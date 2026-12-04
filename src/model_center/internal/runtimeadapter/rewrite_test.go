package runtimeadapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeassets"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimejobs"
	"github.com/aura-bootstrap/fengshen_model_center/internal/upstream/highlight/domain"
)

func TestSubtitleRewritePromptAndStrictResult(t *testing.T) {
	input := &runtimejobs.RewriteInput{Cues: []runtimejobs.RewriteCue{{ID: "cue-1", Text: "你好 世界", ContextBefore: "上一句", ContextAfter: "下一句"}}}
	request, err := buildSubtitleRewriteRequest(input)
	if err != nil {
		t.Fatal(err)
	}
	if request.Temperature != 0 || request.N != 1 || request.MaxTokens < 512 || request.MaxTokens > 8192 || request.ResponseFormat != nil {
		t.Fatalf("unbounded rewrite request: %+v", request)
	}
	if !strings.Contains(request.Grammar, `\"items\"`) || !strings.Contains(request.Grammar, `\"cue-1\"`) {
		t.Fatal("grammar does not pin output mapping")
	}
	valid := `{"items":[{"id":"cue-1","text":"你好，世界！"}]}`
	result, err := parseSubtitleRewriteResult(input, valid)
	if err != nil || len(result.Items) != 1 || result.Items[0].Text != "你好，世界！" {
		t.Fatalf("valid rewrite rejected: %+v %v", result, err)
	}
	for _, content := range []string{
		"```json\n" + valid + "\n```", valid + `{}`, `{"items":null}`,
		`{"items":[{"id":"other","text":"你好"}]}`,
		`{"items":[{"id":"cue-1","text":"你好"},{"id":"cue-1","text":"重复"}]}`,
		`{"items":[{"id":"cue-1","text":""}]}`,
		`{"items":[{"id":"cue-1","text":"你好","extra":true}]}`,
		`{"items":[{"id":"cue-1","id":"cue-1","text":"你好"}]}`,
	} {
		if _, err := parseSubtitleRewriteResult(input, content); err == nil || err.Error() != "subtitle_rewrite_invalid" {
			t.Fatalf("accepted invalid model output %q: %v", content, err)
		}
	}
}

func TestSubtitleRewriteSharesTextSessionIdentity(t *testing.T) {
	resolved := Resolved{ComponentRoot: `C:\component`, Models: []ModelFile{{ModelID: "local-text", Path: `C:\model.gguf`}}}
	resolved.Binding.Scene = "highlight.score"
	resolved.Binding.Ref = integration.ExecutionBindingRef{Scene: "highlight.score", Revision: 1}
	resolved.Binding.Component = integration.ExecutionComponentRef{ID: "llama-runtime", Protocol: domain.CenterLlamaProtocol}
	first, err := llamaCacheIdentity(resolved)
	if err != nil {
		t.Fatal(err)
	}
	resolved.Binding.Scene = "subtitle.rewrite"
	resolved.Binding.Ref = integration.ExecutionBindingRef{Scene: "subtitle.rewrite", Revision: 9}
	resolved.Binding.Component.Protocol = domain.CenterSubtitleRewriteProtocol
	second, err := llamaCacheIdentity(resolved)
	if err != nil || first != second {
		t.Fatal("scene authorization split an otherwise identical text session")
	}
	resolved.Models[0].Path += ".other"
	changed, err := llamaCacheIdentity(resolved)
	if err != nil || changed == first {
		t.Fatal("model identity no longer affects the session cache")
	}
}

