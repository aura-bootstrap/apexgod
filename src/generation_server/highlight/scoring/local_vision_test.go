package scoring

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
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

func TestConstrainedLocalVisionClientWireIsolation(t *testing.T) {
	for _, mode := range []string{"subtitles", "visual"} {
		t.Run(mode, func(t *testing.T) {
			request := ContractCandidate()
			request.Image = &ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9})}
			responseEvents := ContractEvents()
			if mode == "visual" {
				request.EligibleUnits = nil
				request.AudioSummary = "VAD 确认整集无语音"
				for _, event := range responseEvents {
					start, end := 1.25, 2.75
					event.StartUnitID, event.EndUnitID = nil, nil
					event.RecommendedStartSec, event.RecommendedEndSec = &start, &end
				}
			}
			contentBytes, err := json.Marshal(map[string]any{"events": responseEvents})
			content := string(contentBytes)
			if err != nil {
				t.Fatal(err)
			}
			captured := make(chan capturedChatRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				captured <- capturedChatRequest{path: r.URL.Path, header: r.Header.Clone(), body: body}
				respondWithContent(t, w, content)
			}))
			defer server.Close()
			config := LocalVisionConfig{BaseURL: server.URL + "/v1", APIKey: testAPIKey, Model: "bound-model", TimeoutSec: 2, MaxRetries: 1}
			legacy, err := NewLocalVisionClient(config)
			if err != nil {
				t.Fatal(err)
			}
			constrained, err := NewConstrainedLocalVisionClient(config)
			if err != nil {
				t.Fatal(err)
			}
			if constrained.client.config != legacy.client.config || constrained.client.httpClient.Timeout != legacy.client.httpClient.Timeout {
				t.Fatal("constrained constructor changed timeout or retry configuration")
			}
			var legacyWire string
			for i, client := range []*LocalVisionClient{legacy, constrained, legacy} {
				events, err := client.ScoreEvents(context.Background(), request)
				if err != nil || mustJSON(t, events) != mustJSON(t, responseEvents) {
					t.Fatalf("request %d did not preserve model events: %v", i, err)
				}
				got := <-captured
				if got.path != "/v1/chat/completions" || got.header.Get("Authorization") != "Bearer "+config.APIKey {
					t.Fatal("changed local vision endpoint or authentication")
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(got.body, &fields); err != nil {
					t.Fatal(err)
				}
				_, hasFormat := fields["response_format"]
				_, hasSchema := fields["json_schema"]
				grammar, hasGrammar := fields["grammar"]
				if i == 1 {
					var gbnf string
					// fd27b20 ignores NUMBER minimum/maximum and rejects grammar with a schema.
					if hasFormat || hasSchema || !hasGrammar || json.Unmarshal(grammar, &gbnf) != nil || gbnf == "" {
						t.Fatal("owned llama vision request needs grammar alone: NUMBER schema bounds do not constrain scores on fd27b20")
					}
					if gbnf != constrainedVisionGrammar(request) {
						t.Fatal("wire grammar does not match the current eligible units")
					}
					delete(fields, "grammar")
					var messages []struct {
						Role    string          `json:"role"`
						Content json.RawMessage `json:"content"`
					}
					if err := json.Unmarshal(fields["messages"], &messages); err != nil || len(messages) != 2 {
						t.Fatal("invalid constrained messages")
					}
					var system string
					if json.Unmarshal(messages[0].Content, &system) != nil || !strings.Contains(system, "List each distinct event exactly once.") ||
						!strings.Contains(system, "close the events array and root object, then stop.") ||
						!strings.Contains(system, "Do not invent events to fill the array.") {
						t.Fatal("constrained vision lost finite enumeration and explicit JSON termination")
					}
					messages[0].Content = json.RawMessage(strconv.Quote("你是短剧高光片段精评专家。请只返回严格 JSON，不要包含 Markdown、解释或额外文本。"))
					var parts []contentPart
					if json.Unmarshal(messages[1].Content, &parts) != nil || len(parts) != 2 || parts[0].Type != "text" || parts[0].Text != constrainedVisionPrompt(request, true) {
						t.Fatal("constrained vision lost the compact evidence prompt")
					}
					parts[0].Text = BuildPromptWithImage(request, true)
					messages[1].Content = json.RawMessage(mustJSON(t, parts))
					fields["messages"] = json.RawMessage(mustJSON(t, messages))
				} else if hasFormat || hasSchema || hasGrammar {
					t.Fatal("legacy local vision request gained sampling constraints")
				}
				wire := mustJSON(t, fields)
				if i == 0 {
					legacyWire = wire
				} else if wire != legacyWire {
					t.Fatal("constrained request changed legacy prompt, image or other wire fields")
				}
				encoded := mustJSON(t, client)
				if encoded != "{}" || strings.Contains(wire, config.APIKey) {
					t.Fatal("private client state or key crossed JSON boundary")
				}
			}
			encoded := mustJSON(t, config)
			if strings.Contains(encoded, config.APIKey) || strings.Contains(encoded, "response_format") {
				t.Fatal("local vision config exposed key or JSON constraint")
			}
		})
	}
	t.Run("text", func(t *testing.T) {
		config := LocalVisionConfig{BaseURL: LocalBaseURL, Model: "bound-model", TimeoutSec: 2}
		legacy, err := NewLocalVisionClient(config)
		if err != nil {
			t.Fatal(err)
		}
		constrained, err := NewConstrainedLocalVisionClient(config)
		if err != nil {
			t.Fatal(err)
		}
		request := textProtocolCandidate()
		canonical, err := BuildTextRequest(request, ModelConfig{Model: config.Model})
		if err != nil {
			t.Fatal(err)
		}
		var canonicalFields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(mustJSON(t, canonical)), &canonicalFields); err != nil {
			t.Fatal(err)
		}
		for _, client := range []*LocalVisionClient{legacy, constrained, legacy} {
			body, err := client.client.buildRequestBody(request)
			var fields map[string]json.RawMessage
			if err != nil || json.Unmarshal(body, &fields) != nil || mustJSON(t, fields) != mustJSON(t, canonicalFields) {
				t.Fatal("vision constraints changed text wire")
			}
			if _, ok := fields["grammar"]; ok {
				t.Fatal("vision grammar leaked into text wire")
			}
		}
	})
}

