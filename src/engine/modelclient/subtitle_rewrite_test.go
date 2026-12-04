package modelclient_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	mc "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

type rewriteReceipts struct {
	mu         sync.Mutex
	snapshots  []mc.RuntimeSnapshot
	completion *mc.RuntimeCompletion
	rejected   int
}

func (r *rewriteReceipts) record(snapshot mc.RuntimeSnapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snapshots = append(r.snapshots, snapshot)
	return nil
}
func (r *rewriteReceipts) complete(completion mc.RuntimeCompletion) error {
	if err := completion.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.completion = &completion
	return nil
}
func (r *rewriteReceipts) reject(mc.RuntimeSnapshot, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rejected++
	return nil
}

func rewriteBinding() (mc.ExecutionBindingRef, mc.ExecutionComponentRef) {
	return mc.ExecutionBindingRef{Scene: mc.SceneSubtitleRewrite, Revision: 1, SHA256: strings.Repeat("a", 64)},
		mc.ExecutionComponentRef{ID: "llama-runtime", Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: mc.SubtitleRewriteProtocol}
}

func rewriteClient(t *testing.T, handler func(modelcentertest.Request) modelcentertest.Response) (*mc.RuntimeClient, mc.RewriteInput, *modelcentertest.Center, *rewriteReceipts) {
	t.Helper()
	return rewriteClientWithOptions(t, handler, modelcentertest.Options{})
}

func rewriteClientWithOptions(t *testing.T, handler func(modelcentertest.Request) modelcentertest.Response, options modelcentertest.Options) (*mc.RuntimeClient, mc.RewriteInput, *modelcentertest.Center, *rewriteReceipts) {
	t.Helper()
	options.Handler = handler
	center := modelcentertest.New(options)
	t.Cleanup(center.Close)
	shared, err := mc.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	binding, component := rewriteBinding()
	session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-task", []string{mc.SceneSubtitleRewrite}, []mc.ExecutionBindingRef{binding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shared.CloseRuntimeSession(context.Background(), session) })
	runtime := mc.NewRuntimeClient(shared)
	t.Cleanup(runtime.CloseIdleConnections)
	receipts := &rewriteReceipts{}
	input := mc.RewriteInput{Session: session, Binding: binding, Component: component, Record: receipts.record, Complete: receipts.complete, Reject: receipts.reject}
	return runtime, input, center, receipts
}

func successfulRewrite(request modelcentertest.Request) modelcentertest.Response {
	items := make([]mc.RuntimeRewriteItem, len(request.Body.Rewrite.Cues))
	for i, cue := range request.Body.Rewrite.Cues {
		items[i] = mc.RuntimeRewriteItem{ID: cue.ID, Text: cue.Text + "！"}
	}
	return modelcentertest.Response{Rewrite: &mc.RuntimeRewriteResult{Items: items}}
}

func TestRuntimeRewriteLifecycleReceiptAndAck(t *testing.T) {
	runtime, input, center, receipts := rewriteClient(t, successfulRewrite)
	input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "第一句", ContextAfter: "第二句"}, {ID: "cue-2", Text: "第二句", ContextBefore: "第一句"}}
	result, err := runtime.RewriteSubtitles(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || result.Items[0].ID != "cue-1" || result.Items[1].Text != "第二句！" {
		t.Fatalf("rewrite result: %+v", result)
	}
	requests := center.Requests()
	if len(requests) != 1 || requests[0].Scene != mc.SceneSubtitleRewrite || requests[0].SessionID == "" || requests[0].TaskID != "subtitle-task" || requests[0].Body.Component.Protocol != mc.SubtitleRewriteProtocol {
		t.Fatalf("runtime request: %+v", requests)
	}
	if requests[0].Body.Rewrite.Cues[0].ContextAfter != "第二句" {
		t.Fatal("cue context was not preserved")
	}
	receipts.mu.Lock()
	defer receipts.mu.Unlock()
	if receipts.completion == nil || len(receipts.snapshots) < 3 || !receipts.snapshots[len(receipts.snapshots)-1].Acknowledged {
		t.Fatalf("receipt/ack lifecycle: completion=%v snapshots=%+v", receipts.completion != nil, receipts.snapshots)
	}
	frozen := *receipts.completion
	frozen.Body.Rewrite.Cues[0].Text = "tampered"
	if frozen.Validate() == nil {
		t.Fatal("receipt body hash did not detect mutation")
	}
}

