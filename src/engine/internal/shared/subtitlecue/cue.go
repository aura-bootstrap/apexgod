// Package subtitlecue owns subtitle source cues and their final composition timeline.
package subtitlecue

import (
	"errors"
	"fmt"
	"math"
	"strings"

	highlightdomain "fengshen-slicer/engine/modelclient/highlightdomain"
)

// Origin identifies the auditable source of a cue's original text.
type Origin string

const (
	OriginSidecar             Origin = "sidecar"
	OriginHighlightTranscript Origin = "highlight_transcript"
	OriginCenterASR           Origin = "center_asr"
)

var (
	ErrEmpty   = errors.New("字幕为空")
	ErrInvalid = errors.New("字幕格式无效")
)

// Cue keeps source evidence separate from the text and timestamps used in the
// final video. SourceStart/SourceEnd never change when a cue is mapped.
type Cue struct {
	ID          string  `json:"id"`
	SourceStart float64 `json:"source_start"`
	SourceEnd   float64 `json:"source_end"`
	Start       float64 `json:"start"`
	End         float64 `json:"end"`
	SourceText  string  `json:"source_text"`
	FinalText   string  `json:"final_text"`
	Origin      Origin  `json:"origin"`
	// SourcePath is optional for single-source plans. It disambiguates cues when
	// a composition combines transcripts from more than one source file.
	SourcePath string `json:"source_path,omitempty"`
}

// SourceSegment describes one actual compose input and its nominal output
// interval. FPS is optional; when positive, mapped cue bounds are quantized to
// output frame boundaries without extending beyond their visible interval.
type SourceSegment struct {
	SourcePath   string  `json:"source_path"`
	SourceStart  float64 `json:"source_start"`
	SourceEnd    float64 `json:"source_end"`
	OutputStart  float64 `json:"output_start"`
	OutputEnd    float64 `json:"output_end"`
	Speed        float64 `json:"speed"`
	TransitionIn float64 `json:"transition_in"`
	FPS          float64 `json:"fps,omitempty"`
}

// CompositionPlan is the complete source-to-final timeline for one version.
type CompositionPlan struct {
	VersionID string          `json:"version_id"`
	Duration  float64         `json:"duration"`
	Segments  []SourceSegment `json:"segments"`
}

// MappedRange is retained as a small reusable value for compose adapters.
type MappedRange struct {
	SourceStart float64 `json:"source_start"`
	SourceEnd   float64 `json:"source_end"`
	OutputStart float64 `json:"output_start"`
	Speed       float64 `json:"speed"`
}

func (o Origin) valid() bool {
	switch o {
	case OriginSidecar, OriginHighlightTranscript, OriginCenterASR:
		return true
	default:
		return false
	}
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func validSourceRange(start, end float64) bool {
	return finite(start) && finite(end) && start >= 0 && end > start
}

func sourceText(cue Cue) string {
	if cue.SourceText != "" {
		return cue.SourceText
	}
	return cue.FinalText
}

func finalText(cue Cue) string {
	if cue.FinalText != "" {
		return cue.FinalText
	}
	return cue.SourceText
}

// FromTranscriptItems adapts the model-center transcript contract without
// sharing or mutating its slice. With no explicit origin it uses
// highlight_transcript; center ASR callers can pass OriginCenterASR.
func FromTranscriptItems(items []highlightdomain.TranscriptItem, origins ...Origin) ([]Cue, error) {
	origin := OriginHighlightTranscript
	if len(origins) > 1 {
		return nil, fmt.Errorf("%w: 台词来源参数过多", ErrInvalid)
	}
	if len(origins) == 1 {
		origin = origins[0]
	}
	if !origin.valid() {
		return nil, fmt.Errorf("%w: 未知台词来源 %q", ErrInvalid, origin)
	}
	if len(items) == 0 {
		return nil, ErrEmpty
	}

	cues := make([]Cue, len(items))
	for i, item := range items {
		if err := item.Validate(); err != nil {
			return nil, fmt.Errorf("%w: 转写第 %d 条: %v", ErrInvalid, i+1, err)
		}
		// TranscriptItem has no persisted ID. Derive a stable one from its order,
		// while copying all cue-level text and timing evidence unchanged.
		cues[i] = Cue{
			ID:          fmt.Sprintf("transcript-%d", i+1),
			SourceStart: item.StartSec,
			SourceEnd:   item.EndSec,
			Start:       item.StartSec,
			End:         item.EndSec,
			SourceText:  item.Text,
			FinalText:   item.Text,
			Origin:      origin,
		}
	}
	return cues, nil
}

// FromHighlightTranscript is an explicit convenience form for existing
// highlight transcript reuse.
func FromHighlightTranscript(items []highlightdomain.TranscriptItem) ([]Cue, error) {
	return FromTranscriptItems(items, OriginHighlightTranscript)
}

func validateInputCues(cues []Cue) error {
	ids := make(map[string]struct{}, len(cues))
	for i, cue := range cues {
		if strings.TrimSpace(cue.ID) == "" {
			return fmt.Errorf("第 %d 条 cue 缺少稳定 ID", i+1)
		}
		if _, exists := ids[cue.ID]; exists {
			return fmt.Errorf("cue ID %q 重复", cue.ID)
		}
		ids[cue.ID] = struct{}{}
		if !validSourceRange(cue.SourceStart, cue.SourceEnd) {
			return fmt.Errorf("cue %q 的源时间范围无效", cue.ID)
		}
		if strings.TrimSpace(sourceText(cue)) == "" {
			return fmt.Errorf("cue %q 的原文为空", cue.ID)
		}
		if !cue.Origin.valid() {
			return fmt.Errorf("cue %q 的来源 %q 无效", cue.ID, cue.Origin)
		}
	}
	return nil
}
