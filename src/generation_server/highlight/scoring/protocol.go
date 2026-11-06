package scoring

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// RawEvent is one model-selected event. Nil entries in ScoreEvents results mark
// invalid events while preserving their original positions.
type RawEvent struct {
	HighlightScore       float64  `json:"highlight_score"`
	ConflictScore        float64  `json:"conflict_score"`
	EmotionScore         float64  `json:"emotion_score"`
	ReversalScore        float64  `json:"reversal_score"`
	VisualScore          float64  `json:"visual_score"`
	HookScore            float64  `json:"hook_score"`
	CompletenessScore    float64  `json:"completeness_score"`
	StartUnitID          *string  `json:"start_unit_id"`
	EndUnitID            *string  `json:"end_unit_id"`
	RecommendedStartSec  *float64 `json:"recommended_start_sec"`
	RecommendedEndSec    *float64 `json:"recommended_end_sec"`
	Title                string   `json:"title"`
	Reason               string   `json:"reason"`
	Tags                 []string `json:"tags"`
	IncludeInCompilation bool     `json:"include_in_compilation"`
}

type rawEventWire struct {
	HighlightScore       *float64  `json:"highlight_score"`
	ConflictScore        *float64  `json:"conflict_score"`
	EmotionScore         *float64  `json:"emotion_score"`
	ReversalScore        *float64  `json:"reversal_score"`
	VisualScore          *float64  `json:"visual_score"`
	HookScore            *float64  `json:"hook_score"`
	CompletenessScore    *float64  `json:"completeness_score"`
	StartUnitID          *string   `json:"start_unit_id"`
	EndUnitID            *string   `json:"end_unit_id"`
	RecommendedStartSec  *float64  `json:"recommended_start_sec"`
	RecommendedEndSec    *float64  `json:"recommended_end_sec"`
	Title                *string   `json:"title"`
	Reason               *string   `json:"reason"`
	Tags                 *[]string `json:"tags"`
	IncludeInCompilation *bool     `json:"include_in_compilation"`
}

func parseEvents(content string) ([]*RawEvent, error) {
	contentBytes := bytes.TrimSpace([]byte(content))
	if len(contentBytes) > 0 && contentBytes[0] != '{' {
		var value any
		if err := decodeStrictJSON(contentBytes, &value); err != nil {
			return nil, newError(ErrorKindJSON, 0, "", "model content is not strict JSON", err)
		}
		return nil, newError(ErrorKindProtocol, 0, "", "model content must be a JSON object", nil)
	}
	var object map[string]json.RawMessage
	if err := decodeStrictJSON(contentBytes, &object); err != nil {
		return nil, newError(ErrorKindJSON, 0, "", "model content is not strict JSON", err)
	}
	if object == nil {
		return nil, newError(ErrorKindProtocol, 0, "", "model content must be a JSON object", nil)
	}

	var rawEvents []json.RawMessage
	if eventsJSON, ok := object["events"]; ok {
		trimmed := bytes.TrimSpace(eventsJSON)
		if len(trimmed) == 0 || trimmed[0] != '[' {
			return nil, newError(ErrorKindProtocol, 0, "", "events must be an array", nil)
		}
		if err := decodeStrictJSON(eventsJSON, &rawEvents); err != nil {
			return nil, newError(ErrorKindProtocol, 0, "", "events must be an array", err)
		}
	} else if _, ok := object["highlight_score"]; ok {
		legacy, err := json.Marshal(object)
		if err != nil {
			return nil, newError(ErrorKindProtocol, 0, "", "invalid legacy event", err)
		}
		rawEvents = []json.RawMessage{legacy}
	} else {
		return nil, newError(ErrorKindProtocol, 0, "", "model content has no events", nil)
	}

	events := make([]*RawEvent, len(rawEvents))
	for index, raw := range rawEvents {
		if event, ok := parseRawEvent(raw); ok {
			events[index] = event
		}
	}
	return events, nil
}

func parseRawEvent(raw json.RawMessage) (*RawEvent, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var wire rawEventWire
	if err := decodeStrictJSON(trimmed, &wire); err != nil {
		return nil, false
	}
	scores := []*float64{
		wire.HighlightScore,
		wire.ConflictScore,
		wire.EmotionScore,
		wire.ReversalScore,
		wire.VisualScore,
		wire.HookScore,
		wire.CompletenessScore,
	}
	for _, score := range scores {
		if score == nil || !validScore(*score) {
			return nil, false
		}
	}
	if wire.Title == nil || strings.TrimSpace(*wire.Title) == "" || wire.Reason == nil || strings.TrimSpace(*wire.Reason) == "" {
		return nil, false
	}
	if wire.Tags == nil {
		return nil, false
	}
	for _, tag := range *wire.Tags {
		if strings.TrimSpace(tag) == "" {
			return nil, false
		}
	}
	if wire.IncludeInCompilation == nil {
		return nil, false
	}
	if (wire.RecommendedStartSec == nil) != (wire.RecommendedEndSec == nil) {
		return nil, false
	}
	if wire.RecommendedStartSec != nil {
		start, end := *wire.RecommendedStartSec, *wire.RecommendedEndSec
		if !finite(start) || !finite(end) || start < 0 || end <= 0 || end <= start {
			return nil, false
		}
	}

	return &RawEvent{
		HighlightScore:       *wire.HighlightScore,
		ConflictScore:        *wire.ConflictScore,
		EmotionScore:         *wire.EmotionScore,
		ReversalScore:        *wire.ReversalScore,
		VisualScore:          *wire.VisualScore,
		HookScore:            *wire.HookScore,
		CompletenessScore:    *wire.CompletenessScore,
		StartUnitID:          wire.StartUnitID,
		EndUnitID:            wire.EndUnitID,
		RecommendedStartSec:  wire.RecommendedStartSec,
		RecommendedEndSec:    wire.RecommendedEndSec,
		Title:                *wire.Title,
		Reason:               *wire.Reason,
		Tags:                 *wire.Tags,
		IncludeInCompilation: *wire.IncludeInCompilation,
	}, true
}

// ValidateEvent applies the same per-event schema rules to provider responses
// and injected scorers used by local development.
func ValidateEvent(event *RawEvent) error {
	if event == nil {
		return fmt.Errorf("事件结构为空")
	}
	for _, score := range []float64{event.HighlightScore, event.ConflictScore, event.EmotionScore, event.ReversalScore, event.VisualScore, event.HookScore, event.CompletenessScore} {
		if !validScore(score) {
			return fmt.Errorf("事件评分无效")
		}
	}
	if strings.TrimSpace(event.Title) == "" || strings.TrimSpace(event.Reason) == "" || event.Tags == nil {
		return fmt.Errorf("事件标题、理由或标签无效")
	}
	for _, tag := range event.Tags {
		if strings.TrimSpace(tag) == "" {
			return fmt.Errorf("事件标签无效")
		}
	}
	if (event.RecommendedStartSec == nil) != (event.RecommendedEndSec == nil) {
		return fmt.Errorf("推荐起止秒数必须成对出现")
	}
	if event.RecommendedStartSec != nil && (!finite(*event.RecommendedStartSec) || !finite(*event.RecommendedEndSec) || *event.RecommendedStartSec < 0 || *event.RecommendedEndSec <= *event.RecommendedStartSec) {
		return fmt.Errorf("推荐起止秒数无效")
	}
	return nil
}

func validScore(value float64) bool {
	return finite(value) && value >= 0 && value <= 1
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
