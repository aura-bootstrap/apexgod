package transcript

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
)

const (
	DefaultStreamWindowSec             = 30.0
	DefaultStreamStepSec               = 2.0
	DefaultStreamStableRounds          = 2
	DefaultStreamTimestampToleranceSec = 0.20
	DefaultStreamFinalizeDelaySec      = 2.0
)

var (
	ErrStreamingBackendUnavailable = errors.New("原生流式 Whisper 后端不可用")
	ErrStreamWindowUnstable        = errors.New("流式转写窗口无法稳定")
	ErrStreamProtocol              = errors.New("原生流式 Whisper 协议错误")
	ErrNoSpeech                    = errors.New("no_speech")
)

// StreamFailure exposes only an allowlisted stable code. Cause text, transcript
// content and native stderr never cross the diagnostic boundary.
type StreamFailure struct {
	Code  string
	Cause error
}

func (e *StreamFailure) Error() string       { return e.Code }
func (e *StreamFailure) Unwrap() error       { return e.Cause }
func (e *StreamFailure) FailureCode() string { return e.Code }

func NewStreamFailure(code string, cause error) error {
	if !validStreamFailureCode(code) {
		code = "center_stream_protocol_error"
	}
	return &StreamFailure{Code: code, Cause: cause}
}

func StreamFailureCode(err error) string {
	var coded interface{ FailureCode() string }
	if !errors.As(err, &coded) || coded == nil {
		return ""
	}
	code := coded.FailureCode()
	if !validStreamFailureCode(code) {
		return ""
	}
	return code
}

func validStreamFailureCode(code string) bool {
	parts := strings.Split(code, "/")
	if len(parts) == 2 {
		switch parts[0] {
		case "center_result_invalid":
			switch parts[1] {
			case "window_unstable", "window_limit", "model_load", "state_init", "vad_model_load", "cancelled",
				"decode_failed", "vad_failed", "message_decode", "unexpected_eof", "window_chunk_limit", "history_limit",
				"output_limit", "output_write", "token_timeline", "vad_timeline", "arguments", "options_range", "native_exception":
				return true
			}
			return false
		case "center_executor_failed":
			value := strings.TrimPrefix(parts[1], "exit_")
			if value == "" || value == parts[1] || len(value) > 10 {
				return false
			}
			for _, r := range value {
				if r < '0' || r > '9' {
					return false
				}
			}
			parsed, err := strconv.ParseUint(value, 10, 32)
			return err == nil && strconv.FormatUint(parsed, 10) == value
		default:
			return false
		}
	}
	if len(parts) != 1 {
		return false
	}
	switch code {
	case "center_model_incompatible", "center_binding_stale", "center_component_missing", "center_protocol_unsupported",
		"center_whisper_failed", "center_whisper_window_unstable", "center_llama_load_failed", "center_llama_inference_failed",
		"center_result_invalid", "center_request_invalid", "center_runtime_busy", "center_executor_failed",
		"center_job_cancelled", "center_job_timeout", "center_queue_timeout", "center_spool_full", "center_session_expired", "center_session_denied", "center_closed",
		"center_stream_submit_failed", "center_stream_upload_failed", "center_stream_transport_failed", "center_stream_protocol_error", "center_recovery_failed":
		return true
	}
	return false
}

// StreamOptions controls stable-prefix publication. WindowSec and StepSec are
// consumed by the long-lived whisper.cpp decoder; they never cause independent
// whisper-cli invocations. Zero values select defaults only for fields where
// zero is not itself a valid explicit setting.
type StreamOptions struct {
	WindowSec             float64 `json:"window_sec"`
	StepSec               float64 `json:"step_sec"`
	StableRounds          int     `json:"stable_rounds"`
	TimestampToleranceSec float64 `json:"timestamp_tolerance_sec"`
	FinalizeDelaySec      float64 `json:"finalize_delay_sec"`
}

func DefaultStreamOptions() StreamOptions {
	return StreamOptions{
		WindowSec:             DefaultStreamWindowSec,
		StepSec:               DefaultStreamStepSec,
		StableRounds:          DefaultStreamStableRounds,
		TimestampToleranceSec: DefaultStreamTimestampToleranceSec,
		FinalizeDelaySec:      DefaultStreamFinalizeDelaySec,
	}
}

