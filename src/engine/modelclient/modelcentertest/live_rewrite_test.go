package modelcentertest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	integration "fengshen-slicer/engine/modelclient"
)

func liveRewriteOptIn(t *testing.T) (*integration.Client, integration.BindingSnapshot) {
	t.Helper()
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("set MODEL_CENTER_LIVE=1 and MODEL_CENTER_URL for real-center rewrite")
	}
	base := os.Getenv("MODEL_CENTER_URL")
	if base == "" {
		base = "http://127.0.0.1:18121"
	}
	shared, err := integration.New(base)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := shared.Bindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return shared, selection
}

func durableLiveJSON(path string, value any) (err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	if err = json.NewEncoder(file).Encode(value); err != nil {
		return err
	}
	return file.Sync()
}

func TestLiveCenterRewriteHTTPReceiptLifecycle(t *testing.T) {
	shared, selection := liveRewriteOptIn(t)
	view, ok := selection.Bindings[integration.SceneSubtitleRewrite]
	if !ok {
		t.Fatal("real rewrite harness requires a frozen subtitle.rewrite binding; missing binding is not a pass")
	}
	if view.Component.ID != "llama-runtime" || view.Component.Protocol != integration.SubtitleRewriteProtocol {
		t.Fatalf("unexpected rewrite component protocol: %s/%s", view.Component.ID, view.Component.Protocol)
	}
	session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-live-rewrite", []string{integration.SceneSubtitleRewrite}, []integration.ExecutionBindingRef{view.Ref})
	if err != nil {
		t.Fatal(err)
	}
	defer shared.CloseRuntimeSession(context.Background(), session)
	runtime := integration.NewRuntimeClient(shared)
	defer runtime.CloseIdleConnections()
	queryCompletion := func(completion integration.RuntimeCompletion) (integration.RuntimeSnapshot, error) {
		job, err := runtime.Resume(session, completion.Snapshot, completion.Body)
		if err != nil {
			return integration.RuntimeSnapshot{}, err
		}
		return runtime.Query(context.Background(), session, job)
	}

	dir := t.TempDir()
	sequence := 0
	record := func(snapshot integration.RuntimeSnapshot) error {
		sequence++
		t.Logf("real rewrite snapshot state=%s code=%s", snapshot.State, snapshot.Code)
		return durableLiveJSON(filepath.Join(dir, fmt.Sprintf("snapshot-%03d.json", sequence)), snapshot)
	}
	completionPath := filepath.Join(dir, "completion.json")
	complete := func(completion integration.RuntimeCompletion) error {
		t.Logf("real rewrite completion: %+v", completion.Result.Rewrite)
		if err := completion.Validate(); err != nil {
			return err
		}
		beforeAck, err := queryCompletion(completion)
		if err != nil {
			return err
		}
		if beforeAck.State != "succeeded" || beforeAck.Acknowledged {
			return errors.New("completion was acknowledged before durable persistence")
		}
		return durableLiveJSON(completionPath, completion)
	}
	input := integration.RewriteInput{
		Session: session, Binding: view.Ref, Component: view.Component,
		Cues: []integration.RuntimeRewriteCue{{
			ID: "cue-1", Text: "张三说，他今天没有迟到，2026年会议十点开始。",
			ContextAfter: "《封神》和 OpenAI 都没有改名。",
		}},
		Record: record, Complete: complete,
		Reject: func(integration.RuntimeSnapshot, string) error { return nil },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	result, err := runtime.RewriteSubtitles(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].ID != "cue-1" {
		t.Fatalf("rewrite mapping = %+v", result.Items)
	}
	for _, fact := range []string{"张三", "没有", "2026", "十点"} {
		if !strings.Contains(result.Items[0].Text, fact) {
			t.Fatalf("real rewrite lost required fact %q", fact)
		}
	}
	raw, err := os.ReadFile(completionPath)
	if err != nil {
		t.Fatal(err)
	}
	var durable integration.RuntimeCompletion
	if err = json.Unmarshal(raw, &durable); err != nil || durable.Validate() != nil {
		t.Fatalf("durable completion is invalid: %v", err)
	}
	acknowledged, err := queryCompletion(durable)
	if err != nil || !acknowledged.Acknowledged || acknowledged.State != "succeeded" {
		t.Fatalf("final acknowledgement snapshot=%+v err=%v", acknowledged, err)
	}

	// A second real inference checks conservative semantic rejection independently
	// of the valid per-cue mapping above. The model must not remove the work title.
	factCompletion := filepath.Join(dir, "fact-completion.json")
	factInput := input
	factInput.Cues = []integration.RuntimeRewriteCue{{ID: "cue-fact", Text: "《封神》和 OpenAI 都没有改名。"}}
	factInput.Complete = func(completion integration.RuntimeCompletion) error {
		if err := completion.Validate(); err != nil || completion.Result.Rewrite == nil || len(completion.Result.Rewrite.Items) != 1 {
			return errors.New("real rewrite returned an invalid fact-check completion")
		}
		if !strings.Contains(completion.Result.Rewrite.Items[0].Text, "《封神》") || !strings.Contains(completion.Result.Rewrite.Items[0].Text, "OpenAI") || !strings.Contains(completion.Result.Rewrite.Items[0].Text, "没有") {
			return errors.New("real rewrite lost a protected proper name or negation")
		}
		return durableLiveJSON(factCompletion, completion)
	}
	if _, err = runtime.RewriteSubtitles(ctx, factInput); err != nil {
		t.Fatal(err)
	}
	t.Log("real HTTP rewrite completed session, submit, SSE, result, durable receipts and acknowledgements with protected facts")
}

func TestLiveCenterRewriteStaleAndMissingBinding(t *testing.T) {
	shared, selection := liveRewriteOptIn(t)
	view, ok := selection.Bindings[integration.SceneSubtitleRewrite]
	if !ok {
		// Reuse only the isolated llama component identity to reach admission. The
		// synthetic rewrite ref is deliberately absent; no binding is modified.
		view, ok = selection.Bindings["highlight.score"]
		if !ok || view.Component.ID != "llama-runtime" {
			t.Fatal("an isolated llama binding is required for missing-binding admission")
		}
		view.Ref = integration.ExecutionBindingRef{Scene: integration.SceneSubtitleRewrite, Revision: 1, SHA256: strings.Repeat("0", 64)}
		view.Component.Protocol = integration.SubtitleRewriteProtocol
	}
	for _, stage := range []string{"missing_binding", "stale_revision"} {
		t.Run(stage, func(t *testing.T) {
			ref := view.Ref
			if stage == "stale_revision" {
				if _, exists := selection.Bindings[integration.SceneSubtitleRewrite]; !exists {
					t.Skip("stale revision requires a current rewrite binding")
				}
				ref.Revision++
			} else {
				ref.SHA256 = strings.Repeat("0", 64)
			}
			session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-live-rewrite-admission", []string{integration.SceneSubtitleRewrite}, []integration.ExecutionBindingRef{ref})
			if err != nil {
				t.Fatal(err)
			}
			defer shared.CloseRuntimeSession(context.Background(), session)
			runtime := integration.NewRuntimeClient(shared)
			defer runtime.CloseIdleConnections()
			_, err = runtime.RewriteSubtitles(context.Background(), integration.RewriteInput{
				Session: session, Binding: ref, Component: view.Component,
				Cues:     []integration.RuntimeRewriteCue{{ID: "cue-1", Text: "张三没有迟到。"}},
				Record:   func(integration.RuntimeSnapshot) error { return nil },
				Complete: func(integration.RuntimeCompletion) error { return nil },
				Reject:   func(integration.RuntimeSnapshot, string) error { return nil },
			})
			if !errors.Is(err, integration.ErrCenterBindingMissing) {
				t.Fatalf("admission error = %v", err)
			}
		})
	}
}
