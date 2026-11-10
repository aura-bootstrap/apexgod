package scoring

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
)

func textProtocolFloat(value float64) *float64 { return &value }

func textProtocolUnit(id string, start, end float64) domain.SpeechUnit {
	return domain.SpeechUnit{
		ID: id, StartSec: start, EndSec: end, Text: "完整台词。", AlignmentReliable: true,
		Words: []domain.TranscriptWord{{StartSec: start, EndSec: end, Text: "完整台词。", Probability: textProtocolFloat(0.9)}},
	}
}

func textProtocolFeatures(start, end float64) *domain.CandidateAudioFeatures {
	return &domain.CandidateAudioFeatures{
		Schema:  domain.AudioFeatureSchemaV1,
		Window:  domain.AudioInterval{StartSec: start, EndSec: end},
		VAD:     domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:  []domain.AudioInterval{{StartSec: 10, EndSec: 12}, {StartSec: 12.5, EndSec: 14}, {StartSec: 15, EndSec: 17}},
		Silence: []domain.AudioInterval{{StartSec: 12, EndSec: 12.5}, {StartSec: 14, EndSec: 15}},
		Pauses:  []domain.AudioInterval{{StartSec: 12, EndSec: 12.5}}, Overlaps: []domain.OverlapInterval{},
		Loudness:    domain.LoudnessMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		SpeechRate:  domain.SpeechRateMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		Pitch:       domain.PitchMetrics{Available: false, Reason: "insufficient_voiced_frames"},
		UnitMetrics: []domain.UnitAudioMetrics{}, SoundEvents: []domain.SoundEvent{},
	}
}

func textProtocolCandidate() CandidateInput {
	return CandidateInput{
		RequestID: "text-request", TaskID: "text-task", AnalysisChain: domain.AnalysisChainAudioTextV1,
		EpisodeNumber: 1, CandidateIndex: 2, StartSec: 10, EndSec: 80,
		SourceSignals: []string{"speech_pause", "statement_boundary"},
		EligibleUnits: []domain.SpeechUnit{
			textProtocolUnit("U00001", 10, 12), textProtocolUnit("U00002", 12.5, 14), textProtocolUnit("U00003", 15, 17),
		},
		ContextUnits:      []domain.SpeechUnit{textProtocolUnit("U00000", 8, 9)},
		AudioFeatures:     textProtocolFeatures(8, 80),
		MinHighlightScore: DefaultMinHighlightScore, MinCompletenessScore: DefaultMinCompletenessScore,
	}
}

func textProtocolEvent(startID, endID string) map[string]any {
	return map[string]any{
		"highlight_score": 0.9, "conflict_score": 0.8, "emotion_score": 0.85,
		"reversal_score": 0.75, "hook_score": 0.88, "completeness_score": 0.95,
		"start_unit_id": startID, "end_unit_id": endID, "title": "完整冲突",
		"reason": "台词与停顿构成完整冲突", "tags": []string{"冲突"}, "include_in_compilation": true,
	}
}

func textProtocolContent(events ...map[string]any) string {
	values := make([]any, len(events))
	for index, event := range events {
		values[index] = event
	}
	data, _ := json.Marshal(map[string]any{"events": values})
	return string(data)
}

func textProtocolResponse(content string, choiceCount int) []byte {
	choices := make([]any, choiceCount)
	for index := range choices {
		choices[index] = map[string]any{"index": index, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}
	}
	data, _ := json.Marshal(map[string]any{
		"id": "chatcmpl-test", "object": "chat.completion", "created": 1, "model": "shared-text-model",
		"choices": choices, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 20, "total_tokens": 30},
	})
	return data
}

func TestAudioTextPromptV1HasOnlyAudioTextInstructions(t *testing.T) {
	prompt, err := BuildAudioTextPrompt(textProtocolCandidate())
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{domain.AudioTextPromptV1, "冲突", "反转", "笑点", "情绪爆发", "完整性", "eligible_units", "context_units", "audio_features"} {
		if !strings.Contains(prompt, wanted) {
			t.Errorf("prompt missing %q", wanted)
		}
	}
	for _, forbidden := range []string{"画面", "视觉", "图像", "图片", "镜头", "Contact Sheet", "contact sheet", "visual_score", "recommended_start_sec", "recommended_end_sec"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("audio-text prompt contains legacy media instruction %q", forbidden)
		}
	}
}

