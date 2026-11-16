package highlightapi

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
	"os"
	"strings"
	"time"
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

func decodeOne(reader io.Reader, destination any) error {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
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

func safeErrorMessage(code ErrorCode) string {
	switch code {
	case CodeExportPolicyMissing:
		return "highlight export policy is unavailable"
	case CodeExportPolicyChanged:
		return "highlight export policy changed or is inconsistent"
	case CodeQuotaExceeded:
		return "highlight quota exceeded"
	case CodeConfigNotFound:
		return "highlight config was not found"
	case CodeConfigChanged:
		return "highlight config changed"
	case CodeRateLimited:
		return "highlight request rate limit was reached"
	case CodeTemporarilyUnavailable:
		return "highlight authorization is temporarily unavailable"
	case CodeAudioFeaturesInvalid:
		return "highlight audio features are invalid"
	case CodeAnalysisChainInvalid:
		return "highlight analysis chain is invalid"
	default:
		return "highlight request was not authorized"
	}
}