func TestSubtitleRewriteLlamaLifecycleAndInvalidRetry(t *testing.T) {
	for _, badGeneration := range []bool{false, true} {
		t.Run(map[bool]string{false: "valid", true: "retry_invalid"}[badGeneration], func(t *testing.T) {
			e, req, resolved, _ := llamaCacheExecutor(t)
			component := req.Body.Component
			component.Protocol = domain.CenterSubtitleRewriteProtocol
			req.Binding.Scene = "subtitle.rewrite"
			req.Body.Component = component
			req.Body.Score = nil
			req.Body.Rewrite = &runtimejobs.RewriteInput{Cues: []runtimejobs.RewriteCue{{ID: "cue-1", Text: "你好 世界"}}}
			resolved.Binding.Scene = req.Binding.Scene
			resolved.Binding.Ref = req.Binding
			resolved.Binding.Component = component
			resolved.Manifest.Protocols = append(resolved.Manifest.Protocols, domain.CenterSubtitleRewriteProtocol)
			helperBadGenOnce.Store(badGeneration)
			t.Cleanup(func() { helperBadGenOnce.Store(false) })
			result, err := e.Execute(context.Background(), req, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !runtimejobs.RewriteResultValid(req.Body.Rewrite, result.Rewrite) || result.Rewrite.Items[0].Text != "你好，世界！" {
				t.Fatalf("unexpected rewrite result: %+v", result)
			}
		})
	}
}

// This harness performs real inference only with explicit assets. A skipped run
// is not evidence of model quality or a passing real-inference harness.
func TestLlamaRealSubtitleRewrite(t *testing.T) {
	if os.Getenv("FENGSHEN_LLAMA_REAL_INFERENCE") != "1" {
		t.Skip("explicit real inference opt-in required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), llamaRealTotalBudget-30*time.Second)
	defer cancel()
	root, manifest, component := llamaRealComponent(t)
	component.Protocol = domain.CenterSubtitleRewriteProtocol
	declared := false
	for _, protocol := range manifest.Protocols {
		declared = declared || protocol == domain.CenterSubtitleRewriteProtocol
	}
	if !declared {
		t.Fatal("category=rewrite_protocol_not_declared")
	}
	paths := filepath.SplitList(os.Getenv("FENGSHEN_LLAMA_REAL_TEXT_MODEL"))
	resolved := llamaRealResolved(t, ctx, root, manifest, component, "subtitle.rewrite", paths)
	input := &runtimejobs.RewriteInput{Cues: []runtimejobs.RewriteCue{
		{ID: "cue-1", Text: "张三说，他今天没有迟到，2026年会议十点开始。", ContextAfter: "《封神》和 OpenAI 都没有改名。"},
		{ID: "cue-2", Text: "《封神》和 OpenAI 都没有改名。", ContextBefore: "张三说，他今天没有迟到，2026年会议十点开始。"},
	}}
	req := runtimejobs.Request{TaskID: "real-subtitle-rewrite", RequestID: "real-subtitle-rewrite-request", SessionID: "real-llama-session", Binding: resolved.Binding.Ref, Body: runtimejobs.Body{Component: component, Rewrite: input}}
	store, err := runtimeassets.New(t.TempDir())
	if err != nil {
		t.Fatal("category=asset_store_failed")
	}
	defer store.Close()
	e, err := New(func(context.Context, integration.ExecutionBindingRef, integration.ExecutionComponentRef) (Resolved, error) {
		return resolved, nil
	}, store, t.TempDir())
	if err != nil {
		t.Fatal("category=executor_setup_failed")
	}
	e.launchShim = inProcessShimLauncher(t)
	defer func() {
		if e.Close() != nil {
			t.Error("category=owned_cleanup_failed")
		}
	}()
	result, err := e.Execute(ctx, req, nil)
	if err != nil {
		code := "unclassified"
		if strings.HasPrefix(err.Error(), "center_") || err.Error() == "subtitle_rewrite_invalid" {
			code = err.Error()
		}
		t.Fatalf("real subtitle rewrite failed; category=%s code=%s", llamaHarnessContextCategory(ctx, err), code)
	}
	if !runtimejobs.RewriteResultValid(input, result.Rewrite) {
		t.Fatal("real rewrite violated per-cue mapping or conservative fact protection")
	}
	required := [][]string{{"张三", "没有", "2026", "十点"}, {"《封神》", "OpenAI", "没有"}}
	for i, item := range result.Rewrite.Items {
		for _, fact := range required[i] {
			if !strings.Contains(item.Text, fact) {
				t.Fatalf("real rewrite lost required fact %q in cue %s: %q", fact, item.ID, item.Text)
			}
		}
	}
	t.Logf("real subtitle rewrite passed with %d mapped, fact-preserving cues", len(result.Rewrite.Items))
}
