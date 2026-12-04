package pipeline

import (
	"context"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecore/events"
	"fengshen-slicer/engine/internal/shared/subtitlecore/imgx"
	"fengshen-slicer/engine/internal/shared/subtitlecore/repair"
)

func TestComputeBandOddNormalizedGeometry(t *testing.T) {
	cases := []struct {
		h     int
		start float64
		y, bh int
	}{{721, .58, 418, 302}, {720, .58, 418, 302}, {481, .75, 360, 120}, {5, .9, 0, 4}}
	for _, tc := range cases {
		b, err := ComputeBand(tc.h, tc.start)
		if err != nil {
			t.Fatalf("ComputeBand(%d): %v", tc.h, err)
		}
		if b.Y != tc.y || b.H != tc.bh {
			t.Errorf("ComputeBand(%d,%v)=%+v want y=%d h=%d", tc.h, tc.start, b, tc.y, tc.bh)
		}
		if b.Y%2 != 0 || b.H%2 != 0 || b.Y+b.H > tc.h || b.H < 2 {
			t.Errorf("invalid crop %+v for %d", b, tc.h)
		}
	}
	for _, start := range []float64{0, .49, 1, 1.2} {
		if _, err := ComputeBand(720, start); err == nil {
			t.Errorf("start %v accepted", start)
		}
	}
	// A 90-degree rotation swaps dimensions before this function is called;
	// normalized portrait height therefore yields the same invariants.
	b, err := ComputeBand(1080, .58)
	if err != nil || b.Y+b.H > 1080 {
		t.Fatalf("portrait normalized band=%+v err=%v", b, err)
	}
}

func TestEventClosePaddingAndCutIsolation(t *testing.T) {
	r := imgx.Rect{X: 20, Y: 30, W: 100, H: 20}
	evs := []events.Event{{StartF: 2, EndF: 4, Start: .08, End: .2, Box: r}, {StartF: 8, EndF: 10, Start: .32, End: .44, Box: r}}
	shots := make([]int, 20)
	closed := CloseEvents(evs, shots, 4, .5)
	if len(closed) != 1 || closed[0].StartF != 2 || closed[0].EndF != 10 {
		t.Fatalf("close=%+v", closed)
	}
	shots[4], shots[8] = 0, 1
	if got := CloseEvents(evs, shots, 4, .5); len(got) != 2 {
		t.Fatalf("events merged across shots: %+v", got)
	}
	padded := PadEvents(evs, 2, 20, 25)
	if padded[0].StartF != 0 || padded[0].EndF != 6 || padded[1].StartF != 7 || padded[1].EndF != 12 {
		t.Fatalf("padding=%+v", padded)
	}
}

func TestCoverageAndHighRiskList(t *testing.T) {
	p := &Plan{Events: []events.Event{{StartF: 0, EndF: 2, Start: 0, End: .12}, {StartF: 3, EndF: 4, Start: .12, End: .2}}}
	stats := []repair.FrameStat{{Masked: 100, Real: 90}, {Masked: 100, Real: 80}, {Masked: 0}, {Masked: 50, Real: 10}, {Masked: 50, Real: 10}}
	covs, mean, frames := coverage(p, stats)
	if frames != 4 || len(covs) != 2 || covs[0].Coverage < .849 || covs[0].Coverage > .851 || covs[1].Coverage != .2 {
		t.Fatalf("coverage=%+v frames=%d", covs, frames)
	}
	if mean < .632 || mean > .634 {
		t.Fatalf("mean=%f", mean)
	}
	risks := coverageRisks(covs, .65)
	if len(risks) != 1 || risks[0].Event != 2 || risks[0].Code != "low_repair_coverage" {
		t.Fatalf("risks=%+v", risks)
	}
}

func TestOptionRoutingRejectsExperimentalEngines(t *testing.T) {
	for _, engine := range []string{"propainter", "diffuseraser", "wan", "sam2", "unknown"} {
		if _, err := normalizeOptions(RemoveOptions{Engine: engine}); err == nil {
			t.Errorf("engine %q accepted", engine)
		}
	}
	for _, engine := range []string{"temporal", "delogo"} {
		if _, err := normalizeOptions(RemoveOptions{Engine: engine}); err != nil {
			t.Errorf("%s: %v", engine, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Remove(ctx, RemoveRequest{}, DefaultOptions(), nil); err == nil {
		t.Fatal("canceled public Remove succeeded")
	}
	if _, err := Verify(ctx, "", DefaultOptions()); err == nil {
		t.Fatal("canceled public Verify succeeded")
	}
}
