// Package scoringtest provides a deterministic, loopback-only-test model
// server. It never reads real provider credentials or environment variables.
package scoringtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/highlight/scoring"
)

const (
	TestAPIKey          = "highlightmock-fixed-test-credential"
	PresetSuccess       = "success"
	PresetLowScore      = "low_score"
	PresetIncomplete    = "incomplete"
	PresetBoundaryError = "boundary_error"
	PresetZeroOutput    = "zero_output"
	PresetMixed         = "mixed"
	PresetSingle        = "single"
)

// Scenario controls only requests matched by request ID (or candidate ID).
type Scenario struct {
	Preset          string
	Delay           time.Duration
	StatusCode      int
	Failures        int
	Truncated       bool
	InvalidJSON     bool
	Markdown        bool
	MultipleChoices bool
	MissingFields   bool
	Events          []*scoring.RawEvent
}

type Options struct {
	APIKey       string
	DisableAuth  bool
	Default      Scenario
	Scenarios    map[string]Scenario
	MaxBodyBytes int64
}

// RequestRecord intentionally excludes prompts, transcripts, images and auth.
type RequestRecord struct {
	RequestID   string `json:"request_id"`
	CandidateID string `json:"candidate_id"`
	Model       string `json:"model"`
	MessageType string `json:"message_type"`
	ImageBytes  int    `json:"image_bytes,omitempty"`
	BodyBytes   int    `json:"body_bytes"`
	BodySHA256  string `json:"body_sha256"`
	Attempt     int    `json:"attempt"`
	Active      int    `json:"active"`
	Outcome     string `json:"outcome"`
}

type Server struct {
	apiKey       string
	disableAuth  bool
	defaultScene Scenario
	scenarios    map[string]Scenario
	maxBody      int64

	mu       sync.Mutex
	server   *httptest.Server
	records  []RequestRecord
	attempts map[string]int
	active   int
	peak     int
}

func New(options Options) *Server {
	key := options.APIKey
	if key == "" {
		key = TestAPIKey
	}
	maxBody := options.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = scoring.MaxRequestBytes
	}
	scenes := make(map[string]Scenario, len(options.Scenarios))
	for id, scenario := range options.Scenarios {
		scenes[id] = scenario
	}
	return &Server{apiKey: key, disableAuth: options.DisableAuth, defaultScene: options.Default, scenarios: scenes, maxBody: maxBody, attempts: make(map[string]int), records: []RequestRecord{}}
}

func NewServer(options Options) (*Server, *httptest.Server) {
	mock := New(options)
	return mock, mock.Start()
}

func (s *Server) Start() *httptest.Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil {
		s.server = httptest.NewServer(s)
	}
	return s.server
}

func (s *Server) Close() {
	s.mu.Lock()
	server := s.server
	s.server = nil
	s.mu.Unlock()
	if server != nil {
		server.Close()
	}
}

func (s *Server) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil {
		return ""
	}
	return s.server.URL
}

func (s *Server) SetDefault(scenario Scenario) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultScene = scenario
}

func (s *Server) Records() []RequestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]RequestRecord(nil), s.records...)
}

func (s *Server) Attempts(requestID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts[requestID]
}

func (s *Server) PeakConcurrency() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peak
}

