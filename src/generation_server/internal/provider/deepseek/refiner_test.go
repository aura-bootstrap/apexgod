package deepseek

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

const canaryToken = "sk-deepseek-canary-7ff6e0a0a70445a2a48c683fbdd41e62"

const deepSeekSecretARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek"

//go:embed testdata/chat_completion_success.json
var recordedSuccess []byte

type recordedResolver struct {
	tokens []string
	err    error
	calls  int
	arns   []string
}

func (r *recordedResolver) Resolve(_ context.Context, secretARN string) (string, error) {
	index := r.calls
	r.calls++
	r.arns = append(r.arns, secretARN)
	if r.err != nil {
		return "", r.err
	}
	if len(r.tokens) == 0 {
		return canaryToken, nil
	}
	if index >= len(r.tokens) {
		index = len(r.tokens) - 1
	}
	return r.tokens[index], nil
}

func validExecution(endpoint string) contracts.ProviderExecutionConfig {
	return contracts.ProviderExecutionConfig{
		URL: endpoint + "/v1/chat/completions", Model: contracts.DeepSeekModel, SecretARN: deepSeekSecretARN,
	}
}

func validRefineRequest() contracts.RefineRequest {
	return contracts.RefineRequest{
		JobID: "job-1", Model: contracts.DeepSeekModel,
		VisualRequirement: "原始画面：人物站在雨后街道", DialogueText: "原始台词：我们出发吧。",
	}
}

func newRecordedRefiner(t *testing.T, endpoint string, resolver SecretResolver, changes ...func(*Config)) *Refiner {
	t.Helper()
	config := Config{Execution: validExecution(endpoint), SecretResolver: resolver}
	for _, change := range changes {
		change(&config)
	}
	implementation, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return implementation
}

func newServerRefiner(t *testing.T, server *httptest.Server, resolver SecretResolver, changes ...func(*Config)) *Refiner {
	t.Helper()
	changes = append([]func(*Config){func(config *Config) { config.HTTPClient = server.Client() }}, changes...)
	return newRecordedRefiner(t, server.URL, resolver, changes...)
}

func requireDeepSeekError(t *testing.T, err error, code contracts.ErrorCode) *contracts.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s error", code)
	}
	normalized := contracts.NormalizeError(err)
	if normalized.Code != code {
		t.Fatalf("error = %#v, want code %s", normalized, code)
	}
	return normalized
}

