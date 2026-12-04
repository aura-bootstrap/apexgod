package scoring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
)

// CompleteLocalText performs one text-only request against the center-owned
// loopback llama server. It intentionally has no provider fallback or retries;
// scene adapters decide whether a malformed generation is safe to retry.
func (c *Client) CompleteLocalText(ctx context.Context, request TextRequest) (string, error) {
	if c == nil || c.config.Provider != ProviderLocal || request.Model != c.config.Model || request.N != 1 ||
		request.Temperature != 0 || (request.ResponseFormat == nil && request.Grammar == "") ||
		(request.ResponseFormat != nil && request.ResponseFormat.Type != "json_object") ||
		request.MaxTokens < 1 || request.MaxTokens > 8192 || len(request.Messages) != 2 ||
		request.Messages[0].Role != "system" || request.Messages[1].Role != "user" ||
		strings.TrimSpace(request.Messages[0].Content) == "" || strings.TrimSpace(request.Messages[1].Content) == "" {
		return "", newError(ErrorKindRequest, 0, "", "invalid local text completion request", nil)
	}
	if err := ctx.Err(); err != nil {
		return "", contextError(err, "", 1)
	}
	body, err := json.Marshal(request)
	if err != nil || len(body) > MaxRequestBytes {
		return "", newError(ErrorKindRequest, 0, "", "cannot encode local text completion", nil)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.Endpoint(), bytes.NewReader(body))
	if err != nil {
		return "", newError(ErrorKindRequest, 0, "", "cannot create local text completion", nil)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(httpRequest)
	if err != nil {
		if ctx.Err() != nil {
			return "", contextError(ctx.Err(), "", 1)
		}
		kind := ErrorKindLocalModel
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			kind = ErrorKindTimeout
		}
		if errors.Is(err, errLocalEndpointRejected) {
			kind = ErrorKindLocalEndpoint
		}
		return "", newError(kind, 0, "", "local model request failed", SanitizeError(err, ""))
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return "", newError(ErrorKindLocalModel, response.StatusCode, "", "local model returned a non-success status", nil)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return "", contextError(ctx.Err(), "", 1)
		}
		return "", newError(ErrorKindProtocol, 0, "", "cannot read local model response", nil)
	}
	if len(data) > MaxResponseBytes {
		return "", newError(ErrorKindProtocol, 0, "", "local model response exceeds 1 MiB", nil)
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
		return "", newError(ErrorKindProtocol, 0, "", "local model response must be JSON", nil)
	}
	content, _, diagnostic, err := parseResponseDiagnostic(data)
	if err != nil {
		return "", err
	}
	if diagnostic.finishReason != FinishStop {
		return "", newError(ErrorKindProtocol, 0, "", "local model response did not finish cleanly", nil)
	}
	return content, nil
}
