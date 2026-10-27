package minimaxh3

import (
	"context"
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

const canaryToken = "sk-minimax-canary-4e4a5c39e4f04f5392b0f210d2555b7c"

type recordedTokenSource struct {
	token string
	err   error
	calls atomic.Int32
}

func (s *recordedTokenSource) Token(context.Context) (string, error) {
	s.calls.Add(1)
	return s.token, s.err
}

func newRecordedProvider(t *testing.T, endpoint string, source TokenSource, changes ...func(*Config)) *Provider {
	t.Helper()
	config := Config{Endpoint: endpoint, TokenSource: source}
	for _, change := range changes {
		change(&config)
	}
	implementation, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return implementation
}

func validSubmitRequest() contracts.SubmitRequest {
	return contracts.SubmitRequest{
		JobID: "job-1", IdempotencyKey: "idempotency-1", Attempt: 1,
		Input:     json.RawMessage(`{"prompt":"一个男孩在海边打篮球","resolution":"2K","duration_seconds":5,"ratio":"16:9"}`),
		Materials: []contracts.Material{},
		Policy:    contracts.PolicySnapshot{Provider: Name},
	}
}

func requireMiniMaxError(t *testing.T, err error, code contracts.ErrorCode) *contracts.Error {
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

func TestDescriptorIsVideoOnly(t *testing.T) {
	implementation := newRecordedProvider(t, "", &recordedTokenSource{token: canaryToken})
	descriptor, err := implementation.Descriptor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if descriptor.Name != Name || descriptor.MaxInputBytes != 64<<20 || descriptor.MaxMaterials != 0 ||
		!descriptor.SupportsCancel || len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != contracts.ArtifactVideo {
		t.Fatalf("descriptor = %#v", descriptor)
	}
}

func TestSubmitRecordedContractAndTokenCaching(t *testing.T) {
	source := &recordedTokenSource{token: canaryToken}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.Method != http.MethodPost || request.URL.Path != "/v2/video_generation" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer "+canaryToken || request.Header.Get("Content-Type") != "application/json" {
			t.Errorf("headers = %#v", request.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		expected := map[string]any{
			"model":      "MiniMax-H3",
			"content":    []any{map[string]any{"type": "text", "text": "一个男孩在海边打篮球"}},
			"resolution": "2K", "duration": float64(5), "ratio": "16:9", "aigc_watermark": false,
		}
		if fmt.Sprint(body) != fmt.Sprint(expected) {
			t.Errorf("request body = %#v", body)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(response, `{"task_id":"424010985738629"}`)
	}))
	defer server.Close()
	implementation := newRecordedProvider(t, server.URL, source)

	const callers = 12
	errorsChannel := make(chan error, callers)
	for index := 0; index < callers; index++ {
		go func() {
			result, err := implementation.Submit(context.Background(), validSubmitRequest())
			if err == nil && (result.Outcome != contracts.SubmitPending || result.ProviderRef != "424010985738629") {
				err = fmt.Errorf("result = %#v", result)
			}
			errorsChannel <- err
		}()
	}
	for index := 0; index < callers; index++ {
		if err := <-errorsChannel; err != nil {
			t.Error(err)
		}
	}
	if requests.Load() != callers || source.calls.Load() != 1 {
		t.Fatalf("requests=%d token calls=%d", requests.Load(), source.calls.Load())
	}
}

func TestSubmitRejectsInvalidInputBeforeUpstream(t *testing.T) {
	longPrompt, err := json.Marshal(strings.Repeat("界", 7001))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		mutate func(*contracts.SubmitRequest)
	}{
		{"missing job", func(request *contracts.SubmitRequest) { request.JobID = "" }},
		{"missing idempotency", func(request *contracts.SubmitRequest) { request.IdempotencyKey = "" }},
		{"wrong provider", func(request *contracts.SubmitRequest) { request.Policy.Provider = "fake" }},
		{"materials", func(request *contracts.SubmitRequest) {
			request.Materials = []contracts.Material{{ID: "source", DurationMS: 1000}}
		}},
		{"unknown V2 field", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"2K","duration_seconds":5,"ratio":"16:9","src_dir":"C:\\media"}`)
		}},
		{"trailing JSON", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"2K","duration_seconds":5,"ratio":"16:9"} {}`)
		}},
		{"blank prompt", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"  ","resolution":"2K","duration_seconds":5,"ratio":"16:9"}`)
		}},
		{"prompt too long", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(fmt.Sprintf(`{"prompt":%s,"resolution":"2K","duration_seconds":5,"ratio":"16:9"}`, longPrompt))
		}},
		{"invalid UTF8", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage("{\"prompt\":\"" + string([]byte{0xff}) + "\",\"resolution\":\"2K\",\"duration_seconds\":5,\"ratio\":\"16:9\"}")
		}},
		{"resolution", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"1080P","duration_seconds":5,"ratio":"16:9"}`)
		}},
		{"duration low", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"2K","duration_seconds":3,"ratio":"16:9"}`)
		}},
		{"duration high", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"2K","duration_seconds":16,"ratio":"16:9"}`)
		}},
		{"duration fraction", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"2K","duration_seconds":5.5,"ratio":"16:9"}`)
		}},
		{"adaptive ratio", func(request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"x","resolution":"2K","duration_seconds":5,"ratio":"adaptive"}`)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
			request := validSubmitRequest()
			test.mutate(&request)
			if _, err := implementation.Submit(context.Background(), request); err == nil {
				t.Fatal("invalid input reached upstream")
			} else {
				normalized := requireMiniMaxError(t, err, contracts.CodeInvalidRequest)
				if !normalized.NotSubmitted || normalized.SubmissionUnknown {
					t.Fatalf("submission flags = %#v", normalized)
				}
			}
			if upstreamCalls.Load() != 0 {
				t.Fatalf("upstream calls = %d", upstreamCalls.Load())
			}
		})
	}
}

