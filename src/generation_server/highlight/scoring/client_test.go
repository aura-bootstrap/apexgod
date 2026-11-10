package scoring

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testAPIKey = "test-api-key-that-must-not-leak"

func validEventMap() map[string]any {
	startID, endID := "U00001", "U00002"
	return map[string]any{
		"highlight_score":        0.95,
		"conflict_score":         0.90,
		"emotion_score":          0.85,
		"reversal_score":         0.80,
		"visual_score":           0.75,
		"hook_score":             0.90,
		"completeness_score":     0.95,
		"start_unit_id":          startID,
		"end_unit_id":            endID,
		"recommended_start_sec":  nil,
		"recommended_end_sec":    nil,
		"title":                  "完整冲突",
		"reason":                 "有反击和回应",
		"tags":                   []string{"冲突", "反击"},
		"include_in_compilation": true,
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func scoringRequest() ScoringRequest {
	return ScoringRequest{
		EpisodeNumber:        3,
		StartSec:             10,
		EndSec:               70,
		Transcript:           "U00001 [10.000-20.000s] 完整台词。",
		Context:              "U00000 [00.000-09.000s] 上下文。",
		AudioSummary:         "无额外音频测量",
		ShotSummary:          "scene_boundary",
		MinHighlightScore:    0.70,
		MinCompletenessScore: 0.80,
	}
}

func clientForServer(t *testing.T, serverURL string) *Client {
	t.Helper()
	client, err := NewClient(Config{
		Provider:      ProviderVolcano,
		BaseURL:       serverURL,
		APIKey:        testAPIKey,
		Model:         "ep-test",
		TimeoutSec:    2,
		VisionEnabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func respondWithContent(t *testing.T, writer http.ResponseWriter, content string) {
	t.Helper()
	writer.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(writer).Encode(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": content},
		}},
	}); err != nil {
		t.Error(err)
	}
}

func TestScoreEventsMultiLegacyAndEmpty(t *testing.T) {
	invalid := validEventMap()
	delete(invalid, "emotion_score")
	zero := validEventMap()
	for _, name := range []string{
		"highlight_score", "conflict_score", "emotion_score", "reversal_score",
		"visual_score", "hook_score", "completeness_score",
	} {
		zero[name] = 0.0
	}
	zero["include_in_compilation"] = false
	zero["tags"] = []string{}

	tests := []struct {
		name       string
		content    string
		wantLen    int
		nilIndexes map[int]bool
	}{
		{
			name: "multiple events retain invalid positions",
			content: mustJSON(t, map[string]any{
				"events": []any{validEventMap(), invalid, nil, zero},
			}),
			wantLen:    4,
			nilIndexes: map[int]bool{1: true, 2: true},
		},
		{name: "legacy single event", content: mustJSON(t, validEventMap()), wantLen: 1},
		{name: "empty events", content: `{"events":[]}`, wantLen: 0},
		{
			name:       "invalid legacy event remains positional",
			content:    mustJSON(t, invalid),
			wantLen:    1,
			nilIndexes: map[int]bool{0: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				respondWithContent(t, writer, test.content)
			}))
			defer server.Close()
			events, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest())
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != test.wantLen {
				t.Fatalf("got %d events, want %d", len(events), test.wantLen)
			}
			for index, event := range events {
				if test.nilIndexes[index] {
					if event != nil {
						t.Fatalf("event %d should be nil", index)
					}
					continue
				}
				if event == nil {
					t.Fatalf("event %d unexpectedly nil", index)
				}
			}
			if test.name == "legacy single event" {
				if events[0].StartUnitID == nil || *events[0].StartUnitID != "U00001" || events[0].HighlightScore != 0.95 {
					t.Fatalf("legacy event not decoded: %+v", events[0])
				}
			}
		})
	}
}