func completionBody(t *testing.T, id, model, content string, choices int) []byte {
	t.Helper()
	items := make([]map[string]any, choices)
	for index := range items {
		items[index] = map[string]any{"index": index, "message": map[string]any{"role": "assistant", "content": content}}
	}
	body, err := json.Marshal(map[string]any{"id": id, "model": model, "choices": items})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestRefineRecordedContractAndDeterministicFinalPrompt(t *testing.T) {
	resolver := &recordedResolver{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/chat/completions" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer "+canaryToken ||
			request.Header.Get("Content-Type") != "application/json" || request.Header.Get("Accept") != "application/json" {
			t.Errorf("headers = %#v", request.Header)
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}
		if bytes.Contains(body, []byte(canaryToken)) || bytes.Contains(body, []byte("原始运镜")) {
			t.Errorf("request contains secret or camera text: %s", body)
		}
		var payload chatRequest
		if err := decodeOneJSON(body, &payload, true); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if payload.Model != contracts.DeepSeekModel || payload.Stream || payload.ResponseFormat.Type != "json_object" || len(payload.Messages) != 2 {
			t.Errorf("request payload = %#v", payload)
		}
		if payload.Messages[0].Role != "system" || !strings.Contains(payload.Messages[0].Content, "refined_visual") ||
			!strings.Contains(payload.Messages[0].Content, "refined_dialogue") || payload.Messages[1].Role != "user" {
			t.Errorf("messages = %#v", payload.Messages)
		}
		var input refinementInput
		if err := decodeOneJSON([]byte(payload.Messages[1].Content), &input, true); err != nil {
			t.Errorf("decode refinement input: %v", err)
		}
		expected := validRefineRequest()
		if input.VisualRequirement != expected.VisualRequirement || input.DialogueText != expected.DialogueText {
			t.Errorf("refinement input = %#v", input)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write(recordedSuccess)
	}))
	defer server.Close()
	implementation := newServerRefiner(t, server, resolver)

	result, err := implementation.Refine(context.Background(), validRefineRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.RefinedVisual != "雨后清晨，人物正脸朝向镜头，衣领带细小水珠" ||
		result.RefinedDialogue != "今天，我们从这里出发。" || result.UpstreamRequestID != "req-recorded-001" {
		t.Fatalf("result = %#v", result)
	}
	if resolver.calls != 1 || len(resolver.arns) != 1 || resolver.arns[0] != deepSeekSecretARN {
		t.Fatalf("secret resolution = calls %d, ARNs %#v", resolver.calls, resolver.arns)
	}
	prompt, err := contracts.ComposeFinalPrompt(result.RefinedVisual, result.RefinedDialogue, "原始运镜：缓慢推近正脸")
	if err != nil {
		t.Fatal(err)
	}
	expectedText := "画面需求：\n" + result.RefinedVisual + "\n\n人物台词：\n" + result.RefinedDialogue +
		"\n\n运镜需求：\n原始运镜：缓慢推近正脸"
	if prompt.Text != expectedText || prompt.CameraRequirement != "原始运镜：缓慢推近正脸" {
		t.Fatalf("final prompt = %#v", prompt)
	}
	if _, ok := any(implementation).(contracts.Provider); ok {
		t.Fatal("DeepSeek text refiner must not enter the video Provider interface")
	}
}

func TestRefineResolvesCurrentSecretForEveryCall(t *testing.T) {
	const rotatedToken = "sk-deepseek-rotated-4b7c95a1f2c84b3b8f4b95c2db7a6f31"
	resolver := &recordedResolver{tokens: []string{canaryToken, rotatedToken}}
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		current := requests.Add(1)
		expected := canaryToken
		if current == 2 {
			expected = rotatedToken
		}
		if request.Header.Get("Authorization") != "Bearer "+expected {
			t.Errorf("request %d authorization = %q", current, request.Header.Get("Authorization"))
		}
		_, _ = response.Write(recordedSuccess)
	}))
	defer server.Close()
	implementation := newServerRefiner(t, server, resolver)
	for range 2 {
		if _, err := implementation.Refine(context.Background(), validRefineRequest()); err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 2 || resolver.calls != 2 {
		t.Fatalf("requests = %d, secret calls = %d", requests.Load(), resolver.calls)
	}
}

func TestRefineRejectsInvalidInputBeforeSecretOrNetwork(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*contracts.RefineRequest)
	}{
		{"missing job", func(request *contracts.RefineRequest) { request.JobID = "" }},
		{"invalid job", func(request *contracts.RefineRequest) { request.JobID = "../job" }},
		{"missing model", func(request *contracts.RefineRequest) { request.Model = "" }},
		{"other model", func(request *contracts.RefineRequest) { request.Model = "deepseek-chat" }},
		{"MiniMax model", func(request *contracts.RefineRequest) { request.Model = contracts.MiniMaxModel }},
		{"blank visual", func(request *contracts.RefineRequest) { request.VisualRequirement = "  " }},
		{"blank dialogue", func(request *contracts.RefineRequest) { request.DialogueText = "\n" }},
		{"long visual", func(request *contracts.RefineRequest) { request.VisualRequirement = strings.Repeat("界", 16385) }},
		{"long dialogue", func(request *contracts.RefineRequest) { request.DialogueText = strings.Repeat("界", 16385) }},
		{"invalid UTF8", func(request *contracts.RefineRequest) { request.VisualRequirement = string([]byte{0xff}) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resolver := &recordedResolver{}
			implementation := newRecordedRefiner(t, "https://deepseek.example", resolver)
			request := validRefineRequest()
			test.mutate(&request)
			result, err := implementation.Refine(context.Background(), request)
			normalized := requireDeepSeekError(t, err, contracts.CodeInvalidRequest)
			if normalized.Retryable || result != (contracts.RefineResult{}) || resolver.calls != 0 {
				t.Fatalf("result=%#v error=%#v secret calls=%d", result, normalized, resolver.calls)
			}
		})
	}
}