func TestSubmitHTTPErrorMapping(t *testing.T) {
	tests := []struct {
		status            int
		code              contracts.ErrorCode
		retryable         bool
		notSubmitted      bool
		submissionUnknown bool
	}{
		{http.StatusBadRequest, contracts.CodeInvalidRequest, false, true, false},
		{http.StatusUnauthorized, contracts.CodeUnauthorized, false, true, false},
		{http.StatusPaymentRequired, contracts.CodeQuotaExceeded, false, true, false},
		{http.StatusForbidden, contracts.CodeForbidden, false, true, false},
		{http.StatusUnprocessableEntity, contracts.CodeInvalidRequest, false, true, false},
		{http.StatusTooManyRequests, contracts.CodeRateLimited, true, true, false},
		{http.StatusRequestTimeout, contracts.CodeProviderUnavailable, true, false, true},
		{http.StatusInternalServerError, contracts.CodeProviderUnavailable, true, false, true},
		{http.StatusBadGateway, contracts.CodeProviderUnavailable, true, false, true},
		{http.StatusServiceUnavailable, contracts.CodeProviderUnavailable, true, false, true},
		{529, contracts.CodeProviderUnavailable, true, false, true},
	}
	for _, test := range tests {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				response.WriteHeader(test.status)
				_, _ = fmt.Fprintf(response, `{"type":"error","error":{"type":"recorded","message":"%s","http_code":"%d"},"request_id":"req-1"}`, canaryToken, test.status)
			}))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
			result, err := implementation.Submit(context.Background(), validSubmitRequest())
			normalized := requireMiniMaxError(t, err, test.code)
			if normalized.Retryable != test.retryable || normalized.NotSubmitted != test.notSubmitted || normalized.SubmissionUnknown != test.submissionUnknown {
				t.Fatalf("error = %#v", normalized)
			}
			if result.ProviderRef != "" || strings.Contains(fmt.Sprintf("%v %#v", err, result), canaryToken) {
				t.Fatalf("upstream secret leaked: result=%#v err=%v", result, err)
			}
		})
	}
}

