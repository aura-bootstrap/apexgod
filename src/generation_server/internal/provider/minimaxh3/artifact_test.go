package minimaxh3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"fengshen-slicer/generation_server/contracts"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (function roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

func recordedResponse(status int, body io.ReadCloser, length int64) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: body, ContentLength: length}
}

func newArtifactProvider(t *testing.T, maxBytes int64, transport http.RoundTripper) *Provider {
	t.Helper()
	return newRecordedProvider(t, "", &recordedSecretResolver{token: canaryToken}, func(config *Config) {
		config.MaxArtifactBytes = maxBytes
		config.ArtifactHTTPClient = &http.Client{Transport: transport}
	})
}

func useTemporarySpoolDirectory(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	t.Setenv("TMPDIR", directory)
	t.Setenv("TMP", directory)
	t.Setenv("TEMP", directory)
	return directory
}

func requireEmptyDirectory(t *testing.T, directory string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("spool directory contains %d files", len(entries))
	}
}

func TestArtifactDownloadComputesIntegrityAndCleansSpool(t *testing.T) {
	directory := useTemporarySpoolDirectory(t)
	content := []byte("recorded-private-video")
	implementation := newArtifactProvider(t, 1024, roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodGet || request.URL.String() != "https://metaso.cn/api/openai/v1/videos/video_123/content" {
			t.Errorf("artifact request = %s %s", request.Method, request.URL)
		}
		if request.Header.Get("Authorization") != "Bearer "+canaryToken {
			t.Errorf("artifact request did not authenticate to the configured MiniMax API")
		}
		return recordedResponse(http.StatusOK, io.NopCloser(bytes.NewReader(content)), int64(len(content))), nil
	}))
	artifact, err := implementation.downloadArtifact(context.Background(), "video_123")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	if artifact.SourceID != "video_123" || artifact.Kind != contracts.ArtifactVideo || artifact.SchemaVersion != contracts.VideoSchemaV1 ||
		artifact.Size != int64(len(content)) || artifact.SHA256 != hex.EncodeToString(digest[:]) || artifact.OpenedAt.IsZero() {
		t.Fatalf("artifact = %#v", artifact)
	}
	serialized, err := jsonMarshalWithoutContent(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(serialized, "/content") || strings.Contains(serialized, canaryToken) {
		t.Fatalf("artifact metadata leaked source data: %s", serialized)
	}
	spool := artifact.Content.(*spooledArtifact)
	path := spool.path
	actual, err := io.ReadAll(artifact.Content)
	if err != nil || !bytes.Equal(actual, content) {
		t.Fatalf("content=%q err=%v", actual, err)
	}
	if err := artifact.Content.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool still exists: %v", err)
	}
	requireEmptyDirectory(t, directory)
}

func jsonMarshalWithoutContent(artifact contracts.ArtifactSource) (string, error) {
	artifact.Content = nil
	data, err := json.Marshal(artifact)
	return string(data), err
}

func TestArtifactRedirectValidation(t *testing.T) {
	valid := []string{
		"https://metaso.cn/api/openai/v1/videos/video_123/content?part=1",
		"https://cdn.example.com/video.mp4?signature=recorded",
		"https://CDN.EXAMPLE.COM.:443/video.mp4",
	}
	for _, value := range valid {
		parsed, err := url.Parse(value)
		if err != nil || validateArtifactRedirect(parsed) != nil {
			t.Errorf("valid redirect rejected: %s (%v)", value, err)
		}
	}
	invalid := []string{
		"http://cdn.example.com/video.mp4",
		"https://user:password@cdn.example.com/video.mp4",
		"https://cdn.example.com:444/video.mp4",
		"https://cdn.example.com/video.mp4#fragment",
	}
	for _, value := range invalid {
		parsed, err := url.Parse(value)
		if err == nil && validateArtifactRedirect(parsed) == nil {
			t.Errorf("invalid redirect accepted: %s", value)
		}
	}
}

func TestArtifactDownloadHTTPFailures(t *testing.T) {
	tests := []struct {
		status    int
		code      contracts.ErrorCode
		retryable bool
	}{
		{http.StatusForbidden, contracts.CodeTemporarilyUnavailable, true},
		{http.StatusNotFound, contracts.CodeTemporarilyUnavailable, true},
		{http.StatusGone, contracts.CodeTemporarilyUnavailable, true},
		{http.StatusTooManyRequests, contracts.CodeTemporarilyUnavailable, true},
		{http.StatusInternalServerError, contracts.CodeTemporarilyUnavailable, true},
		{http.StatusBadRequest, contracts.CodeArtifactInvalid, false},
		{http.StatusUnauthorized, contracts.CodeArtifactInvalid, false},
	}
	for _, test := range tests {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			directory := useTemporarySpoolDirectory(t)
			implementation := newArtifactProvider(t, 1024, roundTripFunc(func(*http.Request) (*http.Response, error) {
				return recordedResponse(test.status, io.NopCloser(strings.NewReader(canaryToken)), int64(len(canaryToken))), nil
			}))
			_, err := implementation.downloadArtifact(context.Background(), "video_123")
			normalized := requireMiniMaxError(t, err, test.code)
			if normalized.Retryable != test.retryable || strings.Contains(fmt.Sprintf("%v", err), canaryToken) {
				t.Fatalf("error = %#v", normalized)
			}
			requireEmptyDirectory(t, directory)
		})
	}
}

