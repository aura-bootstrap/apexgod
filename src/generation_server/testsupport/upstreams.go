package testsupport

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type Call struct {
	Sequence  int64
	Provider  string
	Operation string
}

type DeepSeekSubmission struct {
	VisualRequirement string `json:"visual_requirement"`
	DialogueText      string `json:"dialogue_text"`
}

type MiniMaxSubmission struct {
	Model      string
	Prompt     string
	Duration   int
	Resolution string
	Ratio      string
	ImagePNG   []byte
}

const signedArtifactURL = "https://cdn.example.com/signed/video-test-1?signature=test"

type Upstreams struct {
	mu                sync.Mutex
	sequence          atomic.Int64
	calls             []Call
	deepSeekRequests  []DeepSeekSubmission
	miniMaxRequests   []MiniMaxSubmission
	deepSeekStatus    int
	miniMaxSubmitCode int
	miniMaxTaskStatus string
	video             []byte
	deepSeekKey       string
	miniMaxKey        string
	deepSeek          *httptest.Server
	miniMax           *httptest.Server
	live              bool
	deepSeekURL       string
	miniMaxURL        string
	deepSeekClient    *http.Client
	miniMaxClient     *http.Client
}

func NewUpstreams(t TestContext, deepSeekKey, miniMaxKey string) *Upstreams {
	t.Helper()
	u := &Upstreams{
		deepSeekStatus: http.StatusOK, miniMaxSubmitCode: http.StatusOK, miniMaxTaskStatus: "processing",
		video: []byte("private-video-from-real-worker"), deepSeekKey: deepSeekKey, miniMaxKey: miniMaxKey,
	}
	u.deepSeek = httptest.NewTLSServer(http.HandlerFunc(u.serveDeepSeek))
	u.miniMax = httptest.NewTLSServer(http.HandlerFunc(u.serveMiniMax))
	u.deepSeekURL = u.deepSeek.URL + "/v1/chat/completions"
	u.miniMaxURL = u.miniMax.URL + "/api/minimax/v2/video_generation"
	u.deepSeekClient = u.deepSeek.Client()
	u.miniMaxClient = u.miniMax.Client()
	transport := u.miniMaxClient.Transport
	u.miniMaxClient.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "cdn.example.com" {
			request = request.Clone(request.Context())
			request.URL.Host = strings.TrimPrefix(u.miniMax.URL, "https://")
		}
		return transport.RoundTrip(request)
	})
	t.Cleanup(u.deepSeek.Close)
	t.Cleanup(u.miniMax.Close)
	return u
}

func NewLiveUpstreams(t *testing.T, deepSeekURL, miniMaxURL string) *Upstreams {
	t.Helper()
	u := &Upstreams{live: true, deepSeekURL: deepSeekURL, miniMaxURL: miniMaxURL}
	u.deepSeekClient = &http.Client{Transport: observingTransport{base: http.DefaultTransport, observe: func(request *http.Request) {
		u.observeDeepSeek(request)
	}}}
	u.miniMaxClient = &http.Client{Transport: observingTransport{base: http.DefaultTransport, observe: func(request *http.Request) {
		u.observeMiniMax(request)
	}}}
	return u
}

func (u *Upstreams) DeepSeekURL() string { return u.deepSeekURL }
func (u *Upstreams) MiniMaxURL() string  { return u.miniMaxURL }
func (u *Upstreams) DeepSeekClient() *http.Client {
	return u.deepSeekClient
}
func (u *Upstreams) MiniMaxClient() *http.Client { return u.miniMaxClient }
func (u *Upstreams) Live() bool                  { return u.live }

func (u *Upstreams) record(provider, operation string) {
	u.mu.Lock()
	u.calls = append(u.calls, Call{Sequence: u.sequence.Add(1), Provider: provider, Operation: operation})
	u.mu.Unlock()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type observingTransport struct {
	base    http.RoundTripper
	observe func(*http.Request)
}

func (t observingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.observe(request)
	return t.base.RoundTrip(request)
}

func observedRequestBody(request *http.Request) []byte {
	if request.GetBody == nil {
		return nil
	}
	body, err := request.GetBody()
	if err != nil {
		return nil
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 64<<20))
	if err != nil {
		return nil
	}
	return data
}

func (u *Upstreams) observeDeepSeek(request *http.Request) {
	u.record("deepseek", "refine")
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(observedRequestBody(request), &payload); err != nil || len(payload.Messages) != 2 {
		return
	}
	var input DeepSeekSubmission
	if err := json.Unmarshal([]byte(payload.Messages[1].Content), &input); err != nil {
		return
	}
	u.mu.Lock()
	u.deepSeekRequests = append(u.deepSeekRequests, input)
	u.mu.Unlock()
}

