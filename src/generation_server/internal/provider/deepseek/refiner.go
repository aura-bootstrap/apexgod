// Package deepseek implements bounded DeepSeek chat-completion text refinement.
package deepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"fengshen-slicer/generation_server/contracts"
)

const (
	maxResponseBytes    = 1 << 20
	defaultMaxAttempts  = 3
	defaultRetryBackoff = 100 * time.Millisecond
)

const systemInstruction = "你是视频生成提示词改写器。只改写用户给出的画面需求和人物台词，保留原意，不添加运镜要求。只返回一个 JSON 对象，且只能包含 refined_visual 与 refined_dialogue 两个字符串字段；两个值都必须非空，不要返回 Markdown 或任何额外文字。"

type SecretResolver interface {
	Resolve(context.Context, string) (string, error)
}

type Config struct {
	Execution      contracts.ProviderExecutionConfig
	SecretResolver SecretResolver
	HTTPClient     *http.Client
	MaxAttempts    int
	RetryBackoff   time.Duration
}

type Refiner struct {
	endpoint     *url.URL
	secretARN    string
	resolver     SecretResolver
	client       *http.Client
	maxAttempts  int
	retryBackoff time.Duration
}

type chatRequest struct {
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	ResponseFormat responseFormat `json:"response_format"`
	Stream         bool           `json:"stream"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type string `json:"type"`
}

type refinementInput struct {
	VisualRequirement string `json:"visual_requirement"`
	DialogueText      string `json:"dialogue_text"`
}

type refinedContent struct {
	RefinedVisual   string `json:"refined_visual"`
	RefinedDialogue string `json:"refined_dialogue"`
}

type chatResponse struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
}

type chatChoice struct {
	Message chatMessage `json:"message"`
}

func New(config Config) (*Refiner, error) {
	if err := config.Execution.ValidateForModel(contracts.DeepSeekModel); err != nil {
		return nil, errors.New("DeepSeek execution configuration is invalid")
	}
	if config.SecretResolver == nil {
		return nil, errors.New("DeepSeek secret resolver is required")
	}
	endpoint, err := url.Parse(config.Execution.URL)
	if err != nil {
		return nil, errors.New("DeepSeek endpoint is invalid")
	}
	client := http.Client{Timeout: 60 * time.Second}
	if config.HTTPClient != nil {
		client = *config.HTTPClient
		if client.Timeout == 0 {
			client.Timeout = 60 * time.Second
		}
	}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	if config.MaxAttempts == 0 {
		config.MaxAttempts = defaultMaxAttempts
	}
	if config.MaxAttempts < 1 || config.MaxAttempts > 5 {
		return nil, errors.New("DeepSeek attempt limit is invalid")
	}
	if config.RetryBackoff == 0 {
		config.RetryBackoff = defaultRetryBackoff
	}
	if config.RetryBackoff < 0 || config.RetryBackoff > time.Second {
		return nil, errors.New("DeepSeek retry backoff is invalid")
	}
	return &Refiner{
		endpoint: endpoint, secretARN: config.Execution.SecretARN, resolver: config.SecretResolver,
		client: &client, maxAttempts: config.MaxAttempts, retryBackoff: config.RetryBackoff,
	}, nil
}

func (r *Refiner) Refine(ctx context.Context, request contracts.RefineRequest) (contracts.RefineResult, error) {
	if err := request.Validate(); err != nil {
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "text refinement input is invalid"}
	}
	input, err := json.Marshal(refinementInput{
		VisualRequirement: request.VisualRequirement, DialogueText: request.DialogueText,
	})
	if err != nil {
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "could not encode text refinement input"}
	}
	payload, err := json.Marshal(chatRequest{
		Model: contracts.DeepSeekModel,
		Messages: []chatMessage{
			{Role: "system", Content: systemInstruction},
			{Role: "user", Content: string(input)},
		},
		ResponseFormat: responseFormat{Type: "json_object"}, Stream: false,
	})
	if err != nil {
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "could not encode text refinement request"}
	}
	for attempt := 0; attempt < r.maxAttempts; attempt++ {
		result, err := r.refineOnce(ctx, payload)
		if err == nil {
			return result, nil
		}
		normalized := contracts.NormalizeError(err)
		if !normalized.Retryable || attempt+1 == r.maxAttempts {
			return contracts.RefineResult{}, normalized
		}
		if err := waitForRetry(ctx, r.retryBackoff<<attempt); err != nil {
			return contracts.RefineResult{}, transportError(err)
		}
	}
	return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeInternal, Message: "text refinement did not produce a result"}
}

func (r *Refiner) refineOnce(ctx context.Context, payload []byte) (contracts.RefineResult, error) {
	token, err := r.resolver.Resolve(ctx, r.secretARN)
	if err != nil {
		if ctx.Err() != nil {
			return contracts.RefineResult{}, transportError(ctx.Err())
		}
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "upstream credential is unavailable", Retryable: true}
	}
	if !validToken(token) {
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "upstream credential is invalid"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "could not construct upstream request"}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := r.client.Do(request)
	if err != nil {
		return contracts.RefineResult{}, transportError(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 32<<10))
		return contracts.RefineResult{}, statusError(response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return contracts.RefineResult{}, transportError(err)
	}
	if len(data) > maxResponseBytes || !utf8.Valid(data) {
		return contracts.RefineResult{}, invalidUpstreamResponse()
	}
	var decoded chatResponse
	if err := decodeOneJSON(data, &decoded, false); err != nil {
		return contracts.RefineResult{}, invalidUpstreamResponse()
	}
	if decoded.Model != "" && decoded.Model != contracts.DeepSeekModel || len(decoded.Choices) != 1 {
		return contracts.RefineResult{}, invalidUpstreamResponse()
	}
	content := decoded.Choices[0].Message.Content
	if !utf8.ValidString(content) {
		return contracts.RefineResult{}, invalidUpstreamResponse()
	}
	var refined refinedContent
	if err := decodeOneJSON([]byte(content), &refined, true); err != nil {
		return contracts.RefineResult{}, invalidUpstreamResponse()
	}
	result := contracts.RefineResult{
		RefinedVisual: refined.RefinedVisual, RefinedDialogue: refined.RefinedDialogue,
		UpstreamRequestID: decoded.ID,
	}
	if err := result.Validate(); err != nil || containsToken(token, result) {
		return contracts.RefineResult{}, invalidUpstreamResponse()
	}
	return result, nil
}

func containsToken(token string, result contracts.RefineResult) bool {
	return token != "" && (strings.Contains(result.RefinedVisual, token) ||
		strings.Contains(result.RefinedDialogue, token) || strings.Contains(result.UpstreamRequestID, token))
}

func invalidUpstreamResponse() *contracts.Error {
	return &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream text refinement response was invalid"}
}

func transportError(cause error) *contracts.Error {
	if errors.Is(cause, context.Canceled) {
		return &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "text refinement was canceled", Cause: cause}
	}
	code := contracts.CodeProviderUnavailable
	message := "upstream text refinement transport failed"
	if errors.Is(cause, context.DeadlineExceeded) {
		code = contracts.CodeTimeout
		message = "upstream text refinement timed out"
	}
	return &contracts.Error{Code: code, Message: message, Retryable: true, Cause: cause}
}

func statusError(status int) *contracts.Error {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "upstream rejected the text refinement request"}
	case http.StatusUnauthorized:
		return &contracts.Error{Code: contracts.CodeUnauthorized, Message: "upstream authentication failed"}
	case http.StatusForbidden:
		return &contracts.Error{Code: contracts.CodeForbidden, Message: "upstream rejected authorization"}
	case http.StatusPaymentRequired:
		return &contracts.Error{Code: contracts.CodeQuotaExceeded, Message: "upstream balance or quota is exhausted"}
	case http.StatusNotFound:
		return &contracts.Error{Code: contracts.CodeNotFound, Message: "upstream text refinement endpoint was not found"}
	case http.StatusConflict:
		return &contracts.Error{Code: contracts.CodeConflict, Message: "upstream text refinement request conflicts with upstream state"}
	case http.StatusTooManyRequests:
		return &contracts.Error{Code: contracts.CodeRateLimited, Message: "upstream rate limit was reached", Retryable: true}
	case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "upstream is temporarily unavailable", Retryable: true}
	default:
		return &contracts.Error{Code: contracts.CodeProviderFailure, Message: fmt.Sprintf("upstream returned HTTP %d", status)}
	}
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func decodeOneJSON(data []byte, target any, disallowUnknown bool) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if disallowUnknown {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("response contains trailing JSON")
	}
	return nil
}

var _ contracts.TextRefiner = (*Refiner)(nil)
