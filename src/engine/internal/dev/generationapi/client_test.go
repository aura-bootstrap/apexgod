package generationapi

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
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

func validTestInput() contracts.PortraitVideoInput {
	return contracts.PortraitVideoInput{
		Image:           contracts.ImageRef{ImageID: "image-1", SHA256: strings.Repeat("a", sha256.Size*2)},
		TemplateID:      "portrait-template",
		TemplateVersion: 1,
		Resolution:      "768P",
		DurationSeconds: 8,
		Ratio:           "16:9",
	}
}

func testToken() string { return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)) }
func testRef() contracts.ConfigRef {
	return contracts.ConfigRef{Track: "v3", ParamVersion: 3, ContractVersion: contracts.ContractVersionV3}
}

func newTestClient(t *testing.T, server *httptest.Server) *Client {
	t.Helper()
	client, err := NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.HTTP = server.Client()
	client.Sleep = func(context.Context, time.Duration) error { return nil }
	return client
}

type countingTransport struct {
	calls int
}

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls++
	return nil, errors.New("unexpected network request")
}

func TestRequireLoopbackBlocksSignedUploadAndDownloadURLs(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"face_detection": map[string]any{"ready": true, "engine": "opencv_haar"},
		})
	}))
	defer local.Close()
	localClient := newTestClient(t, local)
	localClient.RequireLoopback()
	if _, err := localClient.Health(context.Background()); err != nil {
		t.Fatalf("loopback health request should remain available: %v", err)
	}

	transport := &countingTransport{}
	client, err := NewClient("http://127.0.0.1:18091")
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.HTTP = &http.Client{Transport: transport}
	client.RequireLoopback()

	data := []byte("image")
	digest := sha256.Sum256(data)
	sha256Hex := hex.EncodeToString(digest[:])
	err = client.UploadImage(context.Background(), ImageUpload{
		ImageID: "image-1", UploadURL: "https://192.0.2.10/signed-upload",
		RequiredHeaders: testImageHeaders(int64(len(data)), sha256Hex),
	}, data, sha256Hex)
	if err == nil {
		t.Fatal("non-loopback signed upload should be rejected")
	}
	if err := client.Download(context.Background(), "https://192.0.2.10/signed-download", 1, io.Discard); err == nil {
		t.Fatal("non-loopback signed download should be rejected")
	}
	if transport.calls != 0 {
		t.Fatalf("non-loopback secondary URLs reached the network %d times", transport.calls)
	}
}

func TestHealthReadsLocalOpenCVStatusWithoutAuthorization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/health" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected health request: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"face_detection": map[string]any{"ready": true, "engine": "opencv_haar"},
		})
	}))
	defer server.Close()
	health, err := newTestClient(t, server).Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !health.FaceDetection.Ready || health.FaceDetection.Engine != "opencv_haar" {
		t.Fatalf("unexpected health response: %+v", health)
	}
}

