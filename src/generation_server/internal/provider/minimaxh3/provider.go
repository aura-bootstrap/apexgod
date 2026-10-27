// Package minimaxh3 implements the documented MiniMax-H3 asynchronous video API.
package minimaxh3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"fengshen-slicer/generation_server/contracts"
)

const (
	Name                    = "minimax-h3"
	modelID                 = "MiniMax-H3"
	defaultEndpoint         = "https://api.minimax.cn"
	maxResponseBytes        = 1 << 20
	defaultMaxArtifactBytes = int64(1 << 30)
)

type TokenSource interface {
	Token(context.Context) (string, error)
}

type Config struct {
	Endpoint           string
	TokenSource        TokenSource
	HTTPClient         *http.Client
	ArtifactHTTPClient *http.Client
	MaxArtifactBytes   int64
}

type Provider struct {
	endpoint         *url.URL
	tokenSource      TokenSource
	client           *http.Client
	artifactClient   *http.Client
	maxArtifactBytes int64
	tokenMu          sync.Mutex
	token            string
}

type operation int

const (
	operationSubmit operation = iota
	operationStatus
	operationCancel
)

type generationInput struct {
	Prompt          string `json:"prompt"`
	Resolution      string `json:"resolution"`
	DurationSeconds int    `json:"duration_seconds"`
	Ratio           string `json:"ratio"`
}

type createRequest struct {
	Model         string        `json:"model"`
	Content       []contentItem `json:"content"`
	Resolution    string        `json:"resolution"`
	Duration      int           `json:"duration"`
	Ratio         string        `json:"ratio"`
	AIGCWatermark bool          `json:"aigc_watermark"`
}

type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type createResponse struct {
	TaskID string `json:"task_id"`
}

type taskResponse struct {
	Task upstreamTask `json:"task"`
}

