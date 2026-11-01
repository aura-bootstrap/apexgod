package minimaxh3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
	"fengshen-slicer/generation_server/internal/artifacts"
)

const canaryToken = "sk-minimax-canary-4e4a5c39e4f04f5392b0f210d2555b7c"

var recordedPNG = []byte("\x89PNG\r\n\x1a\nrecorded-private-portrait")

type recordedSecretResolver struct {
	token string
	err   error
	calls atomic.Int32
	arns  atomic.Value
}

func (s *recordedSecretResolver) Resolve(_ context.Context, arn string) (string, error) {
	s.calls.Add(1)
	s.arns.Store(arn)
	return s.token, s.err
}

type recordedImageStore struct {
	data             []byte
	err              error
	metadataOverride *artifacts.ObjectMetadata
	calls            atomic.Int32
	keys             atomic.Value
	limits           atomic.Value
}

func (s *recordedImageStore) ReadObject(_ context.Context, key string, maxBytes int64) ([]byte, artifacts.ObjectMetadata, error) {
	s.calls.Add(1)
	s.keys.Store(key)
	s.limits.Store(maxBytes)
	if s.err != nil {
		return nil, artifacts.ObjectMetadata{}, s.err
	}
	digest := sha256.Sum256(s.data)
	metadata := artifacts.ObjectMetadata{Size: int64(len(s.data)), SHA256: hex.EncodeToString(digest[:])}
	if s.metadataOverride != nil {
		metadata = *s.metadataOverride
	}
	return append([]byte(nil), s.data...), metadata, nil
}

func newRecordedProvider(t *testing.T, endpoint string, source SecretResolver, changes ...func(*Config)) *Provider {
	t.Helper()
	if endpoint == "" {
		endpoint = "https://metaso.cn/api/minimax/v2/video_generation"
	}
	config := Config{
		Execution: contracts.ProviderExecutionConfig{
			URL: endpoint, Model: contracts.MiniMaxModel,
			SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax",
		},
		SecretResolver: source,
		ImageStore:     &recordedImageStore{data: recordedPNG},
	}
	for _, change := range changes {
		change(&config)
	}
	implementation, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return implementation
}

func validVideoInputForImage(data []byte) contracts.VideoGenerationInput {
	digest := sha256.Sum256(data)
	return contracts.VideoGenerationInput{
		Image: contracts.ImageRef{ImageID: "image-1", SHA256: hex.EncodeToString(digest[:])},
		FinalPrompt: contracts.FinalPrompt{
			RefinedVisual: "微调后的画面", RefinedDialogue: "微调后的台词", CameraRequirement: "原始运镜",
			Text: "画面需求：\n微调后的画面\n\n人物台词：\n微调后的台词\n\n运镜需求：\n原始运镜",
		},
		Resolution: "2K", DurationSeconds: 5, Ratio: "16:9",
	}
}

func validSubmitRequest() contracts.SubmitRequest {
	return submitRequestForImage(recordedPNG)
}

func submitRequestForImage(data []byte) contracts.SubmitRequest {
	input, err := json.Marshal(validVideoInputForImage(data))
	if err != nil {
		panic(err)
	}
	return contracts.SubmitRequest{
		JobID: "job-1", IdempotencyKey: "idempotency-1", Attempt: 1,
		Input: input, Materials: []contracts.Material{}, Policy: contracts.PolicySnapshot{Provider: Name},
	}
}

