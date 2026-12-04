package subtitlecue

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
)

const timeEpsilon = 1e-9

type plannedSegment struct {
	SourceSegment
	order int
}

// Map projects source cues through the actual full/window/shuffle plan. A cue
// outside every source interval is omitted; a partial intersection is clipped;
// multiple intersections receive stable output-order suffixes.
func Map(cues []Cue, segments []SourceSegment, duration float64) ([]Cue, error) {
	if !finite(duration) || duration <= 0 {
		return nil, fmt.Errorf("成片时长必须为正有限数")
	}
	if err := validateInputCues(cues); err != nil {
		return nil, err
	}
	if len(segments) == 0 {
		if len(cues) == 0 {
			return []Cue{}, nil
		}
		return nil, fmt.Errorf("成片计划缺少源区间")
	}

	planned, err := validateAndOrderSegments(segments, duration)
	if err != nil {
		return nil, err
	}
	mapped := make([]Cue, 0, len(cues))
	for _, cue := range cues {
		pieces := make([]Cue, 0, 1)
		for _, segment := range planned {
			if !sameSource(cue.SourcePath, segment.SourcePath) {
				continue
			}
			piece, ok := mapCueToSegment(cue, segment, duration)
			if ok {
				pieces = append(pieces, piece)
			}
		}
		if len(pieces) == 1 {
			mapped = append(mapped, pieces[0])
			continue
		}
		for i := range pieces {
			pieces[i].ID = fmt.Sprintf("%s-%d", cue.ID, i+1)
			mapped = append(mapped, pieces[i])
		}
	}

	sort.SliceStable(mapped, func(i, j int) bool {
		if mapped[i].Start != mapped[j].Start {
			return mapped[i].Start < mapped[j].Start
		}
		return mapped[i].ID < mapped[j].ID
	})
	if err := Validate(mapped, duration); err != nil {
		return nil, fmt.Errorf("映射后的 cue 无效: %w", err)
	}
	return mapped, nil
}

// MapPlan is the composition-plan convenience form of Map.
func MapPlan(cues []Cue, plan CompositionPlan) ([]Cue, error) {
	return Map(cues, plan.Segments, plan.Duration)
}

func validateAndOrderSegments(segments []SourceSegment, duration float64) ([]plannedSegment, error) {
	planned := make([]plannedSegment, len(segments))
	for i, segment := range segments {
		if !validSourceRange(segment.SourceStart, segment.SourceEnd) {
			return nil, fmt.Errorf("第 %d 段源时间范围无效", i+1)
		}
		if !finite(segment.OutputStart) || !finite(segment.OutputEnd) || segment.OutputStart < 0 || segment.OutputEnd <= segment.OutputStart {
			return nil, fmt.Errorf("第 %d 段输出时间范围无效", i+1)
		}
		if segment.OutputStart >= duration {
			return nil, fmt.Errorf("第 %d 段完全超出成片时长", i+1)
		}
		if !finite(segment.Speed) || segment.Speed <= 0 {
			return nil, fmt.Errorf("第 %d 段速度必须为正有限数", i+1)
		}
		if !finite(segment.TransitionIn) || segment.TransitionIn < 0 || segment.TransitionIn >= segment.OutputEnd-segment.OutputStart {
			return nil, fmt.Errorf("第 %d 段转场时长无效", i+1)
		}
		if !finite(segment.FPS) || segment.FPS < 0 {
			return nil, fmt.Errorf("第 %d 段帧率无效", i+1)
		}
		planned[i] = plannedSegment{SourceSegment: segment, order: i}
	}
	sort.SliceStable(planned, func(i, j int) bool {
		if planned[i].OutputStart != planned[j].OutputStart {
			return planned[i].OutputStart < planned[j].OutputStart
		}
		return planned[i].order < planned[j].order
	})

	for i := range planned {
		current := planned[i]
		for j := 0; j < i; j++ {
			previous := planned[j]
			if previous.OutputEnd <= current.OutputStart+timeEpsilon {
				continue
			}
			if j != i-1 || current.TransitionIn <= 0 {
				return nil, fmt.Errorf("第 %d 段与前一输出区间重叠但未声明唯一转场", current.order+1)
			}
			overlap := previous.OutputEnd - current.OutputStart
			if math.Abs(overlap-current.TransitionIn) > timeEpsilon {
				return nil, fmt.Errorf("第 %d 段转场时长与输出重叠不一致", current.order+1)
			}
		}
		if i > 0 && current.TransitionIn > 0 && planned[i-1].OutputEnd <= current.OutputStart+timeEpsilon {
			return nil, fmt.Errorf("第 %d 段声明了不存在的转场重叠", current.order+1)
		}
	}
	return planned, nil
}