func TestRefineRejectsMalformedOrUnsafeUpstreamResultsWithoutRetry(t *testing.T) {
	validContent := `{"refined_visual":"微调画面","refined_dialogue":"微调台词"}`
	tests := []struct {
		name string
		body []byte
	}{
		{"malformed outer JSON", []byte(`{`)},
		{"extra outer JSON", append(append([]byte(nil), recordedSuccess...), []byte(" {}")...)},
		{"missing choices", []byte(`{}`)},
		{"multiple choices", completionBody(t, "req-1", contracts.DeepSeekModel, validContent, 2)},
		{"wrong response model", completionBody(t, "req-1", "deepseek-chat", validContent, 1)},
		{"malformed structured result", completionBody(t, "req-1", contracts.DeepSeekModel, "{", 1)},
		{"empty structured result", completionBody(t, "req-1", contracts.DeepSeekModel, `{}`, 1)},
		{"blank visual", completionBody(t, "req-1", contracts.DeepSeekModel, `{"refined_visual":" ","refined_dialogue":"台词"}`, 1)},
		{"blank dialogue", completionBody(t, "req-1", contracts.DeepSeekModel, `{"refined_visual":"画面","refined_dialogue":""}`, 1)},
		{"unknown structured field", completionBody(t, "req-1", contracts.DeepSeekModel, `{"refined_visual":"画面","refined_dialogue":"台词","camera_requirement":"改写运镜"}`, 1)},
		{"injected request id", completionBody(t, "req-1", contracts.DeepSeekModel, `{"refined_visual":"画面","refined_dialogue":"台词","upstream_request_id":"forged"}`, 1)},
		{"extra structured JSON", completionBody(t, "req-1", contracts.DeepSeekModel, validContent+` {}`, 1)},
		{"long visual", completionBody(t, "req-1", contracts.DeepSeekModel, `{"refined_visual":"`+strings.Repeat("界", 16385)+`","refined_dialogue":"台词"}`, 1)},
		{"invalid UTF8", []byte{0xff, 0xfe}},
		{"secret in request id", completionBody(t, canaryToken, contracts.DeepSeekModel, validContent, 1)},
		{"secret in refined text", completionBody(t, "req-1", contracts.DeepSeekModel, `{"refined_visual":"`+canaryToken+`","refined_dialogue":"台词"}`, 1)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resolver := &recordedResolver{}
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				_, _ = response.Write(test.body)
			}))
			defer server.Close()
			implementation := newServerRefiner(t, server, resolver)
			result, err := implementation.Refine(context.Background(), validRefineRequest())
			normalized := requireDeepSeekError(t, err, contracts.CodeProviderFailure)
			if normalized.Retryable || calls.Load() != 1 || resolver.calls != 1 || result != (contracts.RefineResult{}) {
				t.Fatalf("result=%#v error=%#v calls=%d secrets=%d", result, normalized, calls.Load(), resolver.calls)
			}
			if strings.Contains(fmt.Sprintf("%v %#v", err, result), canaryToken) {
				t.Fatalf("secret leaked: result=%#v err=%v", result, err)
			}
		})
	}
}

func TestRefineRejectsOversizedResponse(t *testing.T) {
	body := append(append([]byte(nil), recordedSuccess...), bytes.Repeat([]byte(" "), maxResponseBytes)...)
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = response.Write(body)
	}))
	defer server.Close()
	implementation := newServerRefiner(t, server, &recordedResolver{})
	_, err := implementation.Refine(context.Background(), validRefineRequest())
	normalized := requireDeepSeekError(t, err, contracts.CodeProviderFailure)
	if normalized.Retryable {
		t.Fatalf("error = %#v", normalized)
	}
}

