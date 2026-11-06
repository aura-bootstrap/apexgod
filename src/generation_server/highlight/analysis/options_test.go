package analysis

import (
	"context"
	"math"
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestDefaultOptionsAndZeroValueCompatibility(t *testing.T) {
	want := Options{
		CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
		LongShotStepSec: 30, MinCandidateStartGapSec: 20, StatementPauseSec: 0.6,
		MaxContextExpansionSec: 8, MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35, DuplicateOverlapRatio: 0.5,
	}
	if got := DefaultOptions(); got != want {
		t.Fatalf("DefaultOptions() = %+v, want %+v", got, want)
	}
	if got := (Options{}).WithDefaults(); got != want {
		t.Fatalf("zero WithDefaults() = %+v, want %+v", got, want)
	}
	if err := (Options{}).Validate(); err != nil {
		t.Fatalf("zero options must be valid defaults: %v", err)
	}

	legacy, err := BuildCandidates(1, 125, []float64{0, 125})
	if err != nil {
		t.Fatal(err)
	}
	zero, err := BuildCandidatesWithOptions(1, 125, []float64{0, 125}, Options{})
	if err != nil || !reflect.DeepEqual(zero, legacy) {
		t.Fatalf("zero options changed candidates: zero=%+v legacy=%+v err=%v", zero, legacy, err)
	}

	explicitZeros := want
	explicitZeros.MinCandidateStartGapSec = 0
	explicitZeros.StatementPauseSec = 0
	explicitZeros.MaxContextExpansionSec = 0
	explicitZeros.MaxLeadSec = 0
	explicitZeros.MaxTrailSec = 0
	explicitZeros.MinMeanWordProbability = 0
	explicitZeros.MinBoundaryWordProbability = 0
	explicitZeros.DuplicateOverlapRatio = 0
	if got := explicitZeros.WithDefaults(); got != explicitZeros {
		t.Fatalf("valid explicit zero fields were replaced: %+v", got)
	}
	if err := explicitZeros.Validate(); err != nil {
		t.Fatalf("valid explicit zero fields rejected: %v", err)
	}
}

func TestOptionsValidateRejectsInvalidPublicContractValues(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Options)
	}{
		{name: "candidate min zero", mutate: func(o *Options) { o.CandidateMinSec = 0 }},
		{name: "candidate min above target", mutate: func(o *Options) { o.CandidateMinSec = 61 }},
		{name: "candidate target above max", mutate: func(o *Options) { o.CandidateTargetSec = 121 }},
		{name: "candidate max above 600", mutate: func(o *Options) { o.CandidateMaxSec = 601; o.MaxEventDurationSec = 601 }},
		{name: "candidate target NaN", mutate: func(o *Options) { o.CandidateTargetSec = math.NaN() }},
		{name: "long shot below one", mutate: func(o *Options) { o.LongShotStepSec = 0 }},
		{name: "long shot above candidate max", mutate: func(o *Options) { o.LongShotStepSec = 121 }},
		{name: "start gap negative", mutate: func(o *Options) { o.MinCandidateStartGapSec = -1 }},
		{name: "start gap above candidate max", mutate: func(o *Options) { o.MinCandidateStartGapSec = 121 }},
		{name: "statement pause negative", mutate: func(o *Options) { o.StatementPauseSec = -1 }},
		{name: "statement pause above ten", mutate: func(o *Options) { o.StatementPauseSec = 11 }},
		{name: "context expansion negative", mutate: func(o *Options) { o.MaxContextExpansionSec = -1 }},
		{name: "context expansion above sixty", mutate: func(o *Options) { o.MaxContextExpansionSec = 61 }},
		{name: "event below candidate max", mutate: func(o *Options) { o.MaxEventDurationSec = 119 }},
		{name: "event above 600", mutate: func(o *Options) { o.MaxEventDurationSec = 601 }},
		{name: "lead negative", mutate: func(o *Options) { o.MaxLeadSec = -1 }},
		{name: "lead above five", mutate: func(o *Options) { o.MaxLeadSec = 6 }},
		{name: "trail negative", mutate: func(o *Options) { o.MaxTrailSec = -1 }},
		{name: "trail above five", mutate: func(o *Options) { o.MaxTrailSec = 6 }},
		{name: "mean probability negative", mutate: func(o *Options) { o.MinMeanWordProbability = -0.1 }},
		{name: "mean probability above one", mutate: func(o *Options) { o.MinMeanWordProbability = 1.1 }},
		{name: "boundary probability negative", mutate: func(o *Options) { o.MinBoundaryWordProbability = -0.1 }},
		{name: "boundary probability infinite", mutate: func(o *Options) { o.MinBoundaryWordProbability = math.Inf(1) }},
		{name: "duplicate ratio negative", mutate: func(o *Options) { o.DuplicateOverlapRatio = -0.1 }},
		{name: "duplicate ratio above one", mutate: func(o *Options) { o.DuplicateOverlapRatio = 1.1 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := DefaultOptions()
			test.mutate(&options)
			if err := options.Validate(); err == nil {
				t.Fatalf("invalid options accepted: %+v", options)
			}
		})
	}
}