func TestEventValidationRejectsOnlyInvalidEvent(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "missing score", mutate: func(event map[string]any) { delete(event, "hook_score") }},
		{name: "score above one", mutate: func(event map[string]any) { event["visual_score"] = 1.01 }},
		{name: "negative score", mutate: func(event map[string]any) { event["conflict_score"] = -0.01 }},
		{name: "null score", mutate: func(event map[string]any) { event["hook_score"] = nil }},
		{name: "blank title", mutate: func(event map[string]any) { event["title"] = "  " }},
		{name: "blank reason", mutate: func(event map[string]any) { event["reason"] = "\n" }},
		{name: "blank tag", mutate: func(event map[string]any) { event["tags"] = []string{"冲突", ""} }},
		{name: "null tags", mutate: func(event map[string]any) { event["tags"] = nil }},
		{name: "missing include", mutate: func(event map[string]any) { delete(event, "include_in_compilation") }},
		{name: "unpaired seconds", mutate: func(event map[string]any) { event["recommended_start_sec"] = 1.0 }},
		{name: "reverse seconds", mutate: func(event map[string]any) {
			event["recommended_start_sec"] = 2.0
			event["recommended_end_sec"] = 2.0
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			invalid := validEventMap()
			test.mutate(invalid)
			content := mustJSON(t, map[string]any{"events": []any{invalid, validEventMap()}})
			events, err := parseEvents(content)
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 2 || events[0] != nil || events[1] == nil {
				t.Fatalf("unexpected independent validation result: %+v", events)
			}
		})
	}
	if validScore(math.NaN()) || validScore(math.Inf(1)) || validScore(math.Inf(-1)) {
		t.Fatal("non-finite scores must be rejected")
	}
}

func TestUnknownFieldsAndPureVisualNullIDs(t *testing.T) {
	event := validEventMap()
	event["unknown_future_field"] = "tolerated"
	event["start_unit_id"] = nil
	event["end_unit_id"] = nil
	event["recommended_start_sec"] = 12.5
	event["recommended_end_sec"] = 18.75
	events, err := parseEvents(mustJSON(t, map[string]any{"events": []any{event}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0] == nil || events[0].StartUnitID != nil || events[0].RecommendedStartSec == nil || *events[0].RecommendedStartSec != 12.5 {
		t.Fatalf("pure visual event not preserved: %+v", events)
	}
}

func TestStrictOverallProtocolErrors(t *testing.T) {
	tests := []struct {
		name         string
		content      string
		responseBody string
		wantKind     ErrorKind
	}{
		{name: "malformed JSON", content: `{"events":[`, wantKind: ErrorKindJSON},
		{name: "Markdown fence", content: "```json\n{\"events\":[]}\n```", wantKind: ErrorKindJSON},
		{name: "trailing JSON", content: `{"events":[]} {}`, wantKind: ErrorKindJSON},
		{name: "events not array", content: `{"events":{}}`, wantKind: ErrorKindProtocol},
		{name: "events null", content: `{"events":null}`, wantKind: ErrorKindProtocol},
		{name: "missing events", content: `{"title":"none"}`, wantKind: ErrorKindProtocol},
		{name: "top level array", content: `[]`, wantKind: ErrorKindProtocol},
		{name: "empty choices", responseBody: `{"choices":[]}`, wantKind: ErrorKindProtocol},
		{name: "non-string content", responseBody: `{"choices":[{"message":{"content":[]}}]}`, wantKind: ErrorKindProtocol},
		{name: "null content", responseBody: `{"choices":[{"message":{"content":null}}]}`, wantKind: ErrorKindProtocol},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if test.responseBody != "" {
					_, _ = io.WriteString(writer, test.responseBody)
					return
				}
				respondWithContent(t, writer, test.content)
			}))
			defer server.Close()
			_, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest())
			if err == nil {
				t.Fatal("expected protocol error")
			}
			classified, ok := err.(*Error)
			if !ok || classified.Kind != test.wantKind {
				t.Fatalf("got error %#v, want kind %s", err, test.wantKind)
			}
		})
	}
}

type capturedChatRequest struct {
	path   string
	header http.Header
	body   []byte
}

