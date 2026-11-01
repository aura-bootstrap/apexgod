// Package minimaxh3 implements the Metaso MiniMax-H3 asynchronous video API.
package minimaxh3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
	"fengshen-slicer/generation_server/internal/artifacts"
)

const (
	Name                    = "minimax-h3"
	modelID                 = contracts.MiniMaxModel
	maxResponseBytes        = 1 << 20
	defaultMaxImageBytes    = int64(15 << 20)
	defaultMaxArtifactBytes = int64(1 << 30)
)

type SecretResolver interface {
	Resolve(context.Context, string) (string, error)
}

type ImageStore interface {
	ReadObject(context.Context, string, int64) ([]byte, artifacts.ObjectMetadata, error)
}

type Config struct {
	Execution          contracts.ProviderExecutionConfig
	SecretResolver     SecretResolver
	ImageStore         ImageStore
	HTTPClient         *http.Client
	ArtifactHTTPClient *http.Client
	MaxImageBytes      int64
	MaxArtifactBytes   int64
}

type Provider struct {
	endpoint         *url.URL
	secretARN        string
	resolver         SecretResolver
	images           ImageStore
	client           *http.Client
	artifactClient   *http.Client
	maxImageBytes    int64
	maxArtifactBytes int64
}

type operation int

const (
	operationSubmit operation = iota
	operationStatus
)

type createRequest struct {
	Model      string        `json:"model"`
	Content    []contentPart `json:"content"`
	Resolution string        `json:"resolution"`
	Duration   int           `json:"duration"`
	Ratio      string        `json:"ratio"`
}

type contentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *inputReference `json:"image_url,omitempty"`
	Role     string          `json:"role,omitempty"`
}

type inputReference struct {
	URL string `json:"url"`
}

type createResponse struct {
	TaskID string `json:"task_id"`
}

type queryResponse struct {
	Task upstreamTask `json:"task"`
}

type upstreamTask struct {
	ID      string           `json:"id"`
	Model   string           `json:"model"`
	Status  string           `json:"status"`
	Content *upstreamContent `json:"content"`
	Error   *upstreamError   `json:"error"`
	Usage   *upstreamUsage   `json:"usage"`
}

type upstreamContent struct {
	URL string `json:"url"`
}

type upstreamError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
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

func New(config Config) (*Provider, error) {
	if err := config.Execution.ValidateForModel(contracts.MiniMaxModel); err != nil {
		return nil, errors.New("MiniMax execution configuration is invalid")
	}
	if config.SecretResolver == nil {
		return nil, errors.New("MiniMax secret resolver is required")
	}
	if config.ImageStore == nil {
		return nil, errors.New("MiniMax image store is required")
	}
	endpoint, err := url.Parse(config.Execution.URL)
	if err != nil {
		return nil, errors.New("MiniMax endpoint is invalid")
	}
	if strings.TrimSuffix(endpoint.Path, "/") == "/api/openai/v1/videos" {
		endpoint.Path = "/api/minimax/v2/video_generation"
	}
	if config.MaxImageBytes == 0 {
		config.MaxImageBytes = defaultMaxImageBytes
	}
	if config.MaxImageBytes < 1 || config.MaxImageBytes > 64<<20 {
		return nil, errors.New("MiniMax image byte limit is invalid")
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
		if err := validateArtifactRedirect(request.URL); err != nil {
			return fmt.Errorf("%w: %v", errArtifactRedirect, err)
		}
		if len(via) > 0 && !sameOrigin(request.URL, via[0].URL) {
			request.Header.Del("Authorization")
		}
		return nil
	}
	return &Provider{
		endpoint: endpoint, secretARN: config.Execution.SecretARN, resolver: config.SecretResolver,
		images: config.ImageStore, client: &client, artifactClient: &artifactClient,
		maxImageBytes: config.MaxImageBytes, maxArtifactBytes: config.MaxArtifactBytes,
	}, nil
}

func (p *Provider) Descriptor(context.Context) (contracts.ProviderDescriptor, error) {
	return contracts.ProviderDescriptor{
		Name: Name, Capabilities: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxInputBytes: 64 << 20, MaxMaterials: 0, SupportsCancel: false,
	}, nil
}

func (p *Provider) Submit(ctx context.Context, request contracts.SubmitRequest) (contracts.SubmitResult, error) {
	input, err := decodeGenerationInput(request)
	if err != nil {
		return contracts.SubmitResult{}, err
	}
	imageURL, err := p.imageDataURI(ctx, input.Image)
	if err != nil {
		return contracts.SubmitResult{}, err
	}
	payload, err := json.Marshal(createRequest{
		Model: modelID,
		Content: []contentPart{
			{Type: "text", Text: input.FinalPrompt.Text},
			{Type: "image_url", ImageURL: &inputReference{URL: imageURL}, Role: "reference_image"},
		},
		Resolution: input.Resolution, Duration: input.DurationSeconds, Ratio: input.Ratio,
	})
	if err != nil {
		return contracts.SubmitResult{}, preSubmitError(contracts.CodeInvalidRequest, "could not encode generation input", false)
	}
	token, err := p.upstreamToken(ctx, operationSubmit)
	if err != nil {
		return contracts.SubmitResult{}, err
	}
	body, err := p.call(ctx, operationSubmit, http.MethodPost, p.endpoint.String(), payload, token)
	if err != nil {
		return contracts.SubmitResult{}, err
	}
	var response createResponse
	if err := decodeOneJSON(body, &response); err != nil || !contracts.ValidIdentifier(response.TaskID) || strings.Contains(response.TaskID, token) {
		return contracts.SubmitResult{}, &contracts.Error{
			Code: contracts.CodeSubmitUnknown, Message: "upstream create response was invalid",
			Retryable: true, SubmissionUnknown: true,
		}
	}
	return contracts.SubmitResult{Outcome: contracts.SubmitPending, ProviderRef: response.TaskID}, nil
}