func TestSubmitTimeoutAndMalformedSuccessAreUnknown(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			<-release
		}))
		defer server.Close()
		defer close(release)
		implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken}, func(config *Config) {
			config.HTTPClient = &http.Client{Timeout: 20 * time.Millisecond}
		})
		_, err := implementation.Submit(context.Background(), validSubmitRequest())
		normalized := requireMiniMaxError(t, err, contracts.CodeTimeout)
		if !normalized.Retryable || !normalized.SubmissionUnknown || normalized.NotSubmitted {
			t.Fatalf("error = %#v", normalized)
		}
	})
	for _, response := range []string{`{`, `{}`, `{"task_id":123}`, `{"task_id":"bad/id"}`, `{"task_id":"424010985738629"} {}`} {
		t.Run(response, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(writer, response) }))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
			_, err := implementation.Submit(context.Background(), validSubmitRequest())
			normalized := requireMiniMaxError(t, err, contracts.CodeSubmitUnknown)
			if !normalized.Retryable || !normalized.SubmissionUnknown || normalized.NotSubmitted {
				t.Fatalf("error = %#v", normalized)
			}
		})
	}
}

func TestSubmitCredentialFailureIsNotSubmitted(t *testing.T) {
	source := &recordedTokenSource{err: errors.New("secret backend unavailable " + canaryToken)}
	implementation := newRecordedProvider(t, "https://api.minimax.cn", source)
	result, err := implementation.Submit(context.Background(), validSubmitRequest())
	normalized := requireMiniMaxError(t, err, contracts.CodeProviderUnavailable)
	if !normalized.Retryable || !normalized.NotSubmitted || normalized.SubmissionUnknown {
		t.Fatalf("error = %#v", normalized)
	}
	if result.ProviderRef != "" || strings.Contains(err.Error(), canaryToken) {
		t.Fatalf("credential error leaked: result=%#v err=%v", result, err)
	}
}

func TestSubmitRefusesReflectedCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(response, `{"task_id":%q}`, canaryToken)
	}))
	defer server.Close()
	implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
	result, err := implementation.Submit(context.Background(), validSubmitRequest())
	requireMiniMaxError(t, err, contracts.CodeSubmitUnknown)
	if result.ProviderRef != "" || strings.Contains(fmt.Sprintf("%#v %v", result, err), canaryToken) {
		t.Fatalf("reflected credential escaped: result=%#v err=%v", result, err)
	}
}

func TestStatusRecordedStates(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		outcome  contracts.StatusOutcome
		hasError bool
	}{
		{"queued", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"queued","task_type":"generation","modality":"video"}}`, contracts.StatusPending, false},
		{"running", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"running","task_type":"generation","modality":"video"}}`, contracts.StatusPending, false},
		{"documented failure", `{"task":{"id":"424010985738629","status":"failed","error":{"code":"1026","message":"video description contains sensitive content"},"usage":{}}}`, contracts.StatusFailed, true},
		{"cancelled", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"cancelled","task_type":"generation","modality":"video"}}`, contracts.StatusCancelled, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodGet || request.URL.Path != "/v2/query/video_generation/424010985738629" {
					t.Errorf("request = %s %s", request.Method, request.URL.Path)
				}
				_, _ = io.WriteString(response, test.body)
			}))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
			result, err := implementation.Status(context.Background(), "424010985738629")
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome != test.outcome || (result.Error != nil) != test.hasError || len(result.Artifacts) != 0 {
				t.Fatalf("result = %#v", result)
			}
			if test.hasError && result.Error.Code != contracts.CodeProviderFailure {
				t.Fatalf("task error = %#v", result.Error)
			}
		})
	}
}

func TestStatusRejectsInconsistentTask(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"different id", `{"task":{"id":"other","model":"MiniMax-H3","status":"queued"}}`},
		{"different model", `{"task":{"id":"424010985738629","model":"Other","status":"queued"}}`},
		{"unknown status", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"deleted"}}`},
		{"wrong task type", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"succeeded","task_type":"h3_context_ir","modality":"video","content":{"url":"https://cdn.hailuoai.com/video"}}}`},
		{"wrong modality", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"succeeded","task_type":"generation","modality":"text","content":{"url":"https://cdn.hailuoai.com/video"}}}`},
		{"missing artifact", `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"succeeded","task_type":"generation","modality":"video","content":{}}}`},
		{"malformed", `{`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(response, test.body) }))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
			if _, err := implementation.Status(context.Background(), "424010985738629"); err == nil {
				t.Fatal("inconsistent task was accepted")
			}
		})
	}
}