func replaceSubmitInput(t *testing.T, request *contracts.SubmitRequest, change func(*contracts.VideoGenerationInput)) {
	t.Helper()
	var input contracts.VideoGenerationInput
	if err := json.Unmarshal(request.Input, &input); err != nil {
		t.Fatal(err)
	}
	change(&input)
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request.Input = data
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

func TestDescriptorIsVideoOnlyWithoutCredentialRead(t *testing.T) {
	source := &recordedSecretResolver{token: canaryToken}
	images := &recordedImageStore{data: recordedPNG}
	implementation := newRecordedProvider(t, "", source, func(config *Config) { config.ImageStore = images })
	descriptor, err := implementation.Descriptor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if descriptor.Name != Name || descriptor.MaxInputBytes != 64<<20 || descriptor.MaxMaterials != 0 ||
		descriptor.SupportsCancel || len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != contracts.ArtifactVideo {
		t.Fatalf("descriptor = %#v", descriptor)
	}
	if source.calls.Load() != 0 || images.calls.Load() != 0 {
		t.Fatalf("descriptor read dependencies: secrets=%d images=%d", source.calls.Load(), images.calls.Load())
	}
}

func TestSubmitRecordedImageContractAndResolvesSecretEveryTime(t *testing.T) {
	source := &recordedSecretResolver{token: canaryToken}
	images := &recordedImageStore{data: recordedPNG}
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.Method != http.MethodPost || request.URL.Path != "/api/minimax/v2/video_generation" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer "+canaryToken || request.Header.Get("Content-Type") != "application/json" {
			t.Errorf("headers = %#v", request.Header)
		}
		decoder := json.NewDecoder(request.Body)
		decoder.DisallowUnknownFields()
		var body createRequest
		if err := decoder.Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Model != contracts.MiniMaxModel || body.Resolution != "2K" || body.Duration != 5 || body.Ratio != "16:9" ||
			len(body.Content) != 2 || body.Content[0].Type != "text" ||
			body.Content[0].Text != validVideoInputForImage(recordedPNG).FinalPrompt.Text ||
			body.Content[1].Type != "image_url" || body.Content[1].Role != "reference_image" || body.Content[1].ImageURL == nil {
			t.Errorf("request body = %#v", body)
		}
		const prefix = "data:image/png;base64,"
		if len(body.Content) != 2 || body.Content[1].ImageURL == nil || !strings.HasPrefix(body.Content[1].ImageURL.URL, prefix) {
			t.Errorf("image URL is not a PNG data URI")
		} else {
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(body.Content[1].ImageURL.URL, prefix))
			if err != nil || !bytes.Equal(decoded, recordedPNG) {
				t.Errorf("reference image differs from private source: %v", err)
			}
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(response, `{"task_id":"video_123"}`)
	}))
	defer server.Close()
	implementation := newRecordedProvider(t, server.URL+"/api/openai/v1/videos", source, func(config *Config) {
		config.HTTPClient = server.Client()
		config.ImageStore = images
	})

	const callers = 12
	errorsChannel := make(chan error, callers)
	for index := 0; index < callers; index++ {
		go func() {
			result, err := implementation.Submit(context.Background(), validSubmitRequest())
			if err == nil && (result.Outcome != contracts.SubmitPending || result.ProviderRef != "video_123") {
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
	if requests.Load() != callers || source.calls.Load() != callers || images.calls.Load() != callers {
		t.Fatalf("requests=%d secret calls=%d image reads=%d", requests.Load(), source.calls.Load(), images.calls.Load())
	}
	if source.arns.Load() != implementation.secretARN || images.keys.Load() != "images/image-1/source" || images.limits.Load() != defaultMaxImageBytes {
		t.Fatalf("secret ARN=%v image key=%v limit=%v", source.arns.Load(), images.keys.Load(), images.limits.Load())
	}
}

func TestSubmitAcceptsNative480pAdaptive30SecondRequest(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/minimax/v2/video_generation" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		var body createRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Resolution != "480p" || body.Ratio != "adaptive" || body.Duration != 30 {
			t.Errorf("native output options = %#v", body)
		}
		_, _ = io.WriteString(response, `{"task_id":"video_123"}`)
	}))
	defer server.Close()
	implementation := newRecordedProvider(t, server.URL+"/api/minimax/v2/video_generation", &recordedSecretResolver{token: canaryToken}, func(config *Config) {
		config.HTTPClient = server.Client()
	})
	request := validSubmitRequest()
	replaceSubmitInput(t, &request, func(input *contracts.VideoGenerationInput) {
		input.Resolution = "480p"
		input.Ratio = "adaptive"
		input.DurationSeconds = 30
	})
	result, err := implementation.Submit(context.Background(), request)
	if err != nil || result.Outcome != contracts.SubmitPending || result.ProviderRef != "video_123" {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}

