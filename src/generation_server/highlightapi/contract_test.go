package highlightapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/scoring"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
)

type fakeAuthorizer struct {
	mu       sync.Mutex
	requests []AuthorizationRequest
	config   PublicConfig
	ref      ConfigRef
}

func (f *fakeAuthorizer) AuthorizeHighlight(_ context.Context, request AuthorizationRequest) (Authorization, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	return Authorization{
		Principal: "card:test", ConfigRef: f.ref, Config: f.config,
		SecretARN: "arn:test:highlight", SecretVersionID: "secret-version-7",
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil
}

func (f *fakeAuthorizer) RecordHighlightUsage(_ context.Context, request AuthorizationRequest, usage Usage) error {
	request.Usage = &usage
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	return nil
}

type fakeSecrets struct {
	arn, version string
	calls        int
}

func (f *fakeSecrets) ResolveSecret(_ context.Context, arn, version string) (string, error) {
	f.calls++
	f.arn, f.version = arn, version
	return "sk-test-highlight", nil
}

type fakeLambda struct {
	payload []byte
	request AuthorizationRequest
}

func (f *fakeLambda) Invoke(_ context.Context, input *lambda.InvokeInput, _ ...func(*lambda.Options)) (*lambda.InvokeOutput, error) {
	if err := json.Unmarshal(input.Payload, &f.request); err != nil {
		return nil, err
	}
	return &lambda.InvokeOutput{Payload: f.payload}, nil
}

func contractRef() ConfigRef {
	return ConfigRef{Track: TrackTraditional, Version: 7, SHA256: strings.Repeat("a", 64), SecretRevision: "revision-3"}
}

func legacyPublicConfig() PublicConfig {
	config := DefaultPublicConfig()
	config.AnalysisChain = ""
	config.AudioFeatureSchema = ""
	config.Provider = scoring.ProviderVolcano
	config.BaseURL = scoring.VolcanoBaseURL
	config.Model = "doubao-vision-pro-32k"
	config.VisionEnabled = true
	return config
}

func testEnvelope(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"action":"verify-task","task_info":{"task_mode":"highlight"}}`), nil
}

func writeProviderResponse(t *testing.T, response http.ResponseWriter) {
	t.Helper()
	content, err := scoring.ContractContent()
	if err != nil {
		t.Fatal(err)
	}
	response.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(response).Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": 123, "completion_tokens": 45, "total_tokens": 168},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteResolveScoreContract(t *testing.T) {
	var providerBodies [][]byte
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/chat/completions" || request.Header.Get("Authorization") != "Bearer sk-test-highlight" {
			t.Errorf("unexpected provider request path or credential")
			response.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
			return
		}
		providerBodies = append(providerBodies, body)
		writeProviderResponse(t, response)
	}))
	defer provider.Close()

	config := legacyPublicConfig()
	config.BaseURL = provider.URL
	ref := contractRef()
	authorizer := &fakeAuthorizer{config: config, ref: ref}
	secrets := &fakeSecrets{}
	server, err := NewServer(authorizer, secrets, nil)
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

	resolved, err := client.Resolve(context.Background(), "contract-task", "3.14.0", nil, testEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ConfigRef != ref || resolved.Config != config {
		t.Fatalf("unexpected resolve snapshot: %#v", resolved)
	}

	remote := &RemoteScorer{Client: client, TaskID: "contract-task", ClientVersion: "3.14.0", ConfigRef: ref, EnvelopeFactory: testEnvelope}
	candidate := scoring.ContractCandidate()
	candidate.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})}
	events, err := remote.ScoreEvents(context.Background(), candidate)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || *events[0].StartUnitID != "U00001" || *events[1].StartUnitID != "U00003" {
		t.Fatalf("unexpected events: %#v", events)
	}
	if secrets.calls != 1 || secrets.arn != "arn:test:highlight" || secrets.version != "secret-version-7" {
		t.Fatalf("secret was not resolved exactly: %#v", secrets)
	}
	if len(providerBodies) != 1 {
		t.Fatalf("provider calls = %d", len(providerBodies))
	}
	body := string(providerBodies[0])
	for _, expected := range []string{"U00001", "第一句。", "contract-request-001", "data:image/jpeg;base64,"} {
		if !strings.Contains(body, expected) {
			t.Errorf("provider request does not contain %q", expected)
		}
	}
	if strings.Contains(body, "ContactSheetPath") || strings.Contains(body, "sk-test-highlight") {
		t.Fatal("provider request leaked a local path field or credential")
	}
	authorizer.mu.Lock()
	requests := append([]AuthorizationRequest(nil), authorizer.requests...)
	authorizer.mu.Unlock()
	if len(requests) != 3 || requests[0].Purpose != PurposeResolve || requests[1].Purpose != PurposeScore || requests[1].RequestID != candidate.RequestID {
		t.Fatalf("unexpected authorization requests: %#v", requests)
	}
	usage := requests[2].Usage
	if requests[2].Purpose != PurposeScore || usage == nil || usage.Result != "accepted" ||
		usage.Provider != config.Provider || usage.Model != config.Model || usage.Episode != candidate.EpisodeNumber ||
		usage.CandidateIndex != candidate.CandidateIndex || usage.CandidateID != candidate.RequestID ||
		usage.Attempts != 1 || usage.Retries != 0 || usage.ImageBytes != 4 || usage.InputTokens != 123 || usage.OutputTokens != 45 {
		t.Fatalf("actual score usage was not reported: %#v", usage)
	}
}

func assertHighlightAPIInFlightCancellation(t *testing.T, invoke func(context.Context, *Client) error) {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var mu sync.Mutex
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		startOnce.Do(func() { close(started) })
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		api.Close()
	}()
	client, err := NewClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- invoke(ctx, client) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("highlight API request did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight cancellation error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("highlight API request did not return after cancellation")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("cancellation retried the HTTP request: calls=%d", calls)
	}
}

func TestRemoteResolveCancelsInFlightHTTPRequest(t *testing.T) {
	assertHighlightAPIInFlightCancellation(t, func(ctx context.Context, client *Client) error {
		_, err := client.Resolve(ctx, "contract-task", "3.14.0", nil, testEnvelope)
		return err
	})
}

func TestRemoteScoreCancelsInFlightHTTPRequest(t *testing.T) {
	assertHighlightAPIInFlightCancellation(t, func(ctx context.Context, client *Client) error {
		remote := &RemoteScorer{Client: client, TaskID: "contract-task", ClientVersion: "3.14.0", ConfigRef: contractRef(), EnvelopeFactory: testEnvelope}
		candidate := scoring.ContractCandidate()
		candidate.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})}
		_, err := remote.ScoreEvents(ctx, candidate)
		return err
	})
}

func TestRemoteScoreRejectsChangedExecutionRef(t *testing.T) {
	ref := contractRef()
	changed := ref
	changed.Version++
	config := legacyPublicConfig()
	authorizer := &fakeAuthorizer{config: config, ref: changed}
	secrets := &fakeSecrets{}
	server, err := NewServer(authorizer, secrets, func(PublicConfig, string) (ScoreService, error) {
		t.Fatal("scorer must not be constructed for a changed ref")
		return nil, nil
	})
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
	remote := &RemoteScorer{Client: client, TaskID: "contract-task", ClientVersion: "3.14.0", ConfigRef: ref, EnvelopeFactory: testEnvelope}
	_, err = remote.ScoreEvents(context.Background(), scoring.ContractCandidate())
	var classified *Error
	if !errors.As(err, &classified) || classified.Code != CodeConfigChanged {
		t.Fatalf("expected config changed error, got %v", err)
	}
	if secrets.calls != 0 {
		t.Fatal("secret was read before config ref validation")
	}
}

func TestProviderFailureIsSanitized(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusInternalServerError)
		_, _ = response.Write([]byte(`{"error":"sk-test-highlight private-provider-body"}`))
	}))
	defer provider.Close()
	config := legacyPublicConfig()
	config.BaseURL = provider.URL
	ref := contractRef()
	authorizer := &fakeAuthorizer{config: config, ref: ref}
	server, err := NewServer(authorizer, &fakeSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	requestBody, err := json.Marshal(ScoreRequest{
		SignedEnvelope: json.RawMessage(`{"action":"verify-task"}`), TaskID: "contract-task", RequestID: "contract-request-001",
		ClientVersion: "3.14.0", ConfigRef: ref, Candidate: scoring.ContractCandidate(),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/highlight-scores", strings.NewReader(string(requestBody)))
	request.RemoteAddr = "127.0.0.1:1234"
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if strings.Contains(body, "sk-test-highlight") || strings.Contains(body, "private-provider-body") {
		t.Fatalf("response leaked sensitive provider data: %s", body)
	}
	if !strings.Contains(body, string(CodeProviderUnavailable)) {
		t.Fatalf("unexpected error response: %s", body)
	}
	authorizer.mu.Lock()
	requests := append([]AuthorizationRequest(nil), authorizer.requests...)
	authorizer.mu.Unlock()
	if len(requests) != 2 || requests[1].Usage == nil || requests[1].Usage.Result != "failed" ||
		requests[1].Usage.Attempts != scoring.DefaultMaxRetries+1 || requests[1].Usage.Retries != scoring.DefaultMaxRetries || requests[1].Usage.InputTokens != 0 {
		t.Fatalf("failed score usage was not reported exactly once: %#v", requests)
	}
}

func TestLambdaAuthorizerReadsExecutionSnapshot(t *testing.T) {
	config := DefaultPublicConfig()
	ref := contractRef()
	expires := time.Now().Add(time.Hour).Unix()
	payload, err := json.Marshal(map[string]any{
		"ok": true, "principal": "card:test", "device_id": "device-1", "config_ref": ref, "config": config,
		"execution_snapshot": map[string]any{
			"config": config, "config_ref": ref, "secret_arn": "arn:test:highlight", "secret_version_id": "version-9",
		},
		"expires_at": expires, "idempotent": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	invoke := &fakeLambda{payload: payload}
	authorizer, err := NewLambdaAuthorizer(invoke, "highlightauth")
	if err != nil {
		t.Fatal(err)
	}
	authorized, err := authorizer.AuthorizeHighlight(context.Background(), AuthorizationRequest{
		Purpose: PurposeScore, SignedEnvelope: json.RawMessage(`{"action":"verify-task"}`), SourceIP: "127.0.0.1",
		TaskID: "contract-task", RequestID: "contract-request-001", ConfigRef: &ref,
	})
	if err != nil {
		t.Fatal(err)
	}
	if authorized.SecretARN != "arn:test:highlight" || authorized.SecretVersionID != "version-9" || authorized.ConfigRef != ref || authorized.Config != config {
		t.Fatalf("unexpected execution snapshot: %#v", authorized)
	}
	if invoke.request.TaskID != "contract-task" || invoke.request.RequestID != "contract-request-001" || invoke.request.ConfigRef == nil {
		t.Fatalf("unexpected Lambda request: %#v", invoke.request)
	}
	wire, err := json.Marshal(invoke.request)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"client_version", "episode_number", "candidate_index", "image_bytes"} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatalf("Lambda request contains unsupported field %s: %s", forbidden, wire)
		}
	}
}

func TestPublicConfigMatchesBillingLimits(t *testing.T) {
	config := DefaultPublicConfig()
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	if config.AnalysisChain != AnalysisChainAudioTextV1 || config.AudioFeatureSchema != AudioFeatureSchemaV1 ||
		config.Provider != scoring.ProviderDeepSeek || config.Model != "deepseek-chat" || config.VisionEnabled ||
		config.MinHighlightsPerEpisode != 1 {
		t.Fatalf("unexpected audio-text defaults: %+v", config)
	}
	legacy := legacyPublicConfig()
	legacy.Provider = scoring.ProviderDeepSeek
	if err := legacy.Validate(); err == nil {
		t.Fatal("legacy DeepSeek vision configuration must be rejected")
	}
	config.CandidateMaxSec = 121
	if err := config.Validate(); err != nil {
		t.Fatalf("billing-compatible candidate max must be accepted: %v", err)
	}
	config.MinHighlightsPerEpisode = config.MaxHighlightsPerEpisode
	if err := config.Validate(); err != nil {
		t.Fatalf("minimum equal to maximum must be accepted: %v", err)
	}
}