func TestCandidateRecallUsesNonDefaultOptions(t *testing.T) {
	options := DefaultOptions()
	options.CandidateMinSec = 10
	options.CandidateTargetSec = 20
	options.CandidateMaxSec = 25
	options.LongShotStepSec = 15
	options.MinCandidateStartGapSec = 12

	fallback, err := BuildFallbackBoundariesWithOptions(60, options)
	if err != nil {
		t.Fatal(err)
	}
	if want := []float64{0, 20, 40, 60}; !reflect.DeepEqual(fallback, want) {
		t.Fatalf("fallback boundaries = %v, want %v", fallback, want)
	}
	candidates, err := BuildCandidatesWithOptions(1, 60, []float64{0, 24, 39, 54, 60}, options)
	if err != nil {
		t.Fatal(err)
	}
	got := make([][2]float64, len(candidates))
	for index, candidate := range candidates {
		got[index] = [2]float64{candidate.StartSec, candidate.EndSec}
		if length := candidate.EndSec - candidate.StartSec; length < 10 || length > 25 {
			t.Fatalf("configured duration limits not applied: %+v", candidate)
		}
	}
	want := [][2]float64{{0, 24}, {15, 39}, {30, 54}, {45, 60}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("configured candidate recall = %v, want %v", got, want)
	}

	options.MinCandidateStartGapSec = 20
	candidates, err = BuildCandidatesWithOptions(1, 60, []float64{0, 60}, options)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, candidate := range candidates {
		got = append(got, [2]float64{candidate.StartSec, candidate.EndSec})
	}
	if want := [][2]float64{{0, 20}, {30, 50}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("configured start gap not applied: got %v, want %v", got, want)
	}
}

func TestStatementPauseOptionDoesNotSplitOverlappingSpeech(t *testing.T) {
	transcript := transcriptRows(
		[3]interface{}{1.0, 2.0, "没有句末标点"},
		[3]interface{}{2.4, 3.0, "仍属另一句"},
	)
	if units := BuildSpeechUnits(transcript); len(units) != 1 {
		t.Fatalf("default pause behavior changed: %+v", units)
	}
	options := DefaultOptions()
	options.StatementPauseSec = 0.3
	if units := BuildSpeechUnitsWithOptions(transcript, options); len(units) != 2 {
		t.Fatalf("configured pause did not split statements: %+v", units)
	}

	options.StatementPauseSec = 0
	overlapping := transcriptRows(
		[3]interface{}{1.0, 5.0, "第一人"},
		[3]interface{}{3.0, 4.0, "插话"},
		[3]interface{}{4.5, 6.0, "继续"},
	)
	if units := BuildSpeechUnitsWithOptions(overlapping, options); len(units) != 1 || units[0].EndSec != 6 {
		t.Fatalf("zero pause split overlapping speech: %+v", units)
	}
}

func TestContextExpansionOptionChangesEligibleUnits(t *testing.T) {
	unit := domain.SpeechUnit{ID: "U00001", StartSec: 1, EndSec: 11, Text: "跨候选起点。", AlignmentReliable: true}
	candidate := domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}
	if got := EligibleUnits([]domain.SpeechUnit{unit}, candidate, 40); len(got) != 0 {
		t.Fatalf("default expansion behavior changed: %+v", got)
	}
	options := DefaultOptions()
	options.MaxContextExpansionSec = 10
	if got := EligibleUnitsWithOptions([]domain.SpeechUnit{unit}, candidate, 40, options); len(got) != 1 {
		t.Fatalf("configured expansion did not admit complete unit: %+v", got)
	}
}

