package highlightclient

import (
	"context"
	"errors"
	"testing"

	"fengshen-slicer/engine/highlight/transcript"
	integration "fengshen-slicer/engine/modelclient"
)

func TestStreamingBackendJobFailureIsFatal(t *testing.T) {
	for _, code := range []string{
		"center_model_incompatible",
		"center_binding_stale",
		"center_component_missing",
		"center_protocol_unsupported",
	} {
		t.Run(code, func(t *testing.T) {
			client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
			episode, audio := prepared(t)
			runtime.state = "failed"
			runtime.code = code
			err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
			if err == nil || !errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
				t.Fatalf("job failure %s with err=%v must be a backend-unavailable failure", code, err)
			}
		})
	}
}

func TestStreamingEpisodeJobFailuresStayPerEpisode(t *testing.T) {
	for _, code := range []string{"center_whisper_failed", "center_result_invalid"} {
		t.Run(code, func(t *testing.T) {
			client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
			episode, audio := prepared(t)
			runtime.state = "failed"
			runtime.code = code
			err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
			if err == nil || errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
				t.Fatalf("single-episode job failure must not stop the whole task: %v", err)
			}
			var failure *jobFailure
			if !errors.As(err, &failure) || failure.FailureCode() != code {
				t.Fatalf("job failure lost its stable episode diagnostic: %v", err)
			}
		})
	}
}

func TestStreamingWindowUnstableIsRecoverable(t *testing.T) {
	client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
	episode, audio := prepared(t)
	runtime.state = "failed"
	runtime.code = "center_whisper_window_unstable"
	err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
	if err == nil || !errors.Is(err, transcript.ErrStreamWindowUnstable) || errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
		t.Fatalf("window instability must stay recoverable: %v", err)
	}
}

func TestStreamingNonBackendJobFailureStaysPerEpisode(t *testing.T) {
	client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
	episode, audio := prepared(t)
	runtime.state = "failed"
	runtime.code = "center_runtime_busy"
	err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
	if err == nil || errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
		t.Fatalf("transient job failure must stay per-episode: %v", err)
	}
}

func TestStreamingSubmitRejectionIsFatal(t *testing.T) {
	for _, code := range []string{
		"center_binding_stale",
		"center_component_missing",
		"center_protocol_unsupported",
		"center_model_incompatible",
		"center_session_expired",
		"center_session_denied",
		"center_closed",
	} {
		t.Run(code, func(t *testing.T) {
			client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
			episode, audio := prepared(t)
			runtime.submitErr = &integration.RuntimeHTTPError{Status: 409, Code: code}
			err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
			if err == nil || !errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
				t.Fatalf("submit rejection %s with err=%v must be a backend-unavailable failure", code, err)
			}
		})
	}
}

func TestStreamingCapacitySubmitRejectionKeepsStableCode(t *testing.T) {
	client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
	episode, audio := prepared(t)
	runtime.submitErr = &integration.RuntimeHTTPError{Status: 507, Code: "center_spool_full"}
	err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
	if got := transcript.StreamFailureCode(err); got != "center_spool_full" {
		t.Fatalf("capacity code = %q, err=%v", got, err)
	}
	if errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
		t.Fatalf("adapter promoted capacity before pipeline retry policy: %v", err)
	}
}

func TestStreamingTransientSubmitRejectionStaysPerEpisode(t *testing.T) {
	client, runtime, _ := setup(t, "highlight.transcribe", "whisper-stream")
	episode, audio := prepared(t)
	runtime.submitErr = &integration.RuntimeHTTPError{Status: 429, Code: "center_runtime_busy"}
	err := client.StreamingTranscriber(false).TranscribeStream(context.Background(), episode, audio, transcript.DefaultStreamOptions(), func(transcript.StreamCommit) error { return nil })
	if err == nil || errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
		t.Fatalf("transient submit rejection must stay per-episode: %v", err)
	}
}
