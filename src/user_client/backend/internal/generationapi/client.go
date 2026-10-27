// Package generationapi is the user client's strictly typed generation API boundary.
// It contains no provider, MiniMax, billing, or upstream response implementation.
package generationapi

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
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"fengshen-slicer/generation_server/contracts"
)

const (
	maxJSONBodyBytes = 1 << 20
	maxEnvelopeBytes = 256 << 10
	maxMaterials     = 64
	maxDurationMS    = 7 * 24 * 60 * 60 * 1000
)

var idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)

// Error is deliberately URL- and response-body-free. Unknown means that a create
// may have been accepted; callers must retain the idempotency key and must not
// create a replacement job.
type Error struct {
	Status    int
	Code      contracts.ErrorCode
	Message   string
	Retryable bool
	Unknown   bool
	JobID     string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	code := e.Code
	if code == "" {
		code = contracts.CodeInternal
	}
	message := cleanMessage(e.Message)
	if message == "" {
		if e.Status != 0 {
			return fmt.Sprintf("generation API %s (HTTP %d)", code, e.Status)
		}
		return "generation API " + string(code)
	}
	return fmt.Sprintf("generation API %s: %s", code, message)
}

func cleanMessage(message string) string {
	message = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, message)
	if len(message) > 256 {
		message = message[:256]
	}
	return message
}

func knownErrorCode(code contracts.ErrorCode) bool {
	switch code {
	case contracts.CodeInvalidRequest, contracts.CodeUnauthorized, contracts.CodeForbidden,
		contracts.CodeNotFound, contracts.CodeConflict, contracts.CodeIdempotencyConflict,
		contracts.CodeQuotaExceeded, contracts.CodeRateLimited, contracts.CodeTemporarilyUnavailable,
		contracts.CodeTimeout, contracts.CodeSubmitUnknown, contracts.CodeUnsupported,
		contracts.CodeProviderUnavailable, contracts.CodeProviderFailure, contracts.CodeArtifactInvalid,
		contracts.CodeSlicePlanInvalid, contracts.CodeAuthorizationFailed, contracts.CodeConfigStale, contracts.CodeInternal:
		return true
	default:
		return false
	}
}

// NormalizePublicError converts untrusted error identities to a whitelist and
// returns local text; remote messages never cross this boundary.
func NormalizePublicError(raw string, fallback contracts.ErrorCode) (contracts.ErrorCode, string) {
	code := contracts.ErrorCode(raw)
	if raw == "" {
		code = fallback
	}
	if !knownErrorCode(code) {
		code = contracts.CodeInternal
	}
	message := "V3 操作失败"
	switch code {
	case contracts.CodeInvalidRequest, contracts.CodeUnsupported, contracts.CodeSlicePlanInvalid:
		message = "生成请求或切片方案无效"
	case contracts.CodeUnauthorized, contracts.CodeForbidden, contracts.CodeAuthorizationFailed:
		message = "任务授权失败"
	case contracts.CodeQuotaExceeded:
		message = "模型额度不足"
	case contracts.CodeRateLimited, contracts.CodeTemporarilyUnavailable, contracts.CodeTimeout, contracts.CodeProviderUnavailable:
		message = "服务暂时不可用；可按原任务恢复"
	case contracts.CodeSubmitUnknown:
		message = "创建结果未知；保留幂等记录等待恢复"
	case contracts.CodeArtifactInvalid:
		message = "产物校验或交付失败"
	case contracts.CodeNotFound:
		message = "远端任务不存在"
	case contracts.CodeConflict, contracts.CodeIdempotencyConflict:
		message = "任务状态或幂等请求冲突"
	case contracts.CodeConfigStale:
		message = "V3 配置已更新；刷新配置后重试"
	}
	return code, message
}

// CreateParams contains only generic generation contracts. SignedEnvelope is
// supplied per attempt by EnvelopeFactory because billing nonces are one-use.
type CreateParams struct {
	IdempotencyKey string
	JobID          string
	JobAccessToken string
	Input          json.RawMessage
	Materials      []contracts.Material
	ConfigRef      contracts.ConfigRef
	ClientVersion  string
}

type EnvelopeFactory func(context.Context) (json.RawMessage, error)

