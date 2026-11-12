package highlightapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

type scoreServiceFunc func(context.Context, scoring.CandidateInput) (scoring.Result, error)

func (f scoreServiceFunc) Score(ctx context.Context, input scoring.CandidateInput) (scoring.Result, error) {
	return f(ctx, input)
}

func audioTextCandidateForAPI() scoring.CandidateInput {
	candidate := scoring.ContractCandidate()
	candidate.AnalysisChain = domain.AnalysisChainAudioTextV1
	candidate.SourceSignals = []string{"speech_pause", "statement_boundary"}
	candidate.AudioSummary = ""
	candidate.ShotSummary = ""
	candidate.ContextUnits = []domain.SpeechUnit{{ID: "U00000", StartSec: 0, EndSec: 1, Text: "前文。", AlignmentReliable: true}}
	candidate.AudioFeatures = &domain.CandidateAudioFeatures{
		Schema:      domain.AudioFeatureSchemaV1,
		Window:      domain.AudioInterval{StartSec: 0, EndSec: 60},
		VAD:         domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:      []domain.AudioInterval{{StartSec: 0, EndSec: 1}, {StartSec: 1, EndSec: 5}, {StartSec: 5, EndSec: 10}, {StartSec: 20, EndSec: 25}, {StartSec: 25, EndSec: 30}},
		Silence:     []domain.AudioInterval{{StartSec: 10, EndSec: 20}, {StartSec: 30, EndSec: 60}},
		Pauses:      []domain.AudioInterval{{StartSec: 10, EndSec: 20}},
		Overlaps:    []domain.OverlapInterval{},
		Loudness:    domain.LoudnessMetrics{Available: false, Reason: "insufficient_samples"},
		SpeechRate:  domain.SpeechRateMetrics{Available: false, Reason: "insufficient_speech"},
		Pitch:       domain.PitchMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		UnitMetrics: []domain.UnitAudioMetrics{},
		SoundEvents: []domain.SoundEvent{},
	}
	return candidate
}

func audioTextScoreRequest() ScoreRequest {
	candidate := audioTextCandidateForAPI()
	candidate.RequestID = "audio-request-1"
	return ScoreRequest{
		SignedEnvelope: json.RawMessage(`{"action":"verify-task"}`), TaskID: "contract-task", RequestID: "audio-request-1",
		ClientVersion: "3.14.0", ConfigRef: contractRef(), Candidate: candidate,
	}
}

func writeAudioTextProviderResponse(t *testing.T, response http.ResponseWriter) {
	t.Helper()
	events := scoring.ContractEvents()
	wireEvents := make([]map[string]any, 0, len(events))
	for _, event := range events {
		wireEvents = append(wireEvents, map[string]any{
			"highlight_score": event.HighlightScore, "conflict_score": event.ConflictScore,
			"emotion_score": event.EmotionScore, "reversal_score": event.ReversalScore,
			"hook_score": event.HookScore, "completeness_score": event.CompletenessScore,
			"start_unit_id": event.StartUnitID, "end_unit_id": event.EndUnitID,
			"title": event.Title, "reason": event.Reason, "tags": event.Tags,
			"include_in_compilation": event.IncludeInCompilation,
		})
	}
	content, err := json.Marshal(map[string]any{"events": wireEvents})
	if err != nil {
		t.Errorf("encode audio-text model content: %v", err)
		return
	}
	response.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(response).Encode(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop",
		}},
		"usage": map[string]int{"prompt_tokens": 21, "completion_tokens": 8, "total_tokens": 29},
	}); err != nil {
		t.Errorf("encode audio-text provider response: %v", err)
	}
}

func serveScorePayload(t *testing.T, server *Server, payload []byte) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/highlight-scores", bytes.NewReader(payload))
	request.RemoteAddr = "127.0.0.1:1234"
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	return response
}

func responseErrorCode(t *testing.T, response *httptest.ResponseRecorder) ErrorCode {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || envelope.Error == nil {
		t.Fatalf("invalid error response %d: %s (%v)", response.Code, response.Body.String(), err)
	}
	return envelope.Error.Code
}

