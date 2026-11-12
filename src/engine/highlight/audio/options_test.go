package audio

import (
	"errors"
	"math"
	"testing"
)

func TestDefaultAnalysisOptionsAndExplicitZeroVADThresholds(t *testing.T) {
	want := AnalysisOptions{
		VAD: VADOptions{
			NoiseFloorPercentile: 20,
			EnterOffsetDB:        10,
			ExitOffsetDB:         6,
			AbsoluteEnterDBFS:    -50,
			AbsoluteExitDBFS:     -55,
			EnterFrames:          2,
			ExitFrames:           3,
			MinSpeechDurationSec: 0.06,
			MergeSpeechGapSec:    0.20,
			PauseThresholdSec:    0.35,
		},
		Pitch: PitchOptions{
			MinHz:               70,
			MaxHz:               350,
			MinRMS:              0.003,
			MinConfidence:       0.55,
			MaxZeroCrossingRate: 0.30,
			MaxFrames:           DefaultMaxFrames,
		},
		Overlap: ConservativeOverlapDetector{MinConsecutiveFrames: 3, MinConfidence: 0.60},
	}
	if got := DefaultAnalysisOptions(); got != want {
		t.Fatalf("DefaultAnalysisOptions = %+v, want %+v", got, want)
	}
	if got := (AnalysisOptions{}).WithDefaults(); got != want {
		t.Fatalf("zero WithDefaults = %+v, want %+v", got, want)
	}
	if err := (AnalysisOptions{}).Validate(); err != nil {
		t.Fatalf("zero options validation error = %v", err)
	}

	explicit := want
	explicit.VAD.EnterOffsetDB = 0
	explicit.VAD.ExitOffsetDB = 0
	explicit.VAD.AbsoluteEnterDBFS = 0
	explicit.VAD.AbsoluteExitDBFS = 0
	explicit.VAD.MinSpeechDurationSec = 0
	explicit.VAD.MergeSpeechGapSec = 0
	explicit.VAD.PauseThresholdSec = 0
	if got := explicit.WithDefaults(); got != explicit {
		t.Fatalf("complete explicit zero values were defaulted: %+v", got)
	}
	resolved, err := explicit.normalized()
	if err != nil {
		t.Fatalf("explicit zero VAD thresholds rejected: %v", err)
	}
	if resolved != explicit {
		t.Fatalf("explicit zero VAD thresholds changed: got %+v want %+v", resolved, explicit)
	}

	// The old low-level API intentionally retains its historical per-field zero
	// defaults; only the new complete AnalysisOptions path preserves zeros.
	legacy, err := (VADOptions{}).normalized()
	if err != nil {
		t.Fatal(err)
	}
	if legacy != want.VAD {
		t.Fatalf("legacy VAD defaults changed: %+v", legacy)
	}
}

func TestAnalysisOptionsAcceptsDocumentedBoundaries(t *testing.T) {
	options := DefaultAnalysisOptions()
	options.VAD.NoiseFloorPercentile = 99.999
	options.VAD.EnterOffsetDB = 120
	options.VAD.ExitOffsetDB = 120
	options.VAD.AbsoluteEnterDBFS = 0
	options.VAD.AbsoluteExitDBFS = 0
	options.VAD.EnterFrames = 1000
	options.VAD.ExitFrames = 1000
	options.VAD.MinSpeechDurationSec = 86400
	options.VAD.MergeSpeechGapSec = 86400
	options.VAD.PauseThresholdSec = 86400
	options.Pitch.MinHz = 50
	options.Pitch.MaxHz = 500
	options.Pitch.MinRMS = 1
	options.Pitch.MinConfidence = 1
	options.Pitch.MaxZeroCrossingRate = 1
	options.Overlap.MinConsecutiveFrames = 100
	options.Overlap.MinConfidence = 1
	if err := options.Validate(); err != nil {
		t.Fatalf("documented option boundaries rejected: %v", err)
	}
}

