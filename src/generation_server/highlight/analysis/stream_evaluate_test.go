package analysis

import (
	"context"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

func TestStreamEvaluationUsesActualSnapshotThresholds(t *testing.T) {
	for _, test := range []struct {
		name            string
		minHighlight    float64
		minCompleteness float64
		highlight       float64
		completeness    float64
	}{
		{name: "below old clamp", minHighlight: 0.1, minCompleteness: 0.2, highlight: 0.65, completeness: 0.75},
		{name: "explicit zero", highlight: 0.65, completeness: 0.75},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := rawEvent()
			event.VisualScore = 0
			event.HighlightScore = test.highlight
			event.CompletenessScore = test.completeness
			scorer := &fakeScorer{events: []*scoring.RawEvent{event}}
			evaluation := EvaluateCandidateWithOptions(context.Background(), domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 60}, audioTextTranscript(), scorer, EvaluationOptions{
				VideoDurationSec: 60, AnalysisChain: domain.AnalysisChainAudioTextStreamV1,
				AudioFeatures: audioTextFeatures(0, 60), MinHighlightScore: test.minHighlight, MinCompletenessScore: test.minCompleteness,
			}, Options{})
			if evaluation.Failure != "" || len(evaluation.Highlights) != 1 {
				t.Fatalf("valid stream event rejected: %+v", evaluation)
			}
			if scorer.request.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 || scorer.request.MinHighlightScore != test.minHighlight || scorer.request.MinCompletenessScore != test.minCompleteness {
				t.Fatalf("stream request thresholds changed: %+v", scorer.request)
			}
		})
	}
}
