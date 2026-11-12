package scoring

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponseChoiceSizeContentTypeAndRedirectGuards(t *testing.T) {
	t.Run("multiple choices", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"choices":[{"message":{"content":"{\"events\":[]}"}},{"message":{"content":"{\"events\":[]}"}}]}`)
		}))
		defer server.Close()
		if _, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest()); err == nil {
			t.Fatal("multiple choices accepted")
		}
	})
	t.Run("response limit", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, strings.Repeat(" ", MaxResponseBytes+1))
		}))
		defer server.Close()
		if _, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest()); err == nil || !strings.Contains(err.Error(), "1 MiB") {
			t.Fatalf("response limit not enforced: %v", err)
		}
	})
	t.Run("JSON content type", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(writer, `{"choices":[{"message":{"content":"{\"events\":[]}"}}]}`)
		}))
		defer server.Close()
		if _, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest()); err == nil {
			t.Fatal("non-JSON response accepted")
		}
	})
	t.Run("redirect not followed", func(t *testing.T) {
		var redirected atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			redirected.Add(1)
			respondWithContent(t, writer, `{"events":[]}`)
		}))
		defer target.Close()
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			http.Redirect(writer, request, target.URL, http.StatusFound)
		}))
		defer server.Close()
		_, err := clientForServer(t, server.URL).ScoreEvents(context.Background(), scoringRequest())
		if err == nil || redirected.Load() != 0 {
			t.Fatalf("redirect was followed: %v count=%d", err, redirected.Load())
		}
	})
}

func TestRequestLimitPromptPrivacyAndStableErrors(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		respondWithContent(t, writer, `{"events":[]}`)
	}))
	defer server.Close()
	client := clientForServer(t, server.URL)
	request := scoringRequest()
	request.ContactSheetPath = `C:\private\episode-1\candidate.jpg`
	request.Transcript = strings.Repeat("台词", MaxRequestBytes)
	if _, err := client.ScoreEvents(context.Background(), request); err == nil || calls.Load() != 0 {
		t.Fatalf("oversize request reached provider: calls=%d err=%v", calls.Load(), err)
	}
	request = scoringRequest()
	request.ContactSheetPath = `C:\private\episode-1\candidate.jpg`
	prompt := BuildPrompt(request)
	if strings.Contains(prompt, `C:\private`) || strings.Contains(prompt, "candidate.jpg") {
		t.Fatalf("local path entered prompt: %s", prompt)
	}
	for _, test := range []struct {
		kind ErrorKind
		code string
	}{{ErrorKindUnauthorized, CodeUnauthorized}, {ErrorKindQuota, CodeQuotaExceeded}, {ErrorKindConfig, CodeConfigInvalid}, {ErrorKindTimeout, CodeProviderTimeout}} {
		err := NewStableError(test.kind, "safe diagnostic")
		if err.Code != test.code || !json.Valid([]byte(`{}`)) {
			t.Fatalf("wrong stable error: %+v", err)
		}
	}
	sanitized := SanitizeError(io.ErrUnexpectedEOF, "unused")
	if sanitized == nil {
		t.Fatal("sanitizer dropped error")
	}
}

func TestCancellationAfterRetryableResponseDoesNotRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	client, err := NewClient(Config{Provider: ProviderVolcano, BaseURL: server.URL, APIKey: testAPIKey, Model: "ep-test", TimeoutSec: 2, RetryDelay: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err = client.ScoreEvents(ctx, scoringRequest())
	classified, ok := err.(*Error)
	if !ok || classified.Kind != ErrorKindCanceled || classified.Attempts != 1 {
		t.Fatalf("cancellation retried or misclassified: %#v", err)
	}
}