func TestCreateLostResponseRetriesSameRequestWithFreshEnvelope(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	var inputs []contracts.PortraitVideoInput
	var envelopes []string
	attempt := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/jobs" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("create must use its signed envelope, not a bearer token")
		}
		var request createJobRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		attempt++
		current := attempt
		keys = append(keys, request.IdempotencyKey)
		inputs = append(inputs, request.Input)
		envelopes = append(envelopes, string(request.SignedEnvelope))
		mu.Unlock()
		if request.ConfigRef != testRef() || request.ClientVersion != "3.1.0" ||
			request.JobID != "preallocated-job" || request.JobAccessToken != testToken() {
			t.Errorf("creation identity mismatch: %+v %q", request.ConfigRef, request.ClientVersion)
		}
		if current == 1 {
			// The fake has accepted the request, but the client loses the response.
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(contracts.CreateJobResponse{
			JobID: "preallocated-job", Status: contracts.JobQueued,
			JobAccessToken: testToken(), CreatedAt: time.Now().UTC(),
		})
	}))
	defer server.Close()
	client := newTestClient(t, server)
	client.Attempts = 2
	envelopeAttempt := 0
	response, err := client.Create(context.Background(), CreateParams{
		IdempotencyKey: "stable-key", JobID: "preallocated-job", JobAccessToken: testToken(),
		Input: validTestInput(), ConfigRef: testRef(), ClientVersion: "3.1.0",
	}, func(context.Context) (json.RawMessage, error) {
		envelopeAttempt++
		return json.RawMessage(fmt.Sprintf(`{"nonce":%d}`, envelopeAttempt)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.JobID != "preallocated-job" || response.JobAccessToken != testToken() {
		t.Fatalf("unexpected recovery response: %+v", response)
	}
	if len(keys) != 2 || keys[0] != "stable-key" || keys[1] != keys[0] || inputs[0] != inputs[1] {
		t.Fatalf("idempotency or canonical input changed: keys=%v inputs=%v", keys, inputs)
	}
	if len(envelopes) != 2 || envelopes[0] == envelopes[1] {
		t.Fatalf("signed envelope was reused: %v", envelopes)
	}
}

func TestCreateRequiresPreallocatedIdentity(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := newTestClient(t, server)
	envelopes := 0
	_, err := client.Create(context.Background(), CreateParams{
		IdempotencyKey: "stable-key", Input: validTestInput(),
		ConfigRef: testRef(), ClientVersion: "3.1.0",
	}, func(context.Context) (json.RawMessage, error) {
		envelopes++
		return json.RawMessage(`{"nonce":1}`), nil
	})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != contracts.CodeInvalidRequest || apiErr.Unknown {
		t.Fatalf("missing preallocated identity error=%v", err)
	}
	if requests != 0 || envelopes != 0 {
		t.Fatalf("missing identity performed remote work: requests=%d envelopes=%d", requests, envelopes)
	}
}

func TestCreateRejectsReplacementResponseIdentity(t *testing.T) {
	replacementToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))
	for _, test := range []struct {
		name  string
		jobID string
		token string
	}{
		{"job ID", "replacement-job", testToken()},
		{"access token", "preallocated-job", replacementToken},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(contracts.CreateJobResponse{
					JobID: test.jobID, Status: contracts.JobQueued,
					JobAccessToken: test.token, CreatedAt: time.Now().UTC(),
				})
			}))
			defer server.Close()
			client := newTestClient(t, server)
			client.Attempts = 1
			response, err := client.Create(context.Background(), CreateParams{
				IdempotencyKey: "stable-key", JobID: "preallocated-job", JobAccessToken: testToken(),
				Input: validTestInput(), ConfigRef: testRef(), ClientVersion: "3.1.0",
			}, func(context.Context) (json.RawMessage, error) {
				return json.RawMessage(`{"nonce":1}`), nil
			})
			var apiErr *Error
			if response != nil || !errors.As(err, &apiErr) || !apiErr.Unknown || !apiErr.Retryable || apiErr.JobID != "preallocated-job" {
				t.Fatalf("replacement identity response=%+v error=%v", response, err)
			}
		})
	}
}

func TestCreateRejectsEnvelopeReuseAndInvalidPortraitInput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := newTestClient(t, server)
	client.Attempts = 2
	params := CreateParams{
		IdempotencyKey: "stable-key", JobID: "preallocated-job", JobAccessToken: testToken(),
		Input: validTestInput(), ConfigRef: testRef(), ClientVersion: "3.1.0",
	}
	_, err := client.Create(context.Background(), params, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"nonce":"same"}`), nil
	})
	var apiErr *Error
	if !errors.As(err, &apiErr) || !apiErr.Unknown || !strings.Contains(apiErr.Message, "reused") {
		t.Fatalf("reused envelope must fail closed after an ambiguous attempt: %v", err)
	}
	invalidInput := validTestInput()
	invalidInput.Image.SHA256 = "canary"
	params.Input = invalidInput
	if _, err := client.Create(context.Background(), params, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"nonce":"new"}`), nil
	}); err == nil || strings.Contains(err.Error(), "canary") {
		t.Fatalf("invalid image reference must be rejected without reflection: %v", err)
	}
}