func sameSource(cuePath, segmentPath string) bool {
	if cuePath == "" || segmentPath == "" {
		return true
	}
	return filepath.Clean(cuePath) == filepath.Clean(segmentPath)
}

func mapCueToSegment(cue Cue, segment plannedSegment, duration float64) (Cue, bool) {
	// During an xfade both frames are blended, but showing both source cues
	// causes doubled subtitles. Assign the overlap to the outgoing segment and
	// start the incoming cue's visible interval after TransitionIn.
	visibleSourceStart := segment.SourceStart + segment.TransitionIn*segment.Speed
	visibleOutputStart := segment.OutputStart + segment.TransitionIn
	if visibleSourceStart >= segment.SourceEnd || visibleOutputStart >= segment.OutputEnd {
		return Cue{}, false
	}

	startSource := math.Max(cue.SourceStart, visibleSourceStart)
	endSource := math.Min(cue.SourceEnd, segment.SourceEnd)
	// OutputEnd can be shorter than SourceEnd/Speed after a micro-trim.
	outputSourceEnd := segment.SourceStart + (segment.OutputEnd-segment.OutputStart)*segment.Speed
	endSource = math.Min(endSource, outputSourceEnd)
	if endSource <= startSource {
		return Cue{}, false
	}

	start := segment.OutputStart + (startSource-segment.SourceStart)/segment.Speed
	end := segment.OutputStart + (endSource-segment.SourceStart)/segment.Speed
	start = math.Max(start, visibleOutputStart)
	end = math.Min(end, segment.OutputEnd)
	start = clampTime(start, duration)
	end = clampTime(end, duration)
	if segment.FPS > 0 {
		start = math.Ceil(start*segment.FPS-timeEpsilon) / segment.FPS
		end = math.Floor(end*segment.FPS+timeEpsilon) / segment.FPS
		start = clampTime(start, duration)
		end = clampTime(end, duration)
	}
	start = normalizeTime(start)
	end = normalizeTime(end)
	if end <= start {
		return Cue{}, false
	}

	result := cue
	result.Start = start
	result.End = end
	if result.SourceText == "" {
		result.SourceText = cue.FinalText
	}
	if result.FinalText == "" {
		result.FinalText = cue.SourceText
	}
	return result, true
}

func clampTime(value, duration float64) float64 {
	if value < 0 {
		return 0
	}
	if value > duration {
		return duration
	}
	return value
}

func normalizeTime(value float64) float64 {
	return math.Round(value*1e9) / 1e9
}

// Validate checks final timeline ordering, non-overlap, bounds and stable IDs.
// Source metadata is validated by parsers and Map before projection.
func Validate(cues []Cue, duration float64) error {
	if !finite(duration) || duration <= 0 {
		return fmt.Errorf("成片时长必须为正有限数")
	}
	ids := make(map[string]struct{}, len(cues))
	for i, cue := range cues {
		if strings.TrimSpace(cue.ID) == "" {
			return fmt.Errorf("第 %d 条 cue 缺少 ID", i+1)
		}
		if _, exists := ids[cue.ID]; exists {
			return fmt.Errorf("cue ID %q 重复", cue.ID)
		}
		ids[cue.ID] = struct{}{}
		if !finite(cue.Start) || !finite(cue.End) || cue.Start < 0 || cue.End < cue.Start || cue.End > duration {
			return fmt.Errorf("cue %q 超出成片时长或时间无效", cue.ID)
		}
		if cue.End == cue.Start {
			return fmt.Errorf("cue %q 是零长度字幕", cue.ID)
		}
		if strings.TrimSpace(finalText(cue)) == "" {
			return fmt.Errorf("cue %q 的最终文本为空", cue.ID)
		}
		if i > 0 {
			previous := cues[i-1]
			if cue.Start < previous.Start || (cue.Start == previous.Start && cue.ID < previous.ID) {
				return fmt.Errorf("cue %q 未按最终播放顺序排列", cue.ID)
			}
			if cue.Start < previous.End {
				return fmt.Errorf("cue %q 与前一条字幕重叠", cue.ID)
			}
		}
	}
	return nil
}