func TestRuntimeRewriteReconnectsEventCursorWithoutResubmit(t *testing.T) {
	runtime, input, center, receipts := rewriteClientWithOptions(t, successfulRewrite, modelcentertest.Options{DropFirstEventStream: true})
	input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
	result, err := runtime.RewriteSubtitles(context.Background(), input)
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("reconnect result=%+v err=%v", result, err)
	}
	if len(center.Requests()) != 1 || center.EventRequests() != 2 {
		t.Fatalf("reconnect submissions=%d event connections=%d", len(center.Requests()), center.EventRequests())
	}
	cursors := center.EventCursors()
	if len(cursors) != 2 || cursors[0] != 0 || cursors[1] != 1 {
		t.Fatalf("reconnect did not resume after the delivered event: cursors=%v", cursors)
	}
	receipts.mu.Lock()
	defer receipts.mu.Unlock()
	if receipts.completion == nil {
		t.Fatal("reconnect lost completion receipt")
	}
}

func TestRuntimeRewriteEventRetryPolicyAndCancellation(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		connections int
	}{
		{name: "permanent", status: 400, connections: 1},
		{name: "cursor_expired", status: 410, connections: 1},
		{name: "transient_bounded", status: 500, connections: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime, input, center, _ := rewriteClientWithOptions(t, successfulRewrite, modelcentertest.Options{EventHTTPStatus: test.status})
			input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
			if _, err := runtime.RewriteSubtitles(context.Background(), input); err == nil {
				t.Fatal("event HTTP failure succeeded")
			}
			if len(center.Requests()) != 1 || center.EventRequests() != test.connections {
				t.Fatalf("submissions=%d event connections=%d want=%d", len(center.Requests()), center.EventRequests(), test.connections)
			}
			_, cancelCalls, ok := center.Snapshot(center.Requests()[0].RequestID)
			if !ok || cancelCalls != 1 {
				t.Fatalf("submitted failed job was not cancelled once: ok=%v cancel=%d", ok, cancelCalls)
			}
		})
	}
}

func TestRuntimeRewriteStableFailures(t *testing.T) {
	t.Run("binding_missing", func(t *testing.T) {
		runtime, input, center, _ := rewriteClient(t, successfulRewrite)
		input.Binding.Revision = 2
		input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
		if _, err := runtime.RewriteSubtitles(context.Background(), input); !errors.Is(err, mc.ErrCenterBindingMissing) {
			t.Fatalf("error=%v", err)
		}
		if len(center.Requests()) != 0 {
			t.Fatal("unauthorized binding reached transport")
		}
	})
	t.Run("model_failed", func(t *testing.T) {
		runtime, input, center, receipts := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response {
			return modelcentertest.Response{Code: "center_llama_inference_failed"}
		})
		input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
		if _, err := runtime.RewriteSubtitles(context.Background(), input); !errors.Is(err, mc.ErrSubtitleRewriteFailed) {
			t.Fatalf("error=%v", err)
		}
		if receipts.completion != nil {
			t.Fatal("failed inference produced a completion")
		}
		_, cancelCalls, ok := center.Snapshot(center.Requests()[0].RequestID)
		if center.EventRequests() != 1 || !ok || cancelCalls != 1 {
			t.Fatalf("terminal failure retried or leaked: events=%d ok=%v cancel=%d", center.EventRequests(), ok, cancelCalls)
		}
	})
	for _, response := range []modelcentertest.Response{
		{Rewrite: &mc.RuntimeRewriteResult{Items: []mc.RuntimeRewriteItem{{ID: "other", Text: "错位"}}}},
		{Rewrite: &mc.RuntimeRewriteResult{Items: []mc.RuntimeRewriteItem{}}},
		{Rewrite: &mc.RuntimeRewriteResult{Items: []mc.RuntimeRewriteItem{{ID: "cue-1", Text: ""}}}},
	} {
		runtime, input, _, receipts := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response { return response })
		input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
		if _, err := runtime.RewriteSubtitles(context.Background(), input); !errors.Is(err, mc.ErrSubtitleRewriteInvalid) {
			t.Fatalf("invalid output error=%v", err)
		}
		if receipts.rejected != 1 {
			t.Fatal("invalid successful result was not rejected before ack")
		}
	}
}