func TestTextCandidateSerializationIsStructuredAndPathFree(t *testing.T) {
	input := textProtocolCandidate()
	input.Transcript = `C:\private\episode.wav 原始台词`
	input.Context = `/private/episode.mp4 原始上下文`
	data, err := SerializeTextCandidateInput(input)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"prompt_version", "analysis_chain", "request_id", "task_id", "episode", "candidate_index", "candidate_start_sec", "candidate_end_sec", "eligible_units", "context_units", "audio_features", "min_highlight_score", "min_completeness_score"} {
		if _, ok := object[field]; !ok {
			t.Errorf("serialized candidate missing %s: %s", field, data)
		}
	}
	for _, forbidden := range []string{"transcript", "context\"", "image", "contact_sheet", "audio_summary", "shot_summary", "C:\\private", "/private/", "episode.wav", "episode.mp4"} {
		if strings.Contains(string(data), forbidden) {
			t.Errorf("serialized candidate contains forbidden data %q: %s", forbidden, data)
		}
	}
	if string(object["prompt_version"]) != `"audio_text_prompt_v1"` || string(object["min_highlight_score"]) != "0.7" || string(object["min_completeness_score"]) != "0.8" {
		t.Fatalf("protocol identity or thresholds changed: %s", data)
	}
}

func TestBuildTextRequestIsSingleChoiceStrictJSONAndTextOnly(t *testing.T) {
	request, err := BuildTextRequest(textProtocolCandidate(), ModelConfig{Model: "shared-text-model"})
	if err != nil {
		t.Fatal(err)
	}
	if request.Model != "shared-text-model" || request.N != 1 || request.ResponseFormat.Type != "json_object" || len(request.Messages) != 2 {
		t.Fatalf("unexpected text request: %+v", request)
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"model", "messages", "temperature", "n", "response_format"} {
		if _, ok := object[field]; !ok {
			t.Errorf("request missing %s", field)
		}
	}
	for _, forbidden := range []string{"stream", "tools", "image_url", "data:image", "base64"} {
		if strings.Contains(string(data), forbidden) {
			t.Errorf("text request contains %q: %s", forbidden, data)
		}
	}
	for _, message := range request.Messages {
		if strings.TrimSpace(message.Content) == "" || (message.Role != "system" && message.Role != "user") {
			t.Fatalf("invalid text message: %+v", message)
		}
	}
}

func TestAudioTextValidationSharesCompleteContextWindowRules(t *testing.T) {
	if _, err := BuildTextRequest(textProtocolCandidate(), ModelConfig{Model: "shared-text-model"}); err != nil {
		t.Fatalf("valid context projection rejected: %v", err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*CandidateInput)
	}{
		{name: "context outside feature window", mutate: func(input *CandidateInput) {
			input.ContextUnits[0].StartSec = 7
			input.ContextUnits[0].EndSec = 7.5
		}},
		{name: "required array missing", mutate: func(input *CandidateInput) {
			input.AudioFeatures.Speech = nil
		}},
		{name: "feature window excludes candidate", mutate: func(input *CandidateInput) {
			input.ContextUnits = nil
			input.AudioFeatures.Window.StartSec = 11
			input.AudioFeatures.Speech = []domain.AudioInterval{{StartSec: 11, EndSec: 12}, {StartSec: 12.5, EndSec: 14}, {StartSec: 15, EndSec: 17}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := textProtocolCandidate()
			test.mutate(&input)
			_, err := BuildTextRequest(input, ModelConfig{Model: "shared-text-model"})
			var classified *Error
			if !errors.As(err, &classified) || classified.Kind != ErrorKindAudioFeatures {
				t.Fatalf("complete shared validation did not reject input: %v", err)
			}
		})
	}
}

func TestAudioTextRejectsImagesBeforeAnyReadOrRequest(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*CandidateInput)
	}{
		{name: "image", mutate: func(input *CandidateInput) {
			input.Image = &ImageInput{MIMEType: "image/jpeg", DataBase64: "not-base64"}
		}},
		{name: "contact sheet", mutate: func(input *CandidateInput) { input.ContactSheetPath = `C:\private\must-not-read.jpg` }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := textProtocolCandidate()
			test.mutate(&input)
			if _, err := BuildTextRequest(input, ModelConfig{Model: "shared-text-model"}); err == nil {
				t.Fatal("visual state entered text request")
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write(textProtocolResponse(`{"events":[]}`, 1))
			}))
			defer server.Close()
			client, err := NewClient(Config{Provider: ProviderVolcano, BaseURL: server.URL, APIKey: testAPIKey, Model: "shared-text-model", VisionEnabled: true, TimeoutSec: 2})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Score(context.Background(), input)
			var classified *Error
			if !errors.As(err, &classified) || classified.Code != CodeAnalysisChainInvalid || calls.Load() != 0 {
				t.Fatalf("visual input was not rejected before I/O: err=%v calls=%d", err, calls.Load())
			}
			if strings.Contains(err.Error(), "must-not-read") || strings.Contains(err.Error(), `C:\private`) {
				t.Fatalf("local path leaked: %v", err)
			}
		})
	}
}