func TestDialogueBoundaryUsesLeadTrailDurationAndConfidenceOptions(t *testing.T) {
	units := []domain.SpeechUnit{
		{ID: "U00001", StartSec: 8, EndSec: 9, AlignmentReliable: true},
		{ID: "U00002", StartSec: 10, EndSec: 20, AlignmentReliable: true},
		{ID: "U00003", StartSec: 21, EndSec: 22, AlignmentReliable: true},
	}
	options := DefaultOptions()
	options.MaxLeadSec = 0.5
	options.MaxTrailSec = 0.4
	start, end, err := ResolveDialogueRangeWithOptions(units, units[1:2], "U00002", "U00002", 30, options)
	if err != nil || start != 9.5 || end != 20.4 {
		t.Fatalf("configured lead/trail = %f-%f, err=%v", start, end, err)
	}

	longUnit := domain.SpeechUnit{ID: "U00001", StartSec: 0, EndSec: 131, Text: "长句。", AlignmentReliable: true}
	if _, _, err := ResolveDialogueRange([]domain.SpeechUnit{longUnit}, []domain.SpeechUnit{longUnit}, "U00001", "U00001", 140); err != nil {
		t.Fatalf("default event duration rejected safe range: %v", err)
	}
	options = DefaultOptions()
	options.MaxEventDurationSec = 131
	if _, _, err := ResolveDialogueRangeWithOptions([]domain.SpeechUnit{longUnit}, []domain.SpeechUnit{longUnit}, "U00001", "U00001", 140, options); err == nil {
		t.Fatal("configured maximum event duration was not enforced")
	}

	probability := func(value float64) *float64 { return &value }
	confidenceUnit := domain.SpeechUnit{
		ID: "U00001", StartSec: 10, EndSec: 20, Text: "一句。", AlignmentReliable: true,
		Words: []domain.TranscriptWord{
			{StartSec: 10, EndSec: 15, Text: "一", Probability: probability(0.4)},
			{StartSec: 15, EndSec: 20, Text: "句。", Probability: probability(0.6)},
		},
	}
	if _, _, err := ResolveDialogueRange([]domain.SpeechUnit{confidenceUnit}, []domain.SpeechUnit{confidenceUnit}, "U00001", "U00001", 30); err != nil {
		t.Fatalf("default confidence thresholds changed: %v", err)
	}
	options = DefaultOptions()
	options.MinMeanWordProbability = 0.7
	if _, _, err := ResolveDialogueRangeWithOptions([]domain.SpeechUnit{confidenceUnit}, []domain.SpeechUnit{confidenceUnit}, "U00001", "U00001", 30, options); err == nil {
		t.Fatal("configured mean probability was not enforced")
	}
	options.MinMeanWordProbability = 0.4
	options.MinBoundaryWordProbability = 0.5
	if _, _, err := ResolveDialogueRangeWithOptions([]domain.SpeechUnit{confidenceUnit}, []domain.SpeechUnit{confidenceUnit}, "U00001", "U00001", 30, options); err == nil {
		t.Fatal("configured boundary probability was not enforced")
	}
}

func TestDuplicateRatioOptionReachesDirectAndGlobalSelection(t *testing.T) {
	input := []domain.HighlightSegment{highlight(1, 0, 20, 0.9), highlight(1, 10, 30, 0.8)}
	options := DefaultOptions()
	options.DuplicateOverlapRatio = 0.4
	if selected, duplicates, _ := SelectNonduplicateHighlightsWithOptions(input, 0, options); len(selected) != 1 || duplicates != 1 {
		t.Fatalf("direct configured dedup: selected=%+v duplicates=%d", selected, duplicates)
	}
	if selected, duplicates, _ := SelectGlobalWithOptions(input, 0, 10, options); len(selected) != 1 || duplicates != 1 {
		t.Fatalf("global configured dedup: selected=%+v duplicates=%d", selected, duplicates)
	}
}

func TestEvaluateCandidateUsesAnalysisOptionsAndRejectsInvalidOptions(t *testing.T) {
	transcript := transcriptRows([3]interface{}{1.0, 11.0, "跨候选起点的完整句子。"})
	candidate := domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}
	if evaluation := EvaluateCandidate(context.Background(), candidate, transcript, &fakeScorer{events: nil}, EvaluationOptions{VideoDurationSec: 40}); evaluation.Failure != "missing_transcript" {
		t.Fatalf("default evaluation expansion changed: %+v", evaluation)
	}
	options := DefaultOptions()
	options.MaxContextExpansionSec = 10
	evaluation := EvaluateCandidateWithOptions(context.Background(), candidate, transcript, &fakeScorer{events: nil}, EvaluationOptions{VideoDurationSec: 40}, options)
	if evaluation.Failure != "" {
		t.Fatalf("evaluation did not use context expansion: %+v", evaluation)
	}

	options.CandidateMinSec = 0
	evaluation = EvaluateCandidateWithOptions(context.Background(), candidate, transcript, &fakeScorer{events: nil}, EvaluationOptions{VideoDurationSec: 40}, options)
	if evaluation.Failure != "invalid_options" {
		t.Fatalf("evaluation accepted invalid options: %+v", evaluation)
	}
}
