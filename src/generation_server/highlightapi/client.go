package highlightapi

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
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

type EnvelopeFactory func(context.Context) (json.RawMessage, error)

type Client struct {
	BaseURL       string
	HTTP          *http.Client
	AllowInsecure bool
	Attempts      int
	Sleep         func(context.Context, time.Duration) error

	base *url.URL
}

func NewClient(baseURL string) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("highlight API endpoint is not configured")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, errors.New("highlight API endpoint is invalid")
	}
	return &Client{BaseURL: baseURL, base: parsed, Attempts: 3, Sleep: sleepContext}, nil
}

func (c *Client) validate() error {
	if c == nil || c.base == nil {
		return errors.New("highlight API client is not initialized")
	}
	if c.base.Scheme == "http" {
		host := c.base.Hostname()
		if !c.AllowInsecure || !(host == "localhost" || net.ParseIP(host).IsLoopback()) {
			return errors.New("highlight API HTTP endpoint must be loopback and explicitly allowed")
		}
	}
	return nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		clone := *c.HTTP
		clone.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
		if clone.Timeout == 0 {
			clone.Timeout = 130 * time.Second
		}
		return &clone
	}
	return &http.Client{Timeout: 130 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

func (c *Client) attempts() int {
	if c.Attempts < 1 {
		return 3
	}
	if c.Attempts > 5 {
		return 5
	}
	return c.Attempts
}

func (c *Client) Resolve(ctx context.Context, taskID, clientVersion string, ref *ConfigRef, factory EnvelopeFactory) (ResolveResponse, error) {
	if err := c.validate(); err != nil {
		return ResolveResponse{}, err
	}
	if factory == nil {
		return ResolveResponse{}, errors.New("highlight envelope factory is required")
	}
	var last *Error
	for attempt := 0; attempt < c.attempts(); attempt++ {
		if attempt > 0 {
			if err := c.sleep(ctx, time.Duration(1<<(attempt-1))*100*time.Millisecond); err != nil {
				return ResolveResponse{}, err
			}
		}
		envelope, err := factory(ctx)
		if err != nil {
			if last != nil {
				last.Unknown = true
				return ResolveResponse{}, last
			}
			return ResolveResponse{}, fmt.Errorf("highlight envelope: %w", err)
		}
		body, err := json.Marshal(ResolveRequest{SignedEnvelope: envelope, TaskID: taskID, ClientVersion: clientVersion, ConfigRef: ref})
		if err != nil {
			return ResolveResponse{}, err
		}
		var response ResolveResponse
		requestErr := c.doJSON(ctx, http.MethodPost, "/v1/highlight-config/resolve", body, &response)
		if requestErr == nil {
			if err := response.ConfigRef.Validate(); err != nil || response.Config.Validate() != nil || ref != nil && *ref != response.ConfigRef {
				return ResolveResponse{}, &Error{Code: CodeProviderResponse, Message: "highlight resolve response is invalid", Status: http.StatusBadGateway}
			}
			return response, nil
		}
		last = requestErr
		if err := ctx.Err(); err != nil {
			return ResolveResponse{}, err
		}
		if !requestErr.Retryable {
			return ResolveResponse{}, requestErr
		}
	}
	return ResolveResponse{}, last
}

type RemoteScorer struct {
	Client          *Client
	TaskID          string
	ClientVersion   string
	ConfigRef       ConfigRef
	EnvelopeFactory EnvelopeFactory
	// RequestEnvelopeFactory binds each signed task_info to the exact candidate
	// request ID. Concurrent candidates must use this instead of shared state.
	RequestEnvelopeFactory func(context.Context, string) (json.RawMessage, error)
	RequestID              func(scoring.ScoringRequest) string
}

func (r *RemoteScorer) ScoreEvents(ctx context.Context, input scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	if r == nil || r.Client == nil || r.EnvelopeFactory == nil && r.RequestEnvelopeFactory == nil {
		return nil, &Error{Code: CodeInvalidRequest, Message: "highlight remote scorer is not initialized", Status: http.StatusBadRequest}
	}
	if err := r.Client.validate(); err != nil {
		return nil, err
	}
	if err := r.ConfigRef.Validate(); err != nil || !validIdentifier(r.TaskID) || !validClientVersion(r.ClientVersion) {
		return nil, &Error{Code: CodeInvalidRequest, Message: "highlight remote execution reference is invalid", Status: http.StatusBadRequest}
	}
	if input.TaskID != "" && input.TaskID != r.TaskID {
		return nil, &Error{Code: CodeInvalidRequest, Message: "highlight candidate task ID is inconsistent", Status: http.StatusBadRequest}
	}
	requestID := input.RequestID
	if requestID == "" && r.RequestID != nil {
		requestID = r.RequestID(input)
	}
	if requestID == "" {
		requestID = defaultRequestID(input)
	}
	if !validIdentifier(requestID) {
		return nil, &Error{Code: CodeInvalidRequest, Message: "highlight request ID is invalid", Status: http.StatusBadRequest}
	}
	candidate := input
	candidate.TaskID = r.TaskID
	candidate.RequestID = requestID
	if err := validateCandidateAnalysis(candidate); err != nil {
		return nil, scoreValidationError(err)
	}
	if domain.IsAudioTextAnalysis(candidate.AnalysisChain) {
		// Audio-text chains never stat, read or decode a Contact Sheet. Clearing the
		// local-only path also prevents accidental propagation by later adapters.
		candidate.ContactSheetPath = ""
		candidate.Image = nil
	} else {
		candidate.ContactSheetPath = ""
		if candidate.Image == nil {
			image, err := readImage(input.ContactSheetPath)
			if err != nil {
				return nil, &Error{Code: CodeInvalidRequest, Message: "highlight contact sheet cannot be read", Status: http.StatusBadRequest}
			}
			candidate.Image = image
		}
		if _, err := decodeImage(candidate.Image); err != nil {
			return nil, &Error{Code: CodeInvalidRequest, Message: "highlight contact sheet is invalid", Status: http.StatusBadRequest}
		}
	}
	var last *Error
	for attempt := 0; attempt < r.Client.attempts(); attempt++ {
		if attempt > 0 {
			if err := r.Client.sleep(ctx, time.Duration(1<<(attempt-1))*100*time.Millisecond); err != nil {
				return nil, err
			}
		}
		var envelope json.RawMessage
		var err error
		if r.RequestEnvelopeFactory != nil {
			envelope, err = r.RequestEnvelopeFactory(ctx, requestID)
		} else {
			envelope, err = r.EnvelopeFactory(ctx)
		}
		if err != nil {
			if last != nil {
				last.Unknown = true
				return nil, last
			}
			return nil, fmt.Errorf("highlight envelope: %w", err)
		}
		body, err := json.Marshal(ScoreRequest{
			SignedEnvelope: envelope, TaskID: r.TaskID, RequestID: requestID, ClientVersion: r.ClientVersion,
			ConfigRef: r.ConfigRef, Candidate: candidate,
		})
		if err != nil {
			return nil, err
		}
		var response ScoreResponse
		requestErr := r.Client.doJSON(ctx, http.MethodPost, "/v1/highlight-scores", body, &response)
		if requestErr == nil {
			if response.RequestID != requestID || response.Events == nil {
				return nil, &Error{Code: CodeProviderResponse, Message: "highlight score response is invalid", Status: http.StatusBadGateway, Unknown: true}
			}
			return response.Events, nil
		}
		last = requestErr
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !requestErr.Retryable {
			return nil, requestErr
		}
	}
	return nil, last
}

func defaultRequestID(input scoring.ScoringRequest) string {
	if domain.IsAudioTextAnalysis(input.AnalysisChain) {
		canonical := input
		canonical.RequestID = ""
		canonical.TaskID = ""
		canonical.Transcript = ""
		canonical.Context = ""
		canonical.ContactSheetPath = ""
		canonical.Image = nil
		if data, err := json.Marshal(canonical); err == nil {
			digest := sha256.Sum256(data)
			return "req-" + hex.EncodeToString(digest[:16])
		}
	}
	// Keep the legacy request-ID algorithm byte-for-byte unchanged.
	digest := sha256.Sum256([]byte(fmt.Sprintf("%d|%.9f|%.9f|%s|%s", input.EpisodeNumber, input.StartSec, input.EndSec, input.Transcript, input.Context)))
	return "req-" + hex.EncodeToString(digest[:16])
}

func readImage(path string) (*scoring.ImageInput, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxImageBytes {
		return nil, errors.New("invalid image")
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > MaxImageBytes || len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff {
		return nil, errors.New("invalid JPEG")
	}
	return &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString(data)}, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, body []byte, destination any) *Error {
	if len(body) == 0 || len(body) > MaxBodyBytes {
		return &Error{Code: CodeInvalidRequest, Message: "highlight request body is too large", Status: http.StatusBadRequest}
	}
	endpoint := *c.base
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + path
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return &Error{Code: CodeInvalidRequest, Message: "cannot create highlight request", Status: http.StatusBadRequest}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient().Do(request)
	if err != nil {
		code := CodeProviderUnavailable
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			code = CodeProviderTimeout
		}
		return &Error{Code: code, Message: "highlight API transport failed", Status: http.StatusServiceUnavailable, Retryable: true, Unknown: true}
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if readErr != nil {
		return &Error{Code: CodeProviderUnavailable, Message: "highlight API response could not be read", Status: http.StatusServiceUnavailable, Retryable: true, Unknown: true}
	}
	if len(data) > 1<<20 {
		return &Error{Code: CodeProviderResponse, Message: "highlight API response is too large", Status: http.StatusBadGateway, Unknown: true}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return remoteError(response.StatusCode, data)
	}
	if err := decodeOne(bytes.NewReader(data), destination); err != nil {
		return &Error{Code: CodeProviderResponse, Message: "highlight API response is invalid", Status: http.StatusBadGateway, Unknown: true}
	}
	return nil
}

func remoteError(status int, data []byte) *Error {
	var envelope errorEnvelope
	_ = json.Unmarshal(data, &envelope)
	code := CodeProviderFailure
	if envelope.Error != nil {
		switch envelope.Error.Code {
		case CodeExportPolicyMissing, CodeExportPolicyChanged, CodeInvalidRequest, CodeUnauthorized, CodeForbidden, CodeQuotaExceeded, CodeConfigInvalid,
			CodeConfigNotFound, CodeConfigChanged, CodeAudioFeaturesInvalid, CodeAnalysisChainInvalid,
			CodeProviderTimeout, CodeProviderUnavailable, CodeProviderResponse, CodeProviderFailure, CodeRateLimited, CodeTemporarilyUnavailable:
			code = envelope.Error.Code
		}
	}
	retryable := status == http.StatusTooManyRequests || status >= 500
	return &Error{Code: code, Message: safeErrorMessage(code), Status: status, Retryable: retryable, Unknown: retryable}
}

func (c *Client) sleep(ctx context.Context, duration time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, duration)
	}
	return sleepContext(ctx, duration)
}

var _ scoring.Scorer = (*RemoteScorer)(nil)