func TestConstrainedVisionPromptPreservesEvidenceAndRules(t *testing.T) {
	request := ContractCandidate()
	request.ContextUnits = request.EligibleUnits[2:]
	request.EligibleUnits = request.EligibleUnits[:2]
	for _, image := range []bool{false, true} {
		prompt := constrainedVisionPrompt(request, image)
		for _, fragment := range []string{
			"all distinct", "no event quota", "Never repeat", "[0,1]", formatScore(request.MinHighlightScore),
			formatScore(request.MinCompletenessScore), "Context IDs are not eligible", "set both seconds fields to null",
			"whole", "VAD", "both IDs null", "in increasing order", "Exclude uncertain action completeness",
			request.RequestID, request.AudioSummary, request.ShotSummary,
		} {
			if !strings.Contains(prompt, fragment) {
				t.Fatalf("compact prompt lost rule or evidence %q", fragment)
			}
		}
		for _, unit := range append(append([]domain.SpeechUnit{}, request.EligibleUnits...), request.ContextUnits...) {
			if !strings.Contains(prompt, unit.Line()) {
				t.Fatal("compact prompt lost speech identity, timing or content")
			}
		}
		if strings.Contains(prompt, "3x2 JPEG") != image {
			t.Fatal("compact prompt misrepresents attached image")
		}
	}
	request.Transcript, request.Context = "explicit dialogue evidence", "explicit read-only evidence"
	prompt := constrainedVisionPrompt(request, false)
	if !strings.Contains(prompt, request.Transcript) || !strings.Contains(prompt, request.Context) {
		t.Fatal("explicit transcript or context lost")
	}
}

func TestConstrainedVisionGrammarLocationModes(t *testing.T) {
	for _, mode := range []string{"subtitles", "single-unit", "visual", "empty-units"} {
		t.Run(mode, func(t *testing.T) {
			request := ContractCandidate()
			request.ContextUnits = request.EligibleUnits[3:]
			request.EligibleUnits = request.EligibleUnits[:3]
			request.EligibleUnits[0].ID = "id\"\\\n中文"
			switch mode {
			case "single-unit":
				request.EligibleUnits = request.EligibleUnits[:1]
			case "visual":
				request.EligibleUnits = nil
			case "empty-units":
				request.EligibleUnits = request.EligibleUnits[:0]
			}
			rules := map[string]string{}
			for _, line := range strings.Split(strings.TrimSpace(constrainedVisionGrammar(request)), "\n") {
				name, expression, ok := strings.Cut(line, " ::= ")
				if !ok || rules[name] != "" {
					t.Fatal("invalid or duplicate grammar rule")
				}
				rules[name] = expression
			}
			ids := []string{`"null"`}
			seconds := `number space`
			if len(request.EligibleUnits) > 0 {
				ids = nil
				for _, unit := range request.EligibleUnits {
					token, _ := json.Marshal(unit.ID)
					ids = append(ids, strconv.Quote(string(token)))
				}
				seconds = `"null" space`
			}
			if want := "(" + strings.Join(ids, " | ") + ") space"; rules["unit-id"] != want {
				t.Errorf("unit-id must enumerate only current eligible IDs, or null without units: got %s want %s", rules["unit-id"], want)
			}
			if rules["seconds"] != seconds {
				t.Errorf("seconds must match subtitle/visual mode: got %s want %s", rules["seconds"], seconds)
			}
			for _, field := range []struct{ name, rule string }{
				{"start_unit_id", "unit-id"}, {"end_unit_id", "unit-id"},
				{"recommended_start_sec", "seconds"}, {"recommended_end_sec", "seconds"},
			} {
				key, _ := json.Marshal(field.name)
				if strings.Count(rules["event"], strconv.Quote(string(key))+` space ":" space `+field.rule) != 1 {
					t.Fatal("location field bypasses its mode-specific rule")
				}
			}
			if rules["number"] != `("-"? integral-part) ("." decimal-part)? ([eE] [-+]? integral-part)?` {
				t.Fatal("visual seconds numeric syntax changed; range and order remain validator-owned")
			}
		})
	}
}