func TestAudioTextPublicConfigMatchesBillingAndLegacyWire(t *testing.T) {
	config := DefaultPublicConfig()
	if config.AnalysisChain != "audio_text_v1" || config.AudioFeatureSchema != "audio_features_v1" ||
		config.Provider != scoring.ProviderDeepSeek || config.BaseURL != scoring.DeepSeekBaseURL || config.Model != "deepseek-chat" || config.VisionEnabled ||
		config.MinHighlightsPerEpisode != 1 {
		t.Fatalf("Billing audio-text defaults are not mirrored: %+v", config)
	}
	payload, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(payload, &object); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		"analysis_chain", "audio_feature_schema", "candidate_min_sec", "candidate_target_sec", "candidate_max_sec",
		"long_shot_step_sec", "min_candidate_start_gap_sec", "statement_pause_sec", "max_context_expansion_sec",
		"max_event_duration_sec", "min_highlights_per_episode", "max_highlights_per_episode", "candidate_workers",
	} {
		if _, present := object[field]; !present {
			t.Errorf("public config lost Billing field %q: %s", field, payload)
		}
	}
	for _, field := range []string{"api_key", "secret_arn", "secret_version_id", "local_vision_enabled", "contact_sheet_path"} {
		if _, present := object[field]; present {
			t.Errorf("public config exposed forbidden field %q: %s", field, payload)
		}
	}
	for _, provider := range []string{scoring.ProviderVolcano, scoring.ProviderDeepSeek} {
		invalid := config
		invalid.Provider = provider
		invalid.VisionEnabled = true
		if err := invalid.Validate(); err == nil {
			t.Errorf("audio-text cloud vision was accepted for %s", provider)
		}
	}
	config.MinHighlightsPerEpisode = 2
	roundTripPayload, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip PublicConfig
	if err := decodeOne(bytes.NewReader(roundTripPayload), &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.MinHighlightsPerEpisode != 2 {
		t.Fatalf("minimum did not survive JSON round trip: %+v", roundTrip)
	}
	var merged PublicConfig
	if err := decodeOne(strings.NewReader(`{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1"}`), &merged); err != nil {
		t.Fatal(err)
	}
	if merged.MinHighlightsPerEpisode != 1 {
		t.Fatalf("missing minimum did not default to one: %+v", merged)
	}
	legacy := legacyPublicConfig()
	legacyPayload, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"analysis_chain", "audio_feature_schema", "min_highlights_per_episode"} {
		if bytes.Contains(legacyPayload, []byte(field)) {
			t.Errorf("legacy wire gained %s: %s", field, legacyPayload)
		}
	}
	var rejectedLegacy PublicConfig
	withMinimum := append([]byte(nil), legacyPayload[:len(legacyPayload)-1]...)
	withMinimum = append(withMinimum, []byte(`,"min_highlights_per_episode":1}`)...)
	if err := decodeOne(bytes.NewReader(withMinimum), &rejectedLegacy); err == nil || !strings.Contains(err.Error(), "min_highlights_per_episode") {
		t.Fatalf("legacy minimum field was accepted: %v", err)
	}
	legacy.AnalysisChain = AnalysisChainLegacyContactSheetV1
	explicitLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(legacyPayload, explicitLegacy) {
		t.Fatalf("decoded legacy projection changed old wire:\n%s\n%s", legacyPayload, explicitLegacy)
	}
}

type versionedAuthorizer struct {
	current  ConfigRef
	versions map[int64]Authorization
}

func (f *versionedAuthorizer) AuthorizeHighlight(_ context.Context, request AuthorizationRequest) (Authorization, error) {
	ref := f.current
	if request.ConfigRef != nil {
		ref = *request.ConfigRef
	}
	authorized, ok := f.versions[ref.Version]
	if !ok || authorized.ConfigRef != ref {
		return Authorization{}, &Error{Code: CodeConfigChanged, Status: http.StatusConflict}
	}
	return authorized, nil
}

func (f *versionedAuthorizer) RecordHighlightUsage(context.Context, AuthorizationRequest, Usage) error {
	return nil
}

func TestResolveCurrentAndFixedAudioTextConfig(t *testing.T) {
	fixedConfig := DefaultPublicConfig()
	fixedConfig.Model = "fixed-text-model"
	currentConfig := DefaultPublicConfig()
	currentConfig.Model = "current-text-model"
	fixedRef := ConfigRef{Track: TrackTraditional, Version: 1, SHA256: strings.Repeat("b", 64), SecretRevision: "fixed-secret"}
	currentRef := ConfigRef{Track: TrackTraditional, Version: 2, SHA256: strings.Repeat("c", 64), SecretRevision: "current-secret"}
	authorizer := &versionedAuthorizer{current: currentRef, versions: map[int64]Authorization{
		1: {Principal: "card:test", ConfigRef: fixedRef, Config: fixedConfig, SecretARN: "arn:fixed", SecretVersionID: "fixed-version", ExpiresAt: time.Now().Add(time.Hour)},
		2: {Principal: "card:test", ConfigRef: currentRef, Config: currentConfig, SecretARN: "arn:current", SecretVersionID: "current-version", ExpiresAt: time.Now().Add(time.Hour)},
	}}
	server, err := NewServer(authorizer, &fakeSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(server)
	defer api.Close()
	client, err := NewClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 1
	current, err := client.Resolve(context.Background(), "contract-task", "3.14.0", nil, testEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := client.Resolve(context.Background(), "contract-task", "3.14.0", &fixedRef, testEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if current.ConfigRef != currentRef || current.Config.Model != "current-text-model" || current.Config.AnalysisChain != AnalysisChainAudioTextV1 {
		t.Fatalf("current resolve is not current audio-text config: %+v", current)
	}
	if fixed.ConfigRef != fixedRef || fixed.Config.Model != "fixed-text-model" || fixed.Config.AudioFeatureSchema != AudioFeatureSchemaV1 {
		t.Fatalf("fixed resolve did not retain its immutable version: %+v", fixed)
	}
}

func TestScoreRequestAudioTextAcceptsExpandedFeatureContextWindow(t *testing.T) {
	request := audioTextScoreRequest()
	request.Candidate.AudioFeatures.Window.EndSec = 70
	if err := request.Validate(); err != nil {
		t.Fatalf("expanded feature context window was rejected: %v", err)
	}
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateAudioTextWire(payload); err != nil {
		t.Fatalf("strict wire validation rejected expanded feature context window: %v", err)
	}
}

func TestScoreRequestAudioTextValidationClassification(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*scoring.CandidateInput)
		code   ErrorCode
	}{
		{name: "unknown chain", code: CodeAnalysisChainInvalid, mutate: func(c *scoring.CandidateInput) { c.AnalysisChain = "AUDIO_TEXT_V1" }},
		{name: "legacy with features", code: CodeAnalysisChainInvalid, mutate: func(c *scoring.CandidateInput) { c.AnalysisChain = "" }},
		{name: "missing features", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) { c.AudioFeatures = nil }},
		{name: "unknown schema", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) { c.AudioFeatures.Schema = "audio_features_v2" }},
		{name: "image", code: CodeAnalysisChainInvalid, mutate: func(c *scoring.CandidateInput) {
			c.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: "AA=="}
		}},
		{name: "contact sheet", code: CodeAnalysisChainInvalid, mutate: func(c *scoring.CandidateInput) { c.ContactSheetPath = `C:\private\sheet.jpg` }},
		{name: "visual summary", code: CodeAnalysisChainInvalid, mutate: func(c *scoring.CandidateInput) { c.ShotSummary = "legacy" }},
		{name: "missing eligible units", code: CodeInvalidRequest, mutate: func(c *scoring.CandidateInput) { c.EligibleUnits = nil }},
		{name: "unreliable eligible unit", code: CodeInvalidRequest, mutate: func(c *scoring.CandidateInput) { c.EligibleUnits[0].AlignmentReliable = false }},
		{name: "eligible outside candidate", code: CodeInvalidRequest, mutate: func(c *scoring.CandidateInput) { c.EligibleUnits[0].StartSec = -1 }},
		{name: "overlapping eligible units", code: CodeInvalidRequest, mutate: func(c *scoring.CandidateInput) { c.EligibleUnits[1].StartSec = 4 }},
		{name: "missing VAD backend", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) { c.AudioFeatures.VAD.Backend = "" }},
		{name: "feature window does not contain candidate", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) { c.AudioFeatures.Window.EndSec = 59 }},
		{name: "missing required feature array", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) { c.AudioFeatures.Pauses = nil }},
		{name: "unsorted speech intervals", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) {
			c.AudioFeatures.Speech[0], c.AudioFeatures.Speech[1] = c.AudioFeatures.Speech[1], c.AudioFeatures.Speech[0]
		}},
		{name: "context outside feature window", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) { c.ContextUnits[0].EndSec = 61 }},
		{name: "invalid pause interval", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) {
			c.AudioFeatures.Pauses = []domain.AudioInterval{{StartSec: 20, EndSec: 10}}
		}},
		{name: "unknown unit metric", code: CodeAudioFeaturesInvalid, mutate: func(c *scoring.CandidateInput) {
			c.AudioFeatures.UnitMetrics = []domain.UnitAudioMetrics{{UnitID: "not-eligible", StartSec: 1, EndSec: 2}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := audioTextScoreRequest()
			test.mutate(&request.Candidate)
			err := request.Validate()
			if err == nil || scoreValidationError(err).Code != test.code {
				t.Fatalf("validation error = %v, want %s", err, test.code)
			}
		})
	}
}