type createJobRequest struct {
	IdempotencyKey string               `json:"idempotency_key"`
	JobID          string               `json:"job_id"`
	JobAccessToken string               `json:"job_access_token"`
	Input          json.RawMessage      `json:"input"`
	Materials      []contracts.Material `json:"materials"`
	SignedEnvelope json.RawMessage      `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef  `json:"config_ref"`
	ClientVersion  string               `json:"client_version"`
}

type errorEnvelope struct {
	Error *contracts.Error `json:"error"`
}

// Client has no production endpoint default. AllowInsecure is intended only for
// explicitly injected local test servers; production construction leaves it false.
type Client struct {
	BaseURL       string
	HTTP          *http.Client
	AllowInsecure bool
	Attempts      int
	Sleep         func(context.Context, time.Duration) error

	base *url.URL
}

func NewClient(baseURL string) (*Client, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil, errors.New("generation API endpoint is not configured")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, errors.New("generation API endpoint is invalid")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Host == "" {
		return nil, errors.New("generation API endpoint must not contain credentials, query or fragment")
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, errors.New("generation API endpoint must use HTTPS")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return &Client{BaseURL: baseURL, base: parsed, Attempts: 3}, nil
}

func (c *Client) validate() error {
	if c == nil || c.base == nil {
		return errors.New("generation API client is not initialized")
	}
	if c.base.Scheme == "http" && !c.AllowInsecure {
		return errors.New("generation API endpoint must use HTTPS")
	}
	return nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) sleep(ctx context.Context, duration time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, duration)
	}
	return sleepContext(ctx, duration)
}

type generationInput struct {
	Prompt          *string `json:"prompt"`
	Resolution      *string `json:"resolution"`
	DurationSeconds *int    `json:"duration_seconds"`
	Ratio           *string `json:"ratio"`
}

func canonicalInput(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || !utf8.Valid(raw) {
		return nil, errors.New("generation input must be valid UTF-8 JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var input generationInput
	if err := decoder.Decode(&input); err != nil {
		return nil, errors.New("generation input must contain exactly prompt, resolution, duration_seconds and ratio")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("generation input must contain one JSON value")
	}
	if input.Prompt == nil || input.Resolution == nil || input.DurationSeconds == nil || input.Ratio == nil {
		return nil, errors.New("generation input requires prompt, resolution, duration_seconds and ratio")
	}
	promptLength := utf8.RuneCountInString(*input.Prompt)
	if promptLength == 0 || promptLength > 7000 || strings.TrimSpace(*input.Prompt) == "" {
		return nil, errors.New("generation prompt must contain 1 to 7000 characters")
	}
	if *input.Resolution != "768P" && *input.Resolution != "2K" {
		return nil, errors.New("generation resolution must be 768P or 2K")
	}
	if *input.DurationSeconds < 4 || *input.DurationSeconds > 15 {
		return nil, errors.New("generation duration_seconds must be between 4 and 15")
	}
	switch *input.Ratio {
	case "21:9", "16:9", "4:3", "1:1", "3:4", "9:16":
	default:
		return nil, errors.New("generation ratio is unsupported")
	}
	canonical, err := json.Marshal(input)
	if err != nil || len(canonical) == 0 || len(canonical) > maxJSONBodyBytes {
		return nil, errors.New("generation input cannot be encoded within the request limit")
	}
	return json.RawMessage(canonical), nil
}

// ValidateCreateParams validates draft fields; Client.Create additionally requires
// the preallocated remote identity that is absent while a local draft is created.
func ValidateCreateParams(params CreateParams) (CreateParams, error) { return validateCreate(params) }

func validateCreate(params CreateParams) (CreateParams, error) {
	if !idempotencyPattern.MatchString(params.IdempotencyKey) {
		return CreateParams{}, errors.New("invalid generation idempotency key")
	}
	if (params.JobID == "") != (params.JobAccessToken == "") {
		return CreateParams{}, errors.New("generation job identity and access token must be supplied together")
	}
	if params.JobID != "" {
		if !contracts.ValidIdentifier(params.JobID) {
			return CreateParams{}, errors.New("invalid generation job identity")
		}
		if err := validateAccessToken([]byte(params.JobAccessToken)); err != nil {
			return CreateParams{}, err
		}
	}
	if err := params.ConfigRef.Validate(); err != nil {
		return CreateParams{}, err
	}
	if params.ClientVersion == "" || len(params.ClientVersion) > 64 || !utf8.ValidString(params.ClientVersion) {
		return CreateParams{}, errors.New("invalid generation client version")
	}
	input, err := canonicalInput(params.Input)
	if err != nil {
		return CreateParams{}, err
	}
	params.Input = input
	if len(params.Materials) > maxMaterials {
		return CreateParams{}, errors.New("generation material count exceeds the client limit")
	}
	seen := make(map[string]struct{}, len(params.Materials))
	for _, material := range params.Materials {
		if !contracts.ValidIdentifier(material.ID) || material.DurationMS <= 0 || material.DurationMS > maxDurationMS {
			return CreateParams{}, errors.New("generation material identity or duration is invalid")
		}
		if _, exists := seen[material.ID]; exists {
			return CreateParams{}, errors.New("generation material IDs must be unique")
		}
		seen[material.ID] = struct{}{}
	}
	if params.Materials == nil {
		params.Materials = []contracts.Material{}
	}
	return params, nil
}

func validateAccessToken(token []byte) error {
	decoded, err := base64.RawURLEncoding.DecodeString(string(token))
	if err != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != string(token) {
		return errors.New("job access token must encode 256 bits")
	}
	return nil
}

func validateEnvelope(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > maxEnvelopeBytes || len(trimmed) > 0 && trimmed[0] != '{' || !json.Valid(trimmed) {
		return errors.New("signed generation envelope is invalid")
	}
	return nil
}

// Create retries only ambiguous transport/server outcomes. Every attempt obtains
// and checks a distinct envelope; an idempotency key and canonical request never change.
func (c *Client) Create(ctx context.Context, params CreateParams, envelopeFactory EnvelopeFactory) (*contracts.CreateJobResponse, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	validated, err := validateCreate(params)
	if err != nil {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: err.Error()}
	}
	if validated.JobID == "" {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: "preallocated generation job identity is required"}
	}
	if envelopeFactory == nil {
		return nil, errors.New("signed generation envelope factory is required")
	}
	attempts := c.Attempts
	if attempts <= 0 {
		attempts = 3
	}
	seenEnvelopes := make(map[[sha256.Size]byte]struct{}, attempts)
	var last *Error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if err := c.sleep(ctx, time.Duration(1<<(attempt-1))*100*time.Millisecond); err != nil {
				return nil, createContextError(err, last)
			}
		}
		envelope, err := envelopeFactory(ctx)
		if err != nil {
			if last != nil {
				last.Unknown = true
				return nil, last
			}
			return nil, fmt.Errorf("create signed generation envelope: %w", err)
		}
		if err := validateEnvelope(envelope); err != nil {
			return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: err.Error()}
		}
		digest := sha256.Sum256(envelope)
		if _, reused := seenEnvelopes[digest]; reused {
			return nil, &Error{Code: contracts.CodeInvalidRequest, Message: "signed envelope was reused across attempts", Unknown: last != nil}
		}
		seenEnvelopes[digest] = struct{}{}
		requestBody, err := json.Marshal(createJobRequest{
			IdempotencyKey: validated.IdempotencyKey, JobID: validated.JobID, JobAccessToken: validated.JobAccessToken,
			Input: validated.Input, Materials: validated.Materials, SignedEnvelope: envelope,
			ConfigRef: validated.ConfigRef, ClientVersion: validated.ClientVersion,
		})
		if err != nil {
			return nil, err
		}
		var response contracts.CreateJobResponse
		requestErr := c.doJSON(ctx, http.MethodPost, "/v1/jobs", nil, requestBody, &response,
			http.StatusAccepted, http.StatusOK)
		if requestErr == nil {
			if err := validateCreateResponse(&response, validated.JobID, validated.JobAccessToken); err != nil {
				last = &Error{Code: contracts.CodeInternal, Message: err.Error(), Retryable: true, Unknown: true, JobID: validated.JobID}
			} else {
				return &response, nil
			}
		} else {
			var apiErr *Error
			if !errors.As(requestErr, &apiErr) {
				return nil, requestErr
			}
			if last != nil && last.Unknown {
				apiErr.Unknown = true
			}
			last = apiErr
		}
		if !last.Retryable && last.Code != contracts.CodeRateLimited {
			return nil, last
		}
		if last.Code != contracts.CodeRateLimited {
			last.Unknown = true
		}
	}
	if last == nil {
		last = &Error{Code: contracts.CodeInternal, Message: "create attempts exhausted", Unknown: true}
	}
	return nil, last
}

func createContextError(err error, last *Error) error {
	if last != nil {
		last.Unknown = true
		return last
	}
	return &Error{Code: contracts.CodeTimeout, Message: "create interrupted before a response", Retryable: true, Unknown: true}
}

func validateCreateResponse(response *contracts.CreateJobResponse, expectedID, expectedToken string) error {
	if response == nil || !contracts.ValidIdentifier(response.JobID) || !response.Status.Valid() || response.CreatedAt.IsZero() {
		return errors.New("create response has invalid generic job metadata")
	}
	if err := validateAccessToken([]byte(response.JobAccessToken)); err != nil {
		return err
	}
	if response.JobID != expectedID || response.JobAccessToken != expectedToken {
		return errors.New("create response changed the preallocated job identity")
	}
	return nil
}

func (c *Client) endpoint(path string) string {
	copy := *c.base
	copy.Path = c.base.Path + path
	copy.RawPath = ""
	return copy.String()
}

func (c *Client) doJSON(ctx context.Context, method, path string, token []byte, body []byte, destination any, success ...int) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), reader)
	if err != nil {
		return &Error{Code: contracts.CodeInvalidRequest, Message: "cannot construct generation request"}
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != nil {
		if err := validateAccessToken(token); err != nil {
			return &Error{Status: http.StatusUnauthorized, Code: contracts.CodeUnauthorized, Message: err.Error()}
		}
		request.Header.Set("Authorization", "Bearer "+string(token))
	}
	response, err := c.httpClient().Do(request)
	if err != nil {
		return &Error{Code: contracts.CodeTemporarilyUnavailable, Message: "generation service connection failed", Retryable: true, Unknown: true}
	}
	defer response.Body.Close()
	ok := false
	for _, status := range success {
		if response.StatusCode == status {
			ok = true
			break
		}
	}
	limited := io.LimitReader(response.Body, maxJSONBodyBytes+1)
	data, readErr := io.ReadAll(limited)
	if readErr != nil || len(data) > maxJSONBodyBytes {
		return &Error{Status: response.StatusCode, Code: contracts.CodeInternal, Message: "generation response could not be read safely", Retryable: response.StatusCode >= 500}
	}
	if !ok {
		var envelope errorEnvelope
		_ = json.Unmarshal(data, &envelope)
		rawCode := ""
		if envelope.Error != nil {
			rawCode = string(envelope.Error.Code)
		}
		code, message := NormalizePublicError(rawCode, contracts.CodeInternal)
		retryable := response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests
		switch code {
		case contracts.CodeRateLimited, contracts.CodeTemporarilyUnavailable, contracts.CodeTimeout, contracts.CodeProviderUnavailable:
			retryable = true
		}
		return &Error{Status: response.StatusCode, Code: code, Message: message, Retryable: retryable, Unknown: response.StatusCode >= 500}
	}
	if destination == nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return &Error{Status: response.StatusCode, Code: contracts.CodeInternal, Message: "generation response violates the generic contract"}
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return &Error{Status: response.StatusCode, Code: contracts.CodeInternal, Message: "generation response contains trailing data"}
	}
	return nil
}

func ValidateArtifact(artifact contracts.ArtifactView) error {
	if !contracts.ValidIdentifier(artifact.ID) || !artifact.Kind.Valid() || artifact.Size <= 0 || artifact.ExpiresAt.IsZero() {
		return errors.New("artifact identity, type, size or expiry is invalid")
	}
	if artifact.Kind == contracts.ArtifactVideo && artifact.SchemaVersion != contracts.VideoSchemaV1 ||
		artifact.Kind == contracts.ArtifactSlicePlan && artifact.SchemaVersion != contracts.SlicePlanSchemaV1 {
		return errors.New("artifact schema version is unsupported")
	}
	digest, err := hex.DecodeString(artifact.SHA256)
	if err != nil || len(digest) != sha256.Size || artifact.SHA256 != strings.ToLower(artifact.SHA256) {
		return errors.New("artifact SHA-256 is invalid")
	}
	return nil
}

func ValidateJob(view *contracts.JobView, expectedID string, expectedRef contracts.ConfigRef) error {
	if view == nil || !contracts.ValidIdentifier(view.ID) || expectedID != "" && view.ID != expectedID || !view.Status.Valid() {
		return errors.New("job response identity or status is invalid")
	}
	if err := view.ConfigRef.Validate(); err != nil {
		return err
	}
	if expectedRef != (contracts.ConfigRef{}) && view.ConfigRef != expectedRef {
		return errors.New("job response configuration reference does not match the job")
	}
	if view.CreatedAt.IsZero() || view.UpdatedAt.IsZero() {
		return errors.New("job response timestamps are invalid")
	}
	if view.LastError != nil {
		code, message := NormalizePublicError(view.LastError.Code, contracts.CodeInternal)
		view.LastError = &contracts.JobError{Code: string(code), Message: message}
	}
	seen := make(map[string]struct{}, len(view.Artifacts))
	for _, artifact := range view.Artifacts {
		if err := ValidateArtifact(artifact); err != nil {
			return err
		}
		if _, exists := seen[artifact.ID]; exists {
			return errors.New("job response contains duplicate artifact IDs")
		}
		seen[artifact.ID] = struct{}{}
	}
	if view.Status == contracts.JobSucceeded && len(view.Artifacts) == 0 {
		return errors.New("successful job contains no artifacts")
	}
	return nil
}

func (c *Client) Get(ctx context.Context, jobID string, token []byte, expectedRef contracts.ConfigRef) (*contracts.JobView, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if !contracts.ValidIdentifier(jobID) {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: "invalid job ID"}
	}
	var view contracts.JobView
	if err := c.doJSON(ctx, http.MethodGet, "/v1/jobs/"+jobID, token, nil, &view, http.StatusOK); err != nil {
		return nil, err
	}
	if err := ValidateJob(&view, jobID, expectedRef); err != nil {
		return nil, &Error{Code: contracts.CodeInternal, Message: err.Error()}
	}
	return &view, nil
}

func (c *Client) Cancel(ctx context.Context, jobID string, token []byte, expectedRef contracts.ConfigRef) (*contracts.JobView, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if !contracts.ValidIdentifier(jobID) {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: "invalid job ID"}
	}
	var view contracts.JobView
	if err := c.doJSON(ctx, http.MethodPost, "/v1/jobs/"+jobID+"/cancel", token, []byte("{}"), &view, http.StatusOK, http.StatusAccepted); err != nil {
		return nil, err
	}
	if err := ValidateJob(&view, jobID, expectedRef); err != nil {
		return nil, &Error{Code: contracts.CodeInternal, Message: err.Error()}
	}
	return &view, nil
}

func (c *Client) AuthorizeDownload(ctx context.Context, jobID, artifactID string, token []byte, expected contracts.ArtifactView) (*contracts.DownloadAuthorization, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if !contracts.ValidIdentifier(jobID) || !contracts.ValidIdentifier(artifactID) || artifactID != expected.ID {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: "invalid artifact ownership or identity"}
	}
	var authorization contracts.DownloadAuthorization
	path := "/v1/jobs/" + jobID + "/artifacts/" + artifactID + "/download"
	if err := c.doJSON(ctx, http.MethodGet, path, token, nil, &authorization, http.StatusOK); err != nil {
		return nil, err
	}
	if err := ValidateArtifact(authorization.Artifact); err != nil || authorization.Artifact != expected {
		return nil, &Error{Code: contracts.CodeArtifactInvalid, Message: "download authorization does not match the requested job artifact"}
	}
	parsed, err := url.Parse(authorization.URL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" ||
		parsed.Scheme != "https" && !(parsed.Scheme == "http" && c.AllowInsecure) {
		return nil, &Error{Code: contracts.CodeArtifactInvalid, Message: "download URL is invalid"}
	}
	if authorization.ExpiresAt.IsZero() {
		return nil, &Error{Code: contracts.CodeArtifactInvalid, Message: "download authorization has no expiry"}
	}
	return &authorization, nil
}

// Download writes at most expectedSize bytes and never logs or returns a signed URL.
func (c *Client) Download(ctx context.Context, rawURL string, expectedSize int64, destination io.Writer) error {
	if err := c.validate(); err != nil {
		return err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" ||
		parsed.Scheme != "https" && !(parsed.Scheme == "http" && c.AllowInsecure) || expectedSize <= 0 || destination == nil {
		return &Error{Code: contracts.CodeArtifactInvalid, Message: "artifact download parameters are invalid"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return &Error{Code: contracts.CodeArtifactInvalid, Message: "cannot construct artifact download"}
	}
	response, err := c.httpClient().Do(request)
	if err != nil {
		return &Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact connection failed", Retryable: true, Unknown: true}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &Error{Status: response.StatusCode, Code: contracts.CodeTemporarilyUnavailable, Message: "artifact download failed", Retryable: response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests}
	}
	if response.ContentLength >= 0 && response.ContentLength != expectedSize {
		return &Error{Code: contracts.CodeArtifactInvalid, Message: "artifact size does not match its metadata"}
	}
	written, err := io.Copy(destination, io.LimitReader(response.Body, expectedSize+1))
	if err != nil {
		return &Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact transfer was interrupted", Retryable: true, Unknown: true}
	}
	if written != expectedSize {
		return &Error{Code: contracts.CodeArtifactInvalid, Message: "artifact size does not match its metadata"}
	}
	var trailing [1]byte
	if count, err := response.Body.Read(trailing[:]); count != 0 || err != io.EOF {
		return &Error{Code: contracts.CodeArtifactInvalid, Message: "artifact exceeds its declared size"}
	}
	return nil
}