func TestConstrainedVisionGrammarBoundsAndStructure(t *testing.T) {
	request := ContractCandidate()
	request.EligibleUnits[0].ID = "id\"\\\n中文"
	grammar := constrainedVisionGrammar(request)
	rules := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(grammar), "\n") {
		name, expression, ok := strings.Cut(line, " ::= ")
		if !ok || rules[name] != "" {
			t.Fatal("invalid or duplicate grammar rule")
		}
		rules[name] = expression
	}
	// Interpret the emitted score expression, rather than testing a separate range predicate.
	tokens := regexp.MustCompile(`"(?:\\.|[^"\\])*"|\[[^\]]*\]|space|[()|+?*]`)
	var expression strings.Builder
	remaining := rules["score"]
	for _, location := range tokens.FindAllStringIndex(remaining, -1) {
		token := remaining[location[0]:location[1]]
		switch {
		case token == "space":
			expression.WriteString(`[ \t\n\r]*`)
		case strings.HasPrefix(token, `"`):
			value, err := strconv.Unquote(token)
			if err != nil {
				t.Fatal(err)
			}
			expression.WriteString(regexp.QuoteMeta(value))
		default:
			expression.WriteString(token)
		}
	}
	if strings.TrimSpace(tokens.ReplaceAllString(remaining, "")) != "" {
		t.Fatal("uninterpreted score grammar")
	}
	score := regexp.MustCompile("^(?:" + expression.String() + ")$")
	for _, value := range []string{"0", "1", "0.0", "1.0000000000000000", "0.12345678901234567890123456789", "0." + strings.Repeat("0", 300) + "1", "0.999999999999999999999999999999"} {
		if !score.MatchString(value) {
			t.Fatalf("score grammar lost endpoint or decimal precision: %s", value)
		}
	}
	for _, value := range []string{"-0.1", "1.0000000000000001", "1.1", "2", "100", "01", ".5", "0.", `"0.5"`, "null", "true", "NaN", "1e2", "0.9e9"} {
		if score.MatchString(value) {
			t.Fatalf("score grammar admits invalid score: %s", value)
		}
	}
	for _, field := range []string{"highlight_score", "conflict_score", "emotion_score", "reversal_score", "visual_score", "hook_score", "completeness_score"} {
		key, _ := json.Marshal(field)
		if strings.Count(rules["event"], strconv.Quote(string(key))+` space ":" space score`) != 1 {
			t.Fatal("each required score must use the bounded numeric rule")
		}
	}
	if strings.Count(rules["event"], ` space ":" space `) != 15 {
		t.Fatal("fixed event object must have exactly 15 required fields")
	}
	for _, field := range []struct{ name, rule string }{
		{"start_unit_id", "unit-id"}, {"end_unit_id", "unit-id"},
		{"recommended_start_sec", "seconds"}, {"recommended_end_sec", "seconds"},
		{"title", "text"}, {"reason", "text"}, {"tags", "tags"}, {"include_in_compilation", "boolean"},
	} {
		key, _ := json.Marshal(field.name)
		if strings.Count(rules["event"], strconv.Quote(string(key))+` space ":" space `+field.rule) != 1 {
			t.Fatal("fixed event object lost a required typed field")
		}
	}
	for _, fragment := range []string{`(event ("," space event){0,127})?`, `text ("," space text){0,127}`, `char{1,8192}`, `seconds ::= "null" space`, `boolean ::= ("true" | "false") space`, `char ::= [^"\\\x7F\x00-\x1F] | [\\] (["\\bfnrt] | "u" [0-9a-fA-F]{4})`} {
		if !strings.Contains(grammar, fragment) {
			t.Fatal("lost bounded arrays, strings, null, boolean or locked llama JSON escaping")
		}
	}
	for _, unit := range request.EligibleUnits {
		token, _ := json.Marshal(unit.ID)
		if !strings.Contains(rules["unit-id"], strconv.Quote(string(token))) {
			t.Fatal("eligible ID was not safely quoted as a JSON token in GBNF")
		}
	}
	request.EligibleUnits = nil
	if !strings.Contains(constrainedVisionGrammar(request), `unit-id ::= ("null") space`) {
		t.Fatal("empty eligible IDs must allow only null")
	}
}