func TestSubmitRejectsInvalidInputBeforeDependenciesOrUpstream(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *contracts.SubmitRequest)
	}{
		{"missing job", func(_ *testing.T, request *contracts.SubmitRequest) { request.JobID = "" }},
		{"missing idempotency", func(_ *testing.T, request *contracts.SubmitRequest) { request.IdempotencyKey = "" }},
		{"wrong provider", func(_ *testing.T, request *contracts.SubmitRequest) { request.Policy.Provider = "fake" }},
		{"V2 materials", func(_ *testing.T, request *contracts.SubmitRequest) {
			request.Materials = []contracts.Material{{ID: "source", DurationMS: 1000}}
		}},
		{"old text only", func(_ *testing.T, request *contracts.SubmitRequest) {
			request.Input = json.RawMessage(`{"prompt":"一个男孩在海边打篮球","resolution":"2K","duration_seconds":5,"ratio":"16:9"}`)
		}},
		{"unknown field", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) {})
			request.Input = append(bytes.TrimSuffix(request.Input, []byte("}")), []byte(`,"src_dir":"C:\\media"}`)...)
		}},
		{"trailing JSON", func(_ *testing.T, request *contracts.SubmitRequest) {
			request.Input = append(request.Input, []byte(" {}")...)
		}},
		{"missing image", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.Image = contracts.ImageRef{} })
		}},
		{"missing final prompt", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.FinalPrompt = contracts.FinalPrompt{} })
		}},
		{"missing dialogue", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.FinalPrompt.RefinedDialogue = "" })
		}},
		{"missing camera", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.FinalPrompt.CameraRequirement = "" })
		}},
		{"prompt sections changed", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.FinalPrompt.Text = input.FinalPrompt.RefinedVisual })
		}},
		{"resolution", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.Resolution = "1080P" })
		}},
		{"duration low", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.DurationSeconds = 3 })
		}},
		{"duration 31 seconds", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.DurationSeconds = 31 })
		}},
		{"unsupported ratio", func(t *testing.T, request *contracts.SubmitRequest) {
			replaceSubmitInput(t, request, func(input *contracts.VideoGenerationInput) { input.Ratio = "2:3" })
		}},
		{"invalid UTF8", func(_ *testing.T, request *contracts.SubmitRequest) {
			request.Input = json.RawMessage("{\"image\":\"" + string([]byte{0xff}) + "\"}")
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
			defer server.Close()
			source := &recordedSecretResolver{token: canaryToken}
			images := &recordedImageStore{data: recordedPNG}
			implementation := newRecordedProvider(t, server.URL, source, func(config *Config) {
				config.HTTPClient = server.Client()
				config.ImageStore = images
			})
			request := validSubmitRequest()
			test.mutate(t, &request)
			if _, err := implementation.Submit(context.Background(), request); err == nil {
				t.Fatal("invalid input reached upstream")
			} else {
				normalized := requireMiniMaxError(t, err, contracts.CodeInvalidRequest)
				if !normalized.NotSubmitted || normalized.SubmissionUnknown {
					t.Fatalf("submission flags = %#v", normalized)
				}
			}
			if upstreamCalls.Load() != 0 || source.calls.Load() != 0 || images.calls.Load() != 0 {
				t.Fatalf("invalid input used dependencies: upstream=%d secrets=%d images=%d", upstreamCalls.Load(), source.calls.Load(), images.calls.Load())
			}
		})
	}
}

