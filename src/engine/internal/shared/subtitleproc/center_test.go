package subtitleproc

import (
	"context"
	"errors"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

type centerPathSidecar struct {
	results map[string][]modelclient.SubtitleCue
	found   map[string]bool
	errs    map[string]error
	calls   []string
}

func (s *centerPathSidecar) SidecarCues(context.Context) ([]modelclient.SubtitleCue, bool, error) {
	return nil, false, nil
}

func (s *centerPathSidecar) SidecarCuesForPath(_ context.Context, path string) ([]modelclient.SubtitleCue, bool, error) {
	s.calls = append(s.calls, path)
	return s.results[path], s.found[path], s.errs[path]
}

type centerSegmentRecorder struct {
	segments []subtitlecue.SourceSegment
	items    []modelclient.RuntimeTranscriptItem
}

func (r *centerSegmentRecorder) TranscribeSegment(_ context.Context, segment subtitlecue.SourceSegment) ([]modelclient.RuntimeTranscriptItem, error) {
	r.segments = append(r.segments, segment)
	if r.items != nil {
		return append([]modelclient.RuntimeTranscriptItem(nil), r.items...), nil
	}
	return []modelclient.RuntimeTranscriptItem{{StartSec: 0, EndSec: segment.SourceEnd - segment.SourceStart, Text: "补转写"}}, nil
}

func multiSourceCenterPlan() subtitlecue.CompositionPlan {
	return subtitlecue.CompositionPlan{Duration: 2, Segments: []subtitlecue.SourceSegment{
		{SourcePath: "E01.mp4", SourceStart: 10, SourceEnd: 11, OutputStart: 0, OutputEnd: 1, Speed: 1},
		{SourcePath: "E02.mp4", SourceStart: 20, SourceEnd: 21, OutputStart: 1, OutputEnd: 2, Speed: 1},
	}}
}

func newDirectCenterRewriter(t *testing.T, rewrite func(modelclient.RuntimeRewriteInput) modelclient.RuntimeRewriteResult) (*CenterRewriter, *int) {
	t.Helper()
	center := modelcentertest.New(modelcentertest.Options{Handler: func(request modelcentertest.Request) modelcentertest.Response {
		if request.Scene != modelclient.SceneSubtitleRewrite || request.Body.Rewrite == nil {
			t.Errorf("unexpected rewrite request: %+v", request)
			return modelcentertest.Response{Code: "center_request_invalid"}
		}
		result := rewrite(*request.Body.Rewrite)
		return modelcentertest.Response{Rewrite: &result}
	}})
	t.Cleanup(center.Close)
	shared, err := modelclient.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	binding := modelclient.ExecutionBindingRef{Scene: modelclient.SceneSubtitleRewrite, Revision: 1, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	component := modelclient.ExecutionComponentRef{ID: "llama-runtime", Version: "v1", ManifestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Protocol: modelclient.SubtitleRewriteProtocol}
	session, err := shared.OpenRuntimeSession(context.Background(), "center-rewriter-direct", []string{modelclient.SceneSubtitleRewrite}, []modelclient.ExecutionBindingRef{binding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shared.CloseRuntimeSession(context.Background(), session) })
	runtime := modelclient.NewRuntimeClient(shared)
	t.Cleanup(runtime.CloseIdleConnections)
	completeCalls := 0
	return &CenterRewriter{Rewriter: &modelclient.Rewriter{
		Runtime: runtime, Session: session, Binding: binding, Component: component,
		Record:   func(modelclient.RuntimeSnapshot) error { return nil },
		Reject:   func(modelclient.RuntimeSnapshot, string) error { return nil },
		Complete: func(modelclient.RuntimeCompletion) error { completeCalls++; return nil },
	}}, &completeCalls
}

func directCenterCue() subtitlecue.Cue {
	return subtitlecue.Cue{ID: "cue-1", SourceStart: 1.25, SourceEnd: 2.75, Start: 1.25, End: 2.75, SourceText: "张三说，他没有迟到。", FinalText: "张三说，他没有迟到。", Origin: subtitlecue.OriginSidecar}
}

func TestCenterRewriterDirectHTTPAndEvidence(t *testing.T) {
	rewriter, completeCalls := newDirectCenterRewriter(t, func(input modelclient.RuntimeRewriteInput) modelclient.RuntimeRewriteResult {
		if len(input.Cues) != 1 || input.Cues[0].ID != "cue-1" || input.Cues[0].Text != "张三说，他没有迟到。" {
			t.Errorf("rewrite input = %+v", input)
		}
		return modelclient.RuntimeRewriteResult{Items: []modelclient.RuntimeRewriteItem{{ID: "cue-1", Text: "张三说，他没有迟到"}}}
	})
	texts, err := rewriter.Rewrite(context.Background(), []subtitlecue.Cue{directCenterCue()})
	if err != nil || len(texts) != 1 || texts[0] != "张三说，他没有迟到" || *completeCalls != 1 {
		t.Fatalf("rewrite texts=%v calls=%d err=%v", texts, *completeCalls, err)
	}
	evidence := rewriter.Evidence()
	if evidence.Operation != "rewrite" || evidence.SessionID == "" || evidence.JobID == "" || evidence.Receipt == "" ||
		evidence.BindingRevision != 1 || evidence.ComponentID != "llama-runtime" || evidence.ComponentVersion != "v1" || evidence.ComponentRevision == "" {
		t.Fatalf("evidence = %+v", evidence)
	}
}

func TestCenterRewriterMapsFinalCueTimelineAndCleanedText(t *testing.T) {
	rewriter, completeCalls := newDirectCenterRewriter(t, func(input modelclient.RuntimeRewriteInput) modelclient.RuntimeRewriteResult {
		if len(input.Cues) != 2 || input.Cues[0].ID != "cue-1" || input.Cues[1].ID != "cue-2" ||
			input.Cues[0].Text != "第一句" || input.Cues[1].Text != "第二句" ||
			input.Cues[0].ContextAfter != "第二句" || input.Cues[1].ContextBefore != "第一句" {
			t.Errorf("rewrite did not receive cleaned final-order cues: %+v", input.Cues)
		}
		return modelclient.RuntimeRewriteResult{Items: []modelclient.RuntimeRewriteItem{{ID: "cue-1", Text: "第一句"}, {ID: "cue-2", Text: "第二句"}}}
	})
	cues := []subtitlecue.Cue{
		{ID: "cue-1", SourceStart: 20, SourceEnd: 21, Start: 1, End: 2, SourceText: "  第一句  ", FinalText: "第一句", Origin: subtitlecue.OriginSidecar},
		{ID: "cue-2", SourceStart: 10, SourceEnd: 11, Start: 3, End: 4, SourceText: "<i>第二句</i>", FinalText: "第二句", Origin: subtitlecue.OriginSidecar},
	}
	texts, err := rewriter.Rewrite(context.Background(), cues)
	if err != nil || len(texts) != 2 || texts[0] != "第一句" || texts[1] != "第二句" || *completeCalls != 1 {
		t.Fatalf("final cue mapping texts=%v calls=%d err=%v", texts, *completeCalls, err)
	}
}

func TestCenterRewriterDirectRejectsFactChanges(t *testing.T) {
	for _, output := range []string{"李四说，他没有迟到。", "张三说，他迟到了。", "张三说，他没有迟到两次。", "张三说，他没有迟到，OpenAI 已确认。"} {
		t.Run(output, func(t *testing.T) {
			rewriter, completeCalls := newDirectCenterRewriter(t, func(modelclient.RuntimeRewriteInput) modelclient.RuntimeRewriteResult {
				return modelclient.RuntimeRewriteResult{Items: []modelclient.RuntimeRewriteItem{{ID: "cue-1", Text: output}}}
			})
			texts, err := rewriter.Rewrite(context.Background(), []subtitlecue.Cue{directCenterCue()})
			if !errors.Is(err, modelclient.ErrSubtitleRewriteInvalid) || texts != nil || *completeCalls != 0 || rewriter.Evidence() != (ModelEvidence{}) {
				t.Fatalf("texts=%v calls=%d evidence=%+v err=%v", texts, *completeCalls, rewriter.Evidence(), err)
			}
		})
	}
}

func TestCenterCuesResolveEverySourceBeforeASR(t *testing.T) {
	sidecar := &centerPathSidecar{
		results: map[string][]modelclient.SubtitleCue{
			"E01.mp4": {{ID: "duplicate", StartSec: 10, EndSec: 11, Text: "第一集"}},
			"E02.mp4": {{ID: "duplicate", StartSec: 20, EndSec: 21, Text: "第二集"}},
		},
		found: map[string]bool{"E01.mp4": true, "E02.mp4": true},
	}
	asr := &centerSegmentRecorder{}
	provider := &CenterCues{Sidecar: sidecar, Transcriber: asr}
	cues, err := provider.Cues(context.Background(), "E01.mp4", multiSourceCenterPlan(), "composed.mp4")
	if err != nil || len(cues) != 2 || len(asr.segments) != 0 {
		t.Fatalf("multi-source sidecar failed: %+v %v ASR=%d", cues, err, len(asr.segments))
	}
	if cues[0].ID == cues[1].ID || cues[0].SourcePath != "E01.mp4" || cues[1].SourcePath != "E02.mp4" {
		t.Fatalf("source identity collided: %+v", cues)
	}

	sidecar.errs = map[string]error{"E02.mp4": errors.New("bad second sidecar")}
	if _, err := provider.Cues(context.Background(), "E01.mp4", multiSourceCenterPlan(), "composed.mp4"); !errors.Is(err, modelclient.ErrSubtitleSourceInvalid) || len(asr.segments) != 0 {
		t.Fatalf("later bad sidecar allowed ASR: %v ASR=%d", err, len(asr.segments))
	}

	sidecar.errs = nil
	sidecar.found["E02.mp4"] = false
	sidecar.results["E02.mp4"] = nil
	asr.items = []modelclient.RuntimeTranscriptItem{{StartSec: 0, EndSec: 1, Text: "不应进入已有字幕区间"}, {StartSec: 1, EndSec: 2, Text: "补转写"}}
	cues, err = provider.Cues(context.Background(), "E01.mp4", multiSourceCenterPlan(), "composed.mp4")
	if err != nil || len(cues) != 2 || len(asr.segments) != 1 || asr.segments[0].SourcePath != "composed.mp4" ||
		asr.segments[0].SourceStart != 0 || asr.segments[0].SourceEnd != 2 || cues[0].Start != 0 || cues[0].End != 1 || cues[1].Start != 1 || cues[1].End != 2 || cues[1].SourceText != "补转写" {
		t.Fatalf("supplementary ASR did not use and clip the composed timeline: %+v %v ASR=%+v", cues, err, asr.segments)
	}
}