func TestRuntimeRewriteRejectFailureStillRejectsWithoutAck(t *testing.T) {
	runtime, input, center, receipts := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response {
		return modelcentertest.Response{Rewrite: &mc.RuntimeRewriteResult{Items: []mc.RuntimeRewriteItem{{ID: "wrong", Text: "文本"}}}}
	})
	input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
	input.Reject = func(snapshot mc.RuntimeSnapshot, code string) error {
		_ = receipts.reject(snapshot, code)
		return errors.New("private reject path")
	}
	_, err := runtime.RewriteSubtitles(context.Background(), input)
	if !errors.Is(err, mc.ErrSubtitleRewriteInvalid) || strings.Contains(err.Error(), "private") {
		t.Fatalf("reject receipt error=%v", err)
	}
	snapshot, cancelCalls, ok := center.Snapshot(center.Requests()[0].RequestID)
	if !ok || snapshot.State != "succeeded" || snapshot.Acknowledged || cancelCalls != 1 || receipts.rejected != 1 {
		t.Fatalf("reject failure lifecycle: snapshot=%+v cancel=%d rejected=%d", snapshot, cancelCalls, receipts.rejected)
	}
}

func TestRuntimeRewriteRejectsFactChangesBeforeReceipt(t *testing.T) {
	for _, test := range []struct{ name, before, after string }{
		{name: "number", before: "这里有 12 个苹果。", after: "这里有 13 个苹果。"},
		{name: "added_fact", before: "今天交付。", after: "今天交付，并新增 2 个条件。"},
		{name: "negation", before: "现在不能离开。", after: "现在能离开。"},
		{name: "person", before: "张三说：“今天出发。”", after: "李四说：“今天出发。”"},
		{name: "work", before: "《红楼梦》很经典。", after: "《西游记》很经典。"},
		{name: "latin_name", before: "OpenCC 保持标点。", after: "OtherCC 保持标点。"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime, input, _, receipts := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response {
				return modelcentertest.Response{Rewrite: &mc.RuntimeRewriteResult{Items: []mc.RuntimeRewriteItem{{ID: "cue-1", Text: test.after}}}}
			})
			input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: test.before}}
			if _, err := runtime.RewriteSubtitles(context.Background(), input); !errors.Is(err, mc.ErrSubtitleRewriteInvalid) {
				t.Fatalf("error=%v", err)
			}
			if receipts.completion != nil || receipts.rejected != 1 {
				t.Fatalf("unsafe result reached receipt/ack: completion=%v rejected=%d", receipts.completion != nil, receipts.rejected)
			}
		})
	}
}

func assertRewriteCancelled(t *testing.T, center *modelcentertest.Center, receipts *rewriteReceipts) {
	t.Helper()
	requests := center.Requests()
	if len(requests) != 1 {
		t.Fatalf("submissions=%d", len(requests))
	}
	snapshot, cancelCalls, ok := center.Snapshot(requests[0].RequestID)
	if !ok || cancelCalls != 1 || snapshot.State != "cancelled" || snapshot.Code != "center_job_cancelled" || snapshot.Acknowledged {
		t.Fatalf("center cancellation evidence: snapshot=%+v cancel_calls=%d found=%v", snapshot, cancelCalls, ok)
	}
	receipts.mu.Lock()
	defer receipts.mu.Unlock()
	if len(receipts.snapshots) == 0 {
		t.Fatal("no runtime snapshots were recorded")
	}
	last := receipts.snapshots[len(receipts.snapshots)-1]
	if last.State != "cancelled" || last.Code != "center_job_cancelled" {
		t.Fatalf("cancel snapshot was not recorded: %+v", last)
	}
}

func TestRuntimeRewriteUnavailableCancellationAndTimeout(t *testing.T) {
	t.Run("unavailable", func(t *testing.T) {
		runtime, input, center, _ := rewriteClient(t, successfulRewrite)
		input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
		center.Close()
		if _, err := runtime.RewriteSubtitles(context.Background(), input); !errors.Is(err, mc.ErrCenterUnavailable) {
			t.Fatalf("error=%v", err)
		}
		if diagnostic := mc.SubtitleDiagnostic(mc.ErrCenterUnavailable); strings.Contains(diagnostic, "http") || !strings.Contains(diagnostic, "模型中心") {
			t.Fatalf("unsafe diagnostic %q", diagnostic)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		runtime, input, center, receipts := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response { return modelcentertest.Response{Hold: true} })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		baseRecord := input.Record
		input.Record = func(snapshot mc.RuntimeSnapshot) error {
			cancel()
			return baseRecord(snapshot)
		}
		input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
		if _, err := runtime.RewriteSubtitles(ctx, input); !errors.Is(err, context.Canceled) {
			t.Fatalf("error=%v", err)
		}
		assertRewriteCancelled(t, center, receipts)
	})
	t.Run("timeout", func(t *testing.T) {
		runtime, input, center, receipts := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response { return modelcentertest.Response{Hold: true} })
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
		if _, err := runtime.RewriteSubtitles(ctx, input); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error=%v", err)
		}
		assertRewriteCancelled(t, center, receipts)
	})
}