func TestAudioTextWireFailuresPrecedeAuthorizationSecretsAndProvider(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(map[string]any, []byte) []byte
		code   ErrorCode
	}{
		{name: "unknown feature field", code: CodeAudioFeaturesInvalid, mutate: func(object map[string]any, _ []byte) []byte {
			candidate := object["candidate"].(map[string]any)
			candidate["audio_features"].(map[string]any)["pcm"] = []int{1, 2, 3}
			payload, _ := json.Marshal(object)
			return payload
		}},
		{name: "duplicate feature field", code: CodeAudioFeaturesInvalid, mutate: func(_ map[string]any, payload []byte) []byte {
			return bytes.Replace(payload, []byte(`"schema":"audio_features_v1"`), []byte(`"schema":"audio_features_v1","schema":"audio_features_v1"`), 1)
		}},
		{name: "case-variant feature field", code: CodeAudioFeaturesInvalid, mutate: func(_ map[string]any, payload []byte) []byte {
			return bytes.Replace(payload, []byte(`"schema":"audio_features_v1"`), []byte(`"Schema":"audio_features_v1"`), 1)
		}},
		{name: "raw media smuggling", code: CodeAudioFeaturesInvalid, mutate: func(_ map[string]any, payload []byte) []byte {
			return bytes.Replace(payload, []byte(`"backend":"energy_v1"`), []byte(`"backend":"data:audio/wav;base64,AAAA"`), 1)
		}},
		{name: "candidate range keeps base classification", code: CodeInvalidRequest, mutate: func(object map[string]any, _ []byte) []byte {
			object["candidate"].(map[string]any)["candidate_start_sec"] = -1
			payload, _ := json.Marshal(object)
			return payload
		}},
		{name: "speech units keep base classification", code: CodeInvalidRequest, mutate: func(object map[string]any, _ []byte) []byte {
			units := object["candidate"].(map[string]any)["eligible_units"].([]any)
			units[0].(map[string]any)["alignment_reliable"] = false
			payload, _ := json.Marshal(object)
			return payload
		}},
		{name: "image before decode", code: CodeAnalysisChainInvalid, mutate: func(object map[string]any, _ []byte) []byte {
			object["candidate"].(map[string]any)["image"] = map[string]any{"mime_type": "image/jpeg", "data_base64": "not-base64"}
			payload, _ := json.Marshal(object)
			return payload
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload, err := json.Marshal(audioTextScoreRequest())
			if err != nil {
				t.Fatal(err)
			}
			var object map[string]any
			if err := json.Unmarshal(payload, &object); err != nil {
				t.Fatal(err)
			}
			payload = test.mutate(object, payload)
			authorizer := &fakeAuthorizer{config: DefaultPublicConfig(), ref: contractRef()}
			secrets := &fakeSecrets{}
			providerCalls := 0
			server, err := NewServer(authorizer, secrets, func(PublicConfig, string) (ScoreService, error) {
				providerCalls++
				return scoreServiceFunc(func(context.Context, scoring.CandidateInput) (scoring.Result, error) {
					return scoring.Result{}, errors.New("must not score")
				}), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			response := serveScorePayload(t, server, payload)
			if response.Code != http.StatusBadRequest || responseErrorCode(t, response) != test.code {
				t.Fatalf("status/code = %d/%s, body=%s", response.Code, responseErrorCode(t, response), response.Body.String())
			}
			authorizer.mu.Lock()
			authorizationCalls := len(authorizer.requests)
			authorizer.mu.Unlock()
			if authorizationCalls != 0 || secrets.calls != 0 || providerCalls != 0 {
				t.Fatalf("invalid request reached downstream: auth=%d secrets=%d factory=%d", authorizationCalls, secrets.calls, providerCalls)
			}
			if strings.Contains(response.Body.String(), "第一句") || strings.Contains(response.Body.String(), "not-base64") || strings.Contains(response.Body.String(), "data:audio") {
				t.Fatalf("error leaked request content: %s", response.Body.String())
			}
		})
	}
}

func TestFixedConfigAnalysisMismatchPrecedesSecretAndProvider(t *testing.T) {
	for _, test := range []struct {
		name      string
		config    PublicConfig
		candidate scoring.CandidateInput
	}{
		{name: "audio request with legacy config", config: legacyPublicConfig(), candidate: audioTextCandidateForAPI()},
		{name: "legacy request with audio config", config: DefaultPublicConfig(), candidate: scoring.ContractCandidate()},
	} {
		t.Run(test.name, func(t *testing.T) {
			authorizer := &fakeAuthorizer{config: test.config, ref: contractRef()}
			secrets := &fakeSecrets{}
			providerCalls := 0
			server, err := NewServer(authorizer, secrets, func(PublicConfig, string) (ScoreService, error) {
				providerCalls++
				return nil, errors.New("must not construct")
			})
			if err != nil {
				t.Fatal(err)
			}
			request := audioTextScoreRequest()
			request.Candidate = test.candidate
			request.Candidate.TaskID = request.TaskID
			request.Candidate.RequestID = request.RequestID
			payload, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			response := serveScorePayload(t, server, payload)
			if response.Code != http.StatusConflict || responseErrorCode(t, response) != CodeConfigChanged || secrets.calls != 0 || providerCalls != 0 {
				t.Fatalf("mismatch was not rejected before provider: status=%d body=%s secrets=%d factory=%d", response.Code, response.Body.String(), secrets.calls, providerCalls)
			}
		})
	}
}

func TestAudioTextScoreUsageWhitelist(t *testing.T) {
	authorizer := &fakeAuthorizer{config: DefaultPublicConfig(), ref: contractRef()}
	secrets := &fakeSecrets{}
	server, err := NewServer(authorizer, secrets, func(config PublicConfig, key string) (ScoreService, error) {
		if config.AnalysisChain != AnalysisChainAudioTextV1 || config.VisionEnabled || key != "sk-test-highlight" {
			t.Fatalf("unexpected fixed scorer config")
		}
		return scoreServiceFunc(func(_ context.Context, input scoring.CandidateInput) (scoring.Result, error) {
			if input.Image != nil || input.ContactSheetPath != "" || input.AudioFeatures == nil {
				t.Fatalf("audio-text scorer received visual state or lost features")
			}
			return scoring.Result{Events: scoring.ContractEvents(), Usage: scoring.Usage{Attempts: 2, PromptTokens: 123, CompletionTokens: 45}}, nil
		}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(audioTextScoreRequest())
	if err != nil {
		t.Fatal(err)
	}
	response := serveScorePayload(t, server, payload)
	if response.Code != http.StatusOK {
		t.Fatalf("score failed: %d %s", response.Code, response.Body.String())
	}
	var scored ScoreResponse
	if err := json.Unmarshal(response.Body.Bytes(), &scored); err != nil {
		t.Fatal(err)
	}
	if scored.Usage.AnalysisChain != AnalysisChainAudioTextV1 || scored.Usage.AudioFeatureSchema != AudioFeatureSchemaV1 ||
		scored.Usage.ImageBytes != 0 || scored.Usage.Attempts != 2 || scored.Usage.Retries != 1 || scored.Usage.InputTokens != 123 {
		t.Fatalf("unexpected audio-text usage: %+v", scored.Usage)
	}
	authorizer.mu.Lock()
	requests := append([]AuthorizationRequest(nil), authorizer.requests...)
	authorizer.mu.Unlock()
	if len(requests) != 2 || requests[1].Usage == nil {
		t.Fatalf("usage was not recorded exactly once: %+v", requests)
	}
	usageWire, err := json.Marshal(requests[1].Usage)
	if err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []string{`"analysis_chain":"audio_text_v1"`, `"audio_feature_schema":"audio_features_v1"`} {
		if !strings.Contains(string(usageWire), allowed) {
			t.Errorf("usage lost whitelist field %s: %s", allowed, usageWire)
		}
	}
	for _, forbidden := range []string{`"audio_features":`, "eligible_units", "第一句", "data_base64", "prompt", "raw_response", "sk-test-highlight", "image_bytes"} {
		if strings.Contains(string(usageWire), forbidden) {
			t.Errorf("usage leaked %q: %s", forbidden, usageWire)
		}
	}
	legacyWire, err := json.Marshal(Usage{Provider: scoring.ProviderVolcano, Model: "legacy", Result: "accepted", ImageBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacyWire), "analysis_chain") || strings.Contains(string(legacyWire), "audio_feature_schema") {
		t.Fatalf("legacy usage wire gained audio metadata: %s", legacyWire)
	}
}

func TestRemoteAudioTextRejectsImageBeforeReadEnvelopeOrHTTP(t *testing.T) {
	client, err := NewClient("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 1
	for _, withImage := range []bool{false, true} {
		envelopeCalls := 0
		remote := &RemoteScorer{Client: client, TaskID: "contract-task", ClientVersion: "3.14.0", ConfigRef: contractRef(), EnvelopeFactory: func(context.Context) (json.RawMessage, error) {
			envelopeCalls++
			return testEnvelope(context.Background())
		}}
		candidate := audioTextCandidateForAPI()
		if withImage {
			candidate.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: "AA=="}
		} else {
			candidate.ContactSheetPath = filepath.Join(t.TempDir(), "missing-contact-sheet.jpg")
		}
		_, err := remote.ScoreEvents(context.Background(), candidate)
		var classified *Error
		if !errors.As(err, &classified) || classified.Code != CodeAnalysisChainInvalid || envelopeCalls != 0 {
			t.Fatalf("image was not rejected first: withImage=%t err=%v envelopes=%d", withImage, err, envelopeCalls)
		}
		if strings.Contains(err.Error(), "missing-contact-sheet") {
			t.Fatalf("local image path leaked: %v", err)
		}
	}
}

func TestRemoteAudioTextBodyAndSameRequestRetry(t *testing.T) {
	var bodies [][]byte
	api := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
			return
		}
		bodies = append(bodies, body)
		var input ScoreRequest
		if err := decodeOne(bytes.NewReader(body), &input); err != nil {
			t.Errorf("invalid remote score body: %v", err)
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		if input.Candidate.Image != nil || input.Candidate.ContactSheetPath != "" || input.Candidate.AudioFeatures == nil {
			t.Errorf("remote body violated audio-text boundary")
		}
		response.Header().Set("Content-Type", "application/json")
		if len(bodies) == 1 {
			response.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(response).Encode(errorEnvelope{Error: &Error{Code: CodeRateLimited, Message: "limited"}})
			return
		}
		_ = json.NewEncoder(response).Encode(ScoreResponse{RequestID: input.RequestID, Events: []*scoring.RawEvent{}, Usage: Usage{AnalysisChain: AnalysisChainAudioTextV1, AudioFeatureSchema: AudioFeatureSchemaV1}})
	}))
	defer api.Close()
	client, err := NewClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 2
	client.Sleep = func(context.Context, time.Duration) error { return nil }
	remote := &RemoteScorer{Client: client, TaskID: "contract-task", ClientVersion: "3.14.0", ConfigRef: contractRef(), EnvelopeFactory: testEnvelope}
	candidate := audioTextCandidateForAPI()
	candidate.RequestID = "stable-audio-request"
	events, err := remote.ScoreEvents(context.Background(), candidate)
	if err != nil || events == nil || len(events) != 0 {
		t.Fatalf("audio-text retry failed: events=%v err=%v", events, err)
	}
	if len(bodies) != 2 || !bytes.Equal(bodies[0], bodies[1]) {
		t.Fatalf("retry changed request body: count=%d", len(bodies))
	}
	for _, forbidden := range []string{`"image"`, "data:image", "audio_summary", "shot_summary", "contact_sheet_path"} {
		if bytes.Contains(bodies[0], []byte(forbidden)) {
			t.Errorf("remote body contains %q: %s", forbidden, bodies[0])
		}
	}
}

func TestAudioTextProviderErrorsKeepClassificationAndFailedUsage(t *testing.T) {
	for _, test := range []struct {
		name       string
		scoreError *scoring.Error
		status     int
		code       ErrorCode
	}{
		{name: "rate limit", scoreError: &scoring.Error{Kind: scoring.ErrorKindHTTP, StatusCode: http.StatusTooManyRequests, Attempts: 2}, status: http.StatusTooManyRequests, code: CodeRateLimited},
		{name: "provider 5xx", scoreError: &scoring.Error{Kind: scoring.ErrorKindHTTP, StatusCode: http.StatusBadGateway, Attempts: 3}, status: http.StatusServiceUnavailable, code: CodeProviderUnavailable},
		{name: "timeout", scoreError: &scoring.Error{Kind: scoring.ErrorKindTimeout, Attempts: 1}, status: http.StatusGatewayTimeout, code: CodeProviderTimeout},
		{name: "invalid response", scoreError: &scoring.Error{Kind: scoring.ErrorKindProtocol, Attempts: 1}, status: http.StatusBadGateway, code: CodeProviderResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			authorizer := &fakeAuthorizer{config: DefaultPublicConfig(), ref: contractRef()}
			server, err := NewServer(authorizer, &fakeSecrets{}, func(PublicConfig, string) (ScoreService, error) {
				return scoreServiceFunc(func(context.Context, scoring.CandidateInput) (scoring.Result, error) {
					return scoring.Result{}, test.scoreError
				}), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			payload, _ := json.Marshal(audioTextScoreRequest())
			response := serveScorePayload(t, server, payload)
			if response.Code != test.status || responseErrorCode(t, response) != test.code {
				t.Fatalf("provider classification changed: status=%d body=%s", response.Code, response.Body.String())
			}
			authorizer.mu.Lock()
			requests := append([]AuthorizationRequest(nil), authorizer.requests...)
			authorizer.mu.Unlock()
			if len(requests) != 2 || requests[1].Usage == nil || requests[1].Usage.Result != "failed" ||
				requests[1].Usage.Attempts != test.scoreError.Attempts || requests[1].Usage.ImageBytes != 0 || requests[1].Usage.AnalysisChain != AnalysisChainAudioTextV1 {
				t.Fatalf("failed usage semantics changed: %+v", requests)
			}
		})
	}
}

func TestSharedAudioTextScorerEquivalentAcrossLocalDirectAndHighlightAPI(t *testing.T) {
	input := audioTextCandidateForAPI()
	input.TaskID = "contract-task"
	input.RequestID = "equivalent-request"
	canonicalRequest, err := scoring.BuildTextRequest(input, scoring.ModelConfig{Model: "shared-text-model"})
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(canonicalRequest)
	if err != nil {
		t.Fatal(err)
	}
	var selected []*scoring.RawEvent
	for _, route := range []struct {
		name          string
		provider      string
		apiKey        string
		authorization string
	}{
		{name: "local", provider: scoring.ProviderLocal},
		{name: "direct", provider: scoring.ProviderDeepSeek, apiKey: "direct-test-key", authorization: "Bearer direct-test-key"},
		{name: "highlight_api", provider: scoring.ProviderDeepSeek, authorization: "Bearer sk-test-highlight"},
	} {
		t.Run(route.name, func(t *testing.T) {
			var captured []byte
			provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/chat/completions" {
					t.Errorf("provider path = %q", request.URL.Path)
				}
				if authorization := request.Header.Get("Authorization"); authorization != route.authorization {
					t.Errorf("Authorization = %q, want %q", authorization, route.authorization)
				}
				var err error
				captured, err = io.ReadAll(request.Body)
				if err != nil {
					t.Errorf("read provider request: %v", err)
					response.WriteHeader(http.StatusBadRequest)
					return
				}
				writeAudioTextProviderResponse(t, response)
			}))
			defer provider.Close()

			var events []*scoring.RawEvent
			if route.name == "highlight_api" {
				config := DefaultPublicConfig()
				config.BaseURL = provider.URL
				config.Model = "shared-text-model"
				authorizer := &fakeAuthorizer{config: config, ref: contractRef()}
				server, err := NewServer(authorizer, &fakeSecrets{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				api := httptest.NewServer(server)
				defer api.Close()
				client, err := NewClient(api.URL)
				if err != nil {
					t.Fatal(err)
				}
				client.AllowInsecure = true
				client.Attempts = 1
				remote := &RemoteScorer{Client: client, TaskID: input.TaskID, ClientVersion: "3.14.0", ConfigRef: contractRef(), EnvelopeFactory: testEnvelope}
				events, err = remote.ScoreEvents(context.Background(), input)
				if err != nil {
					t.Fatalf("Highlight API shared scoring failed: %v", err)
				}
			} else {
				service, err := scoring.NewService(scoring.Config{
					Provider: route.provider, BaseURL: provider.URL, APIKey: route.apiKey,
					Model: "shared-text-model", TimeoutSec: 2, VisionEnabled: false,
				})
				if err != nil {
					t.Fatal(err)
				}
				result, err := service.Score(context.Background(), input)
				if err != nil {
					t.Fatalf("direct shared scoring failed: %v", err)
				}
				if result.Usage.ImageBytes != 0 || result.Usage.Attempts != 1 {
					t.Fatalf("unexpected shared text usage: %+v", result.Usage)
				}
				events = result.Events
			}
			if !bytes.Equal(captured, canonical) {
				t.Fatalf("provider body differs from shared constructor\ngot:  %s\nwant: %s", captured, canonical)
			}
			for _, forbidden := range []string{"image_url", "data:image", "base64", "contact_sheet", "direct-test-key", "sk-test-highlight"} {
				if bytes.Contains(captured, []byte(forbidden)) {
					t.Errorf("provider body contains forbidden %q", forbidden)
				}
			}
			if selected == nil {
				selected = events
			} else if !reflect.DeepEqual(events, selected) {
				t.Fatalf("route events differ:\ngot:  %+v\nwant: %+v", events, selected)
			}
		})
	}
}

