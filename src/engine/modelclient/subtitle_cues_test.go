package modelclient_test

import (
	"context"
	"errors"
	"math"
	"testing"

	mc "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

type sidecarSourceFunc func(context.Context) ([]mc.SubtitleCue, bool, error)

func (f sidecarSourceFunc) SidecarCues(ctx context.Context) ([]mc.SubtitleCue, bool, error) {
	return f(ctx)
}

type highlightSourceFunc func(context.Context) ([]mc.SubtitleCue, bool, error)

func (f highlightSourceFunc) HighlightTranscriptCues(ctx context.Context) ([]mc.SubtitleCue, bool, error) {
	return f(ctx)
}

type asrSourceFunc func(context.Context) ([]mc.SubtitleCue, error)

func (f asrSourceFunc) TranscribeSubtitleCues(ctx context.Context) ([]mc.SubtitleCue, error) {
	return f(ctx)
}

func sourceCue(id, text string) mc.SubtitleCue {
	return mc.SubtitleCue{ID: id, StartSec: 0, EndSec: 1, SourceText: text, Text: text}
}

func TestSubtitleSourcePriorityAndInvalidSidecar(t *testing.T) {
	asrCalls := 0
	sources := mc.SubtitleSources{
		Sidecar: sidecarSourceFunc(func(context.Context) ([]mc.SubtitleCue, bool, error) { return nil, false, nil }),
		Highlight: highlightSourceFunc(func(context.Context) ([]mc.SubtitleCue, bool, error) {
			return []mc.SubtitleCue{sourceCue("highlight-1", "已有转写")}, true, nil
		}),
		ASR: asrSourceFunc(func(context.Context) ([]mc.SubtitleCue, error) {
			asrCalls++
			return []mc.SubtitleCue{sourceCue("asr-1", "新转写")}, nil
		}),
	}
	cues, err := mc.RouteSubtitleCues(context.Background(), sources)
	if err != nil || len(cues) != 1 || cues[0].Origin != mc.SubtitleOriginHighlightTranscript || asrCalls != 0 {
		t.Fatalf("highlight reuse failed: %+v %v calls=%d", cues, err, asrCalls)
	}
	sources.Sidecar = sidecarSourceFunc(func(context.Context) ([]mc.SubtitleCue, bool, error) {
		return nil, true, errors.New("private parser detail")
	})
	if _, err = mc.RouteSubtitleCues(context.Background(), sources); !errors.Is(err, mc.ErrSubtitleSourceInvalid) || asrCalls != 0 {
		t.Fatalf("invalid sidecar fell through: %v calls=%d", err, asrCalls)
	}
	sources.Sidecar = sidecarSourceFunc(func(context.Context) ([]mc.SubtitleCue, bool, error) { return nil, true, nil })
	if _, err = mc.RouteSubtitleCues(context.Background(), sources); !errors.Is(err, mc.ErrSubtitleNoSpeech) {
		t.Fatalf("empty sidecar error=%v", err)
	}
	sources.Sidecar = nil
	sources.Highlight = nil
	cues, err = mc.RouteSubtitleCues(context.Background(), sources)
	if err != nil || cues[0].Origin != mc.SubtitleOriginCenterASR || asrCalls != 1 {
		t.Fatalf("ASR fallback failed: %+v %v calls=%d", cues, err, asrCalls)
	}
}

func TestWhisperFinalCueTimestampValidation(t *testing.T) {
	items := []mc.RuntimeTranscriptItem{{StartSec: .25, EndSec: 1.5, Text: "第一句", Words: []mc.RuntimeTranscriptWord{{StartSec: .25, EndSec: 1.5, Text: "第一句"}}}, {StartSec: 1.5, EndSec: 2, Text: "第二句"}}
	cues, err := mc.SubtitleCuesFromTranscript(items, 2)
	if err != nil || len(cues) != 2 || cues[0].ID != "center_asr-000001" || cues[0].Origin != mc.SubtitleOriginCenterASR || cues[0].SourceText != cues[0].Text {
		t.Fatalf("cue adaptation: %+v %v", cues, err)
	}
	for _, bad := range [][]mc.RuntimeTranscriptItem{
		{{StartSec: 0, EndSec: 3, Text: "超出音频"}},
		{{StartSec: 0, EndSec: 2, Text: "重叠"}, {StartSec: 1, EndSec: 2, Text: "重叠"}},
		{{StartSec: 0, EndSec: math.NaN(), Text: "非有限时间"}},
		{{StartSec: 0, EndSec: 1, Text: "   "}},
	} {
		if _, err := mc.SubtitleCuesFromTranscript(bad, 2); !errors.Is(err, mc.ErrSubtitleSourceInvalid) {
			t.Fatalf("invalid timestamps/text accepted: %+v %v", bad, err)
		}
	}
	if _, err := mc.SubtitleCuesFromTranscript(nil, 2); !errors.Is(err, mc.ErrSubtitleNoSpeech) {
		t.Fatalf("empty ASR error=%v", err)
	}
}

func TestRewriterPreservesCueIdentityAndNeverFallsBack(t *testing.T) {
	runtime, input, center, _ := rewriteClient(t, successfulRewrite)
	rewriter := &mc.Rewriter{Runtime: runtime, Session: input.Session, Binding: input.Binding, Component: input.Component, Record: input.Record, Complete: input.Complete, Reject: input.Reject, BatchSize: 1}
	cues := []mc.SubtitleCue{sourceCue("cue-1", "第一句"), sourceCue("cue-2", "第二句"), sourceCue("cue-3", "第三句")}
	cues[1].StartSec, cues[1].EndSec = 1, 2
	cues[2].StartSec, cues[2].EndSec = 2, 3
	for i := range cues {
		cues[i].Origin = mc.SubtitleOriginSidecar
	}
	rewritten, err := rewriter.Rewrite(context.Background(), cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(rewritten) != 3 || rewritten[1].Text != "第二句！" || rewritten[1].SourceText != "第二句" || rewritten[1].StartSec != 1 || rewritten[1].EndSec != 2 || rewritten[1].Origin != mc.SubtitleOriginSidecar {
		t.Fatalf("rewrite changed local identity: %+v", rewritten)
	}
	requests := center.Requests()
	if len(requests) != 3 || requests[1].Body.Rewrite.Cues[0].ContextBefore != "第一句" || requests[1].Body.Rewrite.Cues[0].ContextAfter != "第三句" {
		t.Fatalf("batch context boundaries: %+v", requests)
	}
	failedRuntime, failedInput, _, _ := rewriteClient(t, func(modelcentertest.Request) modelcentertest.Response {
		return modelcentertest.Response{Code: "center_llama_inference_failed"}
	})
	rewriter.Runtime, rewriter.Session, rewriter.Binding, rewriter.Component = failedRuntime, failedInput.Session, failedInput.Binding, failedInput.Component
	rewriter.Record, rewriter.Complete, rewriter.Reject = failedInput.Record, failedInput.Complete, failedInput.Reject
	rewritten, err = rewriter.Rewrite(context.Background(), cues[:1])
	if !errors.Is(err, mc.ErrSubtitleRewriteFailed) || rewritten != nil {
		t.Fatalf("source text used as rewrite fallback: %+v %v", rewritten, err)
	}
}