func (u *Upstreams) observeMiniMax(request *http.Request) {
	operation := "content"
	if request.Method == http.MethodPost {
		operation = "submit"
	} else if strings.Contains(request.URL.Path, "/query/video_generation/") {
		operation = "status"
	}
	u.record("minimax", operation)
	if operation != "submit" {
		return
	}
	var payload struct {
		Model   string `json:"model"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
			Role string `json:"role"`
		} `json:"content"`
		Resolution string `json:"resolution"`
		Duration   int    `json:"duration"`
		Ratio      string `json:"ratio"`
	}
	if err := json.Unmarshal(observedRequestBody(request), &payload); err != nil || len(payload.Content) != 2 || payload.Content[1].ImageURL == nil {
		return
	}
	imageURL := payload.Content[1].ImageURL.URL
	marker := strings.Index(imageURL, ";base64,")
	if !strings.HasPrefix(imageURL, "data:image/") || marker < 0 {
		return
	}
	image, err := base64.StdEncoding.DecodeString(imageURL[marker+len(";base64,"):])
	if err != nil {
		return
	}
	u.mu.Lock()
	u.miniMaxRequests = append(u.miniMaxRequests, MiniMaxSubmission{
		Model: payload.Model, Prompt: payload.Content[0].Text, Duration: payload.Duration,
		Resolution: payload.Resolution, Ratio: payload.Ratio, ImagePNG: image,
	})
	u.mu.Unlock()
}

func (u *Upstreams) serveDeepSeek(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost || request.URL.Path != "/v1/chat/completions" || request.Header.Get("Authorization") != "Bearer "+u.deepSeekKey {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	u.record("deepseek", "refine")
	var payload struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload.Model != "deepseek-v4.1-flash" || len(payload.Messages) != 2 {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	var input DeepSeekSubmission
	if err := json.Unmarshal([]byte(payload.Messages[1].Content), &input); err != nil {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	u.mu.Lock()
	u.deepSeekRequests = append(u.deepSeekRequests, input)
	status := u.deepSeekStatus
	u.mu.Unlock()
	if status != http.StatusOK {
		response.WriteHeader(status)
		return
	}
	content, _ := json.Marshal(map[string]string{
		"refined_visual": "微调后的正脸画面", "refined_dialogue": "微调后的自然台词",
	})
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(map[string]any{
		"id": "deepseek-test-request", "model": "deepseek-v4.1-flash",
		"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": string(content)}}},
	})
}

func (u *Upstreams) serveMiniMax(response http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodGet && request.URL.Path == "/signed/video-test-1" {
		u.record("minimax", "content")
		u.mu.Lock()
		video := append([]byte(nil), u.video...)
		u.mu.Unlock()
		response.Header().Set("Content-Type", "application/octet-stream")
		_, _ = response.Write(video)
		return
	}
	if request.Header.Get("Authorization") != "Bearer "+u.miniMaxKey {
		response.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case request.Method == http.MethodPost && request.URL.Path == "/api/minimax/v2/video_generation":
		u.record("minimax", "submit")
		var payload struct {
			Model   string `json:"model"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
				Role string `json:"role"`
			} `json:"content"`
			Resolution string `json:"resolution"`
			Duration   int    `json:"duration"`
			Ratio      string `json:"ratio"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || len(payload.Content) != 2 || payload.Content[1].ImageURL == nil {
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		const prefix = "data:image/png;base64,"
		imageURL := payload.Content[1].ImageURL.URL
		if !strings.HasPrefix(imageURL, prefix) || payload.Content[1].Role != "reference_image" {
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		image, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(imageURL, prefix))
		if err != nil {
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		u.mu.Lock()
		u.miniMaxRequests = append(u.miniMaxRequests, MiniMaxSubmission{
			Model: payload.Model, Prompt: payload.Content[0].Text, Duration: payload.Duration,
			Resolution: payload.Resolution, Ratio: payload.Ratio, ImagePNG: image,
		})
		status := u.miniMaxSubmitCode
		u.mu.Unlock()
		if status == 0 {
			panic(http.ErrAbortHandler)
		}
		if status != http.StatusOK {
			response.WriteHeader(status)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(map[string]any{"task_id": "video-test-1"})
	case request.Method == http.MethodGet && request.URL.Path == "/api/minimax/v2/query/video_generation/video-test-1":
		u.record("minimax", "status")
		u.mu.Lock()
		status := u.miniMaxTaskStatus
		u.mu.Unlock()
		task := map[string]any{"id": "video-test-1", "model": "MiniMax-H3", "status": status}
		if status == "succeeded" {
			task["content"] = map[string]string{"url": signedArtifactURL}
		}
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(map[string]any{"task": task})
	default:
		response.WriteHeader(http.StatusNotFound)
	}
}

func (u *Upstreams) SetDeepSeekStatus(status int) {
	u.mu.Lock()
	u.deepSeekStatus = status
	u.mu.Unlock()
}

func (u *Upstreams) SetMiniMaxSubmitStatus(status int) {
	u.mu.Lock()
	u.miniMaxSubmitCode = status
	u.mu.Unlock()
}

func (u *Upstreams) SetMiniMaxTaskStatus(status string) {
	u.mu.Lock()
	u.miniMaxTaskStatus = status
	u.mu.Unlock()
}

func (u *Upstreams) SetVideo(video []byte) {
	u.mu.Lock()
	u.video = append([]byte(nil), video...)
	u.mu.Unlock()
}

func (u *Upstreams) Calls() []Call {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]Call(nil), u.calls...)
}

func (u *Upstreams) Count(provider, operation string) int {
	count := 0
	for _, call := range u.Calls() {
		if call.Provider == provider && call.Operation == operation {
			count++
		}
	}
	return count
}

func (u *Upstreams) DeepSeekSubmissions() []DeepSeekSubmission {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]DeepSeekSubmission(nil), u.deepSeekRequests...)
}

func (u *Upstreams) MiniMaxSubmissions() []MiniMaxSubmission {
	u.mu.Lock()
	defer u.mu.Unlock()
	result := make([]MiniMaxSubmission, len(u.miniMaxRequests))
	for index, request := range u.miniMaxRequests {
		request.ImagePNG = append([]byte(nil), request.ImagePNG...)
		result[index] = request
	}
	return result
}

func (u *Upstreams) String() string {
	mode := "fake"
	if u.live {
		mode = "live"
	}
	return fmt.Sprintf("%s upstreams: %d calls", mode, len(u.Calls()))
}
