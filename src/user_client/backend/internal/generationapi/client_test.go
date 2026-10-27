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

const validTestInput = `{"prompt":"hello","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`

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

func TestCreateLostResponseRetriesSameRequestWithFreshEnvelope(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	var inputs []string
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
		inputs = append(inputs, string(request.Input))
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
		Input:     json.RawMessage(`{ "prompt": "hello", "resolution": "768P", "duration_seconds": 8, "ratio": "16:9" }`),
		Materials: []contracts.Material{{ID: "m1", DurationMS: 1000}},
		ConfigRef: testRef(), ClientVersion: "3.1.0",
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
		IdempotencyKey: "stable-key", Input: json.RawMessage(validTestInput),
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
				Input: json.RawMessage(validTestInput), ConfigRef: testRef(), ClientVersion: "3.1.0",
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

func TestCreateRejectsEnvelopeReuseAndInvalidGenericInput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client := newTestClient(t, server)
	client.Attempts = 2
	params := CreateParams{
		IdempotencyKey: "stable-key", JobID: "preallocated-job", JobAccessToken: testToken(),
		Input: json.RawMessage(validTestInput), ConfigRef: testRef(), ClientVersion: "3.1.0",
	}
	_, err := client.Create(context.Background(), params, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"nonce":"same"}`), nil
	})
	var apiErr *Error
	if !errors.As(err, &apiErr) || !apiErr.Unknown || !strings.Contains(apiErr.Message, "reused") {
		t.Fatalf("reused envelope must fail closed after an ambiguous attempt: %v", err)
	}
	params.Input = json.RawMessage(`{"prompt":"x","resolution":"768P","duration_seconds":8,"ratio":"16:9","upstream_token":"canary"}`)
	if _, err := client.Create(context.Background(), params, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"nonce":"new"}`), nil
	}); err == nil || strings.Contains(err.Error(), "canary") {
		t.Fatalf("secret input must be rejected without reflection: %v", err)
	}
}

func TestStrictGenerationInputContract(t *testing.T) {
	base := CreateParams{IdempotencyKey: "stable-key", Input: json.RawMessage(validTestInput), ConfigRef: testRef(), ClientVersion: "3.1.0"}
	validated, err := ValidateCreateParams(base)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(validated.Input, &fields); err != nil || len(fields) != 4 {
		t.Fatalf("canonical input fields=%v err=%v", fields, err)
	}
	longPrompt := strings.Repeat("界", 7000)
	base.Input = json.RawMessage(fmt.Sprintf(`{"prompt":%q,"resolution":"2K","duration_seconds":15,"ratio":"9:16"}`, longPrompt))
	if _, err := ValidateCreateParams(base); err != nil {
		t.Fatalf("7000 Unicode characters must be accepted: %v", err)
	}

	tests := []struct {
		name  string
		input string
	}{
		{"empty object", `{}`},
		{"prompt only", `{"prompt":"x"}`},
		{"nested V2 fields", `{"prompt":"x","resolution":"768P","duration_seconds":8,"ratio":"16:9","v2":{"src_dir":"C:\\v2"}}`},
		{"unknown transport field", `{"prompt":"x","resolution":"768P","duration_seconds":8,"ratio":"16:9","authorization":"canary"}`},
		{"resolution", `{"prompt":"x","resolution":"1080P","duration_seconds":8,"ratio":"16:9"}`},
		{"ratio", `{"prompt":"x","resolution":"768P","duration_seconds":8,"ratio":"2:1"}`},
		{"duration below", `{"prompt":"x","resolution":"768P","duration_seconds":3,"ratio":"16:9"}`},
		{"duration above", `{"prompt":"x","resolution":"768P","duration_seconds":16,"ratio":"16:9"}`},
		{"duration fraction", `{"prompt":"x","resolution":"768P","duration_seconds":4.5,"ratio":"16:9"}`},
		{"duration string", `{"prompt":"x","resolution":"768P","duration_seconds":"8","ratio":"16:9"}`},
		{"blank prompt", `{"prompt":"   ","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`},
		{"prompt too long", fmt.Sprintf(`{"prompt":%q,"resolution":"768P","duration_seconds":8,"ratio":"16:9"}`, strings.Repeat("x", 7001))},
		{"trailing JSON", validTestInput + `{}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			base.Input = json.RawMessage(test.input)
			if _, err := ValidateCreateParams(base); err == nil {
				t.Fatalf("invalid input was accepted: %s", test.input)
			}
		})
	}
	base.Input = json.RawMessage(append([]byte(`{"prompt":"`), 0xff))
	base.Input = append(base.Input, []byte(`","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`)...)
	if _, err := ValidateCreateParams(base); err == nil {
		t.Fatal("invalid UTF-8 was accepted")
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
