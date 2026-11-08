package audio

import (
	"errors"
	"math"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestValidateTimelineTable(t *testing.T) {
	validTranscript := domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
		{StartSec: 0.1, EndSec: 0.4, Text: "第一句。"},
		{StartSec: 0.5, EndSec: 0.9, Text: "第二句。"},
	}}
	tests := []struct {
		name          string
		prepared      PreparedAudio
		mediaDuration float64
		transcript    domain.Transcript
		want          error
	}{
		{name: "valid", prepared: validPrepared("audio.wav", 1), mediaDuration: 1, transcript: validTranscript},
		{name: "small container rounding", prepared: validPrepared("audio.wav", 1), mediaDuration: 1.2, transcript: validTranscript},
		{name: "empty WAV", prepared: validPrepared("audio.wav", 0), mediaDuration: 0, transcript: domain.Transcript{}, want: ErrEmptyAudio},
		{name: "WAV probe drift", prepared: validPrepared("audio.wav", 1), mediaDuration: 2, transcript: validTranscript, want: ErrTimeline},
		{name: "zero probe duration", prepared: validPrepared("audio.wav", 1), mediaDuration: 0, transcript: validTranscript, want: ErrTimeline},
		{name: "infinite probe duration", prepared: validPrepared("audio.wav", 1), mediaDuration: math.Inf(1), transcript: validTranscript, want: ErrTimeline},
		{name: "statement beyond WAV", prepared: validPrepared("audio.wav", 1), mediaDuration: 1, transcript: domain.Transcript{Items: []domain.TranscriptItem{{StartSec: 0.8, EndSec: 1.2, Text: "越界"}}}, want: ErrTimeline},
		{name: "statement beyond media", prepared: validPrepared("audio.wav", 1.2), mediaDuration: 1, transcript: domain.Transcript{Items: []domain.TranscriptItem{{StartSec: 0.8, EndSec: 1.1, Text: "越界"}}}, want: ErrTimeline},
		{name: "negative statement", prepared: validPrepared("audio.wav", 1), mediaDuration: 1, transcript: domain.Transcript{Items: []domain.TranscriptItem{{StartSec: -0.2, EndSec: 0.2, Text: "无效"}}}, want: ErrTimeline},
		{name: "NaN statement", prepared: validPrepared("audio.wav", 1), mediaDuration: 1, transcript: domain.Transcript{Items: []domain.TranscriptItem{{StartSec: math.NaN(), EndSec: 0.2, Text: "无效"}}}, want: ErrTimeline},
		{name: "unstable statement order", prepared: validPrepared("audio.wav", 2), mediaDuration: 2, transcript: domain.Transcript{Items: []domain.TranscriptItem{{StartSec: 1, EndSec: 1.2, Text: "后"}, {StartSec: 0.2, EndSec: 0.4, Text: "前"}}}, want: ErrTimeline},
		{name: "unconfirmed silence is not evidence", prepared: validPrepared("audio.wav", 1), mediaDuration: 1, transcript: domain.Transcript{ConfirmedNoSpeech: true}, want: ErrTimeline},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateTimeline(test.prepared, test.mediaDuration, test.transcript)
			if test.want == nil && err != nil {
				t.Fatalf("ValidateTimeline error = %v", err)
			}
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("ValidateTimeline error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestValidateTimelineRejectsSampleDurationMismatch(t *testing.T) {
	prepared := validPrepared("audio.wav", 1)
	prepared.SampleCount = AnalysisSampleRate / 2
	if err := ValidateTimeline(prepared, 1, domain.Transcript{}); !errors.Is(err, ErrTimeline) {
		t.Fatalf("sample/duration mismatch error = %v", err)
	}
}

func TestValidateSpeechUnitTimeline(t *testing.T) {
	prepared := validPrepared("audio.wav", 2)
	valid := []domain.SpeechUnit{{ID: "u001", StartSec: 0.2, EndSec: 0.8}, {ID: "u002", StartSec: 1, EndSec: 1.8}}
	if err := ValidateSpeechUnitTimeline(prepared, 2, valid); err != nil {
		t.Fatal(err)
	}
	invalid := append([]domain.SpeechUnit(nil), valid...)
	invalid[1].EndSec = 3
	if err := ValidateSpeechUnitTimeline(prepared, 2, invalid); !errors.Is(err, ErrTimeline) {
		t.Fatalf("speech unit error = %v", err)
	}
}