func TestSubmitRejectsChangedOrUnreadablePrivateImageBeforeUpstream(t *testing.T) {
	otherPNG := []byte("\x89PNG\r\n\x1a\nanother-image")
	tests := []struct {
		name     string
		data     []byte
		err      error
		override *artifacts.ObjectMetadata
		code     contracts.ErrorCode
	}{
		{"read failure", recordedPNG, errors.New("private storage unavailable " + canaryToken), nil, contracts.CodeTemporarilyUnavailable},
		{"different bytes", otherPNG, nil, nil, contracts.CodeInvalidRequest},
		{"metadata mismatch", recordedPNG, nil, &artifacts.ObjectMetadata{Size: 1, SHA256: strings.Repeat("0", 64)}, contracts.CodeInvalidRequest},
		{"not an image", []byte("plain text"), nil, nil, contracts.CodeInvalidRequest},
		{"empty", []byte{}, nil, nil, contracts.CodeInvalidRequest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { upstreamCalls.Add(1) }))
			defer server.Close()
			source := &recordedSecretResolver{token: canaryToken}
			images := &recordedImageStore{data: test.data, err: test.err, metadataOverride: test.override}
			implementation := newRecordedProvider(t, server.URL, source, func(config *Config) {
				config.HTTPClient = server.Client()
				config.ImageStore = images
			})
			request := validSubmitRequest()
			if test.name == "not an image" {
				request = submitRequestForImage(test.data)
			}
			result, err := implementation.Submit(context.Background(), request)
			normalized := requireMiniMaxError(t, err, test.code)
			if !normalized.NotSubmitted || normalized.SubmissionUnknown || result.ProviderRef != "" ||
				strings.Contains(fmt.Sprintf("%v %#v", err, result), canaryToken) {
				t.Fatalf("result=%#v error=%#v", result, normalized)
			}
			if upstreamCalls.Load() != 0 || source.calls.Load() != 0 {
				t.Fatalf("image failure reached upstream or credential: upstream=%d secrets=%d", upstreamCalls.Load(), source.calls.Load())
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
			server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				response.WriteHeader(test.status)
				_, _ = fmt.Fprintf(response, `{"error":{"message":%q}}`, canaryToken)
			}))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedSecretResolver{token: canaryToken}, func(config *Config) {
				config.HTTPClient = server.Client()
			})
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
		server := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { <-release }))
		defer server.Close()
		defer close(release)
		implementation := newRecordedProvider(t, server.URL, &recordedSecretResolver{token: canaryToken}, func(config *Config) {
			config.HTTPClient = &http.Client{Transport: server.Client().Transport, Timeout: 20 * time.Millisecond}
		})
		_, err := implementation.Submit(context.Background(), validSubmitRequest())
		normalized := requireMiniMaxError(t, err, contracts.CodeTimeout)
		if !normalized.Retryable || !normalized.SubmissionUnknown || normalized.NotSubmitted {
			t.Fatalf("error = %#v", normalized)
		}
	})
	for _, response := range []string{`{`, `{}`, `{"task_id":123}`, `{"task_id":"bad/id"}`, `{"task_id":"video_123"} {}`, fmt.Sprintf(`{"task_id":%q}`, canaryToken)} {
		t.Run(response, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(writer, response) }))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedSecretResolver{token: canaryToken}, func(config *Config) {
				config.HTTPClient = server.Client()
			})
			result, err := implementation.Submit(context.Background(), validSubmitRequest())
			normalized := requireMiniMaxError(t, err, contracts.CodeSubmitUnknown)
			if !normalized.Retryable || !normalized.SubmissionUnknown || normalized.NotSubmitted || result.ProviderRef != "" ||
				strings.Contains(fmt.Sprintf("%v %#v", err, result), canaryToken) {
				t.Fatalf("result=%#v error=%#v", result, normalized)
			}
		})
	}
}

func TestSubmitCredentialFailureIsNotSubmitted(t *testing.T) {
	source := &recordedSecretResolver{err: errors.New("secret backend unavailable " + canaryToken)}
	implementation := newRecordedProvider(t, "", source)
	result, err := implementation.Submit(context.Background(), validSubmitRequest())
	normalized := requireMiniMaxError(t, err, contracts.CodeProviderUnavailable)
	if !normalized.Retryable || !normalized.NotSubmitted || normalized.SubmissionUnknown {
		t.Fatalf("error = %#v", normalized)
	}
	if result.ProviderRef != "" || strings.Contains(err.Error(), canaryToken) {
		t.Fatalf("credential error leaked: result=%#v err=%v", result, err)
	}
}

