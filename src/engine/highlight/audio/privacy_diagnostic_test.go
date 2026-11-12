package audio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPreparedMediaCannotEnterJSON(t *testing.T) {
	prepared := validPrepared(`C:\private\task\E001\audio.wav`, 1)
	prepared.SourceVideoPath = `C:\private\source.mp4`
	tests := []struct {
		name  string
		value any
	}{
		{name: "prepared value", value: prepared},
		{name: "prepared pointer", value: &prepared},
		{name: "prepare request", value: AudioPrepareRequest{SourceVideoPath: prepared.SourceVideoPath, TaskTempDir: `C:\private\task`, EpisodeNumber: 1}},
		{name: "nested scoring-like payload", value: struct {
			Episode int `json:"episode"`
			Audio   any `json:"audio"`
		}{Episode: 1, Audio: prepared}},
		{name: "decoded PCM", value: PCM{Samples: []int16{1, 2}, ContentSHA256: prepared.ContentSHA256}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(test.value)
			if !errors.Is(err, ErrLocalMediaSerialization) {
				t.Fatalf("json.Marshal error = %v, data=%s", err, data)
			}
			text := string(data)
			for _, forbidden := range []string{"audio.wav", "source.mp4", prepared.ContentSHA256, "Samples", "WAVPath"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("local media data escaped into JSON: %s", text)
				}
			}
		})
	}
}

func TestAnalysisProjectionContainsNoLocalMediaIdentity(t *testing.T) {
	analysis := AudioAnalysis{DurationSec: 1}
	data, err := json.Marshal(analysis)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{"wav", "path", "sha256", "samples", "source"} {
		if strings.Contains(strings.ToLower(text), forbidden) {
			t.Fatalf("analysis contains local media identity %q: %s", forbidden, text)
		}
	}
	evidence := analysis.NoSpeechEvidence
	if evidence != nil && evidence.Reliable && strings.TrimSpace(evidence.Backend) != "" {
		t.Fatal("zero analysis cannot confirm no speech")
	}
}

func TestAudioFailureDiagnosticsAreStableAndSanitized(t *testing.T) {
	tests := []struct {
		name string
		err  error
		kind FailureKind
	}{
		{name: "request", err: fmt.Errorf("secret-source.mp4: %w", ErrInvalidRequest), kind: FailureRequest},
		{name: "path", err: fmt.Errorf(`C:\private\audio.wav: %w`, ErrUnsafeOutput), kind: FailurePath},
		{name: "probe", err: errors.New("sensitive ffprobe stderr"), kind: FailureProbe},
		{name: "extraction", err: fmt.Errorf("secret stderr: %w", ErrExtraction), kind: FailureExtraction},
		{name: "format", err: fmt.Errorf("raw PCM: %w", ErrWAVFormat), kind: FailureFormat},
		{name: "oversized WAV", err: ErrWAVTooLarge, kind: FailureFormat},
		{name: "timeline", err: fmt.Errorf("secret timestamps: %w", ErrTimeline), kind: FailureTimeline},
		{name: "analysis", err: errors.New("sensitive analysis failure"), kind: FailureAnalysis},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			wrapped := WrapPreparationError(4, test.kind, test.err)
			var preparationError *PreparationError
			if !errors.As(wrapped, &preparationError) || preparationError.Kind != test.kind {
				t.Fatalf("error classification = %+v", preparationError)
			}
			diagnostic := DiagnosticForError(4, wrapped)
			if diagnostic.Code != DiagnosticCode || diagnostic.EpisodeNumber != 4 {
				t.Fatalf("diagnostic = %+v", diagnostic)
			}
			for _, forbidden := range []string{"secret", "private", "raw PCM", "sensitive"} {
				if strings.Contains(diagnostic.Message, forbidden) {
					t.Fatalf("diagnostic leaked %q: %+v", forbidden, diagnostic)
				}
			}
		})
	}
}

func TestProbeFailurePreservesCancellationWithoutSensitiveText(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		wrapped := WrapPreparationError(2, FailureProbe, fmt.Errorf("sensitive ffprobe stderr: %w", cause))
		if !errors.Is(wrapped, cause) {
			t.Fatalf("cancellation cause %v was not preserved: %v", cause, wrapped)
		}
		if got, want := wrapped.Error(), DiagnosticCode+": 音频分析已取消"; got != want {
			t.Fatalf("cancellation diagnostic = %q, want %q", got, want)
		}
	}
}