func TestDefaultFactoryUsesSharedScoringService(t *testing.T) {
	config := DefaultPublicConfig()
	config.BaseURL = "http://127.0.0.1:11434/v1"
	service, err := defaultScorerFactory(config, "loopback-test-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := service.(*scoring.Service); !ok {
		t.Fatalf("default factory bypassed shared scoring.Service: %T", service)
	}
}

func TestStreamPublicConfigDefaultsMergeAndExplicitZero(t *testing.T) {
	config := DefaultStreamPublicConfig()
	if config.MinHighlightsPerEpisode != 1 {
		t.Fatalf("stream minimum default = %d, want 1", config.MinHighlightsPerEpisode)
	}
	payload, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(payload, &object); err != nil {
		t.Fatal(err)
	}
	expected := map[string]float64{
		"max_candidates_per_episode": 0,
		"stream_window_sec":          30, "stream_step_sec": 2, "stream_stable_rounds": 2,
		"stream_timestamp_tolerance_sec": 0.20, "stream_finalize_delay_sec": 2,
		"vad_noise_floor_percentile": 20, "vad_enter_offset_db": 10, "vad_exit_offset_db": 6,
		"vad_absolute_enter_dbfs": -50, "vad_absolute_exit_dbfs": -55,
		"vad_enter_frames": 2, "vad_exit_frames": 3,
		"vad_min_speech_duration_sec": 0.06, "vad_merge_speech_gap_sec": 0.20, "vad_pause_threshold_sec": 0.35,
		"pitch_min_hz": 70, "pitch_max_hz": 350, "pitch_min_rms": 0.003,
		"pitch_min_confidence": 0.55, "pitch_max_zero_crossing_rate": 0.30,
		"overlap_min_consecutive_frames": 3, "overlap_min_confidence": 0.60,
	}
	if len(expected) != len(publicStreamOnlyFieldNames) {
		t.Fatalf("流式公开字段清单不完整: test=%d production=%d", len(expected), len(publicStreamOnlyFieldNames))
	}
	for field, want := range expected {
		raw, present := object[field]
		if !present {
			t.Errorf("公开投影缺少 %s: %s", field, payload)
			continue
		}
		var got float64
		if err := json.Unmarshal(raw, &got); err != nil || got != want {
			t.Errorf("%s = %v, want %v (err=%v)", field, got, want, err)
		}
	}

	var merged PublicConfig
	if err := decodeOne(strings.NewReader(`{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"audio_features_v1"}`), &merged); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(merged, config) {
		t.Fatalf("字段存在性合并与 Billing 默认值不一致:\n got=%+v\nwant=%+v", merged, config)
	}

	for _, field := range []string{
		"min_highlight_score", "min_completeness_score", "max_candidates_per_episode",
		"stream_timestamp_tolerance_sec", "stream_finalize_delay_sec",
		"vad_enter_offset_db", "vad_exit_offset_db", "vad_absolute_enter_dbfs", "vad_absolute_exit_dbfs",
		"vad_min_speech_duration_sec", "vad_merge_speech_gap_sec", "vad_pause_threshold_sec",
	} {
		object[field] = json.RawMessage("0")
	}
	zeroPayload, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var zero PublicConfig
	if err := decodeOne(bytes.NewReader(zeroPayload), &zero); err != nil {
		t.Fatal(err)
	}
	if err := zero.Validate(); err != nil {
		t.Fatalf("合法显式零值被拒绝: %v", err)
	}
	if zero.MinHighlightScore != 0 || zero.MinCompletenessScore != 0 || zero.MaxCandidatesPerEpisode != 0 ||
		zero.StreamTimestampToleranceSec != 0 || zero.StreamFinalizeDelaySec != 0 ||
		zero.VADEnterOffsetDB != 0 || zero.VADExitOffsetDB != 0 || zero.VADAbsoluteEnterDBFS != 0 || zero.VADAbsoluteExitDBFS != 0 ||
		zero.VADMinSpeechDurationSec != 0 || zero.VADMergeSpeechGapSec != 0 || zero.VADPauseThresholdSec != 0 {
		t.Fatalf("显式零值被默认值覆盖: %+v", zero)
	}
}