func TestArtifactDownloadSizeAndReadFailuresCleanSpool(t *testing.T) {
	tests := []struct {
		name   string
		body   io.ReadCloser
		length int64
		code   contracts.ErrorCode
	}{
		{"declared too large", io.NopCloser(strings.NewReader("12345")), 5, contracts.CodeArtifactInvalid},
		{"streamed too large", io.NopCloser(strings.NewReader("12345")), -1, contracts.CodeArtifactInvalid},
		{"empty", io.NopCloser(strings.NewReader("")), 0, contracts.CodeArtifactInvalid},
		{"interrupted", io.NopCloser(&interruptedReader{}), -1, contracts.CodeTemporarilyUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := useTemporarySpoolDirectory(t)
			implementation := newArtifactProvider(t, 4, roundTripFunc(func(*http.Request) (*http.Response, error) {
				return recordedResponse(http.StatusOK, test.body, test.length), nil
			}))
			_, err := implementation.downloadArtifact(context.Background(), "video_123")
			requireMiniMaxError(t, err, test.code)
			requireEmptyDirectory(t, directory)
		})
	}
}

type interruptedReader struct {
	data []byte
}

func (r *interruptedReader) Read(buffer []byte) (int, error) {
	if len(r.data) == 0 {
		r.data = []byte("abc")
		return copy(buffer, r.data), nil
	}
	return 0, errors.New("recorded connection reset")
}

func TestArtifactRejectsNonHTTPSRedirectWithoutLeaks(t *testing.T) {
	directory := useTemporarySpoolDirectory(t)
	implementation := newArtifactProvider(t, 1024, roundTripFunc(func(request *http.Request) (*http.Response, error) {
		response := recordedResponse(http.StatusFound, io.NopCloser(strings.NewReader("")), 0)
		response.Header.Set("Location", "http://example.com/ stolen="+canaryToken)
		return response, nil
	}))
	_, err := implementation.downloadArtifact(context.Background(), "video_123")
	normalized := requireMiniMaxError(t, err, contracts.CodeArtifactInvalid)
	if normalized.Retryable || strings.Contains(fmt.Sprintf("%v", err), canaryToken) {
		t.Fatalf("error = %#v", normalized)
	}
	requireEmptyDirectory(t, directory)
}

func TestArtifactRedirectDropsCredentialOnCrossOriginDownload(t *testing.T) {
	directory := useTemporarySpoolDirectory(t)
	content := []byte("redirected-video")
	var requests atomic.Int32
	implementation := newArtifactProvider(t, 1024, roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch requests.Add(1) {
		case 1:
			if request.Header.Get("Authorization") != "Bearer "+canaryToken {
				t.Error("initial content request was not authenticated")
			}
			response := recordedResponse(http.StatusFound, io.NopCloser(strings.NewReader("")), 0)
			response.Header.Set("Location", "https://cdn.example.com/private-video?signature=recorded")
			return response, nil
		case 2:
			if request.URL.Hostname() != "cdn.example.com" || request.Header.Get("Authorization") != "" {
				t.Errorf("cross-origin redirect leaked authorization: %s %#v", request.URL, request.Header)
			}
			return recordedResponse(http.StatusOK, io.NopCloser(bytes.NewReader(content)), int64(len(content))), nil
		default:
			t.Errorf("unexpected request %s", request.URL)
			return nil, errors.New("unexpected request")
		}
	}))
	artifact, err := implementation.downloadArtifact(context.Background(), "video_123")
	if err != nil {
		t.Fatal(err)
	}
	if err := artifact.Content.Close(); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want 2", requests.Load())
	}
	requireEmptyDirectory(t, directory)
}

func TestStatusCompletedDownloadsAndRetriesWithoutResubmission(t *testing.T) {
	directory := useTemporarySpoolDirectory(t)
	var queries atomic.Int32
	var downloads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+canaryToken {
			t.Error("MiniMax request was not authenticated")
		}
		switch request.URL.Path {
		case "/api/openai/v1/videos/video_123":
			queries.Add(1)
			_, _ = io.WriteString(response, `{"id":"video_123","object":"video","model":"MiniMax-H3","status":"completed","progress":100,"usage":{"total_seconds":5,"output_seconds":5,"total_tokens":20,"completion_tokens":20}}`)
		case "/api/openai/v1/videos/video_123/content":
			if downloads.Add(1) == 1 {
				response.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(response, "expired")
				return
			}
			_, _ = io.WriteString(response, "video")
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			response.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	implementation := newRecordedProvider(t, server.URL+"/api/openai/v1/videos", &recordedSecretResolver{token: canaryToken}, func(config *Config) {
		config.HTTPClient = server.Client()
		config.ArtifactHTTPClient = server.Client()
	})
	if _, err := implementation.Status(context.Background(), "video_123"); err == nil {
		t.Fatal("failed content download was not surfaced")
	} else {
		normalized := requireMiniMaxError(t, err, contracts.CodeTemporarilyUnavailable)
		if !normalized.Retryable {
			t.Fatalf("error = %#v", normalized)
		}
	}
	result, err := implementation.Status(context.Background(), "video_123")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != contracts.StatusSucceeded || len(result.Artifacts) != 1 || result.Usage == nil ||
		result.Usage.TotalSeconds != 5 || result.Usage.OutputSeconds != 5 || result.Usage.TotalTokens != 20 || result.Usage.CompletionTokens != 20 {
		t.Fatalf("result = %#v", result)
	}
	if err := result.Artifacts[0].Content.Close(); err != nil {
		t.Fatal(err)
	}
	if queries.Load() != 2 || downloads.Load() != 2 {
		t.Fatalf("queries=%d downloads=%d", queries.Load(), downloads.Load())
	}
	requireEmptyDirectory(t, directory)
}
