package modelclient

import (
	"context"
	"errors"
	"fmt"
)

type SubtitleCueOrigin string

const (
	SubtitleOriginSidecar             SubtitleCueOrigin = "sidecar"
	SubtitleOriginHighlightTranscript SubtitleCueOrigin = "highlight_transcript"
	SubtitleOriginCenterASR           SubtitleCueOrigin = "center_asr"
)

// SubtitleCue is the narrow integration DTO for the future subtitle pipeline.
// SourceText is immutable evidence; Text is the current final text. Rewriting
// never changes identity, timing, origin or SourceText.
type SubtitleCue struct {
	ID         string            `json:"id"`
	StartSec   float64           `json:"start_sec"`
	EndSec     float64           `json:"end_sec"`
	SourceText string            `json:"source_text"`
	Text       string            `json:"text"`
	Origin     SubtitleCueOrigin `json:"origin"`
}

func normalizeSubtitleCues(cues []SubtitleCue, origin SubtitleCueOrigin) ([]SubtitleCue, error) {
	if len(cues) == 0 {
		return nil, ErrSubtitleNoSpeech
	}
	if len(cues) > 16384 {
		return nil, ErrSubtitleSourceInvalid
	}
	out := append([]SubtitleCue(nil), cues...)
	lastEnd := 0.0
	seen := make(map[string]struct{}, len(out))
	for i := range out {
		cue := &out[i]
		if cue.ID == "" {
			cue.ID = fmt.Sprintf("%s-%06d", origin, i+1)
		}
		if cue.SourceText == "" {
			cue.SourceText = cue.Text
		}
		if cue.Text == "" {
			cue.Text = cue.SourceText
		}
		cue.Origin = origin
		if !runtimeSafeID(cue.ID) || !runtimeRange(cue.StartSec, cue.EndSec) || cue.StartSec < lastEnd ||
			!runtimeRewriteText(cue.SourceText) || !runtimeRewriteText(cue.Text) {
			return nil, ErrSubtitleSourceInvalid
		}
		if _, exists := seen[cue.ID]; exists {
			return nil, ErrSubtitleSourceInvalid
		}
		seen[cue.ID] = struct{}{}
		lastEnd = cue.EndSec
	}
	return out, nil
}

func ValidateSubtitleCues(cues []SubtitleCue) error {
	if len(cues) == 0 {
		return ErrSubtitleNoSpeech
	}
	_, err := normalizeSubtitleCues(cues, cues[0].Origin)
	return err
}

// SubtitleCuesFromTranscript adapts the existing batch Whisper wire result to
// final cues. No process, upload or alternate ASR implementation is introduced.
func SubtitleCuesFromTranscript(items []RuntimeTranscriptItem, durationSec float64) ([]SubtitleCue, error) {
	if len(items) == 0 {
		return nil, ErrSubtitleNoSpeech
	}
	if !runtimeFinite(durationSec) || durationSec <= 0 || durationSec > 86400 || !runtimeItems(items, 0, durationSec) {
		return nil, ErrSubtitleSourceInvalid
	}
	cues := make([]SubtitleCue, len(items))
	for i, item := range items {
		cues[i] = SubtitleCue{
			ID: fmt.Sprintf("center_asr-%06d", i+1), StartSec: item.StartSec, EndSec: item.EndSec,
			SourceText: item.Text, Text: item.Text, Origin: SubtitleOriginCenterASR,
		}
	}
	return cues, nil
}

// SidecarSubtitleSource distinguishes absence from a present but invalid file.
// A caller must return found=true whenever a sidecar exists, even when parsing
// fails; the router will then fail rather than silently replacing it with ASR.
type SidecarSubtitleSource interface {
	SidecarCues(context.Context) (cues []SubtitleCue, found bool, err error)
}

// PathSidecarSubtitleSource is the plan-aware form used by multi-source plans.
// The original interface remains valid for single-source providers.
type PathSidecarSubtitleSource interface {
	SidecarCuesForPath(context.Context, string) (cues []SubtitleCue, found bool, err error)
}

type HighlightTranscriptSubtitleSource interface {
	HighlightTranscriptCues(context.Context) (cues []SubtitleCue, found bool, err error)
}

// PathHighlightTranscriptSubtitleSource resolves the read-only analysis product
// belonging to one SourceVersion instead of relying on replaceable session state.
type PathHighlightTranscriptSubtitleSource interface {
	HighlightTranscriptCuesForPath(context.Context, string) (cues []SubtitleCue, found bool, err error)
}
type ASRSubtitleSource interface {
	TranscribeSubtitleCues(context.Context) ([]SubtitleCue, error)
}

type SubtitleSources struct {
	Sidecar   SidecarSubtitleSource
	Highlight HighlightTranscriptSubtitleSource
	ASR       ASRSubtitleSource
}

func RouteSubtitleCues(ctx context.Context, sources SubtitleSources) ([]SubtitleCue, error) {
	return RouteSubtitleCuesForPath(ctx, "", sources)
}

// RouteSubtitleCuesForPath preserves the source priority while allowing the
// application adapters to select evidence for the exact SourceVersion path.
func RouteSubtitleCuesForPath(ctx context.Context, sourcePath string, sources SubtitleSources) ([]SubtitleCue, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sources.Sidecar != nil {
		var cues []SubtitleCue
		var found bool
		var err error
		if source, ok := sources.Sidecar.(PathSidecarSubtitleSource); ok {
			cues, found, err = source.SidecarCuesForPath(ctx, sourcePath)
		} else {
			cues, found, err = sources.Sidecar.SidecarCues(ctx)
		}
		if err != nil {
			return nil, subtitleSourceError(err)
		}
		if found {
			return normalizeSubtitleCues(cues, SubtitleOriginSidecar)
		}
	}
	if sources.Highlight != nil {
		var cues []SubtitleCue
		var found bool
		var err error
		if source, ok := sources.Highlight.(PathHighlightTranscriptSubtitleSource); ok {
			cues, found, err = source.HighlightTranscriptCuesForPath(ctx, sourcePath)
		} else {
			cues, found, err = sources.Highlight.HighlightTranscriptCues(ctx)
		}
		if err != nil {
			return nil, subtitleSourceError(err)
		}
		if found {
			return normalizeSubtitleCues(cues, SubtitleOriginHighlightTranscript)
		}
	}
	if sources.ASR == nil {
		return nil, ErrSubtitleSourceNotFound
	}
	cues, err := sources.ASR.TranscribeSubtitleCues(ctx)
	if err != nil {
		return nil, subtitleSourceError(err)
	}
	return normalizeSubtitleCues(cues, SubtitleOriginCenterASR)
}

func subtitleSourceError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var subtitle *SubtitleError
	if errors.As(err, &subtitle) {
		return subtitle
	}
	return ErrSubtitleSourceInvalid
}
