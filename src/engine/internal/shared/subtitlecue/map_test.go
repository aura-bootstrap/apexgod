package subtitlecue

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func mappingCue(id string, start, end float64) Cue {
	return Cue{ID: id, SourceStart: start, SourceEnd: end, SourceText: "原文-" + id, FinalText: "原文-" + id, Origin: OriginSidecar}
}

func TestMapFullWindowAndMicroTrim(t *testing.T) {
	t.Run("full and outside omission", func(t *testing.T) {
		got, err := Map([]Cue{mappingCue("in", 1, 2), mappingCue("before", 8, 11), mappingCue("after", 11, 12)},
			[]SourceSegment{{SourceStart: 0, SourceEnd: 10, OutputStart: 0, OutputEnd: 10, Speed: 1}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].ID != "in" || got[1].ID != "before" || got[1].Start != 8 || got[1].End != 10 {
			t.Fatalf("mapped = %#v", got)
		}
	})

	t.Run("window clips both boundaries", func(t *testing.T) {
		got, err := Map([]Cue{mappingCue("left", 9, 11), mappingCue("right", 19, 21), mappingCue("out", 25, 26)},
			[]SourceSegment{{SourceStart: 10, SourceEnd: 20, OutputStart: 0, OutputEnd: 10, Speed: 1}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Start != 0 || got[0].End != 1 || got[1].Start != 9 || got[1].End != 10 {
			t.Fatalf("mapped = %#v", got)
		}
		if got[0].SourceStart != 9 || got[0].SourceEnd != 11 || got[0].SourceText != "原文-left" {
			t.Fatalf("source evidence changed = %#v", got[0])
		}
	})

	t.Run("micro trim uses actual output end", func(t *testing.T) {
		got, err := Map([]Cue{mappingCue("trim", 13, 16)},
			[]SourceSegment{{SourceStart: 10, SourceEnd: 20, OutputStart: 0, OutputEnd: 4, Speed: 1}}, 4)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Start != 3 || got[0].End != 4 {
			t.Fatalf("mapped = %#v", got)
		}
	})
}

func TestMapShuffleSplitAndStableDerivedIDs(t *testing.T) {
	segments := []SourceSegment{
		// Deliberately provide source order rather than output order.
		{SourceStart: 0, SourceEnd: 10, OutputStart: 10, OutputEnd: 20, Speed: 1},
		{SourceStart: 20, SourceEnd: 30, OutputStart: 0, OutputEnd: 10, Speed: 1},
	}
	got, err := Map([]Cue{mappingCue("cross", 0, 30)}, segments, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d: %#v", len(got), got)
	}
	if got[0].ID != "cross-1" || got[0].Start != 0 || got[0].End != 10 || got[0].SourceText != "原文-cross" ||
		got[1].ID != "cross-2" || got[1].Start != 10 || got[1].End != 20 || got[1].SourceText != "原文-cross" {
		t.Fatalf("shuffle split = %#v", got)
	}
	again, err := Map([]Cue{mappingCue("cross", 0, 30)}, segments, 20)
	if err != nil || again[0].ID != got[0].ID || again[1].ID != got[1].ID {
		t.Fatalf("derived IDs not deterministic: %#v, %v", again, err)
	}
}

func TestMapSpeedFrameQuantizationAndTransition(t *testing.T) {
	t.Run("speed", func(t *testing.T) {
		got, err := Map([]Cue{mappingCue("fast", 12, 14)},
			[]SourceSegment{{SourceStart: 10, SourceEnd: 20, OutputStart: 0, OutputEnd: 5, Speed: 2}}, 5)
		if err != nil || len(got) != 1 || got[0].Start != 1 || got[0].End != 2 {
			t.Fatalf("speed map = %#v, %v", got, err)
		}
	})

	t.Run("frame quantization stays inside visible interval", func(t *testing.T) {
		got, err := Map([]Cue{mappingCue("frames", 0.11, 0.39)},
			[]SourceSegment{{SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1, FPS: 10}}, 2)
		if err != nil || len(got) != 1 || got[0].Start != 0.2 || got[0].End != 0.3 {
			t.Fatalf("frame map = %#v, %v", got, err)
		}
	})

	t.Run("transition has no duplicate display", func(t *testing.T) {
		segments := []SourceSegment{
			{SourceStart: 0, SourceEnd: 4, OutputStart: 0, OutputEnd: 2, Speed: 1},
			{SourceStart: 2, SourceEnd: 5, OutputStart: 1.5, OutputEnd: 3.5, Speed: 1, TransitionIn: 0.5},
		}
		got, err := Map([]Cue{mappingCue("xfade", 1.75, 3)}, segments, 3.5)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Start != 1.75 || got[0].End != 2 || got[1].Start != 2 || got[1].End != 2.5 {
			t.Fatalf("transition map = %#v", got)
		}
		if got[0].End > got[1].Start {
			t.Fatalf("transition duplicates cue display: %#v", got)
		}
	})
}

func TestMapRejectsInvalidPlansAndFinalCues(t *testing.T) {
	valid := mappingCue("valid", 0, 1)
	if _, err := Map([]Cue{valid}, []SourceSegment{{SourceStart: 0, SourceEnd: 1, OutputStart: 0, OutputEnd: 1, Speed: 0}}, 1); err == nil {
		t.Fatal("zero speed accepted")
	}
	if _, err := Map([]Cue{valid}, []SourceSegment{{SourceStart: 0, SourceEnd: 1, OutputStart: 0, OutputEnd: 1, Speed: 1}}, 0); err == nil {
		t.Fatal("zero duration accepted")
	}
	if _, err := Map([]Cue{valid, valid}, []SourceSegment{{SourceStart: 0, SourceEnd: 1, OutputStart: 0, OutputEnd: 1, Speed: 1}}, 1); err == nil {
		t.Fatal("duplicate stable IDs accepted")
	}

	overlapping := []Cue{{ID: "b", Start: 0.5, End: 1.5, FinalText: "b"}, {ID: "a", Start: 1, End: 2, FinalText: "a"}}
	if err := Validate(overlapping, 2); err == nil || !strings.Contains(err.Error(), "重叠") {
		t.Fatalf("overlap error = %v", err)
	}
	if err := Validate([]Cue{{ID: "zero", Start: 1, End: 1, FinalText: "zero"}}, 2); err == nil {
		t.Fatal("zero-length cue accepted")
	}
	if err := Validate([]Cue{{ID: "outside", Start: 1, End: 3, FinalText: "outside"}}, 2); err == nil {
		t.Fatal("out-of-duration cue accepted")
	}
}

// Property: for arbitrary non-overlapping legal source cues and composition
// intervals, mapping never invents out-of-range, zero-length, overlapping or
// unstable cues. Random shuffling of the input plan must not change playback.
func TestMapRandomLegalPlanProperty(t *testing.T) {
	random := rand.New(rand.NewSource(20260316))
	for iteration := 0; iteration < 1000; iteration++ {
		segmentCount := 1 + random.Intn(7)
		segments := make([]SourceSegment, segmentCount)
		outputCursor := 0.0
		sourceCursor := 0.0
		fps := []float64{0, 24, 25, 30000.0 / 1001.0}[random.Intn(4)]
		for i := range segments {
			sourceLength := 0.5 + random.Float64()*4
			speed := 0.5 + random.Float64()*1.5
			outputLength := sourceLength / speed
			segments[i] = SourceSegment{
				SourceStart: sourceCursor, SourceEnd: sourceCursor + sourceLength,
				OutputStart: outputCursor, OutputEnd: outputCursor + outputLength,
				Speed: speed, FPS: fps,
			}
			sourceCursor += sourceLength
			outputCursor += outputLength
		}

		cueCount := 1 + random.Intn(8)
		cues := make([]Cue, 0, cueCount)
		cursor := 0.0
		for i := 0; i < cueCount && cursor < sourceCursor; i++ {
			start := cursor + random.Float64()*0.1
			remaining := sourceCursor - start
			if remaining <= 0.02 {
				break
			}
			end := start + 0.01 + random.Float64()*(remaining-0.01)
			cues = append(cues, mappingCue(fmt.Sprintf("c-%d", i+1), start, end))
			cursor = end + 0.001
		}
		if len(cues) == 0 {
			continue
		}
		random.Shuffle(len(segments), func(i, j int) { segments[i], segments[j] = segments[j], segments[i] })
		got, err := Map(cues, segments, outputCursor)
		if err != nil {
			t.Fatalf("iteration %d: Map error: %v\ncues=%#v\nsegments=%#v", iteration, err, cues, segments)
		}
		if err := Validate(got, outputCursor); err != nil {
			t.Fatalf("iteration %d: %v", iteration, err)
		}
		previousID := ""
		for _, cue := range got {
			if cue.Start < 0 || cue.End > outputCursor || cue.End <= cue.Start {
				t.Fatalf("iteration %d: invalid bounds: %#v", iteration, cue)
			}
			if previousID == cue.ID {
				t.Fatalf("iteration %d: unstable duplicate ID %q", iteration, cue.ID)
			}
			previousID = cue.ID
		}
	}
}