func TestParseTextResponseAcceptsLlamaTimingMetadata(t *testing.T) {
	data := textProtocolResponse(`{"events":[]}`, 1)
	var envelope map[string]any
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	envelope["timings"] = map[string]any{"prompt_n": 36, "predicted_n": 5}
	data, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ParseTextResponse(data, textProtocolCandidate())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 0 {
		t.Fatalf("unexpected events: %+v", result.Events)
	}
}

func TestParseTextResponseStrictMultiEventMatrix(t *testing.T) {
	input := textProtocolCandidate()
	valid := textProtocolResponse(textProtocolContent(textProtocolEvent("U00001", "U00001"), textProtocolEvent("U00002", "U00003")), 1)
	result, err := ParseTextResponse(valid, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 2 || result.Events[0].VisualScore != 0 || result.Events[0].RecommendedStartSec != nil || result.Usage.TotalTokens != 30 || result.RequestID != input.RequestID {
		t.Fatalf("unexpected parsed text result: %+v", result)
	}

	truncated := textProtocolResponse(textProtocolContent(textProtocolEvent("U00001", "U00001")), 1)
	var envelope map[string]any
	if err := json.Unmarshal(truncated, &envelope); err != nil {
		t.Fatal(err)
	}
	envelope["choices"].([]any)[0].(map[string]any)["finish_reason"] = "length"
	truncated, _ = json.Marshal(envelope)
	unknownEnvelope := textProtocolResponse(`{"events":[]}`, 1)
	var rawEnvelope map[string]any
	_ = json.Unmarshal(unknownEnvelope, &rawEnvelope)
	rawEnvelope["unknown_future_field"] = true
	unknownEnvelope, _ = json.Marshal(rawEnvelope)

	for _, test := range []struct {
		name string
		data []byte
	}{
		{name: "Markdown", data: textProtocolResponse("```json\n{\"events\":[]}\n```", 1)},
		{name: "malformed truncated JSON", data: textProtocolResponse(`{"events":[`, 1)},
		{name: "finish reason truncation", data: truncated},
		{name: "trailing JSON", data: textProtocolResponse(`{"events":[]} {}`, 1)},
		{name: "multiple choices", data: textProtocolResponse(`{"events":[]}`, 2)},
		{name: "zero choices", data: textProtocolResponse(`{"events":[]}`, 0)},
		{name: "unknown envelope field", data: unknownEnvelope},
		{name: "unknown content field", data: textProtocolResponse(`{"events":[],"extra":true}`, 1)},
		{name: "missing events", data: textProtocolResponse(`{}`, 1)},
		{name: "unknown event field", data: textProtocolResponse(textProtocolContent(func() map[string]any {
			event := textProtocolEvent("U00001", "U00001")
			event["extra"] = true
			return event
		}()), 1)},
		{name: "visual score field", data: textProtocolResponse(textProtocolContent(func() map[string]any {
			event := textProtocolEvent("U00001", "U00001")
			event["visual_score"] = 0
			return event
		}()), 1)},
		{name: "model seconds have no entry", data: textProtocolResponse(textProtocolContent(func() map[string]any {
			event := textProtocolEvent("U00001", "U00001")
			event["recommended_start_sec"] = 11
			event["recommended_end_sec"] = 12
			return event
		}()), 1)},
		{name: "missing field", data: textProtocolResponse(textProtocolContent(func() map[string]any {
			event := textProtocolEvent("U00001", "U00001")
			delete(event, "hook_score")
			return event
		}()), 1)},
		{name: "one invalid event rejects all", data: textProtocolResponse(textProtocolContent(textProtocolEvent("U00001", "U00001"), func() map[string]any {
			event := textProtocolEvent("U00002", "U00002")
			delete(event, "title")
			return event
		}()), 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ParseTextResponse(test.data, input); err == nil {
				t.Fatal("invalid text response accepted")
			}
		})
	}
}

type textEventDiagnosticCase struct {
	name     string
	event    any
	category EventCategory
	field    ScoreField
	reason   ScoreReason
	unit     bool
}

func textEventDiagnosticCases() []textEventDiagnosticCase {
	var cases []textEventDiagnosticCase
	for _, field := range []ScoreField{ScoreFieldHighlight, ScoreFieldConflict, ScoreFieldEmotion, ScoreFieldReversal, ScoreFieldHook, ScoreFieldCompleteness} {
		for _, reason := range []ScoreReason{ScoreReasonMissing, ScoreReasonNull, ScoreReasonOutOfRange} {
			event := textProtocolEvent("U00001", "U00001")
			switch reason {
			case ScoreReasonMissing:
				delete(event, string(field))
			case ScoreReasonNull:
				event[string(field)] = nil
			case ScoreReasonOutOfRange:
				event[string(field)] = 1.01
			}
			cases = append(cases, textEventDiagnosticCase{name: string(field) + "/" + string(reason), event: event, category: EventScore, field: field, reason: reason})
		}
	}
	for _, field := range []struct {
		name     string
		category EventCategory
	}{{"title", EventTitle}, {"reason", EventReason}, {"tags", EventTags}, {"include_in_compilation", EventBool}} {
		for _, mode := range []string{"missing", "null", "invalid"} {
			event := textProtocolEvent("U00001", "U00001")
			category := field.category
			switch mode {
			case "missing":
				delete(event, field.name)
			case "null":
				event[field.name] = nil
			case "invalid":
				switch field.name {
				case "tags":
					event[field.name] = []string{" "}
				case "include_in_compilation":
					event[field.name] = "not-a-bool"
					category = EventDecode
				default:
					event[field.name] = " \n"
				}
			}
			cases = append(cases, textEventDiagnosticCase{name: field.name + "/" + mode, event: event, category: category})
		}
	}
	for _, field := range []string{"unknown-secret-field", "visual_score", "recommended_start_sec", "hook_score"} {
		event := textProtocolEvent("U00001", "U00001")
		event[field] = "token=hidden-secret"
		cases = append(cases, textEventDiagnosticCase{name: "decode/" + field, event: event, category: EventDecode})
	}
	for _, value := range []any{nil, []any{}, "token=hidden-secret"} {
		cases = append(cases, textEventDiagnosticCase{name: "non-object", event: value, category: EventObject})
	}
	event := textProtocolEvent("U00001", "U00001")
	event["conflict_score"] = -0.01
	cases = append(cases, textEventDiagnosticCase{name: "negative-score", event: event, category: EventScore, field: ScoreFieldConflict, reason: ScoreReasonOutOfRange})
	event = textProtocolEvent("U00001", "U00001")
	delete(event, "start_unit_id")
	cases = append(cases, textEventDiagnosticCase{name: "missing-unit", event: event})
	cases = append(cases, textEventDiagnosticCase{name: "ineligible-unit", event: textProtocolEvent("forged-secret-id", "U00001"), unit: true})
	return cases
}

func textEventDiagnosticContent(t *testing.T, tc textEventDiagnosticCase, index int) string {
	t.Helper()
	valid := textProtocolEvent("U00001", "U00001")
	valid["title"] = "素材台词-private-material " + testAPIKey
	valid["reason"] = "token=hidden-secret https://private.invalid/x W:/private/model.gguf"
	valid["tags"] = []string{"private-tag"}
	events := []any{valid, valid, nil}
	events[index] = tc.event
	return " \n" + mustJSON(t, map[string]any{"events": events}) + "\t "
}

func assertTextEventDiagnostic(t *testing.T, err error, tc textEventDiagnosticCase, index, attempts int) *Error {
	t.Helper()
	classified, ok := err.(*Error)
	if !ok || classified.Kind != ErrorKindProtocol || classified.Code != CodeResponseInvalid {
		t.Fatal("missing stable text protocol error")
	}
	if classified.EventCategory() != tc.category || classified.ScoreField() != tc.field || classified.ScoreReason() != tc.reason ||
		classified.FirstInvalidEventIndex() != index+1 || classified.EventCount() != 3 || classified.InvalidEventCount() != 1 {
		t.Fatalf("incorrect event diagnostic: %+v", classified.parse)
	}
	message := fmt.Sprintf("text response contains an invalid event at index %d", index)
	if tc.unit {
		message = "text event unit IDs must be eligible and ordered"
	}
	if classified.Message() != message || err.Error() != "HIGHLIGHT_RESPONSE_INVALID (protocol): "+message || classified.Attempts != attempts {
		t.Fatal("changed stable error text or attempts")
	}
	if errors.Unwrap(err) != nil {
		t.Fatal("text error retained a parser cause")
	}
	wire, marshalErr := json.Marshal(err)
	wantWire := `{"kind":"protocol","code":"HIGHLIGHT_RESPONSE_INVALID"}`
	if attempts != 0 {
		wantWire = fmt.Sprintf(`{"kind":"protocol","code":"HIGHLIGHT_RESPONSE_INVALID","attempts":%d}`, attempts)
	}
	if marshalErr != nil || string(wire) != wantWire {
		t.Fatal("text diagnostics changed public error JSON")
	}
	output := fmt.Sprintf("%v %+v %#v %s %s", err, err, err, classified.Message(), wire)
	for _, forbidden := range []string{testAPIKey, "hidden-secret", "private.invalid", "W:/private", "private-material", "素材台词", "private-tag", "forged-secret-id", "unknown-secret-field", "not-a-bool"} {
		if strings.Contains(output, forbidden) {
			t.Fatal("text error retained sensitive response data")
		}
	}
	return classified
}

func TestParseTextResponseEventDiagnostics(t *testing.T) {
	for _, tc := range textEventDiagnosticCases() {
		for index := 0; index < 2; index++ {
			t.Run(fmt.Sprintf("%s/index-%d", tc.name, index+1), func(t *testing.T) {
				content := textEventDiagnosticContent(t, tc, index)
				result, err := ParseTextResponse(textProtocolResponse(content, 1), textProtocolCandidate())
				if result.Events != nil {
					t.Fatal("invalid text candidate returned partial events")
				}
				assertTextEventDiagnostic(t, err, tc, index, 0)
			})
		}
	}
}

func TestParseTextEventDiagnosticDoesNotCarryScoreFields(t *testing.T) {
	diagnostic := parseDiagnostic{eventCategory: EventScore, scoreField: ScoreFieldHook, scoreReason: ScoreReasonNull}
	event := textProtocolEvent("U00001", "U00001")
	delete(event, "title")
	raw := json.RawMessage(mustJSON(t, event))
	_, err := parseTextEventWithDiagnostic(raw, &diagnostic)
	if err == nil || err.Error() != "event required field is missing" || diagnostic.eventCategory != EventTitle || diagnostic.scoreField != "" || diagnostic.scoreReason != "" {
		t.Fatal("non-score diagnostic retained stale score fields or changed internal error")
	}
	_, err = parseTextEvent(raw)
	if err == nil || err.Error() != "event required field is missing" {
		t.Fatal("parseTextEvent compatibility changed")
	}
}

func TestAudioTextThresholdsCannotBeLowered(t *testing.T) {
	for _, test := range []struct{ highlight, completeness float64 }{{0.69, 0.8}, {0.7, 0.79}, {0, 0.8}} {
		input := textProtocolCandidate()
		input.MinHighlightScore = test.highlight
		input.MinCompletenessScore = test.completeness
		if _, err := BuildTextRequest(input, ModelConfig{Model: "shared-text-model"}); err == nil {
			t.Fatalf("lower thresholds accepted: %+v", test)
		}
	}
	input := textProtocolCandidate()
	input.MinHighlightScore = 0.9
	input.MinCompletenessScore = 0.9
	request, err := BuildTextRequest(input, ModelConfig{Model: "shared-text-model"})
	if err != nil || !strings.Contains(request.Messages[1].Content, "highlight_score >= 0.9") || !strings.Contains(request.Messages[1].Content, "completeness_score >= 0.9") {
		t.Fatalf("stricter thresholds not shared: request=%+v err=%v", request, err)
	}
}

func TestParseTextResponseRequiresContinuousReliableEligibleIDs(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*CandidateInput)
		start  string
		end    string
	}{
		{name: "reverse", start: "U00002", end: "U00001", mutate: func(*CandidateInput) {}},
		{name: "context ID", start: "U00000", end: "U00000", mutate: func(*CandidateInput) {}},
		{name: "forged ID", start: "U99999", end: "U99999", mutate: func(*CandidateInput) {}},
		{name: "unreliable", start: "U00002", end: "U00002", mutate: func(input *CandidateInput) { input.EligibleUnits[1].AlignmentReliable = false }},
		{name: "skip through context", start: "U00001", end: "U00003", mutate: func(input *CandidateInput) {
			input.ContextUnits = append(input.ContextUnits, input.EligibleUnits[1])
			input.EligibleUnits = []domain.SpeechUnit{input.EligibleUnits[0], input.EligibleUnits[2]}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := textProtocolCandidate()
			test.mutate(&input)
			data := textProtocolResponse(textProtocolContent(textProtocolEvent(test.start, test.end)), 1)
			if _, err := ParseTextResponse(data, input); err == nil {
				t.Fatal("unsafe unit range accepted")
			}
		})
	}
}

