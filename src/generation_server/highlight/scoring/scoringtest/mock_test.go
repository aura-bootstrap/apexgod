package scoringtest

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/scoring"
)

func mockClient(t *testing.T, url, provider string) *scoring.Client {
	t.Helper()
	if provider == "" {
		provider = scoring.ProviderVolcano
	}
	client, err := scoring.NewClient(scoring.Config{
		Provider: provider, BaseURL: url, APIKey: TestAPIKey, Model: "mock-model",
		TimeoutSec: 2, RetryDelay: time.Millisecond, VisionEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestDeterministicMultiEventTextVisionAndProviderPaths(t *testing.T) {
	mock, server := NewServer(Options{})
	defer mock.Close()
	input := scoring.ContractCandidate()
	client := mockClient(t, server.URL+"/api/v3", scoring.ProviderVolcano)
	first, err := client.Score(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.ScoreEvents(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 2 || !reflect.DeepEqual(first.Events, second) {
		t.Fatalf("non-deterministic multi-event response: %+v %+v", first.Events, second)
	}
	if first.Usage.TotalTokens != 30 || first.Usage.Attempts != 1 {
		t.Fatalf("safe usage missing: %+v", first.Usage)
	}
	image := []byte{0xff, 0xd8, 0x01, 0xff, 0xd9}
	input.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString(image)}
	if _, err := client.ScoreEvents(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	deepSeekInput := scoring.ContractCandidate()
	deepSeekInput.RequestID = "deepseek-request"
	deepSeekClient := mockClient(t, server.URL+"/v1", scoring.ProviderDeepSeek)
	if _, err := deepSeekClient.ScoreEvents(context.Background(), deepSeekInput); err != nil {
		t.Fatal(err)
	}
	records := mock.Records()
	if len(records) != 4 {
		t.Fatalf("record count = %d", len(records))
	}
	if records[2].MessageType != "vision" || records[2].ImageBytes != len(image) {
		t.Fatalf("vision metadata not recorded: %+v", records[2])
	}
	encoded, _ := json.Marshal(records)
	for _, forbidden := range []string{"第一句", "data:image", TestAPIKey, input.Image.DataBase64} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("sanitized records contain %q: %s", forbidden, encoded)
		}
	}
}

func TestAudioTextPromptUsesStructuredEligibleUnitIDs(t *testing.T) {
	content, err := json.Marshal("协议版本：audio_text_prompt_v1\n候选输入（严格 JSON）：\n" +
		`{"request_id":"structured-request","candidate_index":2,"eligible_units":[{"id":"U00007"},{"id":"U00008"},{"id":"U00009"}],"context_units":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	messages := []chatMessage{{Role: "user", Content: content}}
	if ids := eligibleIDs(messages); !reflect.DeepEqual(ids, []string{"U00007", "U00008", "U00009"}) {
		t.Fatalf("structured eligible IDs = %v", ids)
	}
	if requestID, candidateID := idsFromPrompt(allPromptText(messages), "", ""); requestID != "structured-request" || candidateID != "2" {
		t.Fatalf("structured request metadata = %q/%q", requestID, candidateID)
	}
	responseContent := scenarioContent("request", "0", messages, Scenario{Preset: PresetSingle})
	var wire struct {
		Events []map[string]json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal([]byte(responseContent), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Events) != 1 {
		t.Fatalf("audio-text mock events = %s", responseContent)
	}
	for _, field := range []string{"visual_score", "recommended_start_sec", "recommended_end_sec"} {
		if _, exists := wire.Events[0][field]; exists {
			t.Fatalf("audio-text mock response contains legacy field %q: %s", field, responseContent)
		}
	}
	var response struct {
		Events []*scoring.RawEvent `json:"events"`
	}
	if err := json.Unmarshal([]byte(responseContent), &response); err != nil {
		t.Fatal(err)
	}
	if response.Events[0].StartUnitID == nil || *response.Events[0].StartUnitID != "U00007" ||
		response.Events[0].EndUnitID == nil || *response.Events[0].EndUnitID != "U00008" {
		t.Fatalf("audio-text mock response does not use unit boundaries: %+v", response.Events)
	}
}

func TestConcurrentDeterminismAndScenarioIsolation(t *testing.T) {
	mock, server := NewServer(Options{Default: Scenario{Delay: 20 * time.Millisecond}, Scenarios: map[string]Scenario{
		"bad-request": {InvalidJSON: true},
	}})
	defer mock.Close()
	client := mockClient(t, server.URL+"/api/v3", "")
	const callers = 6
	results := make([][]*scoring.RawEvent, callers)
	errs := make([]error, callers)
	var wait sync.WaitGroup
	for index := 0; index < callers; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			input := scoring.ContractCandidate()
			if index == callers-1 {
				input.RequestID = "bad-request"
			}
			results[index], errs[index] = client.ScoreEvents(context.Background(), input)
		}()
	}
	wait.Wait()
	for index := 0; index < callers-1; index++ {
		if errs[index] != nil || !reflect.DeepEqual(results[0], results[index]) {
			t.Fatalf("concurrent result %d differs: %v", index, errs[index])
		}
	}
	if errs[callers-1] == nil {
		t.Fatal("isolated invalid JSON scenario did not fail")
	}
	if mock.Attempts("contract-request-001") != callers-1 || mock.Attempts("bad-request") != 1 || mock.PeakConcurrency() < 2 {
		t.Fatalf("attempt/concurrency accounting wrong: good=%d bad=%d peak=%d", mock.Attempts("contract-request-001"), mock.Attempts("bad-request"), mock.PeakConcurrency())
	}
}

func TestRetryHTTPDelayCancellationAndProtocolFaults(t *testing.T) {
	mock, server := NewServer(Options{Scenarios: map[string]Scenario{
		"retry-429": {StatusCode: http.StatusTooManyRequests, Failures: 1},
		"retry-500": {Failures: 1},
		"down":      {StatusCode: http.StatusServiceUnavailable},
		"delay":     {Delay: 500 * time.Millisecond},
		"truncated": {Truncated: true},
		"invalid":   {InvalidJSON: true},
		"markdown":  {Markdown: true},
		"choices":   {MultipleChoices: true},
		"missing":   {MissingFields: true},
	}})
	defer mock.Close()
	client := mockClient(t, server.URL+"/api/v3", "")
	for _, id := range []string{"retry-429", "retry-500"} {
		input := scoring.ContractCandidate()
		input.RequestID = id
		result, err := client.Score(context.Background(), input)
		if err != nil || result.Usage.Attempts != 2 || mock.Attempts(id) != 2 {
			t.Fatalf("%s retry failed: attempts=%d mock=%d err=%v", id, result.Usage.Attempts, mock.Attempts(id), err)
		}
	}
	input := scoring.ContractCandidate()
	input.RequestID = "down"
	_, err := client.ScoreEvents(context.Background(), input)
	if err == nil || mock.Attempts("down") != 3 {
		t.Fatalf("5xx was not bounded: attempts=%d err=%v", mock.Attempts("down"), err)
	}
	for _, id := range []string{"truncated", "invalid", "markdown", "choices"} {
		input = scoring.ContractCandidate()
		input.RequestID = id
		if _, err := client.ScoreEvents(context.Background(), input); err == nil {
			t.Fatalf("%s response was accepted", id)
		}
		if mock.Attempts(id) != 1 {
			t.Fatalf("protocol error %s was retried", id)
		}
	}
	input = scoring.ContractCandidate()
	input.RequestID = "missing"
	events, err := client.ScoreEvents(context.Background(), input)
	if err != nil || len(events) != 2 || events[0] != nil || events[1] == nil {
		t.Fatalf("single event validation was not isolated: %+v %v", events, err)
	}
	input.RequestID = "delay"
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = client.ScoreEvents(ctx, input)
	if err == nil || time.Since(started) > 300*time.Millisecond || mock.Attempts("delay") != 1 {
		t.Fatalf("cancellation did not propagate: %v", err)
	}
}

func TestPresetMatrix(t *testing.T) {
	presets := []string{PresetSuccess, PresetLowScore, PresetIncomplete, PresetBoundaryError, PresetZeroOutput, PresetMixed, PresetSingle}
	for _, preset := range presets {
		t.Run(preset, func(t *testing.T) {
			mock, server := NewServer(Options{Default: Scenario{Preset: preset}})
			defer mock.Close()
			events, err := mockClient(t, server.URL+"/api/v3", "").ScoreEvents(context.Background(), scoring.ContractCandidate())
			if err != nil {
				t.Fatal(err)
			}
			switch preset {
			case PresetZeroOutput:
				if len(events) != 0 {
					t.Fatalf("zero output returned events")
				}
			case PresetSingle:
				if len(events) != 1 {
					t.Fatalf("single preset returned %d", len(events))
				}
			case PresetLowScore:
				if events[0].HighlightScore >= 0.70 {
					t.Fatalf("low score preset accepted")
				}
			case PresetIncomplete:
				if events[0].CompletenessScore >= 0.80 {
					t.Fatalf("incomplete preset accepted")
				}
			case PresetBoundaryError:
				if events[0].StartUnitID == nil || *events[0].StartUnitID != "U99999" {
					t.Fatalf("boundary preset wrong")
				}
			case PresetMixed:
				if len(events) != 2 || events[0].HighlightScore < 0.70 || events[1].HighlightScore >= 0.70 {
					t.Fatalf("mixed preset wrong")
				}
			default:
				if len(events) != 2 {
					t.Fatalf("success preset returned %d", len(events))
				}
			}
		})
	}
}

func TestOptionalAuthenticationAndSanitizedBodyDigest(t *testing.T) {
	mock, server := NewServer(Options{DisableAuth: true})
	defer mock.Close()
	body := []byte(`{"model":"mock-model","messages":[{"role":"user","content":"请求 ID：no-auth\\n候选索引：0\\n私密台词"}]}`)
	request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Request-ID", "私密台词")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("no-auth status = %d", response.StatusCode)
	}
	records := mock.Records()
	if len(records) != 1 || records[0].RequestID != "no-auth" || records[0].BodySHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) {
		t.Fatalf("sanitized digest mismatch: %+v", records)
	}
	encoded, _ := json.Marshal(records)
	for _, forbidden := range []string{"私密台词", "Authorization", TestAPIKey} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("records contain %q: %s", forbidden, encoded)
		}
	}
}

func TestHealthAndFixedCredentialGate(t *testing.T) {
	mock, server := NewServer(Options{})
	defer mock.Close()
	response, err := http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", response.StatusCode)
	}
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v3/chat/completions", strings.NewReader(`{"model":"private-model","messages":[{"role":"user","content":"private transcript"}]}`))
	request.Header.Set("Authorization", "Bearer real-key-must-not-be-used")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || strings.Contains(string(body), "private") || strings.Contains(string(body), "real-key") {
		t.Fatalf("credential gate leaked request: status=%d body=%s", response.StatusCode, body)
	}
	if len(mock.Records()) != 0 {
		t.Fatal("unauthorized request was recorded with content")
	}
}