func TestStreamPublicConfigValidationAndLegacyWire(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*PublicConfig)
	}{
		{name: "stream window", mutate: func(config *PublicConfig) { config.StreamWindowSec, config.StreamStepSec = 5, 10 }},
		{name: "long shot continuity", mutate: func(config *PublicConfig) { config.LongShotStepSec = config.CandidateTargetSec + 1 }},
		{name: "VAD offsets", mutate: func(config *PublicConfig) { config.VADExitOffsetDB = config.VADEnterOffsetDB + 1 }},
		{name: "VAD absolute thresholds", mutate: func(config *PublicConfig) { config.VADAbsoluteExitDBFS = config.VADAbsoluteEnterDBFS + 1 }},
		{name: "pitch bounds", mutate: func(config *PublicConfig) { config.PitchMaxHz = config.PitchMinHz }},
		{name: "candidate limit", mutate: func(config *PublicConfig) { config.MaxCandidatesPerEpisode = -1 }},
		{name: "zero minimum", mutate: func(config *PublicConfig) { config.MinHighlightsPerEpisode = 0 }},
		{name: "minimum above range", mutate: func(config *PublicConfig) { config.MinHighlightsPerEpisode = 10000 }},
		{name: "minimum exceeds maximum", mutate: func(config *PublicConfig) { config.MinHighlightsPerEpisode = config.MaxHighlightsPerEpisode + 1 }},
		{name: "non finite", mutate: func(config *PublicConfig) { config.OverlapMinConfidence = math.NaN() }},
		{name: "infinite", mutate: func(config *PublicConfig) { config.StreamFinalizeDelaySec = math.Inf(1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := DefaultStreamPublicConfig()
			test.mutate(&config)
			if err := config.Validate(); err == nil {
				t.Fatal("非法流式公开配置被接受")
			}
		})
	}

	legacy := legacyPublicConfig()
	legacy.AnalysisChain = AnalysisChainLegacyContactSheetV1
	payload, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range append([]string{"analysis_chain", "audio_feature_schema", "min_highlights_per_episode"}, publicStreamOnlyFieldNames...) {
		if bytes.Contains(payload, []byte(`"`+field+`"`)) {
			t.Errorf("legacy wire 增加字段 %s: %s", field, payload)
		}
	}
	var decoded PublicConfig
	if err := decodeOne(bytes.NewReader(payload), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.analysisChain() != domain.AnalysisChainLegacyContactSheetV1 || decoded.AudioFeatureSchema != "" {
		t.Fatalf("旧配置被迁移为音频链: %+v", decoded)
	}
}

func TestResolveStreamPublicConfigSnapshotRoundTrip(t *testing.T) {
	config := DefaultStreamPublicConfig()
	config.MinHighlightsPerEpisode = 2
	config.StreamFinalizeDelaySec = 0
	config.StreamTimestampToleranceSec = 0
	config.VADEnterOffsetDB = 0
	config.VADExitOffsetDB = 0
	ref := contractRef()
	server, err := NewServer(&fakeAuthorizer{config: config, ref: ref}, &fakeSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(server)
	defer api.Close()
	client, err := NewClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 1
	resolved, err := client.Resolve(context.Background(), "stream-contract", "3.14.0", &ref, testEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ConfigRef != ref || !reflect.DeepEqual(resolved.Config, config) {
		t.Fatalf("流式执行快照字段或显式零值丢失:\n got=%+v\nwant=%+v", resolved.Config, config)
	}
}

func audioTextStreamScoreRequest() ScoreRequest {
	request := audioTextScoreRequest()
	request.Candidate.AnalysisChain = domain.AnalysisChainAudioTextStreamV1
	return request
}

func TestStreamScoreRequestUsesSamePrivateCandidateBoundary(t *testing.T) {
	request := audioTextStreamScoreRequest()
	if err := request.Validate(); err != nil {
		t.Fatalf("固化流式候选未复用音频文本协议: %v", err)
	}
	if err := validateAuthorizedAnalysis(request.Candidate, DefaultStreamPublicConfig()); err != nil {
		t.Fatalf("流式候选与固定配置不匹配: %v", err)
	}
	if err := validateAuthorizedAnalysis(request.Candidate, DefaultPublicConfig()); err == nil {
		t.Fatal("流式候选被旧 audio_text_v1 固定配置接受")
	}
	request.Candidate.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: "AA=="}
	if err := request.Validate(); scoreValidationError(err).Code != CodeAnalysisChainInvalid {
		t.Fatalf("流式候选图片边界错误: %v", err)
	}

	payload, err := json.Marshal(audioTextStreamScoreRequest())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(payload, &object); err != nil {
		t.Fatal(err)
	}
	object["candidate"].(map[string]any)["hypothesis"] = "unstable-private-text"
	var decoded ScoreRequest
	if err := decodeOne(bytes.NewReader(mustJSONBytes(t, object)), &decoded); err == nil {
		t.Fatal("ScoreRequest 接受 hypothesis 字段")
	}
}

func TestStreamRemoteScoreUsageAndNoProviderFallback(t *testing.T) {
	for _, test := range []struct {
		name      string
		scoreErr  error
		wantCalls int
	}{
		{name: "success", wantCalls: 1},
		{name: "provider failure", scoreErr: &scoring.Error{Kind: scoring.ErrorKindTransport, Attempts: 1}, wantCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := DefaultStreamPublicConfig()
			authorizer := &fakeAuthorizer{config: config, ref: contractRef()}
			factoryCalls, scoreCalls := 0, 0
			server, err := NewServer(authorizer, &fakeSecrets{}, func(actual PublicConfig, key string) (ScoreService, error) {
				factoryCalls++
				if !reflect.DeepEqual(actual, config) || key != "sk-test-highlight" {
					t.Fatalf("评分路由或固定配置被替换: %+v", actual)
				}
				return scoreServiceFunc(func(_ context.Context, input scoring.CandidateInput) (scoring.Result, error) {
					scoreCalls++
					if input.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 || input.Image != nil || input.ContactSheetPath != "" || input.AudioFeatures == nil {
						t.Fatalf("流式评分隐私边界改变: %+v", input)
					}
					return scoring.Result{Events: []*scoring.RawEvent{}, Usage: scoring.Usage{Attempts: 1}}, test.scoreErr
				}), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			response := serveScorePayload(t, server, mustJSONBytes(t, audioTextStreamScoreRequest()))
			if test.scoreErr == nil && response.Code != http.StatusOK {
				t.Fatalf("流式评分失败: %d %s", response.Code, response.Body.String())
			}
			if test.scoreErr != nil && response.Code != http.StatusServiceUnavailable {
				t.Fatalf("评分失败分类改变: %d %s", response.Code, response.Body.String())
			}
			if factoryCalls != test.wantCalls || scoreCalls != test.wantCalls {
				t.Fatalf("发生自动跨 Provider/端点 fallback: factory=%d score=%d", factoryCalls, scoreCalls)
			}
			authorizer.mu.Lock()
			requests := append([]AuthorizationRequest(nil), authorizer.requests...)
			authorizer.mu.Unlock()
			if len(requests) != 2 || requests[1].Usage == nil || requests[1].Usage.AnalysisChain != AnalysisChainAudioTextStreamV1 ||
				requests[1].Usage.AudioFeatureSchema != AudioFeatureSchemaV1 || requests[1].Usage.ImageBytes != 0 {
				t.Fatalf("流式审计白名单或图片边界错误: %+v", requests)
			}
		})
	}
}

func TestRemoteStreamRejectsVisualInputBeforeEnvelope(t *testing.T) {
	client, err := NewClient("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 1
	envelopeCalls := 0
	remote := &RemoteScorer{Client: client, TaskID: "contract-task", ClientVersion: "3.14.0", ConfigRef: contractRef(), EnvelopeFactory: func(context.Context) (json.RawMessage, error) {
		envelopeCalls++
		return testEnvelope(context.Background())
	}}
	candidate := audioTextStreamScoreRequest().Candidate
	candidate.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: "AA=="}
	_, err = remote.ScoreEvents(context.Background(), candidate)
	if scoreValidationError(err).Code != CodeAnalysisChainInvalid || envelopeCalls != 0 {
		t.Fatalf("流式视觉输入未在授权前拒绝: err=%v envelopes=%d", err, envelopeCalls)
	}
}

func mustJSONBytes(t *testing.T, value any) []byte {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}
