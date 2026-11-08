package scoring

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLocalVisionClientUsesLoopbackAndOptionalAuthorization(t *testing.T) {
	for _, apiKey := range []string{"", "sk-local-vision-test"} {
		t.Run("key_"+map[bool]string{true: "set", false: "empty"}[apiKey != ""], func(t *testing.T) {
			content, err := ContractContent()
			if err != nil {
				t.Fatal(err)
			}
			var authorization string
			var requestModel string
			var hasImage bool
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				authorization = request.Header.Get("Authorization")
				var body struct {
					Model    string `json:"model"`
					Messages []struct {
						Content json.RawMessage `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
					writer.WriteHeader(http.StatusBadRequest)
					return
				}
				requestModel = body.Model
				for _, message := range body.Messages {
					hasImage = hasImage || strings.Contains(string(message.Content), `"type":"image_url"`)
				}
				respondWithContent(t, writer, content)
			}))
			defer server.Close()

			config := DefaultLocalVisionConfig()
			config.BaseURL = server.URL
			config.Model = "qwen3-vl:4b"
			config.APIKey = apiKey
			client, err := NewLocalVisionClient(config)
			if err != nil {
				t.Fatal(err)
			}
			events, err := client.ScoreEvents(context.Background(), CandidateInput{
				EpisodeNumber: 1, CandidateIndex: 0, StartSec: 0, EndSec: 10,
				Image: &ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})},
			})
			if err != nil || len(events) != 2 {
				t.Fatalf("local vision scoring failed: events=%d err=%v", len(events), err)
			}
			wantAuthorization := ""
			if apiKey != "" {
				wantAuthorization = "Bearer " + apiKey
			}
			if authorization != wantAuthorization || requestModel != config.Model || !hasImage {
				t.Fatalf("unexpected local vision request: authorization=%q model=%q image=%t", authorization, requestModel, hasImage)
			}
			encoded, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			if apiKey != "" && strings.Contains(string(encoded), apiKey) {
				t.Fatalf("local vision config serialized its key: %s", encoded)
			}
		})
	}
}

func TestLocalVisionClientRejectsNonLoopbackWithoutLeakingKey(t *testing.T) {
	config := DefaultLocalVisionConfig()
	config.BaseURL = "http://192.0.2.20/v1"
	config.Model = "qwen3-vl:4b"
	config.APIKey = "sk-must-not-leak"
	client, err := NewLocalVisionClient(config)
	if err == nil || client != nil {
		t.Fatal("non-loopback local vision endpoint was accepted")
	}
	classified, ok := err.(*Error)
	if !ok || classified.Code != CodeLocalVisionFailed || strings.Contains(err.Error(), config.APIKey) {
		t.Fatalf("unexpected local vision configuration error: %#v", err)
	}
}

func TestLocalVisionClientDoesNotFallbackToCloud(t *testing.T) {
	var cloudCalls atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		cloudCalls.Add(1)
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer cloud.Close()
	local := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer local.Close()

	config := DefaultLocalVisionConfig()
	config.BaseURL = local.URL
	config.Model = "qwen3-vl:4b"
	config.MaxRetries = 1
	client, err := NewLocalVisionClient(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ScoreEvents(context.Background(), CandidateInput{
		EpisodeNumber: 1, CandidateIndex: 0, StartSec: 0, EndSec: 10,
		Image: &ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})},
	}); err == nil {
		t.Fatal("failing local vision model unexpectedly succeeded")
	}
	if cloudCalls.Load() != 0 {
		t.Fatalf("local vision failure reached cloud fallback %d times", cloudCalls.Load())
	}
}
