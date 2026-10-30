package testsupport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

const (
	DeepSeekSecretARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:v3-deepseek-test"
	MiniMaxSecretARN  = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:v3-minimax-test"
)

type SecretStore struct {
	mu        sync.Mutex
	values    map[string]string
	versions  map[string]int
	getErrors map[string]error
}

func NewSecretStore() *SecretStore {
	return &SecretStore{values: make(map[string]string), versions: make(map[string]int), getErrors: make(map[string]error)}
}

func (s *SecretStore) PutSecretValue(_ context.Context, input *secretsmanager.PutSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error) {
	if input == nil || input.SecretId == nil || input.SecretString == nil {
		return nil, fmt.Errorf("secret id and value are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	arn := *input.SecretId
	s.versions[arn]++
	s.values[arn] = *input.SecretString
	version := fmt.Sprintf("version-%d", s.versions[arn])
	return &secretsmanager.PutSecretValueOutput{ARN: aws.String(arn), VersionId: aws.String(version)}, nil
}

func (s *SecretStore) GetSecretValue(_ context.Context, input *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	if input == nil || input.SecretId == nil {
		return nil, fmt.Errorf("secret id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.getErrors[*input.SecretId]; err != nil {
		return nil, err
	}
	value, ok := s.values[*input.SecretId]
	if !ok {
		return nil, fmt.Errorf("secret not found")
	}
	return &secretsmanager.GetSecretValueOutput{ARN: input.SecretId, SecretString: aws.String(value)}, nil
}

func (s *SecretStore) SetGetError(arn string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.getErrors, arn)
		return
	}
	s.getErrors[arn] = err
}

type HTTPResponse struct {
	Path string
	Body []byte
}

type Harness struct {
	Server  *core.Server
	Secrets *SecretStore
	HTTP    *httptest.Server
	Token   string

	mu        sync.Mutex
	responses []HTTPResponse
}

func New(t *testing.T) *Harness {
	t.Helper()
	server := testutil.NewServer(t)
	secrets := NewSecretStore()
	server.ConfigureProviderSecrets(secrets, DeepSeekSecretARN, MiniMaxSecretARN)
	testutil.SeedUser(t, server, "root", "test-root-password", core.RoleRoot)
	harness := &Harness{Server: server, Secrets: secrets, Token: testutil.LoginToken(t, server, "root", "test-root-password")}
	harness.HTTP = httptest.NewServer(http.HandlerFunc(harness.serveHTTP))
	t.Cleanup(harness.HTTP.Close)
	return harness
}

func (h *Harness) serveHTTP(response http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(request.Body, 2<<20))
	ip, _, _ := net.SplitHostPort(request.RemoteAddr)
	path := request.URL.Path
	if request.URL.RawQuery != "" {
		path += "?" + request.URL.RawQuery
	}
	result := h.Server.HandleRequest(request.Context(), core.Request{
		Method: request.Method, Path: path, Body: body, SourceIP: ip, AuthHeader: request.Header.Get("Authorization"),
	})
	payload, _ := json.Marshal(result)
	h.mu.Lock()
	h.responses = append(h.responses, HTTPResponse{Path: path, Body: append([]byte(nil), payload...)})
	h.mu.Unlock()
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	if !result.OK {
		response.WriteHeader(statusForCode(result.Code))
	}
	_, _ = response.Write(append(payload, '\n'))
}

func (h *Harness) Responses() []HTTPResponse {
	h.mu.Lock()
	defer h.mu.Unlock()
	responses := make([]HTTPResponse, len(h.responses))
	for index, response := range h.responses {
		response.Body = append([]byte(nil), response.Body...)
		responses[index] = response
	}
	return responses
}

func statusForCode(code string) int {
	switch code {
	case core.CodeUnauthorized:
		return http.StatusUnauthorized
	case core.CodeForbidden:
		return http.StatusForbidden
	case core.CodeConflict:
		return http.StatusConflict
	case core.CodeRateLimited:
		return http.StatusTooManyRequests
	case core.CodeServerBusy:
		return http.StatusServiceUnavailable
	case core.CodeBadRequest, core.CodeTaskInfoInvalid, core.CodeReplay, core.CodeTSSkew:
		return http.StatusBadRequest
	default:
		return http.StatusForbidden
	}
}

func (h *Harness) Admin(t *testing.T, method, path string, body any) core.Resp {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, h.HTTP.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+h.Token)
	request.Header.Set("Content-Type", "application/json")
	response, err := h.HTTP.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result core.Resp
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if !result.OK {
		t.Fatalf("admin %s %s failed: code=%s message=%s", method, path, result.Code, result.Message)
	}
	return result
}

func (h *Harness) ConfigureV3(t *testing.T, deepSeekURL, miniMaxURL, deepSeekKey, miniMaxKey string) {
	t.Helper()
	payload := map[string]any{
		"contract_version": 2,
		"server": map[string]any{
			"templates": []any{map[string]any{
				"id": "portrait-template", "version": 7, "name": "正脸模板",
				"visual_requirement": "原始画面需求", "camera_requirement": "原始运镜需求", "dialogue_text": "原始人物台词",
			}},
			"poll_interval_seconds": 1,
		},
	}
	h.Admin(t, http.MethodPut, "/admin/params?track=v3", map[string]any{"payload": payload, "base_version": 0})
	system := map[string]any{"server": map[string]any{
		"deepseek": map[string]any{"url": deepSeekURL, "model": "deepseek-v4.1-flash"},
		"minimax":  map[string]any{"url": miniMaxURL, "model": "MiniMax-H3"},
	}}
	h.Admin(t, http.MethodPut, "/admin/params/system?track=v3", map[string]any{"payload": system})
	h.Admin(t, http.MethodPut, "/admin/params/provider-key?track=v3", map[string]any{"provider": "deepseek", "key": deepSeekKey})
	h.Admin(t, http.MethodPut, "/admin/params/provider-key?track=v3", map[string]any{"provider": "minimax", "key": miniMaxKey})
}

func (h *Harness) GenerateCard(t *testing.T) string {
	t.Helper()
	result := h.Admin(t, http.MethodPost, "/admin/cards/generate", map[string]any{"count": 1, "valid_days": 30})
	card := strings.TrimSpace(result.Message)
	if card == "" || strings.Contains(card, "\n") {
		t.Fatalf("generated card is invalid: %q", card)
	}
	return card
}

func (h *Harness) InvokeGenerationAuth(_ context.Context, payload []byte) ([]byte, error) {
	var request core.GenerationAuthRequest
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return nil, err
	}
	response := h.Server.AuthorizeGeneration(context.Background(), request)
	return json.Marshal(response)
}