type upstreamTask struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Status  string `json:"status"`
	Content struct {
		URL string `json:"url"`
	} `json:"content"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Usage    *upstreamUsage `json:"usage"`
	TaskType string         `json:"task_type"`
	Modality string         `json:"modality"`
}

type upstreamUsage struct {
	TotalSeconds      int64 `json:"total_seconds"`
	InputSeconds      int64 `json:"input_seconds"`
	OutputSeconds     int64 `json:"output_seconds"`
	InputImageCount   int64 `json:"input_image_count"`
	InputAudioSeconds int64 `json:"input_audio_seconds"`
	TotalTokens       int64 `json:"total_tokens"`
	PromptTokens      int64 `json:"prompt_tokens"`
	CompletionTokens  int64 `json:"completion_tokens"`
}

type deleteResponse struct {
	TaskID string `json:"task_id"`
	Action string `json:"action"`
	Status string `json:"status"`
}

func New(config Config) (*Provider, error) {
	if config.TokenSource == nil {
		return nil, errors.New("MiniMax token source is required")
	}
	if config.Endpoint == "" {
		config.Endpoint = defaultEndpoint
	}
	endpoint, err := url.Parse(config.Endpoint)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, errors.New("MiniMax endpoint is invalid")
	}
	if endpoint.Scheme != "https" && !isLoopbackHTTP(endpoint) {
		return nil, errors.New("MiniMax endpoint must use HTTPS")
	}
	if endpoint.Path != "" && endpoint.Path != "/" {
		return nil, errors.New("MiniMax endpoint must not contain a path")
	}
	if config.MaxArtifactBytes == 0 {
		config.MaxArtifactBytes = defaultMaxArtifactBytes
	}
	if config.MaxArtifactBytes < 1 || config.MaxArtifactBytes > 1<<40 {
		return nil, errors.New("MiniMax artifact byte limit is invalid")
	}
	client := http.Client{Timeout: 30 * time.Second}
	if config.HTTPClient != nil {
		client = *config.HTTPClient
		if client.Timeout == 0 {
			client.Timeout = 30 * time.Second
		}
	}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	artifactClient := http.Client{Timeout: 4 * time.Minute}
	if config.ArtifactHTTPClient != nil {
		artifactClient = *config.ArtifactHTTPClient
		if artifactClient.Timeout == 0 {
			artifactClient.Timeout = 4 * time.Minute
		}
	}
	artifactClient.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("%w: redirect limit reached", errArtifactRedirect)
		}
		if err := validateArtifactURL(request.URL); err != nil {
			return fmt.Errorf("%w: %v", errArtifactRedirect, err)
		}
		return nil
	}
	return &Provider{
		endpoint: endpoint, tokenSource: config.TokenSource, client: &client,
		artifactClient: &artifactClient, maxArtifactBytes: config.MaxArtifactBytes,
	}, nil
}

func isLoopbackHTTP(endpoint *url.URL) bool {
	if endpoint.Scheme != "http" {
		return false
	}
	if strings.EqualFold(endpoint.Hostname(), "localhost") {
		return true
	}
	ip := net.ParseIP(endpoint.Hostname())
	return ip != nil && ip.IsLoopback()
}

func (p *Provider) Descriptor(context.Context) (contracts.ProviderDescriptor, error) {
	return contracts.ProviderDescriptor{
		Name: Name, Capabilities: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxInputBytes: 64 << 20, MaxMaterials: 0, SupportsCancel: true,
	}, nil
}

func (p *Provider) Submit(ctx context.Context, request contracts.SubmitRequest) (contracts.SubmitResult, error) {
	input, err := decodeGenerationInput(request)
	if err != nil {
		return contracts.SubmitResult{}, err
	}
	payload, err := json.Marshal(createRequest{
		Model: modelID, Content: []contentItem{{Type: "text", Text: input.Prompt}},
		Resolution: input.Resolution, Duration: input.DurationSeconds, Ratio: input.Ratio,
	})
	if err != nil {
		return contracts.SubmitResult{}, preSubmitError(contracts.CodeInvalidRequest, "could not encode generation input", false)
	}
	body, err := p.call(ctx, operationSubmit, http.MethodPost, "/v2/video_generation", payload)
	if err != nil {
		return contracts.SubmitResult{}, err
	}
	var response createResponse
	if err := decodeOneJSON(body, &response); err != nil || !contracts.ValidIdentifier(response.TaskID) || p.containsUpstreamToken(response.TaskID) {
		return contracts.SubmitResult{}, &contracts.Error{
			Code: contracts.CodeSubmitUnknown, Message: "upstream create response was invalid",
			Retryable: true, SubmissionUnknown: true,
		}
	}
	return contracts.SubmitResult{Outcome: contracts.SubmitPending, ProviderRef: response.TaskID}, nil
}

func decodeGenerationInput(request contracts.SubmitRequest) (generationInput, error) {
	var input generationInput
	invalid := func(message string) (generationInput, error) {
		return generationInput{}, preSubmitError(contracts.CodeInvalidRequest, message, false)
	}
	if request.JobID == "" || request.IdempotencyKey == "" || request.Policy.Provider != Name {
		return invalid("job, idempotency key and MiniMax policy are required")
	}
	if len(request.Materials) != 0 {
		return invalid("MiniMax-H3 text-to-video does not accept materials")
	}
	if !utf8.Valid(request.Input) {
		return invalid("generation input must be valid UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(request.Input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return invalid("generation input does not match the V3 video schema")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return invalid("generation input must contain one JSON value")
	}
	if !utf8.ValidString(input.Prompt) || strings.TrimSpace(input.Prompt) == "" || utf8.RuneCountInString(input.Prompt) > 7000 {
		return invalid("prompt must contain 1 through 7000 characters")
	}
	if input.Resolution != "768P" && input.Resolution != "2K" {
		return invalid("resolution must be 768P or 2K")
	}
	if input.DurationSeconds < 4 || input.DurationSeconds > 15 {
		return invalid("duration_seconds must be from 4 through 15")
	}
	switch input.Ratio {
	case "21:9", "16:9", "4:3", "1:1", "3:4", "9:16":
	default:
		return invalid("ratio is not supported for text-to-video")
	}
	return input, nil
}

func (p *Provider) Status(ctx context.Context, providerRef string) (contracts.StatusResult, error) {
	task, err := p.queryTask(ctx, providerRef)
	if err != nil {
		return contracts.StatusResult{}, err
	}
	result, err := normalizeTask(task)
	if err != nil {
		return contracts.StatusResult{}, err
	}
	if result.Outcome != contracts.StatusSucceeded {
		return result, nil
	}
	artifact, err := p.downloadArtifact(ctx, task)
	if err != nil {
		return contracts.StatusResult{}, err
	}
	result.Artifacts = []contracts.ArtifactSource{artifact}
	return result, nil
}

func (p *Provider) queryTask(ctx context.Context, providerRef string) (upstreamTask, error) {
	if !contracts.ValidIdentifier(providerRef) {
		return upstreamTask{}, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "upstream task reference is invalid"}
	}
	body, err := p.call(ctx, operationStatus, http.MethodGet, "/v2/query/video_generation/"+url.PathEscape(providerRef), nil)
	if err != nil {
		return upstreamTask{}, err
	}
	var response taskResponse
	if err := decodeOneJSON(body, &response); err != nil {
		return upstreamTask{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream query response was invalid", Retryable: true}
	}
	task := response.Task
	if task.ID != providerRef || (task.Model != "" && task.Model != modelID) {
		return upstreamTask{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream query returned a different task", Retryable: true}
	}
	return task, nil
}

func normalizeTask(task upstreamTask) (contracts.StatusResult, error) {
	usage, err := normalizeUsage(task.Usage)
	if err != nil {
		return contracts.StatusResult{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream usage was invalid", Retryable: true}
	}
	result := contracts.StatusResult{Usage: usage}
	switch task.Status {
	case "queued", "running":
		result.Outcome = contracts.StatusPending
	case "succeeded":
		if task.TaskType != "generation" || task.Modality != "video" || task.Content.URL == "" {
			return contracts.StatusResult{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "succeeded task has no video artifact", Retryable: true}
		}
		result.Outcome = contracts.StatusSucceeded
	case "failed":
		result.Outcome = contracts.StatusFailed
		result.Error = &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream video generation failed"}
	case "cancelled":
		result.Outcome = contracts.StatusCancelled
	default:
		return contracts.StatusResult{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream task status is unknown", Retryable: true}
	}
	return result, nil
}

func normalizeUsage(usage *upstreamUsage) (*contracts.ProviderUsage, error) {
	if usage == nil {
		return nil, nil
	}
	values := []int64{
		usage.TotalSeconds, usage.InputSeconds, usage.OutputSeconds, usage.InputImageCount,
		usage.InputAudioSeconds, usage.TotalTokens, usage.PromptTokens, usage.CompletionTokens,
	}
	for _, value := range values {
		if value < 0 {
			return nil, errors.New("negative upstream usage")
		}
	}
	return &contracts.ProviderUsage{
		TotalSeconds: usage.TotalSeconds, InputSeconds: usage.InputSeconds,
		OutputSeconds: usage.OutputSeconds, InputImageCount: usage.InputImageCount,
		InputAudioSeconds: usage.InputAudioSeconds, TotalTokens: usage.TotalTokens,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
	}, nil
}

func (p *Provider) Cancel(ctx context.Context, providerRef string) (contracts.CancelResult, error) {
	if !contracts.ValidIdentifier(providerRef) {
		return contracts.CancelResult{}, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "upstream task reference is invalid"}
	}
	task, err := p.queryTask(ctx, providerRef)
	if err != nil {
		return contracts.CancelResult{}, err
	}
	if task.Status != "queued" {
		return cancellationState(task)
	}
	body, err := p.call(ctx, operationCancel, http.MethodDelete, "/v2/video_generation/"+url.PathEscape(providerRef), nil)
	if err != nil {
		normalized := contracts.NormalizeError(err)
		if normalized.Code != contracts.CodeInvalidRequest && normalized.Code != contracts.CodeConflict && normalized.Code != contracts.CodeNotFound {
			return contracts.CancelResult{}, err
		}
		task, queryErr := p.queryTask(ctx, providerRef)
		if queryErr != nil {
			return contracts.CancelResult{}, queryErr
		}
		return cancellationState(task)
	}
	var response deleteResponse
	if err := decodeOneJSON(body, &response); err != nil || response.TaskID != providerRef || p.containsUpstreamToken(response.TaskID) {
		return contracts.CancelResult{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream cancel response was invalid", Retryable: true}
	}
	if response.Action == "deleted" && response.Status == "deleted" {
		return contracts.CancelResult{Supported: false}, nil
	}
	if response.Action != "cancelled" || response.Status != "cancelled" {
		return contracts.CancelResult{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream cancel response was inconsistent", Retryable: true}
	}
	return contracts.CancelResult{Supported: true, Cancelled: true}, nil
}

func cancellationState(task upstreamTask) (contracts.CancelResult, error) {
	switch task.Status {
	case "queued":
		return contracts.CancelResult{}, &contracts.Error{Code: contracts.CodeConflict, Message: "upstream cancellation was rejected", Retryable: true}
	case "running", "succeeded", "failed":
		return contracts.CancelResult{Supported: false}, nil
	case "cancelled":
		return contracts.CancelResult{Supported: true, Cancelled: true}, nil
	default:
		return contracts.CancelResult{}, &contracts.Error{Code: contracts.CodeConflict, Message: "upstream task state is unknown", Retryable: true}
	}
}

func (p *Provider) call(ctx context.Context, op operation, method, path string, payload []byte) ([]byte, error) {
	token, err := p.upstreamToken(ctx)
	if err != nil {
		if op == operationSubmit {
			return nil, preSubmitError(contracts.CodeProviderUnavailable, "upstream credential is unavailable", true)
		}
		return nil, &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "upstream credential is unavailable", Retryable: true}
	}
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	endpoint := *p.endpoint
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/") + path
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		if op == operationSubmit {
			return nil, preSubmitError(contracts.CodeInvalidRequest, "could not construct upstream request", false)
		}
		return nil, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "could not construct upstream request"}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := p.client.Do(request)
	if err != nil {
		return nil, transportError(op, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 32<<10))
		return nil, statusError(op, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		if op == operationSubmit {
			return nil, &contracts.Error{Code: contracts.CodeSubmitUnknown, Message: "upstream create response could not be read", Retryable: true, SubmissionUnknown: true}
		}
		return nil, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream response could not be read", Retryable: true}
	}
	return data, nil
}

func (p *Provider) containsUpstreamToken(value string) bool {
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	return p.token != "" && strings.Contains(value, p.token)
}

func (p *Provider) upstreamToken(ctx context.Context) (string, error) {
	p.tokenMu.Lock()
	defer p.tokenMu.Unlock()
	if p.token != "" {
		return p.token, nil
	}
	token, err := p.tokenSource.Token(ctx)
	if err != nil || !validToken(token) {
		return "", errors.New("invalid upstream credential")
	}
	p.token = token
	return token, nil
}

func validToken(token string) bool {
	if token == "" || len(token) > 16<<10 || strings.TrimSpace(token) != token {
		return false
	}
	for _, r := range token {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

func preSubmitError(code contracts.ErrorCode, message string, retryable bool) *contracts.Error {
	return &contracts.Error{Code: code, Message: message, Retryable: retryable, NotSubmitted: true}
}

func transportError(op operation, cause error) *contracts.Error {
	code := contracts.CodeProviderUnavailable
	if errors.Is(cause, context.DeadlineExceeded) {
		code = contracts.CodeTimeout
	}
	if op == operationSubmit {
		return &contracts.Error{Code: code, Message: "upstream create outcome is unknown", Retryable: true, SubmissionUnknown: true, Cause: cause}
	}
	return &contracts.Error{Code: code, Message: "upstream transport failed", Retryable: true, Cause: cause}
}

func statusError(op operation, status int) *contracts.Error {
	var result *contracts.Error
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		result = &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "upstream rejected the request"}
	case http.StatusUnauthorized:
		result = &contracts.Error{Code: contracts.CodeUnauthorized, Message: "upstream authentication failed"}
	case http.StatusForbidden:
		result = &contracts.Error{Code: contracts.CodeForbidden, Message: "upstream rejected authorization"}
	case http.StatusPaymentRequired:
		result = &contracts.Error{Code: contracts.CodeQuotaExceeded, Message: "upstream balance or quota is exhausted"}
	case http.StatusNotFound:
		result = &contracts.Error{Code: contracts.CodeNotFound, Message: "upstream task was not found"}
	case http.StatusConflict:
		result = &contracts.Error{Code: contracts.CodeConflict, Message: "upstream task state conflicts with the operation"}
	case http.StatusTooManyRequests:
		result = &contracts.Error{Code: contracts.CodeRateLimited, Message: "upstream rate limit was reached", Retryable: true}
	case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		result = &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "upstream is temporarily unavailable", Retryable: true}
	default:
		result = &contracts.Error{Code: contracts.CodeProviderFailure, Message: fmt.Sprintf("upstream returned HTTP %d", status)}
	}
	if op == operationSubmit {
		if status >= 400 && status < 500 && status != http.StatusRequestTimeout {
			result.NotSubmitted = true
		} else {
			result.SubmissionUnknown = true
		}
	}
	return result
}

func decodeOneJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("response contains trailing JSON")
	}
	return nil
}

var _ contracts.Provider = (*Provider)(nil)
