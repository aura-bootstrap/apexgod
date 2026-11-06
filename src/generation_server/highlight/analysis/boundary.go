package analysis

import (
	"fmt"
	"math"

	"fengshen-slicer/generation_server/highlight/domain"
)

func ResolveDialogueRange(units, allowed []domain.SpeechUnit, startID, endID string, duration float64) (float64, float64, error) {
	return ResolveDialogueRangeWithOptions(units, allowed, startID, endID, duration, Options{})
}

// ResolveDialogueRangeWithOptions applies configured confidence, lead/trail,
// and event-duration limits without cutting through adjacent speech.
func ResolveDialogueRangeWithOptions(units, allowed []domain.SpeechUnit, startID, endID string, duration float64, options Options) (float64, float64, error) {
	options, err := validatedOptions(options)
	if err != nil {
		return 0, 0, err
	}
	if !domain.Finite(duration) || duration <= 0 {
		return 0, 0, fmt.Errorf("视频时长无效")
	}
	indices := make(map[string]int, len(units))
	allowedIDs := make(map[string]struct{}, len(allowed))
	for index, unit := range units {
		indices[unit.ID] = index
	}
	for _, unit := range allowed {
		allowedIDs[unit.ID] = struct{}{}
	}
	if _, ok := allowedIDs[startID]; !ok {
		return 0, 0, fmt.Errorf("AI 未选择有效的起始语句 ID")
	}
	if _, ok := allowedIDs[endID]; !ok {
		return 0, 0, fmt.Errorf("AI 未选择有效的结束语句 ID")
	}
	first, last := indices[startID], indices[endID]
	if last < first {
		return 0, 0, fmt.Errorf("AI 语句顺序无效")
	}
	for _, unit := range units[first : last+1] {
		if _, ok := allowedIDs[unit.ID]; !ok {
			return 0, 0, fmt.Errorf("AI 语句范围包含不可选语句")
		}
	}
	selected := units[first : last+1]
	probabilities := make([]float64, 0)
	for _, unit := range selected {
		if !unit.AlignmentReliable {
			return 0, 0, fmt.Errorf("语音词对齐缺失或异常，无法安全裁剪")
		}
		for _, word := range unit.Words {
			if word.Probability != nil {
				if !domain.Finite(*word.Probability) {
					return 0, 0, fmt.Errorf("语音对齐置信度无效")
				}
				probabilities = append(probabilities, *word.Probability)
			}
		}
	}
	if len(probabilities) > 0 {
		total := 0.0
		for _, probability := range probabilities {
			total += probability
		}
		if total/float64(len(probabilities)) < options.MinMeanWordProbability {
			return 0, 0, fmt.Errorf("语音平均对齐置信度不足")
		}
	}
	for _, word := range []domain.TranscriptWord{firstWord(selected[0]), lastWord(selected[len(selected)-1])} {
		if word.Probability != nil && *word.Probability < options.MinBoundaryWordProbability {
			return 0, 0, fmt.Errorf("语音首尾对齐置信度不足")
		}
	}

	start, end := selected[0].StartSec, selected[len(selected)-1].EndSec
	previousEnd := 0.0
	if first > 0 {
		previousEnd = units[first-1].EndSec
	}
	nextStart := duration
	if last+1 < len(units) {
		nextStart = units[last+1].StartSec
	}
	if previousEnd > start || nextStart < end || end > duration || start < 0 {
		return 0, 0, fmt.Errorf("切点与相邻语音重叠或超出源视频")
	}
	start -= math.Min(options.MaxLeadSec, math.Max(0, start-previousEnd)/2)
	end += math.Min(options.MaxTrailSec, math.Max(0, nextStart-end)/2)
	start = math.Max(0, start)
	end = math.Min(duration, end)
	if !domain.ValidRange(start, end) || end-start > options.MaxEventDurationSec {
		return 0, 0, fmt.Errorf("完整语句过长或切点无效，拒绝硬切")
	}
	return start, end, nil
}

func firstWord(unit domain.SpeechUnit) domain.TranscriptWord {
	if len(unit.Words) == 0 {
		return domain.TranscriptWord{}
	}
	return unit.Words[0]
}

func lastWord(unit domain.SpeechUnit) domain.TranscriptWord {
	if len(unit.Words) == 0 {
		return domain.TranscriptWord{}
	}
	return unit.Words[len(unit.Words)-1]
}