func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path == "/healthz" {
		writeJSON(writer, http.StatusOK, map[string]any{"status": "ok"})
		return
	}
	if request.Method != http.MethodPost || (request.URL.Path != "/api/v3/chat/completions" && request.URL.Path != "/v1/chat/completions") {
		writeJSON(writer, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !s.disableAuth && request.Header.Get("Authorization") != "Bearer "+s.apiKey {
		writeJSON(writer, http.StatusUnauthorized, map[string]any{"error": "invalid test credential"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, s.maxBody+1))
	if err != nil || int64(len(body)) > s.maxBody {
		writeJSON(writer, http.StatusRequestEntityTooLarge, map[string]any{"error": "request too large"})
		return
	}
	var payload chatPayload
	if err := decodeOne(body, &payload); err != nil || payload.Model == "" || len(payload.Messages) == 0 {
		writeJSON(writer, http.StatusBadRequest, map[string]any{"error": "invalid chat request"})
		return
	}
	requestID, candidateID, messageType, imageBytes, err := inspectMessages(payload.Messages)
	if err != nil {
		writeJSON(writer, http.StatusBadRequest, map[string]any{"error": "invalid message content"})
		return
	}
	if headerID := request.Header.Get("X-Request-ID"); validRequestIDPattern.MatchString(headerID) {
		requestID = headerID
	}
	if requestID == "" {
		requestID = "unknown-request"
	}
	s.mu.Lock()
	s.attempts[requestID]++
	attempt := s.attempts[requestID]
	s.active++
	active := s.active
	if active > s.peak {
		s.peak = active
	}
	scenario := s.defaultScene
	if matched, ok := s.scenarios[requestID]; ok {
		scenario = matched
	} else if matched, ok := s.scenarios[candidateID]; ok {
		scenario = matched
	}
	s.mu.Unlock()

	outcome := "success"
	defer func() {
		s.mu.Lock()
		s.active--
		s.records = append(s.records, RequestRecord{RequestID: requestID, CandidateID: candidateID, Model: payload.Model, MessageType: messageType, ImageBytes: imageBytes, BodyBytes: len(body), BodySHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Attempt: attempt, Active: active, Outcome: outcome})
		s.mu.Unlock()
	}()

	if scenario.Delay > 0 {
		timer := time.NewTimer(scenario.Delay)
		defer timer.Stop()
		select {
		case <-request.Context().Done():
			outcome = "canceled"
			return
		case <-timer.C:
		}
	}
	if scenario.StatusCode != 0 && (scenario.Failures <= 0 || attempt <= scenario.Failures) {
		outcome = "http_" + strconv.Itoa(scenario.StatusCode)
		writeJSON(writer, scenario.StatusCode, map[string]any{"error": "orchestrated provider failure"})
		return
	}
	if attempt <= scenario.Failures {
		outcome = "http_500"
		writeJSON(writer, http.StatusInternalServerError, map[string]any{"error": "orchestrated retry failure"})
		return
	}
	if scenario.Truncated {
		outcome = "truncated"
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(writer, `{"choices":[{"message":{"content":"{\"events\":[`)
		return
	}
	if scenario.InvalidJSON {
		outcome = "invalid_json"
		writeChatResponse(writer, "not-json", false)
		return
	}
	content := scenarioContent(requestID, candidateID, payload.Messages, scenario)
	if scenario.Markdown {
		outcome = "markdown"
		content = "```json\n" + content + "\n```"
	}
	if scenario.MultipleChoices {
		outcome = "multiple_choices"
	}
	writeChatResponse(writer, content, scenario.MultipleChoices)
}

type chatPayload struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}
type chatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}
type contentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

func inspectMessages(messages []chatMessage) (requestID, candidateID, messageType string, imageBytes int, err error) {
	messageType = "text"
	for _, message := range messages {
		var text string
		if len(message.Content) == 0 {
			continue
		}
		if unmarshalErr := json.Unmarshal(message.Content, &text); unmarshalErr == nil {
			requestID, candidateID = idsFromPrompt(text, requestID, candidateID)
			continue
		}
		var parts []contentPart
		if unmarshalErr := json.Unmarshal(message.Content, &parts); unmarshalErr != nil {
			return "", "", "", 0, fmt.Errorf("invalid content")
		}
		for _, part := range parts {
			switch part.Type {
			case "text":
				requestID, candidateID = idsFromPrompt(part.Text, requestID, candidateID)
			case "image_url":
				messageType = "vision"
				const prefix = "data:image/jpeg;base64,"
				if !strings.HasPrefix(part.ImageURL.URL, prefix) {
					return "", "", "", 0, fmt.Errorf("not a JPEG data URL")
				}
				decoded, decodeErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(part.ImageURL.URL, prefix))
				if decodeErr != nil || len(decoded) == 0 {
					return "", "", "", 0, fmt.Errorf("invalid JPEG data")
				}
				imageBytes += len(decoded)
			}
		}
	}
	return requestID, candidateID, messageType, imageBytes, nil
}

