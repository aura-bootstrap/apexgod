package scoring_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/analysis"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

type textRouteScorer struct {
	client *scoring.Client
	usage  scoring.Usage
}

func (s *textRouteScorer) ScoreEvents(ctx context.Context, input scoring.CandidateInput) ([]*scoring.RawEvent, error) {
	result, err := s.client.Score(ctx, input)
	s.usage = result.Usage
	return result.Events, err
}

func textRouteProbability(value float64) *float64 { return &value }

func textRouteTranscript() domain.Transcript {
	return domain.Transcript{Source: "whisper-cli:contract", Items: []domain.TranscriptItem{
		{StartSec: 10, EndSec: 12, Text: "冲突开始。", Words: []domain.TranscriptWord{{StartSec: 10, EndSec: 12, Text: "冲突开始。", Probability: textRouteProbability(0.9)}}},
		{StartSec: 13, EndSec: 15, Text: "完整回应。", Words: []domain.TranscriptWord{{StartSec: 13, EndSec: 15, Text: "完整回应。", Probability: textRouteProbability(0.9)}}},
	}}
}

func textRouteFeatures() *domain.CandidateAudioFeatures {
	return &domain.CandidateAudioFeatures{
		Schema: domain.AudioFeatureSchemaV1, Window: domain.AudioInterval{StartSec: 0, EndSec: 60},
		VAD:     domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:  []domain.AudioInterval{{StartSec: 10, EndSec: 12}, {StartSec: 13, EndSec: 15}},
		Silence: []domain.AudioInterval{{StartSec: 12, EndSec: 13}}, Pauses: []domain.AudioInterval{{StartSec: 12, EndSec: 13}}, Overlaps: []domain.OverlapInterval{},
		Loudness:    domain.LoudnessMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		SpeechRate:  domain.SpeechRateMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		Pitch:       domain.PitchMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		UnitMetrics: []domain.UnitAudioMetrics{}, SoundEvents: []domain.SoundEvent{},
	}
}

func textRouteCandidate() scoring.CandidateInput {
	units := analysis.BuildSpeechUnits(textRouteTranscript())
	return scoring.CandidateInput{
		RequestID: "route-request", TaskID: "route-task", AnalysisChain: domain.AnalysisChainAudioTextV1,
		EpisodeNumber: 1, CandidateIndex: 0, StartSec: 0, EndSec: 60, SourceSignals: []string{"speech_pause"},
		EligibleUnits: units, ContextUnits: units, AudioFeatures: textRouteFeatures(),
		MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
	}
}

func textRouteResponse() []byte {
	content, _ := json.Marshal(map[string]any{"events": []any{map[string]any{
		"highlight_score": 0.9, "conflict_score": 0.9, "emotion_score": 0.8, "reversal_score": 0.7,
		"hook_score": 0.85, "completeness_score": 0.95, "start_unit_id": "U00001", "end_unit_id": "U00002",
		"title": "完整冲突", "reason": "铺垫与回应完整", "tags": []string{"冲突"}, "include_in_compilation": true,
	}}})
	response, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20},
	})
	return response
}

func TestLocalDirectAndHighlightAPIConstructionContractsAreEquivalent(t *testing.T) {
	input := textRouteCandidate()
	var canonical []byte
	for _, route := range []string{"local", "direct", "highlight_api"} {
		request, err := scoring.BuildTextRequest(input, scoring.ModelConfig{Model: "shared-text-model"})
		if err != nil {
			t.Fatalf("%s BuildTextRequest: %v", route, err)
		}
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if canonical == nil {
			canonical = body
		} else if !bytes.Equal(body, canonical) {
			t.Fatalf("%s request differs from shared constructor", route)
		}
	}
	for _, forbidden := range []string{"image_url", "data:image", "base64", "contact_sheet", ".wav", ".mp4", "raw_audio", "recommended_start_sec"} {
		if bytes.Contains(canonical, []byte(forbidden)) {
			t.Fatalf("shared request contains forbidden media/model-second data %q: %s", forbidden, canonical)
		}
	}

	routes := []struct {
		name     string
		provider string
		apiKey   string
		vision   bool
	}{
		{name: "local", provider: scoring.ProviderLocal},
		{name: "direct", provider: scoring.ProviderDeepSeek, apiKey: "direct-test-key"},
		// Highlight API is proven at the construction/adapter boundary here; its
		// package remains untouched and must call this same shared constructor.
		{name: "highlight_api", provider: scoring.ProviderVolcano, apiKey: "api-test-key", vision: true},
	}
	var selected []domain.HighlightSegment
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			var captured []byte
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var err error
				captured, err = io.ReadAll(request.Body)
				if err != nil {
					t.Error(err)
				}
				if request.URL.Path != "/chat/completions" {
					t.Errorf("unexpected path %s", request.URL.Path)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write(textRouteResponse())
			}))
			defer server.Close()
			client, err := scoring.NewClient(scoring.Config{
				Provider: route.provider, BaseURL: server.URL, APIKey: route.apiKey, Model: "shared-text-model",
				TimeoutSec: 2, VisionEnabled: route.vision,
			})
			if err != nil {
				t.Fatal(err)
			}
			scorer := &textRouteScorer{client: client}
			evaluation := analysis.EvaluateCandidateWithOptions(context.Background(), domain.CandidateSegment{
				EpisodeNumber: 1, StartSec: 0, EndSec: 60, SourceSignals: []string{"speech_pause"},
			}, textRouteTranscript(), scorer, analysis.EvaluationOptions{
				TaskID: "route-task", RequestID: "route-request", VideoDurationSec: 60,
				AnalysisChain: domain.AnalysisChainAudioTextV1, AudioFeatures: textRouteFeatures(),
				MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
			}, analysis.Options{})
			if evaluation.Failure != "" || len(evaluation.Highlights) != 1 {
				t.Fatalf("route selection failed: %+v", evaluation)
			}
			if !bytes.Equal(captured, canonical) {
				t.Fatalf("wire request differs from BuildTextRequest\ngot:  %s\nwant: %s", captured, canonical)
			}
			for _, forbidden := range []string{"image_url", "data:image", "base64", ".wav", ".mp4", "direct-test-key", "api-test-key"} {
				if strings.Contains(string(captured), forbidden) {
					t.Fatalf("route leaked forbidden data %q", forbidden)
				}
			}
			if scorer.usage.ImageBytes != 0 || scorer.usage.Attempts != 1 {
				t.Fatalf("unexpected route usage: %+v", scorer.usage)
			}
			if selected == nil {
				selected = evaluation.Highlights
			} else if !reflect.DeepEqual(evaluation.Highlights, selected) {
				t.Fatalf("unstable route selection: got=%+v want=%+v", evaluation.Highlights, selected)
			}
		})
	}
}