func TestRefineHTTPErrorMapping(t *testing.T) {
	tests := []struct {
		status    int
		code      contracts.ErrorCode
		retryable bool
	}{
		{http.StatusBadRequest, contracts.CodeInvalidRequest, false},
		{http.StatusUnauthorized, contracts.CodeUnauthorized, false},
		{http.StatusPaymentRequired, contracts.CodeQuotaExceeded, false},
		{http.StatusForbidden, contracts.CodeForbidden, false},
		{http.StatusNotFound, contracts.CodeNotFound, false},
		{http.StatusConflict, contracts.CodeConflict, false},
		{http.StatusUnprocessableEntity, contracts.CodeInvalidRequest, false},
		{http.StatusRequestTimeout, contracts.CodeProviderUnavailable, true},
		{http.StatusTooManyRequests, contracts.CodeRateLimited, true},
		{http.StatusInternalServerError, contracts.CodeProviderUnavailable, true},
		{http.StatusBadGateway, contracts.CodeProviderUnavailable, true},
		{http.StatusServiceUnavailable, contracts.CodeProviderUnavailable, true},
		{http.StatusGatewayTimeout, contracts.CodeProviderUnavailable, true},
		{529, contracts.CodeProviderUnavailable, true},
		{http.StatusTeapot, contracts.CodeProviderFailure, false},
	}
	for _, test := range tests {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				response.WriteHeader(test.status)
				_, _ = fmt.Fprintf(response, `{"error":{"message":"%s"},"request_id":"req-secret"}`, canaryToken)
			}))
			defer server.Close()
			implementation := newServerRefiner(t, server, &recordedResolver{}, func(config *Config) { config.MaxAttempts = 1 })
			result, err := implementation.Refine(context.Background(), validRefineRequest())
			normalized := requireDeepSeekError(t, err, test.code)
			if normalized.Retryable != test.retryable || result != (contracts.RefineResult{}) {
				t.Fatalf("result=%#v error=%#v", result, normalized)
			}
			if strings.Contains(fmt.Sprintf("%v %#v", err, result), canaryToken) {
				t.Fatalf("secret leaked: result=%#v err=%v", result, err)
			}
		})
	}
}

func TestRefineAuthenticationFailureIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		response.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	resolver := &recordedResolver{}
	implementation := newServerRefiner(t, server, resolver)
	_, err := implementation.Refine(context.Background(), validRefineRequest())
	requireDeepSeekError(t, err, contracts.CodeUnauthorized)
	if calls.Load() != 1 || resolver.calls != 1 {
		t.Fatalf("requests=%d secrets=%d", calls.Load(), resolver.calls)
	}
}

func TestRefineRetriesTemporaryErrorsWithinLimit(t *testing.T) {
	t.Run("recovers", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			switch calls.Add(1) {
			case 1:
				response.WriteHeader(http.StatusTooManyRequests)
			case 2:
				response.WriteHeader(http.StatusServiceUnavailable)
			default:
				_, _ = response.Write(recordedSuccess)
			}
		}))
		defer server.Close()
		resolver := &recordedResolver{}
		implementation := newServerRefiner(t, server, resolver, func(config *Config) { config.RetryBackoff = time.Nanosecond })
		result, err := implementation.Refine(context.Background(), validRefineRequest())
		if err != nil || result.UpstreamRequestID != "req-recorded-001" {
			t.Fatalf("result=%#v err=%v", result, err)
		}
		if calls.Load() != 3 || resolver.calls != 3 {
			t.Fatalf("requests=%d secrets=%d", calls.Load(), resolver.calls)
		}
	})
	t.Run("exhausted", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			response.WriteHeader(http.StatusTooManyRequests)
		}))
		defer server.Close()
		resolver := &recordedResolver{}
		implementation := newServerRefiner(t, server, resolver, func(config *Config) {
			config.MaxAttempts = 2
			config.RetryBackoff = time.Nanosecond
		})
		_, err := implementation.Refine(context.Background(), validRefineRequest())
		normalized := requireDeepSeekError(t, err, contracts.CodeRateLimited)
		if !normalized.Retryable || calls.Load() != 2 || resolver.calls != 2 {
			t.Fatalf("error=%#v requests=%d secrets=%d", normalized, calls.Load(), resolver.calls)
		}
	})
}

