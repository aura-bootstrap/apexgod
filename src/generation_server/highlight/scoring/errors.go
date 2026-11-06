package scoring

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// ErrorKind classifies failures without exposing provider response bodies.
type ErrorKind string

const (
	ErrorKindConfig       ErrorKind = "config"
	ErrorKindRequest      ErrorKind = "request"
	ErrorKindTransport    ErrorKind = "transport"
	ErrorKindTimeout      ErrorKind = "timeout"
	ErrorKindCanceled     ErrorKind = "canceled"
	ErrorKindHTTP         ErrorKind = "http"
	ErrorKindProtocol     ErrorKind = "protocol"
	ErrorKindJSON         ErrorKind = "json"
	ErrorKindUnauthorized ErrorKind = "unauthorized"
	ErrorKindQuota        ErrorKind = "quota"
)

const (
	CodeConfigInvalid       = "HIGHLIGHT_CONFIG_INVALID"
	CodeRequestInvalid      = "HIGHLIGHT_REQUEST_INVALID"
	CodeUnauthorized        = "HIGHLIGHT_UNAUTHORIZED"
	CodeQuotaExceeded       = "HIGHLIGHT_QUOTA_EXCEEDED"
	CodeProviderTimeout     = "HIGHLIGHT_PROVIDER_TIMEOUT"
	CodeProviderUnavailable = "HIGHLIGHT_PROVIDER_UNAVAILABLE"
	CodeResponseInvalid     = "HIGHLIGHT_RESPONSE_INVALID"
	CodeCanceled            = "HIGHLIGHT_CANCELED"
)

// Error is safe to return across the server/engine boundary. Message and Code
// are stable; cause is retained only for local errors.Is cancellation checks.
type Error struct {
	Kind       ErrorKind `json:"kind"`
	Code       string    `json:"code"`
	StatusCode int       `json:"status_code,omitempty"`
	Attempts   int       `json:"attempts,omitempty"`
	message    string
	cause      error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	message := e.message
	if message == "" {
		message = "highlight scoring failed"
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("%s (%s, status %d): %s", e.Code, e.Kind, e.StatusCode, message)
	}
	return fmt.Sprintf("%s (%s): %s", e.Code, e.Kind, message)
}

func (e *Error) Unwrap() error { return e.cause }

// Message returns the sanitized diagnostic without implementation metadata.
func (e *Error) Message() string {
	if e == nil {
		return ""
	}
	return e.message
}

func newError(kind ErrorKind, status int, apiKey, message string, cause error) *Error {
	return &Error{Kind: kind, Code: codeFor(kind), StatusCode: status, message: sanitizeText(message, apiKey), cause: cause}
}

// NewStableError creates a safe authorization/quota/configuration boundary error.
func NewStableError(kind ErrorKind, message string) *Error {
	return newError(kind, 0, "", message, nil)
}

func codeFor(kind ErrorKind) string {
	switch kind {
	case ErrorKindConfig:
		return CodeConfigInvalid
	case ErrorKindRequest:
		return CodeRequestInvalid
	case ErrorKindUnauthorized:
		return CodeUnauthorized
	case ErrorKindQuota:
		return CodeQuotaExceeded
	case ErrorKindTimeout:
		return CodeProviderTimeout
	case ErrorKindCanceled:
		return CodeCanceled
	case ErrorKindProtocol, ErrorKindJSON:
		return CodeResponseInvalid
	default:
		return CodeProviderUnavailable
	}
}

// SanitizeError removes credentials and does not wrap the original error.
func SanitizeError(err error, apiKey string) error {
	if err == nil {
		return nil
	}
	return errors.New(sanitizeText(err.Error(), apiKey))
}

var base64PayloadPattern = regexp.MustCompile(`data:[^;]+;base64,[A-Za-z0-9+/=_-]+`)
var credentialTextPattern = regexp.MustCompile(`(?i)((?:authorization|api[_-]?key|access[_-]?token|secret|token)\s*[:=]\s*(?:bearer\s+)?)[^\s,;]+`)

func sanitizeText(text, apiKey string) string {
	text = credentialTextPattern.ReplaceAllString(text, `${1}[REDACTED]`)
	if apiKey != "" {
		text = strings.ReplaceAll(text, apiKey, "[REDACTED]")
		if encoded := url.QueryEscape(apiKey); encoded != apiKey {
			text = strings.ReplaceAll(text, encoded, "[REDACTED]")
		}
	}
	text = base64PayloadPattern.ReplaceAllString(text, "[IMAGE_REDACTED]")
	return text
}