func TestCancelDoesNotDeleteNonQueuedTasks(t *testing.T) {
	tests := []struct {
		status    string
		supported bool
		cancelled bool
	}{
		{"running", false, false},
		{"succeeded", false, false},
		{"failed", false, false},
		{"cancelled", true, true},
	}
	for _, test := range tests {
		t.Run(test.status, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				if request.Method != http.MethodGet {
					t.Errorf("must not send %s for %s task", request.Method, test.status)
					response.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = fmt.Fprintf(response, `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":%q,"task_type":"generation","modality":"video","content":{"url":"https://cdn.hailuoai.com/video"}}}`, test.status)
			}))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
			result, err := implementation.Cancel(context.Background(), "424010985738629")
			if err != nil {
				t.Fatal(err)
			}
			if result.Supported != test.supported || result.Cancelled != test.cancelled || calls.Load() != 1 {
				t.Fatalf("result=%#v calls=%d", result, calls.Load())
			}
		})
	}
}

func TestCancelQueuedAndRaceRecovery(t *testing.T) {
	t.Run("queued", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			switch calls.Add(1) {
			case 1:
				if request.Method != http.MethodGet {
					t.Errorf("first method = %s", request.Method)
				}
				_, _ = io.WriteString(response, `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"queued"}}`)
			case 2:
				if request.Method != http.MethodDelete || request.URL.Path != "/v2/video_generation/424010985738629" {
					t.Errorf("cancel request = %s %s", request.Method, request.URL.Path)
				}
				_, _ = io.WriteString(response, `{"task_id":"424010985738629","action":"cancelled","status":"cancelled"}`)
			default:
				t.Errorf("unexpected request %s", request.Method)
			}
		}))
		defer server.Close()
		implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
		result, err := implementation.Cancel(context.Background(), "424010985738629")
		if err != nil || !result.Supported || !result.Cancelled || calls.Load() != 2 {
			t.Fatalf("result=%#v err=%v calls=%d", result, err, calls.Load())
		}
	})
	t.Run("queued becomes running", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			switch calls.Add(1) {
			case 1:
				_, _ = io.WriteString(response, `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"queued"}}`)
			case 2:
				response.WriteHeader(http.StatusBadRequest)
			case 3:
				_, _ = io.WriteString(response, `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"running"}}`)
			}
		}))
		defer server.Close()
		implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
		result, err := implementation.Cancel(context.Background(), "424010985738629")
		if err != nil || result.Supported || result.Cancelled || calls.Load() != 3 {
			t.Fatalf("result=%#v err=%v calls=%d", result, err, calls.Load())
		}
	})
}

func TestCancelDeletedIsNotReportedAsCancelled(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(response, `{"task":{"id":"424010985738629","model":"MiniMax-H3","status":"queued"}}`)
			return
		}
		_, _ = io.WriteString(response, `{"task_id":"424010985738629","action":"deleted","status":"deleted"}`)
	}))
	defer server.Close()
	implementation := newRecordedProvider(t, server.URL, &recordedTokenSource{token: canaryToken})
	result, err := implementation.Cancel(context.Background(), "424010985738629")
	if err != nil || result.Supported || result.Cancelled {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}