func TestRewriterPreservesCueMetadata(t *testing.T) {
	runtime, input, _, _ := rewriteClient(t, successfulRewrite)
	var progress []mc.RuntimeProgress
	rewriter := mc.Rewriter{
		Runtime: runtime, Session: input.Session, Binding: input.Binding, Component: input.Component,
		Record: input.Record, Complete: input.Complete, Reject: input.Reject,
		Progress: func(update mc.RuntimeProgress) error { progress = append(progress, update); return nil },
	}
	cues := []mc.SubtitleCue{{ID: "cue-1", StartSec: 1.25, EndSec: 2.75, SourceText: "文本", Text: "不应发送给模型", Origin: mc.SubtitleOriginSidecar}}
	output, err := rewriter.Rewrite(context.Background(), cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(output) != 1 || output[0].ID != cues[0].ID || output[0].StartSec != cues[0].StartSec || output[0].EndSec != cues[0].EndSec || output[0].SourceText != cues[0].SourceText || output[0].Origin != cues[0].Origin || output[0].Text != "文本！" {
		t.Fatalf("metadata changed: input=%+v output=%+v", cues, output)
	}
	if len(progress) != 1 || progress[0].Stage != "cues" || progress[0].Completed != 1 || progress[0].Total != 1 {
		t.Fatalf("cue progress=%+v", progress)
	}
}

func TestRuntimeRewriteDurableReceiptGate(t *testing.T) {
	runtime, input, center, receipts := rewriteClient(t, successfulRewrite)
	input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
	input.Complete = func(mc.RuntimeCompletion) error { return errors.New("private disk failure must not escape") }
	_, err := runtime.RewriteSubtitles(context.Background(), input)
	if !errors.Is(err, mc.ErrSubtitleRewriteFailed) || strings.Contains(err.Error(), "private disk") {
		t.Fatalf("receipt error=%v", err)
	}
	requests := center.Requests()
	snapshot, cancelCalls, ok := center.Snapshot(requests[0].RequestID)
	if !ok || snapshot.State != "succeeded" || snapshot.Acknowledged || cancelCalls != 1 || receipts.rejected != 1 || receipts.completion != nil {
		t.Fatalf("durable failure lifecycle: snapshot=%+v cancel=%d rejected=%d completion=%v", snapshot, cancelCalls, receipts.rejected, receipts.completion != nil)
	}
}

func TestRuntimeRewriteRecordFailureCleansUpWithoutAck(t *testing.T) {
	for _, stage := range []string{"submitted", "succeeded"} {
		t.Run(stage, func(t *testing.T) {
			runtime, input, center, receipts := rewriteClient(t, successfulRewrite)
			input.Cues = []mc.RuntimeRewriteCue{{ID: "cue-1", Text: "文本"}}
			baseRecord := input.Record
			input.Record = func(snapshot mc.RuntimeSnapshot) error {
				if snapshot.State == "queued" && stage == "submitted" || snapshot.State == "succeeded" && stage == "succeeded" {
					return errors.New("private receipt path must not escape")
				}
				return baseRecord(snapshot)
			}
			_, err := runtime.RewriteSubtitles(context.Background(), input)
			if !errors.Is(err, mc.ErrCenterUnavailable) || strings.Contains(err.Error(), "private") {
				t.Fatalf("record failure error=%v", err)
			}
			requests := center.Requests()
			snapshot, cancelCalls, ok := center.Snapshot(requests[0].RequestID)
			if !ok || snapshot.Acknowledged || cancelCalls != 1 || receipts.completion != nil {
				t.Fatalf("record failure lifecycle: snapshot=%+v cancel=%d completion=%v", snapshot, cancelCalls, receipts.completion != nil)
			}
			if stage == "submitted" && snapshot.State != "cancelled" || stage == "succeeded" && snapshot.State != "succeeded" {
				t.Fatalf("unexpected terminal state=%s", snapshot.State)
			}
		})
	}
}