func TestStrictPortraitVideoInputContract(t *testing.T) {
	base := CreateParams{IdempotencyKey: "stable-key", Input: validTestInput(), ConfigRef: testRef(), ClientVersion: "3.1.0"}
	validated, err := ValidateCreateParams(base)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(validated.Input)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil || len(fields) != 6 {
		t.Fatalf("canonical input fields=%v err=%v", fields, err)
	}
	for _, name := range []string{"image", "template_id", "template_version", "resolution", "duration_seconds", "ratio"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("canonical input omitted %s: %v", name, fields)
		}
	}
	alternate := validTestInput()
	alternate.Resolution = "2K"
	alternate.DurationSeconds = 15
	alternate.Ratio = "9:16"
	base.Input = alternate
	if _, err := ValidateCreateParams(base); err != nil {
		t.Fatalf("valid alternate output specification was rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*contracts.PortraitVideoInput)
	}{
		{"empty input", func(input *contracts.PortraitVideoInput) { *input = contracts.PortraitVideoInput{} }},
		{"missing image identity", func(input *contracts.PortraitVideoInput) { input.Image.ImageID = "" }},
		{"invalid image identity", func(input *contracts.PortraitVideoInput) { input.Image.ImageID = "image/1" }},
		{"short image SHA", func(input *contracts.PortraitVideoInput) { input.Image.SHA256 = strings.Repeat("a", 63) }},
		{"uppercase image SHA", func(input *contracts.PortraitVideoInput) { input.Image.SHA256 = strings.Repeat("A", 64) }},
		{"missing template identity", func(input *contracts.PortraitVideoInput) { input.TemplateID = "" }},
		{"invalid template identity", func(input *contracts.PortraitVideoInput) { input.TemplateID = "../template" }},
		{"invalid UTF-8 template identity", func(input *contracts.PortraitVideoInput) { input.TemplateID = string([]byte{0xff}) }},
		{"template version zero", func(input *contracts.PortraitVideoInput) { input.TemplateVersion = 0 }},
		{"template version negative", func(input *contracts.PortraitVideoInput) { input.TemplateVersion = -1 }},
		{"unsupported resolution", func(input *contracts.PortraitVideoInput) { input.Resolution = "1080P" }},
		{"unsupported ratio", func(input *contracts.PortraitVideoInput) { input.Ratio = "2:1" }},
		{"duration below", func(input *contracts.PortraitVideoInput) { input.DurationSeconds = 3 }},
		{"duration above", func(input *contracts.PortraitVideoInput) { input.DurationSeconds = 31 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validTestInput()
			test.mutate(&input)
			base.Input = input
			if _, err := ValidateCreateParams(base); err == nil {
				t.Fatalf("invalid typed input was accepted: %+v", input)
			}
		})
	}
}