func TestStatusRecordedStates(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		outcome  contracts.StatusOutcome
		hasError bool
	}{
		{"queued", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"queued","content":null,"error":null,"usage":null}}`, contracts.StatusPending, false},
		{"processing", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"processing","content":null,"error":null,"usage":null}}`, contracts.StatusPending, false},
		{"running", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"running","content":null,"error":null,"usage":null}}`, contracts.StatusPending, false},
		{"failed", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"failed","content":null,"error":{"code":"1026","message":"sensitive content"},"usage":{}}}`, contracts.StatusFailed, true},
		{"cancelled", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"cancelled","content":null,"error":null,"usage":null}}`, contracts.StatusCancelled, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodGet || request.URL.Path != "/api/minimax/v2/query/video_generation/video_123" {
					t.Errorf("request = %s %s", request.Method, request.URL.Path)
				}
				_, _ = io.WriteString(response, test.body)
			}))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL+"/api/minimax/v2/video_generation", &recordedSecretResolver{token: canaryToken}, func(config *Config) {
				config.HTTPClient = server.Client()
			})
			result, err := implementation.Status(context.Background(), "video_123")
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
		{"different model", `{"task":{"id":"video_123","model":"Other","status":"queued"}}`},
		{"missing task", `{}`},
		{"unknown status", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"deleted"}}`},
		{"negative usage", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"failed","usage":{"total_seconds":-1}}}`},
		{"malformed", `{`},
		{"trailing", `{"task":{"id":"video_123","model":"MiniMax-H3","status":"queued"}} {}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(response, test.body) }))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedSecretResolver{token: canaryToken}, func(config *Config) {
				config.HTTPClient = server.Client()
			})
			if _, err := implementation.Status(context.Background(), "video_123"); err == nil {
				t.Fatal("inconsistent task was accepted")
			}
		})
	}
}

func TestCancelOnlyQueriesBecauseDirectAPIHasNoCancellationEndpoint(t *testing.T) {
	tests := []struct {
		status    string
		cancelled bool
	}{
		{"queued", false},
		{"processing", false},
		{"running", false},
		{"succeeded", false},
		{"failed", false},
		{"cancelled", true},
	}
	for _, test := range tests {
		t.Run(test.status, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				if request.Method != http.MethodGet {
					t.Errorf("must not send %s for %s task", request.Method, test.status)
					response.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = fmt.Fprintf(response, `{"task":{"id":"video_123","model":"MiniMax-H3","status":%q}}`, test.status)
			}))
			defer server.Close()
			implementation := newRecordedProvider(t, server.URL, &recordedSecretResolver{token: canaryToken}, func(config *Config) {
				config.HTTPClient = server.Client()
			})
			result, err := implementation.Cancel(context.Background(), "video_123")
			if err != nil {
				t.Fatal(err)
			}
			if result.Supported || result.Cancelled != test.cancelled || calls.Load() != 1 {
				t.Fatalf("result=%#v calls=%d", result, calls.Load())
			}
		})
	}
}

func TestNewValidatesExecutionAndDependencies(t *testing.T) {
	valid := Config{
		Execution: contracts.ProviderExecutionConfig{
			URL: "https://metaso.cn/api/minimax/v2/video_generation", Model: contracts.MiniMaxModel, SecretARN: "secret-arn",
		},
		SecretResolver: &recordedSecretResolver{token: canaryToken}, ImageStore: &recordedImageStore{data: recordedPNG},
	}
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"http URL", func(config *Config) { config.Execution.URL = "http://metaso.cn/api/minimax/v2/video_generation" }},
		{"wrong model", func(config *Config) { config.Execution.Model = "sora-2" }},
		{"missing ARN", func(config *Config) { config.Execution.SecretARN = "" }},
		{"missing resolver", func(config *Config) { config.SecretResolver = nil }},
		{"missing images", func(config *Config) { config.ImageStore = nil }},
		{"image bound", func(config *Config) { config.MaxImageBytes = -1 }},
		{"artifact bound", func(config *Config) { config.MaxArtifactBytes = -1 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			test.mutate(&config)
			if _, err := New(config); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}