func (o StreamOptions) WithDefaults() StreamOptions {
	if o.WindowSec == 0 {
		o.WindowSec = DefaultStreamWindowSec
	}
	if o.StepSec == 0 {
		o.StepSec = DefaultStreamStepSec
	}
	if o.StableRounds == 0 {
		o.StableRounds = DefaultStreamStableRounds
	}
	return o
}

func (o StreamOptions) Validate() error {
	o = o.WithDefaults()
	if !domain.Finite(o.WindowSec) || o.WindowSec < 5 || o.WindowSec > 120 {
		return fmt.Errorf("stream_window_sec 须在 5..120 之间")
	}
	if !domain.Finite(o.StepSec) || o.StepSec < 0.5 || o.StepSec > 10 || o.StepSec > o.WindowSec {
		return fmt.Errorf("stream_step_sec 须在 0.5..10 之间且不大于 stream_window_sec")
	}
	if o.StableRounds < 1 || o.StableRounds > 5 {
		return fmt.Errorf("stream_stable_rounds 须为 1..5")
	}
	if !domain.Finite(o.TimestampToleranceSec) || o.TimestampToleranceSec < 0 || o.TimestampToleranceSec > 2 {
		return fmt.Errorf("stream_timestamp_tolerance_sec 须在 0..2 之间")
	}
	if !domain.Finite(o.FinalizeDelaySec) || o.FinalizeDelaySec < 0 || o.FinalizeDelaySec > 10 {
		return fmt.Errorf("stream_finalize_delay_sec 须在 0..10 之间")
	}
	return nil
}

// StreamCommit is the only transcription output visible to the streaming
// pipeline. Items contains newly committed, immutable statements, never a
// hypothesis. Empty Items with a later CommittedThroughSec represents verified
// non-speech progress and can make pending candidates ready.
type StreamCommit struct {
	EpisodeNumber       int                     `json:"episode_number"`
	Revision            uint64                  `json:"revision"`
	CommittedThroughSec float64                 `json:"committed_through_sec"`
	Items               []domain.TranscriptItem `json:"items"`
	Final               bool                    `json:"final"`
}

// StreamHypothesis is private backend evidence presented to the stable
// committer. Callers outside the ASR adapter should consume StreamCommit only.
type StreamHypothesis struct {
	EpisodeNumber       int
	Revision            uint64
	CommittedThroughSec float64
	Items               []domain.TranscriptItem
	Final               bool
}

// StreamingTranscriber keeps one native decoding context alive for the whole
// episode. Implementations must not emulate this interface by splitting an
// episode into WAV files and repeatedly invoking batch whisper-cli.
type StreamingTranscriber interface {
	TranscribeStream(
		context.Context,
		domain.Episode,
		audio.PreparedAudio,
		StreamOptions,
		func(StreamCommit) error,
	) error
}

// StreamProtocolError exposes a stable, sanitized classification. Backend
// stdout/stderr, transcript text, and local media contents are never included.
type StreamProtocolError struct {
	Code string
}

func (e *StreamProtocolError) Error() string {
	code := "protocol"
	if e != nil && strings.TrimSpace(e.Code) != "" {
		code = e.Code
	}
	return fmt.Sprintf("%s: %s", ErrStreamProtocol, code)
}

func (e *StreamProtocolError) Unwrap() error { return ErrStreamProtocol }

func streamProtocolError(code string) error {
	return &StreamProtocolError{Code: code}
}

func cloneStreamItem(item domain.TranscriptItem) domain.TranscriptItem {
	cloned := item
	if item.Probability != nil {
		probability := *item.Probability
		cloned.Probability = &probability
	}
	cloned.Words = make([]domain.TranscriptWord, len(item.Words))
	for index, word := range item.Words {
		cloned.Words[index] = word
		if word.Probability != nil {
			probability := *word.Probability
			cloned.Words[index].Probability = &probability
		}
	}
	return cloned
}

func cloneStreamItems(items []domain.TranscriptItem) []domain.TranscriptItem {
	cloned := make([]domain.TranscriptItem, len(items))
	for index, item := range items {
		cloned[index] = cloneStreamItem(item)
	}
	return cloned
}

func cloneStreamCommit(commit StreamCommit) StreamCommit {
	commit.Items = cloneStreamItems(commit.Items)
	return commit
}
