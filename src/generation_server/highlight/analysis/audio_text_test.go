package analysis

import (
	"context"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

func audioTextProbability(value float64) *float64 { return &value }

func audioTextTranscript() domain.Transcript {
	return domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{
		{
			StartSec: 10, EndSec: 12, Text: "第一句话。",
			Words: []domain.TranscriptWord{{StartSec: 10, EndSec: 12, Text: "第一句话。", Probability: audioTextProbability(0.9)}},
		},
		{
			StartSec: 13, EndSec: 15, Text: "第二句话。",
			Words: []domain.TranscriptWord{{StartSec: 13, EndSec: 15, Text: "第二句话。", Probability: audioTextProbability(0.9)}},
		},
	}}
}

func audioTextFeatures(start, end float64) *domain.CandidateAudioFeatures {
	return &domain.CandidateAudioFeatures{
		Schema: domain.AudioFeatureSchemaV1, Window: domain.AudioInterval{StartSec: start, EndSec: end},
		VAD:     domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:  []domain.AudioInterval{{StartSec: 10, EndSec: 12}, {StartSec: 13, EndSec: 15}},
		Silence: []domain.AudioInterval{{StartSec: 9, EndSec: 10}, {StartSec: 12, EndSec: 13}, {StartSec: 15, EndSec: 16}},
		Pauses:  []domain.AudioInterval{{StartSec: 12, EndSec: 13}}, Overlaps: []domain.OverlapInterval{},
		Loudness:    domain.LoudnessMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		SpeechRate:  domain.SpeechRateMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		Pitch:       domain.PitchMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		UnitMetrics: []domain.UnitAudioMetrics{}, SoundEvents: []domain.SoundEvent{},
	}
}

func TestAudioTextEvaluationUsesOnlyProgramComputedSafeRange(t *testing.T) {
	event := rawEvent()
	event.StartUnitID, event.EndUnitID = stringPointer("U00001"), stringPointer("U00001")
	event.VisualScore = 0
	modelStart, modelEnd := 50.0, 55.0
	event.RecommendedStartSec, event.RecommendedEndSec = &modelStart, &modelEnd
	scorer := &fakeScorer{events: []*scoring.RawEvent{event}}
	features := audioTextFeatures(0, 60)
	evaluation := EvaluateCandidateWithOptions(context.Background(), domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 60}, audioTextTranscript(), scorer, EvaluationOptions{
		VideoDurationSec: 60, AnalysisChain: domain.AnalysisChainAudioTextV1, AudioFeatures: features,
		MinHighlightScore: 0.1, MinCompletenessScore: 0.1,
	}, Options{})
	if evaluation.Failure != "" || len(evaluation.Highlights) != 1 {
		t.Fatalf("valid audio-text event rejected: %+v", evaluation)
	}
	highlight := evaluation.Highlights[0]
	if highlight.StartSec == modelStart || highlight.EndSec == modelEnd || highlight.StartSec >= 10 || highlight.EndSec <= 12 {
		t.Fatalf("model seconds influenced safe range: %+v", highlight)
	}
	if highlight.StartSec < 9 || highlight.EndSec > 13 {
		t.Fatalf("silence/margin bounds were not applied: %+v", highlight)
	}
	if scorer.request.AudioSummary != "" || scorer.request.ShotSummary != "" || scorer.request.Transcript != "" || scorer.request.Context != "" || scorer.request.AnalysisChain != domain.AnalysisChainAudioTextV1 || scorer.request.AudioFeatures != features {
		t.Fatalf("legacy fields entered audio-text request: %+v", scorer.request)
	}
	if scorer.request.MinHighlightScore != 0.70 || scorer.request.MinCompletenessScore != 0.80 {
		t.Fatalf("audio-text thresholds were lowered: %+v", scorer.request)
	}
}

func TestAudioTextEvaluationKeepsDualThresholds(t *testing.T) {
	for _, test := range []struct {
		name        string
		mutate      func(*scoring.RawEvent)
		wantOutcome string
	}{
		{name: "highlight below shared minimum", wantOutcome: "low_score", mutate: func(event *scoring.RawEvent) { event.HighlightScore = 0.69 }},
		{name: "completeness below shared minimum", wantOutcome: "incomplete", mutate: func(event *scoring.RawEvent) { event.CompletenessScore = 0.79 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := rawEvent()
			event.VisualScore = 0
			test.mutate(event)
			scorer := &fakeScorer{events: []*scoring.RawEvent{event}}
			evaluation := EvaluateCandidateWithOptions(context.Background(), domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 60}, audioTextTranscript(), scorer, EvaluationOptions{
				VideoDurationSec: 60, AnalysisChain: domain.AnalysisChainAudioTextV1, AudioFeatures: audioTextFeatures(0, 60),
				MinHighlightScore: 0.1, MinCompletenessScore: 0.1,
			}, Options{})
			if len(evaluation.Highlights) != 0 || len(evaluation.Decisions) != 1 || evaluation.Decisions[0].Outcome != test.wantOutcome {
				t.Fatalf("shared threshold not enforced: %+v", evaluation)
			}
		})
	}
}

func TestAudioTextBoundaryRequiresWordsAndProtectsOverlap(t *testing.T) {
	units := BuildSpeechUnits(audioTextTranscript())
	options := DefaultOptions()
	start, end, err := ResolveAudioTextDialogueRange(units, units[:1], "U00001", "U00001", audioTextFeatures(0, 60), 60, options)
	if err != nil {
		t.Fatal(err)
	}
	if start != 9.88 || end != 12.2 {
		t.Fatalf("word/silence/margin calculation changed: %f-%f", start, end)
	}

	withoutWords := append([]domain.SpeechUnit(nil), units[:1]...)
	withoutWords[0].Words = nil
	if _, _, err := ResolveAudioTextDialogueRange(withoutWords, withoutWords, "U00001", "U00001", audioTextFeatures(0, 60), 60, options); err == nil {
		t.Fatal("missing word timeline accepted")
	}

	crossing := audioTextFeatures(0, 60)
	crossing.Overlaps = []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 9.8, EndSec: 9.9}, Confidence: 0.8}}
	if _, _, err := ResolveAudioTextDialogueRange(units, units[:1], "U00001", "U00001", crossing, 60, options); err == nil {
		t.Fatal("cut through overlap protection accepted")
	}

	contained := audioTextFeatures(0, 60)
	contained.Overlaps = []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 10.5, EndSec: 10.8}, Confidence: 0.8}}
	if _, _, err := ResolveAudioTextDialogueRange(units, units[:1], "U00001", "U00001", contained, 60, options); err != nil {
		t.Fatalf("fully contained overlap should not reject complete unit: %v", err)
	}
}