func TestRefineTimeoutAndCancellation(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
			select {
			case <-request.Context().Done():
			case <-time.After(time.Second):
			}
		}))
		defer server.Close()
		implementation := newServerRefiner(t, server, &recordedResolver{}, func(config *Config) {
			config.HTTPClient = server.Client()
			config.HTTPClient.Timeout = 20 * time.Millisecond
			config.MaxAttempts = 1
		})
		_, err := implementation.Refine(context.Background(), validRefineRequest())
		normalized := requireDeepSeekError(t, err, contracts.CodeTimeout)
		if !normalized.Retryable {
			t.Fatalf("error = %#v", normalized)
		}
	})
	t.Run("cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var calls atomic.Int32
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		server := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			started <- struct{}{}
			<-release
		}))
		defer server.Close()
		defer close(release)
		go func() {
			<-started
			cancel()
		}()
		resolver := &recordedResolver{}
		implementation := newServerRefiner(t, server, resolver, func(config *Config) { config.RetryBackoff = time.Nanosecond })
		_, err := implementation.Refine(ctx, validRefineRequest())
		normalized := requireDeepSeekError(t, err, contracts.CodeProviderUnavailable)
		if normalized.Retryable || calls.Load() != 1 || resolver.calls != 1 {
			t.Fatalf("error=%#v requests=%d secrets=%d", normalized, calls.Load(), resolver.calls)
		}
	})
}

func TestRefineDoesNotFollowRedirects(t *testing.T) {
	var redirected atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/redirected" {
			redirected.Add(1)
			_, _ = response.Write(recordedSuccess)
			return
		}
		response.Header().Set("Location", "/redirected")
		response.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	implementation := newServerRefiner(t, server, &recordedResolver{})
	_, err := implementation.Refine(context.Background(), validRefineRequest())
	normalized := requireDeepSeekError(t, err, contracts.CodeProviderFailure)
	if normalized.Retryable || redirected.Load() != 0 {
		t.Fatalf("error=%#v redirected=%d", normalized, redirected.Load())
	}
}

func TestRefineSecretFailuresAreSanitized(t *testing.T) {
	resolver := &recordedResolver{err: errors.New("backend rejected " + canaryToken)}
	implementation := newRecordedRefiner(t, "https://deepseek.example", resolver, func(config *Config) {
		config.MaxAttempts = 2
		config.RetryBackoff = time.Nanosecond
	})
	result, err := implementation.Refine(context.Background(), validRefineRequest())
	normalized := requireDeepSeekError(t, err, contracts.CodeProviderUnavailable)
	if !normalized.Retryable || resolver.calls != 2 || result != (contracts.RefineResult{}) {
		t.Fatalf("result=%#v error=%#v secrets=%d", result, normalized, resolver.calls)
	}
	if strings.Contains(fmt.Sprintf("%v %#v", err, result), canaryToken) {
		t.Fatalf("secret leaked: result=%#v err=%v", result, err)
	}
}

func TestNewValidatesExecutionAndRetryBounds(t *testing.T) {
	valid := func() Config {
		return Config{Execution: validExecution("https://deepseek.example"), SecretResolver: &recordedResolver{}}
	}
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"nil resolver", func(config *Config) { config.SecretResolver = nil }},
		{"wrong model", func(config *Config) { config.Execution.Model = contracts.MiniMaxModel }},
		{"HTTP endpoint", func(config *Config) { config.Execution.URL = "http://deepseek.example/v1/chat/completions" }},
		{"userinfo", func(config *Config) { config.Execution.URL = "https://user@deepseek.example/v1/chat/completions" }},
		{"query", func(config *Config) { config.Execution.URL += "?key=canary" }},
		{"fragment", func(config *Config) { config.Execution.URL += "#secret" }},
		{"missing secret", func(config *Config) { config.Execution.SecretARN = "" }},
		{"negative attempts", func(config *Config) { config.MaxAttempts = -1 }},
		{"excess attempts", func(config *Config) { config.MaxAttempts = 6 }},
		{"negative backoff", func(config *Config) { config.RetryBackoff = -time.Nanosecond }},
		{"excess backoff", func(config *Config) { config.RetryBackoff = time.Second + time.Nanosecond }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := valid()
			test.mutate(&config)
			if _, err := New(config); err == nil {
				t.Fatal("invalid config was accepted")
			}
		})
	}
	if _, err := New(valid()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}