var requestIDPattern = regexp.MustCompile(`请求 ID：([A-Za-z0-9][A-Za-z0-9._~-]{0,127})`)
var validRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)
var candidateIDPattern = regexp.MustCompile(`候选索引：([0-9]+)`)
var unitIDPattern = regexp.MustCompile(`U[0-9]{5}`)
var candidateTimePattern = regexp.MustCompile(`时间：([0-9]+(?:\.[0-9]+)?) 秒到 ([0-9]+(?:\.[0-9]+)?) 秒`)

func idsFromPrompt(text, requestID, candidateID string) (string, string) {
	if match := requestIDPattern.FindStringSubmatch(text); len(match) == 2 {
		requestID = match[1]
	}
	if match := candidateIDPattern.FindStringSubmatch(text); len(match) == 2 {
		candidateID = match[1]
	}
	if candidate, ok := decodeAudioTextCandidate(text); ok {
		if candidate.RequestID != "" {
			requestID = candidate.RequestID
		}
		if candidate.CandidateIndex != nil {
			candidateID = strconv.Itoa(*candidate.CandidateIndex)
		}
	}
	return requestID, candidateID
}

func scenarioContent(requestID, candidateID string, messages []chatMessage, scenario Scenario) string {
	if scenario.Events != nil {
		return marshalScenarioEvents(scenario.Events, messages)
	}
	preset := scenario.Preset
	if preset == "" {
		preset = PresetSuccess
	}
	if preset == PresetZeroOutput {
		return `{"events":[]}`
	}
	ids := eligibleIDs(messages)
	events := scoring.ContractEvents()
	if preset == PresetSingle || len(ids) < 2 {
		events = events[:1]
	}
	for index, event := range events {
		if len(ids) > 0 {
			start := ids[min(index*2, len(ids)-1)]
			end := ids[min(index*2+1, len(ids)-1)]
			event.StartUnitID, event.EndUnitID = &start, &end
		} else {
			event.StartUnitID, event.EndUnitID = nil, nil
			candidateStart, candidateEnd := candidateTimes(messages)
			start := candidateStart + 1 + float64(index)
			end := candidateStart + 5 + float64(index)
			if end > candidateEnd {
				end = candidateEnd
			}
			if end <= start {
				start = candidateStart
			}
			event.RecommendedStartSec, event.RecommendedEndSec = &start, &end
		}
		digest := sha256.Sum256([]byte(requestID + "/" + candidateID + "/" + strconv.Itoa(index)))
		event.HighlightScore = 0.90 + float64(digest[0]%6)/100
		switch preset {
		case PresetLowScore:
			event.HighlightScore = 0.69
		case PresetIncomplete:
			event.CompletenessScore = 0.79
		case PresetBoundaryError:
			unknown := "U99999"
			event.StartUnitID, event.EndUnitID = &unknown, &unknown
			event.RecommendedStartSec, event.RecommendedEndSec = nil, nil
		case PresetMixed:
			if index == 1 {
				event.HighlightScore = 0.69
			}
		}
	}
	if scenario.MissingFields {
		var envelope struct {
			Events []map[string]any `json:"events"`
		}
		_ = json.Unmarshal([]byte(marshalScenarioEvents(events, messages)), &envelope)
		if len(envelope.Events) > 0 {
			delete(envelope.Events[0], "emotion_score")
		}
		encoded, _ := json.Marshal(map[string]any{"events": envelope.Events})
		return string(encoded)
	}
	return marshalScenarioEvents(events, messages)
}

