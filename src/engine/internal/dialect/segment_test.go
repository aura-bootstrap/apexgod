package dialect

import (
	"context"
	"testing"

	"apexgod/engine/modelclient"
)

func TestGroupSegmentsMergesAndSplitsOnPunctuation(t *testing.T) {
	items := []modelclient.RuntimeTranscriptItem{
		{StartSec: 0.0, EndSec: 0.6, Text: "你到底"},
		{StartSec: 0.65, EndSec: 1.3, Text: "在干什么"},
		{StartSec: 1.35, EndSec: 2.4, Text: "为什么要骗我？"},
		{StartSec: 3.0, EndSec: 4.5, Text: "我不知道这件事"},
		{StartSec: 4.55, EndSec: 5.6, Text: "别问了"},
	}
	segs, dropped := GroupSegments(items, 6.0, 6.0, 32)
	if dropped != 0 {
		t.Fatalf("unexpected dropped=%d", dropped)
	}
	if len(segs) != 2 {
		t.Fatalf("expected 2 groups got %d: %+v", len(segs), segs)
	}
	if segs[0].Text != "你到底在干什么为什么要骗我？" {
		t.Fatalf("unexpected merged text %q", segs[0].Text)
	}
	if segs[1].StartMS < segs[0].EndMS {
		t.Fatal("overlapping segments")
	}
}

func TestResolveASRVAD(t *testing.T) {
	tr, fa := true, false
	supported := modelclient.ExecutionComponentRef{ID: "whisper-batch", Version: "4979e04-batch-v4-vulkan"}
	oldVer := modelclient.ExecutionComponentRef{ID: "whisper-batch", Version: "4979e04-batch-v1"}
	if resolveASRVAD(modelclient.RuntimeCapability{VADEnabled: nil, Component: &supported}) {
		t.Fatal("nil VADEnabled must stay cue_mode")
	}
	if resolveASRVAD(modelclient.RuntimeCapability{VADEnabled: &fa, Component: &supported}) {
		t.Fatal("VADEnabled=false must stay cue_mode")
	}
	if resolveASRVAD(modelclient.RuntimeCapability{VADEnabled: &tr, Component: &oldVer}) {
		t.Fatal("unsupported whisper-batch version must stay cue_mode")
	}
	if !resolveASRVAD(modelclient.RuntimeCapability{VADEnabled: &tr, Component: &supported}) {
		t.Fatal("VADEnabled=true with supported component must enable silero_vad")
	}
}

func TestGroupSegmentsNonOverlapAnd128Cap(t *testing.T) {
	var items []modelclient.RuntimeTranscriptItem
	for i := 0; i < 300; i++ {
		start := float64(i) * 0.4
		items = append(items, modelclient.RuntimeTranscriptItem{StartSec: start, EndSec: start + 0.35, Text: "嗯"})
	}
	segs, _ := GroupSegments(items, 130.0, 2.0, 24)
	if len(segs) == 0 || len(segs) > 128 {
		t.Fatalf("segment cap violated: %d", len(segs))
	}
	for i := 1; i < len(segs); i++ {
		if segs[i].StartMS < segs[i-1].EndMS || segs[i].EndMS-segs[i].StartMS < 200 {
			t.Fatalf("bad interval at %d: %+v", i, segs[i])
		}
	}
}

func TestSichuanTimbreRouteSteps(t *testing.T) {
	if sc, ok := routeRegistry["scclone"]; ok {
		if len(sc.steps) != 1 || sc.steps[0].scene != "dialect.tts-clone" || sc.steps[0].style != "sichuan_natural" {
			t.Fatalf("scclone steps mismatch: %+v", sc.steps)
		}
	}
	for _, key := range []string{"scseedvc", "sccosyvc"} {
		r, ok := routeRegistry[key]
		if !ok {
			continue
		}
		if len(r.steps) != 2 {
			t.Fatalf("%s steps mismatch: %+v", key, r.steps)
		}
		if r.steps[0].speaker != "uncle_ins" {
			t.Fatalf("%s source speaker = %q, want uncle_ins", key, r.steps[0].speaker)
		}
		if !r.steps[1].refOrigVocals || r.steps[1].speaker != "" {
			t.Fatalf("%s vc step must use original vocals reference and empty speaker: %+v", key, r.steps[1])
		}
	}
}

func TestRuntimeCapabilitiesWithRetry(t *testing.T) {
	t.Run("retries center_unavailable then succeeds", func(t *testing.T) {
		calls := 0
		_, err := runtimeCapabilitiesWithRetry(context.Background(), func(context.Context) (modelclient.RuntimeCapabilities, error) {
			calls++
			if calls < 2 {
				return modelclient.RuntimeCapabilities{}, modelclient.ErrCenterUnavailable
			}
			return modelclient.RuntimeCapabilities{Build: "ok"}, nil
		})
		if err != nil || calls != 2 {
			t.Fatalf("expected retry success with 2 calls, got calls=%d err=%v", calls, err)
		}
	})
	t.Run("does not retry non transient error", func(t *testing.T) {
		calls := 0
		_, err := runtimeCapabilitiesWithRetry(context.Background(), func(context.Context) (modelclient.RuntimeCapabilities, error) {
			calls++
			return modelclient.RuntimeCapabilities{}, modelclient.ErrCenterBindingMissing
		})
		if err == nil || calls != 1 {
			t.Fatalf("expected single attempt on non-transient error, got calls=%d err=%v", calls, err)
		}
	})
}
