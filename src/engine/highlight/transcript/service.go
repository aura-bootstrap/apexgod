package transcript

import (
	"context"
	"strings"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
)

type ProgressFunc func(message string, percent int)

type Transcriber interface {
	Transcribe(context.Context, domain.Episode, ProgressFunc) (domain.Transcript, error)
}

// PreparedAudioTranscriber consumes the per-episode WAV prepared for analysis
// instead of invoking a second FFmpeg extraction in the ASR backend.
type PreparedAudioTranscriber interface {
	TranscribeWithAudio(context.Context, domain.Episode, audio.PreparedAudio, ProgressFunc) (domain.Transcript, error)
}

func usable(result domain.Transcript) bool {
	return strings.TrimSpace(result.Source) != "" && (len(result.Items) > 0 || result.ConfirmedNoSpeech) && result.Validate() == nil
}