func newCapturingServer(t *testing.T) (*httptest.Server, <-chan capturedChatRequest) {
	t.Helper()
	captured := make(chan capturedChatRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
		}
		captured <- capturedChatRequest{path: request.URL.Path, header: request.Header.Clone(), body: body}
		respondWithContent(t, writer, `{"events":[]}`)
	}))
	return server, captured
}

func TestVisionRequestUsesBase64JPEGAndFullPrompt(t *testing.T) {
	server, captured := newCapturingServer(t)
	defer server.Close()
	image := []byte{0xff, 0xd8, 0x01, 0x02, 0xff, 0xd9}
	imagePath := filepath.Join(t.TempDir(), "sheet.jpg")
	if err := os.WriteFile(imagePath, image, 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(Config{
		Provider:      ProviderVolcano,
		BaseURL:       server.URL + "/v1/",
		APIKey:        testAPIKey,
		Model:         "ep-vision",
		TimeoutSec:    2,
		VisionEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := scoringRequest()
	request.ContactSheetPath = imagePath
	request.MinHighlightScore = 0.72
	request.MinCompletenessScore = 0.83
	if _, err := client.ScoreEvents(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	got := <-captured
	if got.path != "/v1/chat/completions" {
		t.Fatalf("unexpected request path %q", got.path)
	}
	if got.header.Get("Authorization") != "Bearer "+testAPIKey || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected request headers: %+v", got.header)
	}
	var payload struct {
		Model       string  `json:"model"`
		Temperature float64 `json:"temperature"`
		Messages    []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(got.body, &fields); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"stream", "tools", "response_format"} {
		if _, ok := fields[forbidden]; ok {
			t.Fatalf("unexpected request field %s", forbidden)
		}
	}
	if payload.Model != "ep-vision" || payload.Temperature != 0.2 || len(payload.Messages) != 2 {
		t.Fatalf("unexpected chat request: %+v", payload)
	}
	var system string
	if err := json.Unmarshal(payload.Messages[0].Content, &system); err != nil || !strings.Contains(system, "只返回严格 JSON") {
		t.Fatalf("unexpected system message %q", system)
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(payload.Messages[1].Content, &parts); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || parts[0].Type != "text" || parts[1].Type != "image_url" {
		t.Fatalf("unexpected multimodal content: %+v", parts)
	}
	wantImage := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(image)
	if parts[1].ImageURL.URL != wantImage {
		t.Fatalf("unexpected image URL %q", parts[1].ImageURL.URL)
	}
	for _, fragment := range []string{
		"冲突、反击、反转、身份揭露、机智对白、笑点、温情互动",
		"highlight_score >= 0.72",
		"completeness_score 必须 >= 0.83",
		"禁止用秒数替代语句 ID",
		"上下文仅供理解",
		"VAD 确认整集无语音且实际提供图像",
		"recommended_start_sec 和 recommended_end_sec",
		"不是连续视频",
		"不得据此声称已测量音量、情绪或说话人",
		"U00001 [10.000-20.000s] 完整台词。",
	} {
		if !strings.Contains(parts[0].Text, fragment) {
			t.Errorf("prompt missing %q", fragment)
		}
	}
}

func TestTextOnlyRequest(t *testing.T) {
	for _, test := range []struct {
		name          string
		visionEnabled bool
		missingImage  bool
	}{
		{name: "vision disabled", visionEnabled: false},
		{name: "missing sheet falls back", visionEnabled: true, missingImage: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, captured := newCapturingServer(t)
			defer server.Close()
			imagePath := filepath.Join(t.TempDir(), "sheet.jpg")
			if !test.missingImage {
				if err := os.WriteFile(imagePath, []byte("jpeg"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			client, err := NewClient(Config{
				Provider: ProviderVolcano, BaseURL: server.URL, APIKey: testAPIKey,
				Model: "ep-test", TimeoutSec: 2, VisionEnabled: test.visionEnabled,
			})
			if err != nil {
				t.Fatal(err)
			}
			request := scoringRequest()
			request.ContactSheetPath = imagePath
			if _, err := client.ScoreEvents(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			got := <-captured
			var payload struct {
				Messages []struct {
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(got.body, &payload); err != nil {
				t.Fatal(err)
			}
			var prompt string
			if err := json.Unmarshal(payload.Messages[1].Content, &prompt); err != nil {
				t.Fatalf("user content is not text-only: %s", payload.Messages[1].Content)
			}
			if !strings.Contains(prompt, "目标：全面提取所有有吸引力的剧情") {
				t.Fatalf("unexpected prompt %q", prompt)
			}
		})
	}
}

func TestHTTPErrorsUseBoundedRetriesAndAreSanitized(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		attempts.Add(1)
		writer.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(writer, `{"error":"`+testAPIKey+` sensitive-response-body"}`)
	}))
	defer server.Close()
	_, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest())
	if err == nil {
		t.Fatal("expected HTTP error")
	}
	classified, ok := err.(*Error)
	if !ok || classified.Kind != ErrorKindHTTP || classified.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("unexpected error: %#v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("request attempts = %d, want bounded default of 3", attempts.Load())
	}
	if strings.Contains(err.Error(), testAPIKey) || strings.Contains(err.Error(), "sensitive-response-body") {
		t.Fatalf("HTTP error leaked sensitive data: %v", err)
	}
}

func TestModelJSONErrorDoesNotEchoContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		respondWithContent(t, writer, `not-json `+testAPIKey)
	}))
	defer server.Close()
	_, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest())
	if err == nil || strings.Contains(err.Error(), testAPIKey) {
		t.Fatalf("model content leaked or error missing: %v", err)
	}
}

func TestClientTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		select {
		case <-request.Context().Done():
		case <-time.After(1500 * time.Millisecond):
		}
	}))
	defer server.Close()
	client, err := NewClient(Config{
		Provider: ProviderVolcano, BaseURL: server.URL, APIKey: testAPIKey,
		Model: "ep-test", TimeoutSec: 1, VisionEnabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ScoreEvents(context.Background(), scoringRequest())
	if err == nil {
		t.Fatal("expected timeout")
	}
	classified, ok := err.(*Error)
	if !ok || classified.Kind != ErrorKindTimeout {
		t.Fatalf("unexpected timeout error: %#v", err)
	}
	if strings.Contains(err.Error(), testAPIKey) {
		t.Fatalf("timeout leaked key: %v", err)
	}
}

func TestParseFailureAttemptsAndEnvelopeSafety(t *testing.T) {
	for _, text := range []bool{false, true} {
		for _, body := range []string{
			`{"choices":[{"message":{"content":"token=hidden-secret https://private.invalid/x W:/private/model.gguf"},"finish_reason":"token=hidden-secret"}]}`,
			`{"choices":[{"message":{"content":null},"finish_reason":"length"}]}`,
			`{"choices":[]}`,
			`{"choices":"token=hidden-secret https://private.invalid/x W:/private/model.gguf"}`,
			`{"choices":[`,
		} {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls < 3 {
					w.WriteHeader(503)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			client := clientForServer(t, server.URL)
			client.config.RetryDelay = 0
			request := scoringRequest()
			if text {
				request = textProtocolCandidate()
			}
			_, err := client.Score(context.Background(), request)
			server.Close()
			classified, ok := err.(*Error)
			if !ok || classified.Attempts != 3 || calls != 3 || errors.Unwrap(err) != nil {
				t.Fatal("parse failure lost actual attempts or retained cause")
			}
			formatted := fmt.Sprintf("%v %+v %#v", err, err, err)
			for _, forbidden := range []string{"hidden-secret", "private.invalid", "W:/private"} {
				if strings.Contains(formatted, forbidden) {
					t.Fatal("parse error retained sensitive input")
				}
			}
		}
	}
	_, _, err := parseResponse([]byte(`{"choices":"hidden-secret"}`))
	if err == nil || errors.Unwrap(err) != nil {
		t.Fatal("envelope decoder cause escaped")
	}
}

func TestLocalParseDiagnostics(t *testing.T) {
	const secret = "token=hidden-secret https://private.invalid/x W:/private/model.gguf"
	for _, tc := range []struct {
		name, content string
		category      ParseCategory
		kind          ErrorKind
	}{
		{"empty", " \n\t", ParseEmpty, ErrorKindJSON},
		{"invalid", "```json\n" + secret, ParseInvalidJSON, ErrorKindJSON},
		{"eof", `{"events":[`, ParseUnexpectedEOF, ErrorKindJSON},
		{"string-eof", `{"secret":"` + secret, ParseUnexpectedEOF, ErrorKindJSON},
		{"trailing-value", `{"events":[]} {}`, ParseTrailingJSON, ErrorKindJSON},
		{"trailing-invalid", `{"events":[]} ` + secret, ParseTrailingJSON, ErrorKindJSON},
		{"array", `[]`, ParseNonObject, ErrorKindProtocol},
		{"null", `null`, ParseNonObject, ErrorKindProtocol},
		{"scalar", `"` + secret + `"`, ParseNonObject, ErrorKindProtocol},
		{"schema", `{"events":null}`, "", ErrorKindProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseEvents(tc.content)
			classified, ok := err.(*Error)
			if !ok || classified.Kind != tc.kind || classified.ParseCategory() != tc.category || classified.ContentLength() != len(tc.content) {
				t.Fatal("incorrect deterministic classification")
			}
			if errors.Unwrap(err) != nil {
				t.Fatal("retained parser cause")
			}
			for _, output := range []string{fmt.Sprintf("%v %+v %#v", err, err, err), classified.Message()} {
				if strings.Contains(output, "hidden-secret") || strings.Contains(output, "private.invalid") || strings.Contains(output, "W:/private") {
					t.Fatal("retained sensitive parser input")
				}
			}
		})
	}
	for _, reason := range []any{"stop", "length", "content_filter", "tool_calls", "function_call", secret, nil, 123, map[string]any{"secret": secret}} {
		t.Run(fmt.Sprintf("finish-%T", reason), func(t *testing.T) {
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				if attempts == 1 {
					w.WriteHeader(503)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "not-json " + secret}, "finish_reason": reason}}})
			}))
			defer server.Close()
			client := clientForServer(t, server.URL)
			client.config.RetryDelay = 0
			_, err := client.Score(context.Background(), scoringRequest())
			classified, ok := err.(*Error)
			if !ok || classified.Attempts != 2 || attempts != 2 || classified.ParseCategory() != ParseInvalidJSON || classified.ContentLength() != len("not-json "+secret) {
				t.Fatal("incorrect response metadata or retries")
			}
			wantReason := FinishReason("")
			if s, ok := reason.(string); ok && s != secret {
				wantReason = FinishReason(s)
			}
			if classified.FinishReason() != wantReason || errors.Unwrap(err) != nil {
				t.Fatal("unsafe finish reason or cause")
			}
			raw, marshalErr := json.Marshal(err)
			if marshalErr != nil || string(raw) != `{"kind":"json","code":"HIGHLIGHT_RESPONSE_INVALID","attempts":2}` {
				t.Fatal("changed error wire fields")
			}
			if err.Error() != "HIGHLIGHT_RESPONSE_INVALID (json): model content is not strict JSON" {
				t.Fatal("changed public error string")
			}
			if strings.Contains(fmt.Sprintf("%#v", err), "hidden-secret") {
				t.Fatal("retained unknown finish reason")
			}
		})
	}
}