func TestTextModelFailureClassificationHasNoProviderFallback(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		response   []byte
		wantKind   ErrorKind
		wantCalls  int32
		wantStatus int
	}{
		{name: "rate limited", status: http.StatusTooManyRequests, wantKind: ErrorKindHTTP, wantCalls: 2, wantStatus: http.StatusTooManyRequests},
		{name: "server error", status: http.StatusInternalServerError, wantKind: ErrorKindHTTP, wantCalls: 2, wantStatus: http.StatusInternalServerError},
		{name: "invalid response", status: http.StatusOK, response: []byte(`{"choices":[]}`), wantKind: ErrorKindProtocol, wantCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls, fallbackCalls atomic.Int32
			fallback := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { fallbackCalls.Add(1) }))
			defer fallback.Close()
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(test.status)
				if test.response != nil {
					_, _ = writer.Write(test.response)
				}
			}))
			defer server.Close()
			client, err := NewClient(Config{Provider: ProviderVolcano, BaseURL: server.URL, APIKey: testAPIKey, Model: "shared-text-model", TimeoutSec: 2, MaxRetries: 1, RetryDelay: time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Score(context.Background(), textProtocolCandidate())
			var classified *Error
			if !errors.As(err, &classified) || classified.Kind != test.wantKind || classified.StatusCode != test.wantStatus {
				t.Fatalf("wrong failure classification: %#v", err)
			}
			if calls.Load() != test.wantCalls || fallbackCalls.Load() != 0 {
				t.Fatalf("retry/fallback mismatch: calls=%d fallback=%d", calls.Load(), fallbackCalls.Load())
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			select {
			case <-request.Context().Done():
			case <-time.After(1500 * time.Millisecond):
			}
		}))
		defer server.Close()
		client, err := NewClient(Config{Provider: ProviderVolcano, BaseURL: server.URL, APIKey: testAPIKey, Model: "shared-text-model", TimeoutSec: 1, MaxRetries: 1})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Score(context.Background(), textProtocolCandidate())
		var classified *Error
		if !errors.As(err, &classified) || classified.Kind != ErrorKindTimeout {
			t.Fatalf("timeout classification changed: %#v", err)
		}
	})

	t.Run("connection", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		baseURL := server.URL
		server.Close()
		client, err := NewClient(Config{Provider: ProviderVolcano, BaseURL: baseURL, APIKey: testAPIKey, Model: "shared-text-model", TimeoutSec: 1, MaxRetries: 1, RetryDelay: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Score(context.Background(), textProtocolCandidate())
		var classified *Error
		if !errors.As(err, &classified) || classified.Kind != ErrorKindTransport {
			t.Fatalf("connection classification changed: %#v", err)
		}
	})
}