func TestQueryCancelAndDownloadUseOnlyJobToken(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	digest := sha256.Sum256([]byte("video"))
	artifact := contracts.ArtifactView{
		ID: "artifact-1", Kind: contracts.ArtifactVideo, SchemaVersion: contracts.VideoSchemaV1,
		Size: 5, SHA256: hex.EncodeToString(digest[:]), ExpiresAt: now.Add(time.Hour),
	}
	view := contracts.JobView{
		ID: "job-1", Status: contracts.JobSucceeded, ConfigRef: testRef(),
		Artifacts: []contracts.ArtifactView{artifact}, CreatedAt: now, UpdatedAt: now,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/jobs/job-1", "/v1/jobs/job-1/cancel", "/v1/jobs/job-1/artifacts/artifact-1/download":
			if got := r.Header.Get("Authorization"); got != "Bearer "+testToken() {
				t.Errorf("wrong job authorization: %q", got)
			}
			if r.Header.Get("X-Card-Key") != "" || r.Header.Get("X-Signed-Envelope") != "" {
				t.Error("billing credentials must not be used after creation")
			}
			if r.URL.Path == "/v1/jobs/job-1/artifacts/artifact-1/download" {
				_ = json.NewEncoder(w).Encode(contracts.DownloadAuthorization{
					URL: serverURL(r) + "/media", ExpiresAt: now.Add(time.Minute), Artifact: artifact,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(view)
		case "/media":
			if r.Header.Get("Authorization") != "" {
				t.Error("signed artifact URL must not receive a job or billing credential")
			}
			_, _ = w.Write([]byte("video"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server)
	if _, err := client.Get(context.Background(), "job-1", []byte(testToken()), testRef()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Cancel(context.Background(), "job-1", []byte(testToken()), testRef()); err != nil {
		t.Fatal(err)
	}
	authorization, err := client.AuthorizeDownload(context.Background(), "job-1", "artifact-1", []byte(testToken()), artifact)
	if err != nil {
		t.Fatal(err)
	}
	var destination bytes.Buffer
	if err := client.Download(context.Background(), authorization.URL, artifact.Size, &destination); err != nil {
		t.Fatal(err)
	}
	if destination.String() != "video" {
		t.Fatalf("download=%q", destination.String())
	}
	if _, err := client.AuthorizeDownload(context.Background(), "job-1", "other", []byte(testToken()), artifact); err == nil {
		t.Fatal("cross-artifact authorization must fail")
	}
}

func serverURL(r *http.Request) string { return "http://" + r.Host }

func TestRemoteErrorsUseWhitelistedCodesAndLocalMessages(t *testing.T) {
	const canary = "remote-canary-EXTERNAL_secret"
	now := time.Now().UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/jobs/unknown-error":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
				"code": "PROVIDER_NATIVE_SECRET", "message": canary + " https://invalid.example/media?signature=" + canary,
			}})
		case "/v1/jobs/job-1":
			_ = json.NewEncoder(w).Encode(contracts.JobView{
				ID: "job-1", Status: contracts.JobFailed, ConfigRef: testRef(), Artifacts: []contracts.ArtifactView{},
				LastError: &contracts.JobError{Code: string(contracts.CodeProviderFailure), Message: canary},
				CreatedAt: now, UpdatedAt: now,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server)
	_, err := client.Get(context.Background(), "unknown-error", []byte(testToken()), testRef())
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != contracts.CodeInternal || strings.Contains(err.Error(), canary) {
		t.Fatalf("remote error crossed the public boundary: %v", err)
	}
	view, err := client.Get(context.Background(), "job-1", []byte(testToken()), testRef())
	if err != nil {
		t.Fatal(err)
	}
	_, localMessage := NormalizePublicError(string(contracts.CodeProviderFailure), contracts.CodeInternal)
	if view.LastError == nil || view.LastError.Code != string(contracts.CodeProviderFailure) || view.LastError.Message != localMessage {
		t.Fatalf("job error was not normalized: %+v", view.LastError)
	}
	serialized, _ := json.Marshal(view)
	if bytes.Contains(serialized, []byte(canary)) || bytes.Contains(serialized, []byte("signature=")) {
		t.Fatalf("job response retained remote secret material: %s", serialized)
	}
}

func TestStrictGenericResponsesAndDownloadSize(t *testing.T) {
	now := time.Now().UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/jobs/job-1":
			_, _ = io.WriteString(w, `{"id":"job-1","status":"running","config_ref":{"track":"v3","param_version":3,"contract_version":2},"artifacts":[],"cancel_requested":false,"created_at":"`+now.Format(time.RFC3339Nano)+`","updated_at":"`+now.Format(time.RFC3339Nano)+`","provider_ref":"secret"}`)
		case "/media":
			_, _ = io.WriteString(w, "too long")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := newTestClient(t, server)
	if _, err := client.Get(context.Background(), "job-1", []byte(testToken()), testRef()); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("provider-native response field must be rejected without reflection: %v", err)
	}
	var destination bytes.Buffer
	if err := client.Download(context.Background(), server.URL+"/media", 3, &destination); err == nil {
		t.Fatal("oversized artifact must be rejected")
	}
	if destination.Len() > 3 {
		t.Fatalf("download wrote beyond bounded size: %d", destination.Len())
	}
}