func TestConstrainedLocalVisionClientRejectsInvalidContent(t *testing.T) {
	const secret = "private-response-content"
	for _, tc := range []struct {
		name     string
		content  string
		category ParseCategory
	}{
		{"bad-json", "not-json " + secret + " " + testAPIKey, ParseInvalidJSON},
		{"truncated", `{"events":[`, ParseUnexpectedEOF},
		{"trailing-value", `{"events":[]} {"secret":"` + secret + `"}`, ParseTrailingJSON},
		{"trailing-text", `{"events":[]} ` + secret, ParseTrailingJSON},
		{"array", `["` + secret + `"]`, ParseNonObject},
		{"null", `null`, ParseNonObject},
		{"string", `"` + secret + `"`, ParseNonObject},
		{"missing-events", `{"secret":"` + secret + `"}`, ""},
		{"null-events", `{"events":null}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				respondWithContent(t, w, tc.content)
			}))
			defer server.Close()
			client, err := NewConstrainedLocalVisionClient(LocalVisionConfig{BaseURL: server.URL, APIKey: testAPIKey, Model: "bound-model", TimeoutSec: 2, MaxRetries: 1})
			if err != nil {
				t.Fatal(err)
			}
			events, err := client.ScoreEvents(context.Background(), ContractCandidate())
			var classified *Error
			if events != nil || !errors.As(err, &classified) || classified.Code != CodeResponseInvalid || classified.ParseCategory() != tc.category || classified.Attempts != 1 || calls.Load() != 1 {
				t.Fatal("invalid model output was accepted or parse/retry behavior changed")
			}
			if errors.Unwrap(err) != nil {
				t.Fatal("retained raw parse error")
			}
			formatted := fmt.Sprintf("%s %v %+v %#v %s", err, err, err, err, mustJSON(t, err))
			if strings.Contains(formatted, secret) || strings.Contains(formatted, testAPIKey) {
				t.Fatal("parse error leaked model content or key")
			}
		})
	}
}

func TestConstrainedLocalVisionClientFinishReason(t *testing.T) {
	const secret = "private-enumeration-content token=hidden-secret https://private.invalid/x W:/private/model.gguf data:image/jpeg;base64,c2VjcmV0"
	distinct := ContractEvents()
	distinct[0].Reason = secret + " " + testAPIKey
	for _, tc := range []struct {
		name    string
		content string
		count   int
		eof     bool
	}{
		{"empty", `{"events":[]}`, 0, false},
		{"distinct-events", " \n" + mustJSON(t, map[string]any{"events": distinct}) + "\t ", 2, false},
		{"truncated", `{"events":[`, 0, true},
	} {
		for _, finish := range []FinishReason{FinishLength, FinishStop} {
			for _, constrained := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/constrained-%t", tc.name, finish, constrained), func(t *testing.T) {
					var calls atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						w.Header().Set("Content-Type", "application/json")
						if err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
							"message": map[string]any{"content": tc.content}, "finish_reason": finish,
						}}}); err != nil {
							t.Error(err)
						}
					}))
					defer server.Close()
					constructor := NewLocalVisionClient
					if constrained {
						constructor = NewConstrainedLocalVisionClient
					}
					client, err := constructor(LocalVisionConfig{BaseURL: server.URL, APIKey: testAPIKey, Model: "bound-model", TimeoutSec: 2, MaxRetries: 1})
					if err != nil {
						t.Fatal(err)
					}
					events, err := client.ScoreEvents(context.Background(), ContractCandidate())
					if calls.Load() != 1 {
						t.Fatalf("response was retried: calls=%d", calls.Load())
					}
					if !tc.eof && (!constrained || finish == FinishStop) {
						want, parseErr := parseEvents(tc.content)
						if parseErr != nil || err != nil || events == nil || len(events) != tc.count || mustJSON(t, events) != mustJSON(t, want) {
							t.Fatalf("valid enumeration changed: events=%d err=%v", len(events), err)
						}
						return
					}
					var classified *Error
					if events != nil || !errors.As(err, &classified) {
						t.Fatalf("incomplete enumeration accepted: events=%d err=%v", len(events), err)
					}
					wantKind, wantCategory := ErrorKindProtocol, ParseCategory("")
					if tc.eof {
						wantKind, wantCategory = ErrorKindJSON, ParseUnexpectedEOF
					}
					if classified.Kind != wantKind || classified.Code != CodeResponseInvalid || classified.Attempts != 1 || classified.ParseCategory() != wantCategory || classified.FinishReason() != finish || classified.ContentLength() != len(tc.content) || errors.Unwrap(err) != nil {
						t.Fatal("incomplete enumeration lost safe diagnostics or changed error contract")
					}
					wantWire := fmt.Sprintf(`{"kind":%q,"code":"HIGHLIGHT_RESPONSE_INVALID","attempts":1}`, wantKind)
					if mustJSON(t, err) != wantWire {
						t.Fatal("parse diagnostics crossed the public JSON boundary")
					}
					formatted := fmt.Sprintf("%s %v %+v %#v %q %s %s", err, err, err, err, err, classified.Message(), mustJSON(t, err))
					for _, forbidden := range []string{tc.content, "private-enumeration-content", "hidden-secret", "private.invalid", "W:/private", "c2VjcmV0", testAPIKey} {
						if strings.Contains(formatted, forbidden) {
							t.Fatal("incomplete enumeration retained sensitive content")
						}
					}
				})
			}
		}
	}
}

func TestConstrainedVisionFinishReasonPreservesTextBehavior(t *testing.T) {
	for _, finish := range []string{"length", "stop"} {
		t.Run(finish, func(t *testing.T) {
			content := textProtocolContent(textProtocolEvent("U00001", "U00001"), textProtocolEvent("U00002", "U00003"))
			body := strings.Replace(string(textProtocolResponse(content, 1)), `"finish_reason":"stop"`, `"finish_reason":"`+finish+`"`, 1)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			var baseline string
			for _, constrained := range []bool{false, true} {
				client := clientForServer(t, server.URL)
				client.constrainedVision = constrained
				result, err := client.Score(context.Background(), textProtocolCandidate())
				got := mustJSON(t, result) + mustJSON(t, err)
				if !constrained {
					baseline = got
				}
				if got != baseline || (finish == "stop" && (err != nil || len(result.Events) != 2)) || (finish == "length" && err == nil) {
					t.Fatal("vision finish-reason guard changed text behavior")
				}
			}
			if calls.Load() != 2 {
				t.Fatal("text finish-reason handling changed retries")
			}
		})
	}
}

func TestConstrainedLocalVisionClientReusesValidationAndTransport(t *testing.T) {
	for _, base := range []string{"http://192.0.2.20/v1", "https://example.invalid/v1"} {
		client, err := NewConstrainedLocalVisionClient(LocalVisionConfig{BaseURL: base, APIKey: testAPIKey, Model: "bound-model", TimeoutSec: 2})
		var classified *Error
		if client != nil || !errors.As(err, &classified) || classified.Code != CodeLocalVisionFailed || strings.Contains(fmt.Sprintf("%+v %#v", err, err), testAPIKey) {
			t.Fatal("constrained constructor bypassed local validation or leaked key")
		}
	}
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		respondWithContent(t, w, `{"events":[]}`)
	}))
	defer target.Close()
	var redirectCalls atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectCalls.Add(1)
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	t.Setenv("HTTP_PROXY", target.URL)
	t.Setenv("HTTPS_PROXY", target.URL)
	t.Setenv("ALL_PROXY", target.URL)
	client, err := NewConstrainedLocalVisionClient(LocalVisionConfig{BaseURL: redirect.URL, Model: "bound-model", TimeoutSec: 2, MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ScoreEvents(context.Background(), ContractCandidate())
	var classified *Error
	if !errors.As(err, &classified) || classified.StatusCode != http.StatusTemporaryRedirect || redirectCalls.Load() != 1 || targetCalls.Load() != 0 {
		t.Fatal("constrained constructor followed redirect or proxy")
	}
}

func TestEventDiagnosticsPreserveLegacyAndConstrainNilSlots(t *testing.T) {
	const secret = "raw-event-secret token=hidden-secret https://private.invalid/x W:/private/model.gguf data:image/jpeg;base64,c2VjcmV0"
	type eventCase struct {
		name        string
		category    EventCategory
		mutate      func(map[string]any)
		raw         string
		scoreField  ScoreField
		scoreReason ScoreReason
	}
	cases := []eventCase{
		{name: "null", category: EventObject, raw: `null`},
		{name: "array", category: EventObject, raw: `[]`},
		{name: "scalar", category: EventObject, raw: `"raw-event-secret"`},
		{name: "decode", category: EventDecode, mutate: func(e map[string]any) { e["highlight_score"] = secret }},
		{name: "multiple-scores", category: EventScore, scoreField: ScoreFieldHighlight, scoreReason: ScoreReasonNull, mutate: func(e map[string]any) {
			e["highlight_score"] = nil
			delete(e, "conflict_score")
			e["hook_score"] = 1.0123456789
		}},
		{name: "unknown-score", category: EventScore, scoreField: ScoreFieldHook, scoreReason: ScoreReasonMissing, mutate: func(e map[string]any) {
			delete(e, "hook_score")
			e[secret+"_score"] = -0.123456789
		}},
		{name: "non-finite-json", category: EventDecode, raw: strings.Replace(mustJSON(t, validEventMap()), `"highlight_score":0.95`, `"highlight_score":1e999`, 1)},
		{name: "title", category: EventTitle, mutate: func(e map[string]any) { e["title"] = " " }},
		{name: "missing-title", category: EventTitle, mutate: func(e map[string]any) { delete(e, "title") }},
		{name: "reason", category: EventReason, mutate: func(e map[string]any) { e["reason"] = "\n" }},
		{name: "null-reason", category: EventReason, mutate: func(e map[string]any) { e["reason"] = nil }},
		{name: "tags-null", category: EventTags, mutate: func(e map[string]any) { e["tags"] = nil }},
		{name: "tags-blank", category: EventTags, mutate: func(e map[string]any) { e["tags"] = []string{secret, " "} }},
		{name: "bool", category: EventBool, mutate: func(e map[string]any) { delete(e, "include_in_compilation") }},
		{name: "bool-null", category: EventBool, mutate: func(e map[string]any) { e["include_in_compilation"] = nil }},
		{name: "seconds-pair", category: EventRecommendedPair, mutate: func(e map[string]any) { e["recommended_start_sec"] = 1.0 }},
		{name: "seconds-negative", category: EventRecommendedRange, mutate: func(e map[string]any) { e["recommended_start_sec"], e["recommended_end_sec"] = -1.0, 2.0 }},
		{name: "seconds-reverse", category: EventRecommendedRange, mutate: func(e map[string]any) { e["recommended_start_sec"], e["recommended_end_sec"] = 2.0, 1.0 }},
	}
	for _, field := range []ScoreField{ScoreFieldHighlight, ScoreFieldConflict, ScoreFieldEmotion, ScoreFieldReversal, ScoreFieldVisual, ScoreFieldHook, ScoreFieldCompleteness} {
		for _, mutation := range []struct {
			name   string
			reason ScoreReason
			value  any
		}{
			{"missing", ScoreReasonMissing, nil},
			{"null", ScoreReasonNull, nil},
			{"negative", ScoreReasonOutOfRange, -0.123456789},
			{"above-one", ScoreReasonOutOfRange, 1.0123456789},
		} {
			cases = append(cases, eventCase{
				name: string(field) + "/" + mutation.name, category: EventScore, scoreField: field, scoreReason: mutation.reason,
				mutate: func(e map[string]any) {
					if mutation.reason == ScoreReasonMissing {
						delete(e, string(field))
					} else {
						e[string(field)] = mutation.value
					}
				},
			})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := validEventMap()
			event["title"], event["reason"], event["tags"] = secret, secret, []string{secret}
			if tc.mutate != nil {
				tc.mutate(event)
			}
			raw := tc.raw
			if raw == "" {
				raw = mustJSON(t, event)
			}
			parsed, ok := parseRawEvent(json.RawMessage(raw))
			_, category := parseRawEventDiagnostic(json.RawMessage(raw))
			if ok || parsed != nil || category != tc.category {
				t.Fatal("event classification changed legacy rejection")
			}
			laterScore := validEventMap()
			laterScore["hook_score"] = nil
			contents := []string{`{"events":[` + mustJSON(t, validEventMap()) + `,` + raw + `,` + mustJSON(t, laterScore) + `,` + mustJSON(t, validEventMap()) + `]}`}
			if _, hasHighlight := event["highlight_score"]; tc.raw == "" && hasHighlight {
				contents = append(contents, raw)
			}
			for _, content := range contents {
				legacyEvents, err := parseEvents(content)
				if err != nil || len(legacyEvents) == 0 {
					t.Fatal("legacy parse no longer succeeds")
				}
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}, "finish_reason": "length"}}})
				}))
				defer server.Close()
				config := LocalVisionConfig{BaseURL: server.URL, APIKey: testAPIKey, Model: "bound-model", TimeoutSec: 2, MaxRetries: 1}
				legacy, err := NewLocalVisionClient(config)
				if err != nil {
					t.Fatal(err)
				}
				got, err := legacy.ScoreEvents(context.Background(), ContractCandidate())
				if err != nil || mustJSON(t, got) != mustJSON(t, legacyEvents) {
					t.Fatal("legacy client changed positional results")
				}
				constrained, err := NewConstrainedLocalVisionClient(config)
				if err != nil {
					t.Fatal(err)
				}
				got, err = constrained.ScoreEvents(context.Background(), ContractCandidate())
				var classified *Error
				wantInvalid, wantIndex := 2, 2
				if len(legacyEvents) == 1 {
					wantInvalid, wantIndex = 1, 1
					if legacyEvents[0] != nil {
						t.Fatal("legacy invalid event lost its nil slot")
					}
				} else if len(legacyEvents) != 4 || legacyEvents[0] == nil || legacyEvents[1] != nil || legacyEvents[2] != nil || legacyEvents[3] == nil {
					t.Fatal("legacy event positions changed")
				}
				if got != nil || !errors.As(err, &classified) || classified.Kind != ErrorKindProtocol || classified.EventCategory() != tc.category || classified.EventCount() != len(legacyEvents) || classified.InvalidEventCount() != wantInvalid {
					t.Fatal("constrained client lost first-invalid classification or counts")
				}
				if classified.FirstInvalidEventIndex() != wantIndex || classified.ScoreField() != tc.scoreField || classified.ScoreReason() != tc.scoreReason {
					t.Fatal("constrained client lost first-invalid position or score details")
				}
				if classified.ParseCategory() != "" || classified.FinishReason() != FinishLength || classified.ContentLength() != len(content) || classified.Attempts != 1 || calls.Load() != 2 || errors.Unwrap(err) != nil {
					t.Fatal("event failure changed parse metadata, retry behavior or cause")
				}
				if classified.Error() != "HIGHLIGHT_RESPONSE_INVALID (protocol): model content contains invalid events" || classified.Message() != "model content contains invalid events" || mustJSON(t, err) != `{"kind":"protocol","code":"HIGHLIGHT_RESPONSE_INVALID","attempts":1}` {
					t.Fatal("event diagnostic changed public error boundary")
				}
				formatted := fmt.Sprintf("%s %v %+v %#v %q %s", err, err, err, err, err, mustJSON(t, err))
				for _, forbidden := range []string{content, "raw-event-secret", "hidden-secret", "private.invalid", "W:/private", "c2VjcmV0", testAPIKey, "-0.123456789", "1.0123456789", "1e999"} {
					if strings.Contains(formatted, forbidden) {
						t.Fatal("event diagnostic retained sensitive content")
					}
				}
			}
		})
	}
	var absent *Error
	if absent.EventCategory() != "" || absent.EventCount() != 0 || absent.InvalidEventCount() != 0 || absent.FirstInvalidEventIndex() != 0 || absent.ScoreField() != "" || absent.ScoreReason() != "" {
		t.Fatal("nil diagnostic getters must be empty")
	}
	for _, raw := range []string{"", "{", `{} {}`} {
		_, category := parseRawEventDiagnostic(json.RawMessage(raw))
		want := EventDecode
		if raw == "" {
			want = EventObject
		}
		if category != want {
			t.Fatal("raw event syntax category changed")
		}
	}
}

func TestEventDiagnosticsResetAndFirstInvalidPosition(t *testing.T) {
	valid := validEventMap()
	bad := validEventMap()
	bad["visual_score"] = nil
	diagnostic := parseDiagnostic{finishReason: FinishStop, contentLength: 123}
	for _, tc := range []struct {
		name     string
		content  string
		index    int
		count    int
		invalid  int
		category EventCategory
		field    ScoreField
		reason   ScoreReason
		wantErr  bool
	}{
		{"first", mustJSON(t, map[string]any{"events": []any{bad, valid}}), 1, 2, 1, EventScore, ScoreFieldVisual, ScoreReasonNull, false},
		{"last", mustJSON(t, map[string]any{"events": []any{valid, valid, bad}}), 3, 3, 1, EventScore, ScoreFieldVisual, ScoreReasonNull, false},
		{"non-score-first", mustJSON(t, map[string]any{"events": []any{valid, nil, bad}}), 2, 3, 2, EventObject, "", "", false},
		{"valid", mustJSON(t, map[string]any{"events": []any{valid}}), 0, 1, 0, "", "", "", false},
		{"bad-again", mustJSON(t, bad), 1, 1, 1, EventScore, ScoreFieldVisual, ScoreReasonNull, false},
		{"empty", `{"events":[]}`, 0, 0, 0, "", "", "", false},
		{"bad-before-syntax", mustJSON(t, bad), 1, 1, 1, EventScore, ScoreFieldVisual, ScoreReasonNull, false},
		{"syntax", `{"events":[`, 0, 0, 0, "", "", "", true},
		{"bad-before-envelope", mustJSON(t, bad), 1, 1, 1, EventScore, ScoreFieldVisual, ScoreReasonNull, false},
		{"envelope", `{"events":null}`, 0, 0, 0, "", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := parseEventsDiagnostic(tc.content, &diagnostic)
			if (err != nil) != tc.wantErr || len(events) != tc.count {
				t.Fatal("parse result changed")
			}
			classified := &Error{parse: diagnostic}
			if classified.FirstInvalidEventIndex() != tc.index || classified.EventCount() != tc.count || classified.InvalidEventCount() != tc.invalid || classified.EventCategory() != tc.category || classified.ScoreField() != tc.field || classified.ScoreReason() != tc.reason {
				t.Fatal("event diagnostic was not reset or first-invalid metadata changed")
			}
			if classified.FinishReason() != FinishStop || classified.ContentLength() != 123 {
				t.Fatal("event reset changed envelope metadata")
			}
			if err != nil && errors.Unwrap(err) != nil {
				t.Fatal("syntax failure retained decoder cause")
			}
		})
	}
	for _, tc := range []struct {
		name  string
		value float64
		valid bool
	}{
		{"zero", 0, true},
		{"one", 1, true},
		{"negative", -0.123456789, false},
		{"above-one", 1.0123456789, false},
		{"nan", math.NaN(), false},
		{"positive-infinity", math.Inf(1), false},
		{"negative-infinity", math.Inf(-1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if validScore(tc.value) != tc.valid {
				t.Fatal("score must remain finite and within [0,1]")
			}
		})
	}
}

func TestConstrainedEventDiagnosticsPreserveValidLegacyResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "normal"},
		{name: "zero-false-empty", mutate: func(e map[string]any) {
			for _, key := range []string{"highlight_score", "conflict_score", "emotion_score", "reversal_score", "visual_score", "hook_score", "completeness_score"} {
				e[key] = 0.0
			}
			e["include_in_compilation"], e["tags"] = false, []string{}
		}},
		{name: "one", mutate: func(e map[string]any) {
			for _, key := range []string{"highlight_score", "conflict_score", "emotion_score", "reversal_score", "visual_score", "hook_score", "completeness_score"} {
				e[key] = 1.0
			}
		}},
		{name: "unknown-fields", mutate: func(e map[string]any) { e["future_field"] = "ignored" }},
		{name: "id-pair-runtime-only", mutate: func(e map[string]any) { e["end_unit_id"] = nil }},
		{name: "visual", mutate: func(e map[string]any) {
			e["start_unit_id"], e["end_unit_id"] = nil, nil
			e["recommended_start_sec"], e["recommended_end_sec"] = 1.0, 2.0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := validEventMap()
			if tc.mutate != nil {
				tc.mutate(event)
			}
			for _, content := range []string{mustJSON(t, event), mustJSON(t, map[string]any{"events": []any{event}}), `{"events":[]}`} {
				want, err := parseEvents(content)
				if err != nil {
					t.Fatal(err)
				}
				var diagnostic parseDiagnostic
				parsed, err := parseEventsDiagnostic(content, &diagnostic)
				classified := &Error{parse: diagnostic}
				if err != nil || mustJSON(t, parsed) != mustJSON(t, want) || classified.EventCount() != len(want) || classified.InvalidEventCount() != 0 || classified.EventCategory() != "" || classified.FirstInvalidEventIndex() != 0 || classified.ScoreField() != "" || classified.ScoreReason() != "" {
					t.Fatal("valid events acquired invalid-event diagnostics")
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { respondWithContent(t, w, content) }))
				defer server.Close()
				client, err := NewConstrainedLocalVisionClient(LocalVisionConfig{BaseURL: server.URL, Model: "bound-model", TimeoutSec: 2})
				if err != nil {
					t.Fatal(err)
				}
				got, err := client.ScoreEvents(context.Background(), ContractCandidate())
				if err != nil || got == nil || mustJSON(t, got) != mustJSON(t, want) {
					t.Fatal("constrained client changed valid legacy result")
				}
			}
		})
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
