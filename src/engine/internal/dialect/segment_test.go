package dialect

import (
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
