package contracts

import (
	"context"
	"errors"
	"fmt"
)

type ErrorCode string

const (
	CodeInvalidRequest          ErrorCode = "INVALID_REQUEST"
	CodeGenerationDisabled      ErrorCode = "generation_mode_disabled"
	CodeUnauthorized            ErrorCode = "UNAUTHORIZED"
	CodeForbidden               ErrorCode = "FORBIDDEN"
	CodeNotFound                ErrorCode = "NOT_FOUND"
	CodeConflict                ErrorCode = "CONFLICT"
	CodeIdempotencyConflict     ErrorCode = "IDEMPOTENCY_CONFLICT"
	CodeQuotaExceeded           ErrorCode = "QUOTA_EXCEEDED"
	CodeRateLimited             ErrorCode = "RATE_LIMITED"
	CodeTemporarilyUnavailable  ErrorCode = "TEMPORARILY_UNAVAILABLE"
	CodeTimeout                 ErrorCode = "TIMEOUT"
	CodeSubmitUnknown           ErrorCode = "SUBMIT_UNKNOWN"
	CodeUnsupported             ErrorCode = "UNSUPPORTED"
	CodeProviderUnavailable     ErrorCode = "PROVIDER_UNAVAILABLE"
	CodeProviderFailure         ErrorCode = "PROVIDER_FAILURE"
	CodeArtifactInvalid         ErrorCode = "ARTIFACT_INVALID"
	CodeImageInvalid            ErrorCode = "IMAGE_INVALID"
	CodeImageTooLarge           ErrorCode = "IMAGE_TOO_LARGE"
	CodeImageChecksumMismatch   ErrorCode = "IMAGE_CHECKSUM_MISMATCH"
	CodeImageNoFace             ErrorCode = "IMAGE_NO_FACE"
	CodeImageNotFrontal         ErrorCode = "IMAGE_NOT_FRONTAL"
	CodeImageFaceDetection      ErrorCode = "IMAGE_FACE_DETECTION_FAILED"
	CodeImageUploadExpired      ErrorCode = "IMAGE_UPLOAD_EXPIRED"
	CodeImageValidationConflict ErrorCode = "IMAGE_VALIDATION_CONFLICT"
	CodeSlicePlanInvalid        ErrorCode = "SLICE_PLAN_INVALID"
	CodeAuthorizationFailed     ErrorCode = "AUTHORIZATION_FAILED"
	CodeConfigStale             ErrorCode = "CONFIG_STALE"
	CodeInternal                ErrorCode = "INTERNAL"
)

// Error is the normalized provider/API error. SubmissionUnknown and NotSubmitted
// make submit retry safety explicit: workers only retry NotSubmitted errors.
type Error struct {
	Code              ErrorCode `json:"code"`
	Message           string    `json:"message"`
	Retryable         bool      `json:"retryable,omitempty"`
	SubmissionUnknown bool      `json:"submission_unknown,omitempty"`
	NotSubmitted      bool      `json:"not_submitted,omitempty"`
	Cause             error     `json:"-"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Cause }

func NewError(code ErrorCode, message string) *Error {
	return &Error{Code: code, Message: message}
}

func NormalizeError(err error) *Error {
	if err == nil {
		return nil
	}
	var normalized *Error
	if errors.As(err, &normalized) {
		return normalized
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Code: CodeTimeout, Message: "operation deadline exceeded", Retryable: true, SubmissionUnknown: true, Cause: err}
	}
	return &Error{Code: CodeInternal, Message: "internal operation failed", Cause: err}
}