type textDiagnosticTransport func(*http.Request) (*http.Response, error)

func (transport textDiagnosticTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestClientTextEventDiagnosticsPreserveEnvelope(t *testing.T) {
	for _, tc := range textEventDiagnosticCases() {
		for index := 0; index < 2; index++ {
			t.Run(fmt.Sprintf("%s/index-%d", tc.name, index+1), func(t *testing.T) {
				content := textEventDiagnosticContent(t, tc, index)
				for _, finish := range []string{"stop", "content_filter", "token=hidden-secret"} {
					calls := 0
					body := strings.Replace(string(textProtocolResponse(content, 1)), `"finish_reason":"stop"`, `"finish_reason":"`+finish+`"`, 1)
					client, err := NewClientWithHTTPClient(Config{
						Provider: ProviderVolcano, BaseURL: "https://text-diagnostic.invalid", APIKey: testAPIKey,
						Model: "shared-text-model", TimeoutSec: 2, MaxRetries: 1,
					}, &http.Client{Transport: textDiagnosticTransport(func(*http.Request) (*http.Response, error) {
						calls++
						status := http.StatusOK
						if calls == 1 {
							status = http.StatusServiceUnavailable
						}
						return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
					})})
					if err != nil {
						t.Fatal(err)
					}
					client.config.RetryDelay = 0
					events, err := client.ScoreEvents(context.Background(), textProtocolCandidate())
					if events != nil || calls != 2 {
						t.Fatal("invalid text response returned partial events or was retried")
					}
					classified := assertTextEventDiagnostic(t, err, tc, index, 2)
					wantFinish := FinishReason(finish)
					if finish == "token=hidden-secret" {
						wantFinish = ""
					}
					if classified.FinishReason() != wantFinish || classified.ContentLength() != len(content) || classified.ParseCategory() != "" {
						t.Fatal("lost envelope metadata or retained unsafe finish reason")
					}
				}
			})
		}
	}
}

func TestClientTextSyntaxDiagnosticsPreserveEnvelope(t *testing.T) {
	for _, tc := range []struct {
		content  string
		category ParseCategory
	}{
		{" \n\t", ParseEmpty},
		{"token=hidden-secret", ParseInvalidJSON},
		{`{"events":[`, ParseUnexpectedEOF},
		{`{"events":[]} token=hidden-secret`, ParseTrailingJSON},
		{`["token=hidden-secret"]`, ParseNonObject},
	} {
		client, err := NewClientWithHTTPClient(Config{
			Provider: ProviderVolcano, BaseURL: "https://text-diagnostic.invalid", APIKey: testAPIKey,
			Model: "shared-text-model", TimeoutSec: 2,
		}, &http.Client{Transport: textDiagnosticTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(textProtocolResponse(tc.content, 1))))}, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		events, err := client.ScoreEvents(context.Background(), textProtocolCandidate())
		classified, ok := err.(*Error)
		if !ok || events != nil || classified.ParseCategory() != tc.category || classified.FinishReason() != FinishStop || classified.ContentLength() != len(tc.content) || classified.Attempts != 1 {
			t.Fatal("lost text syntax or envelope diagnostic")
		}
		if classified.EventCategory() != "" || classified.EventCount() != 0 || classified.ScoreField() != "" || classified.ScoreReason() != "" || errors.Unwrap(err) != nil {
			t.Fatal("syntax error retained event fields or parser cause")
		}
		wire, marshalErr := json.Marshal(err)
		if marshalErr != nil || strings.Contains(fmt.Sprintf("%v %+v %#v %s", err, err, err, wire), "hidden-secret") {
			t.Fatal("syntax diagnostic retained sensitive input")
		}
	}
}

func TestDefaultThresholdsAndRequestValidation(t *testing.T) {
	request := scoringRequest()
	request.MinHighlightScore = 0
	request.MinCompletenessScore = 0
	normalized, err := normalizeScoringRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MinHighlightScore != DefaultMinHighlightScore || normalized.MinCompletenessScore != DefaultMinCompletenessScore {
		t.Fatalf("default thresholds not applied: %+v", normalized)
	}
	request.EndSec = request.StartSec
	if _, err := normalizeScoringRequest(request); err == nil {
		t.Fatal("expected invalid time range error")
	}
	request = scoringRequest()
	request.StartSec = math.NaN()
	if _, err := normalizeScoringRequest(request); err == nil {
		t.Fatal("expected non-finite time error")
	}
}