func TestAnalysisOptionsRejectsInvalidAndNonFiniteValues(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*AnalysisOptions)
	}{
		{name: "partial configuration is not a default request", mutate: func(o *AnalysisOptions) {
			*o = AnalysisOptions{VAD: VADOptions{NoiseFloorPercentile: 20}}
		}},
		{name: "zero noise percentile", mutate: func(o *AnalysisOptions) { o.VAD.NoiseFloorPercentile = 0 }},
		{name: "noise percentile at hundred", mutate: func(o *AnalysisOptions) { o.VAD.NoiseFloorPercentile = 100 }},
		{name: "NaN noise percentile", mutate: func(o *AnalysisOptions) { o.VAD.NoiseFloorPercentile = math.NaN() }},
		{name: "negative enter offset", mutate: func(o *AnalysisOptions) { o.VAD.EnterOffsetDB = -1 }},
		{name: "enter offset above maximum", mutate: func(o *AnalysisOptions) { o.VAD.EnterOffsetDB = 121 }},
		{name: "exit offset above enter", mutate: func(o *AnalysisOptions) { o.VAD.ExitOffsetDB = 11 }},
		{name: "absolute enter below silence floor", mutate: func(o *AnalysisOptions) { o.VAD.AbsoluteEnterDBFS = SilenceDBFS - 1 }},
		{name: "absolute exit above enter", mutate: func(o *AnalysisOptions) { o.VAD.AbsoluteExitDBFS = -40 }},
		{name: "infinite VAD duration", mutate: func(o *AnalysisOptions) { o.VAD.MinSpeechDurationSec = math.Inf(1) }},
		{name: "negative merge gap", mutate: func(o *AnalysisOptions) { o.VAD.MergeSpeechGapSec = -0.01 }},
		{name: "unbounded pause threshold", mutate: func(o *AnalysisOptions) { o.VAD.PauseThresholdSec = 86401 }},
		{name: "zero enter frames", mutate: func(o *AnalysisOptions) { o.VAD.EnterFrames = 0 }},
		{name: "too many exit frames", mutate: func(o *AnalysisOptions) { o.VAD.ExitFrames = 1001 }},
		{name: "pitch minimum below bound", mutate: func(o *AnalysisOptions) { o.Pitch.MinHz = 49 }},
		{name: "pitch maximum above bound", mutate: func(o *AnalysisOptions) { o.Pitch.MaxHz = 501 }},
		{name: "inverted pitch window", mutate: func(o *AnalysisOptions) { o.Pitch.MinHz = o.Pitch.MaxHz }},
		{name: "zero pitch RMS", mutate: func(o *AnalysisOptions) { o.Pitch.MinRMS = 0 }},
		{name: "NaN pitch confidence", mutate: func(o *AnalysisOptions) { o.Pitch.MinConfidence = math.NaN() }},
		{name: "infinite zero crossing threshold", mutate: func(o *AnalysisOptions) { o.Pitch.MaxZeroCrossingRate = math.Inf(1) }},
		{name: "lowered pitch resource limit", mutate: func(o *AnalysisOptions) { o.Pitch.MaxFrames = 1 }},
		{name: "raised pitch resource limit", mutate: func(o *AnalysisOptions) { o.Pitch.MaxFrames = DefaultMaxFrames + 1 }},
		{name: "zero overlap run", mutate: func(o *AnalysisOptions) { o.Overlap.MinConsecutiveFrames = 0 }},
		{name: "overlap run above maximum", mutate: func(o *AnalysisOptions) { o.Overlap.MinConsecutiveFrames = 101 }},
		{name: "zero overlap confidence", mutate: func(o *AnalysisOptions) { o.Overlap.MinConfidence = 0 }},
		{name: "overlap confidence above one", mutate: func(o *AnalysisOptions) { o.Overlap.MinConfidence = 1.01 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := DefaultAnalysisOptions()
			test.mutate(&options)
			if err := options.Validate(); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("Validate error = %v, want ErrInvalidRequest", err)
			}
		})
	}
}