func decodeGenerationInput(request contracts.SubmitRequest) (contracts.VideoGenerationInput, error) {
	var input contracts.VideoGenerationInput
	invalid := func(message string) (contracts.VideoGenerationInput, error) {
		return contracts.VideoGenerationInput{}, preSubmitError(contracts.CodeInvalidRequest, message, false)
	}
	if !contracts.ValidIdentifier(request.JobID) || request.IdempotencyKey == "" || request.Policy.Provider != Name {
		return invalid("job, idempotency key and MiniMax policy are required")
	}
	if len(request.Materials) != 0 {
		return invalid("MiniMax-H3 image-to-video does not accept V2 materials")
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
	if err := input.Validate(); err != nil {
		return invalid("generation input requires the original image, complete final prompt and valid output options")
	}
	return input, nil
}

func (p *Provider) imageDataURI(ctx context.Context, reference contracts.ImageRef) (string, error) {
	key := "images/" + reference.ImageID + "/source"
	data, metadata, err := p.images.ReadObject(ctx, key, p.maxImageBytes)
	if err != nil {
		return "", preSubmitError(contracts.CodeTemporarilyUnavailable, "private source image could not be read", true)
	}
	digest := sha256.Sum256(data)
	actualSHA256 := hex.EncodeToString(digest[:])
	if len(data) == 0 || int64(len(data)) > p.maxImageBytes || metadata.Size != int64(len(data)) ||
		metadata.SHA256 != reference.SHA256 || actualSHA256 != reference.SHA256 {
		return "", preSubmitError(contracts.CodeInvalidRequest, "private source image does not match its immutable reference", false)
	}
	mediaType := http.DetectContentType(data)
	if mediaType != "image/png" && mediaType != "image/jpeg" {
		return "", preSubmitError(contracts.CodeInvalidRequest, "private source image is not PNG or JPEG", false)
	}
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data), nil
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
	if task.Content == nil || task.Content.URL == "" {
		return contracts.StatusResult{}, &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact URL is not available", Retryable: true}
	}
	artifact, err := p.downloadArtifact(ctx, providerRef, task.Content.URL)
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
	token, err := p.upstreamToken(ctx, operationStatus)
	if err != nil {
		return upstreamTask{}, err
	}
	body, err := p.call(ctx, operationStatus, http.MethodGet, p.taskURL(providerRef), nil, token)
	if err != nil {
		return upstreamTask{}, err
	}
	var response queryResponse
	if err := decodeOneJSON(body, &response); err != nil {
		return upstreamTask{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream query response was invalid", Retryable: true}
	}
	task := response.Task
	if task.ID != providerRef || (task.Model != "" && task.Model != modelID) {
		return upstreamTask{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream query returned a different task", Retryable: true}
	}
	return task, nil
}

func (p *Provider) taskURL(providerRef string) string {
	endpoint := *p.endpoint
	path := strings.TrimSuffix(endpoint.Path, "/")
	if strings.HasSuffix(path, "/video_generation") {
		path = strings.TrimSuffix(path, "/video_generation") + "/query/video_generation"
	} else {
		path += "/query/video_generation"
	}
	endpoint.Path = path + "/" + url.PathEscape(providerRef)
	return endpoint.String()
}

func normalizeTask(task upstreamTask) (contracts.StatusResult, error) {
	usage, err := normalizeUsage(task.Usage)
	if err != nil {
		return contracts.StatusResult{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream usage was invalid", Retryable: true}
	}
	result := contracts.StatusResult{Usage: usage}
	switch task.Status {
	case "queued", "processing", "running":
		result.Outcome = contracts.StatusPending
	case "succeeded":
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
	task, err := p.queryTask(ctx, providerRef)
	if err != nil {
		return contracts.CancelResult{}, err
	}
	result, err := normalizeTask(task)
	if err != nil {
		return contracts.CancelResult{}, err
	}
	return contracts.CancelResult{Supported: false, Cancelled: result.Outcome == contracts.StatusCancelled}, nil
}

func (p *Provider) call(ctx context.Context, op operation, method, endpoint string, payload []byte, token string) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		if op == operationSubmit {
			return nil, preSubmitError(contracts.CodeInvalidRequest, "could not construct upstream request", false)
		}
		return nil, &contracts.Error{Code: contracts.CodeInvalidRequest, Message: "could not construct upstream request"}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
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
	if err != nil || len(data) > maxResponseBytes || !utf8.Valid(data) {
		if op == operationSubmit {
			return nil, &contracts.Error{Code: contracts.CodeSubmitUnknown, Message: "upstream create response could not be read", Retryable: true, SubmissionUnknown: true}
		}
		return nil, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "upstream response could not be read", Retryable: true}
	}
	return data, nil
}

func (p *Provider) upstreamToken(ctx context.Context, op operation) (string, error) {
	token, err := p.resolver.Resolve(ctx, p.secretARN)
	if err != nil || !validToken(token) {
		if op == operationSubmit {
			return "", preSubmitError(contracts.CodeProviderUnavailable, "upstream credential is unavailable", true)
		}
		return "", &contracts.Error{Code: contracts.CodeProviderUnavailable, Message: "upstream credential is unavailable", Retryable: true}
	}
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
