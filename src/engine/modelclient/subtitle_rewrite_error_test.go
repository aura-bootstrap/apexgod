package modelclient

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSubtitleRewriteErrorMappingTable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{name: "binding missing", err: &RuntimeHTTPError{Status: 409, Code: "center_binding_missing"}, want: ErrCenterBindingMissing},
		{name: "stale revision", err: &RuntimeHTTPError{Status: 409, Code: "center_binding_stale"}, want: ErrCenterBindingMissing},
		{name: "session denied", err: &RuntimeHTTPError{Status: 403, Code: "center_session_denied"}, want: ErrCenterBindingMissing},
		{name: "protocol", err: &RuntimeHTTPError{Status: 409, Code: "center_protocol_unsupported"}, want: ErrCenterBindingMissing},
		{name: "component missing", err: &RuntimeHTTPError{Status: 409, Code: "center_component_missing"}, want: ErrCenterBindingMissing},
		{name: "component unverified", err: &RuntimeHTTPError{Status: 409, Code: "center_component_unverified"}, want: ErrCenterBindingMissing},
		{name: "request invalid", err: &RuntimeHTTPError{Status: 422, Code: "center_request_invalid"}, want: ErrSubtitleRewriteInvalid},
		{name: "request large", err: &RuntimeHTTPError{Status: 413, Code: "center_request_too_large"}, want: ErrSubtitleRewriteInvalid},
		{name: "result invalid", err: &RuntimeHTTPError{Status: 422, Code: "center_result_invalid"}, want: ErrSubtitleRewriteInvalid},
		{name: "rewrite invalid", err: &RuntimeHTTPError{Status: 422, Code: "subtitle_rewrite_invalid"}, want: ErrSubtitleRewriteInvalid},
		{name: "llama load", err: &RuntimeHTTPError{Status: 500, Code: "center_llama_load_failed"}, want: ErrSubtitleRewriteFailed},
		{name: "llama inference", err: &RuntimeHTTPError{Status: 500, Code: "center_llama_inference_failed"}, want: ErrSubtitleRewriteFailed},
		{name: "executor", err: &RuntimeHTTPError{Status: 500, Code: "center_executor_failed"}, want: ErrSubtitleRewriteFailed},
		{name: "job timeout", err: &RuntimeHTTPError{Status: 500, Code: "center_job_timeout"}, want: ErrSubtitleRewriteFailed},
		{name: "rewrite failed", err: &RuntimeHTTPError{Status: 500, Code: "subtitle_rewrite_failed"}, want: ErrSubtitleRewriteFailed},
		{name: "transport", err: &RuntimeHTTPError{Status: 500, Code: "center_transport_failed"}, want: ErrCenterUnavailable},
		{name: "closed", err: &RuntimeHTTPError{Status: 503, Code: "center_closed"}, want: ErrCenterUnavailable},
		{name: "runtime unavailable", err: &RuntimeHTTPError{Status: 503, Code: "center_runtime_unavailable"}, want: ErrCenterUnavailable},
		{name: "busy", err: &RuntimeHTTPError{Status: 503, Code: "center_runtime_busy"}, want: ErrCenterUnavailable},
		{name: "spool full", err: &RuntimeHTTPError{Status: 507, Code: "center_spool_full"}, want: ErrCenterUnavailable},
		{name: "cancelled", err: context.Canceled, want: context.Canceled},
		{name: "deadline", err: context.DeadlineExceeded, want: context.DeadlineExceeded},
		{name: "existing sentinel", err: fmt.Errorf("wrapped: %w", ErrSubtitleRewriteInvalid), want: ErrSubtitleRewriteInvalid},
		{name: "private transport error", err: errors.New("secret token and private path"), want: ErrCenterUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := subtitleRewriteError(test.err)
			if !errors.Is(got, test.want) {
				t.Fatalf("mapping = %v, want %v", got, test.want)
			}
			if strings.Contains(got.Error(), "secret") || strings.Contains(got.Error(), "private") {
				t.Fatalf("private error escaped: %v", got)
			}
		})
	}
	if got := subtitleRewriteError(nil); got != nil {
		t.Fatalf("nil mapped to %v", got)
	}
}
