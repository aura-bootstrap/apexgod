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
	return resolveDialogueRange(units, allowed, startID, endID, duration, options, nil, false)
}

// ResolveAudioTextDialogueRange is the audio_text_v1 safety boundary. Model
// output contributes IDs only: word timestamps, silence/pause evidence,
// configured margins and overlap intervals determine the actual source range.
func ResolveAudioTextDialogueRange(units, allowed []domain.SpeechUnit, startID, endID string, features *domain.CandidateAudioFeatures, duration float64, options Options) (float64, float64, error) {
	if features == nil {
		return 0, 0, fmt.Errorf("缺少音频安全切点证据")
	}
	return resolveDialogueRange(units, allowed, startID, endID, duration, options, features, true)
}

func resolveDialogueRange(units, allowed []domain.SpeechUnit, startID, endID string, duration float64, options Options, features *domain.CandidateAudioFeatures, requireWords bool) (float64, float64, error) {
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
	first, firstOK := indices[startID]
	last, lastOK := indices[endID]
	if !firstOK || !lastOK {
		return 0, 0, fmt.Errorf("AI 未选择有效的语句 ID")
	}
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
		if requireWords && !validSelectedWordTimeline(unit) {
			return 0, 0, fmt.Errorf("语音词级时间缺失或异常，无法安全裁剪")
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
	if requireWords {
		start = firstWord(selected[0]).StartSec
		end = lastWord(selected[len(selected)-1]).EndSec
	}
	previousEnd := 0.0
	if first > 0 {
		previousEnd = units[first-1].EndSec
		if requireWords && len(units[first-1].Words) > 0 {
			previousEnd = lastWord(units[first-1]).EndSec
		}
	}
	nextStart := duration
	if last+1 < len(units) {
		nextStart = units[last+1].StartSec
		if requireWords && len(units[last+1].Words) > 0 {
			nextStart = firstWord(units[last+1]).StartSec
		}
	}
	if requireWords {
		previousEnd, nextStart, err = constrainMarginsBySilence(features, start, end, previousEnd, nextStart, duration)
		if err != nil {
			return 0, 0, err
		}
	}
	if previousEnd > start || nextStart < end || end > duration || start < 0 {
		return 0, 0, fmt.Errorf("切点与相邻语音重叠或超出源视频")
	}
	start -= math.Min(options.MaxLeadSec, math.Max(0, start-previousEnd)/2)
	end += math.Min(options.MaxTrailSec, math.Max(0, nextStart-end)/2)
	start = math.Max(0, start)
	end = math.Min(duration, end)
	if requireWords && cutCrossesOverlap(features.Overlaps, start, end, duration) {
		return 0, 0, fmt.Errorf("切点落入重叠说话保护区")
	}
	if !domain.ValidRange(start, end) || end-start > options.MaxEventDurationSec {
		return 0, 0, fmt.Errorf("完整语句过长或切点无效，拒绝硬切")
	}
	return start, end, nil
}

func validSelectedWordTimeline(unit domain.SpeechUnit) bool {
	if len(unit.Words) == 0 {
		return false
	}
	previousEnd := -1.0
	for _, word := range unit.Words {
		if word.Validate() != nil || word.StartSec < unit.StartSec || word.EndSec > unit.EndSec || word.StartSec < previousEnd {
			return false
		}
		previousEnd = word.EndSec
	}
	return true
}

func constrainMarginsBySilence(features *domain.CandidateAudioFeatures, start, end, previousEnd, nextStart, duration float64) (float64, float64, error) {
	intervals := make([]domain.AudioInterval, 0, len(features.Silence)+len(features.Pauses))
	intervals = append(intervals, features.Silence...)
	intervals = append(intervals, features.Pauses...)
	for _, interval := range intervals {
		if err := interval.Validate(); err != nil || interval.EndSec > duration {
			return 0, 0, fmt.Errorf("静音或停顿证据无效")
		}
		if interval.EndSec <= start && interval.EndSec >= previousEnd {
			previousEnd = math.Max(previousEnd, interval.StartSec)
		}
		if interval.StartSec >= end && interval.StartSec <= nextStart {
			nextStart = math.Min(nextStart, interval.EndSec)
		}
	}
	return previousEnd, nextStart, nil
}

func cutCrossesOverlap(overlaps []domain.OverlapInterval, start, end, duration float64) bool {
	for _, overlap := range overlaps {
		if overlap.Validate() != nil || overlap.EndSec > duration {
			return true
		}
		if (overlap.StartSec < start && start < overlap.EndSec) || (overlap.StartSec < end && end < overlap.EndSec) {
			return true
		}
	}
	return false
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