func marshalScenarioEvents(events []*scoring.RawEvent, messages []chatMessage) string {
	if strings.Contains(allPromptText(messages), "候选输入（严格 JSON）：\n") {
		projected := make([]map[string]any, 0, len(events))
		for _, event := range events {
			if event == nil {
				projected = append(projected, nil)
				continue
			}
			projected = append(projected, map[string]any{
				"highlight_score": event.HighlightScore, "conflict_score": event.ConflictScore,
				"emotion_score": event.EmotionScore, "reversal_score": event.ReversalScore,
				"hook_score": event.HookScore, "completeness_score": event.CompletenessScore,
				"start_unit_id": event.StartUnitID, "end_unit_id": event.EndUnitID,
				"title": event.Title, "reason": event.Reason, "tags": event.Tags,
				"include_in_compilation": event.IncludeInCompilation,
			})
		}
		data, _ := json.Marshal(map[string]any{"events": projected})
		return string(data)
	}
	data, _ := json.Marshal(map[string]any{"events": events})
	return string(data)
}

func candidateTimes(messages []chatMessage) (float64, float64) {
	match := candidateTimePattern.FindStringSubmatch(allPromptText(messages))
	if len(match) != 3 {
		return 0, 30
	}
	start, _ := strconv.ParseFloat(match[1], 64)
	end, _ := strconv.ParseFloat(match[2], 64)
	return start, end
}

func allPromptText(messages []chatMessage) string {
	var prompt strings.Builder
	for _, message := range messages {
		var text string
		if json.Unmarshal(message.Content, &text) == nil {
			prompt.WriteString(text)
		} else {
			var parts []contentPart
			if json.Unmarshal(message.Content, &parts) == nil {
				for _, part := range parts {
					prompt.WriteString(part.Text)
				}
			}
		}
	}
	return prompt.String()
}

type audioTextPromptCandidate struct {
	RequestID      string `json:"request_id"`
	CandidateIndex *int   `json:"candidate_index"`
	EligibleUnits  []struct {
		ID string `json:"id"`
	} `json:"eligible_units"`
}

func decodeAudioTextCandidate(text string) (audioTextPromptCandidate, bool) {
	const marker = "候选输入（严格 JSON）：\n"
	start := strings.Index(text, marker)
	if start < 0 {
		return audioTextPromptCandidate{}, false
	}
	var candidate audioTextPromptCandidate
	if err := json.Unmarshal([]byte(strings.TrimSpace(text[start+len(marker):])), &candidate); err != nil {
		return audioTextPromptCandidate{}, false
	}
	return candidate, true
}

func eligibleIDs(messages []chatMessage) []string {
	text := allPromptText(messages)
	if candidate, ok := decodeAudioTextCandidate(text); ok {
		ids := make([]string, 0, len(candidate.EligibleUnits))
		for _, unit := range candidate.EligibleUnits {
			ids = append(ids, unit.ID)
		}
		return ids
	}
	start := strings.Index(text, "字幕：")
	end := strings.Index(text, "\n上下文：")
	if start < 0 || end <= start {
		return nil
	}
	matches := unitIDPattern.FindAllString(text[start:end], -1)
	seen := make(map[string]bool)
	ids := make([]string, 0, len(matches))
	for _, id := range matches {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func writeChatResponse(writer http.ResponseWriter, content string, multiple bool) {
	choice := map[string]any{"message": map[string]any{"role": "assistant", "content": content}}
	choices := []any{choice}
	if multiple {
		choices = append(choices, choice)
	}
	writeJSON(writer, http.StatusOK, map[string]any{"choices": choices, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 20, "total_tokens": 30}})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func decodeOne(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("trailing JSON")
	}
	return nil
}

// ContextCanceled is a test-friendly classification for orchestrated delays.
func ContextCanceled(ctx context.Context) bool { return ctx.Err() != nil }
