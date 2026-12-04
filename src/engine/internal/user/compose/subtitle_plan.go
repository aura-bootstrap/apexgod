package compose

import (
	"fmt"
	"strconv"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/user/dedup"
)

func subtitleCompositionPlan(p *dedup.Params, seq int, masterPath string) (subtitlecue.CompositionPlan, error) {
	if p == nil {
		return subtitlecue.CompositionPlan{}, fmt.Errorf("字幕成片计划参数为空")
	}
	speed := p.Atempo
	if speed == 0 {
		speed = 1
	}
	if speed < 0.25 || speed > 4 {
		return subtitlecue.CompositionPlan{}, fmt.Errorf("字幕成片计划速度 %.3f 无效", speed)
	}
	fps, _ := strconv.ParseFloat(p.FPS, 64)
	plan := subtitlecue.CompositionPlan{VersionID: strconv.Itoa(seq)}
	if p.FullDuration > 0 {
		plan.Duration = p.FullDuration / speed
		plan.Segments = []subtitlecue.SourceSegment{{
			SourcePath: masterPath, SourceStart: 0, SourceEnd: p.FullDuration,
			OutputStart: 0, OutputEnd: plan.Duration, Speed: speed, FPS: fps,
		}}
		return plan, nil
	}
	if len(p.Segments) == 0 {
		if p.HeadCut < 0 || p.TargetDuration <= 0 {
			return subtitlecue.CompositionPlan{}, fmt.Errorf("字幕窗口区间无效")
		}
		plan.Duration = float64(p.TargetDuration) / speed
		plan.Segments = []subtitlecue.SourceSegment{{
			SourcePath: masterPath, SourceStart: p.HeadCut, SourceEnd: p.HeadCut + float64(p.TargetDuration),
			OutputStart: 0, OutputEnd: plan.Duration, Speed: speed, FPS: fps,
		}}
		return plan, nil
	}
	for _, transition := range p.Transitions {
		if transition.AfterSeg < 0 || transition.AfterSeg+1 >= len(p.Segments) || transition.Frames <= 0 || fps <= 0 {
			return subtitlecue.CompositionPlan{}, fmt.Errorf("字幕转场索引或帧率无效")
		}
	}
	windows := transitionWindows(p)
	plan.Segments = make([]subtitlecue.SourceSegment, len(windows))
	outputEnd := 0.0
	for i, window := range windows {
		if window.Start < 0 || window.Dur <= 0 || p.Segments[i].Dur <= 0 {
			return subtitlecue.CompositionPlan{}, fmt.Errorf("第 %d 段字幕源区间无效", i+1)
		}
		transitionIn := 0.0
		for _, transition := range p.Transitions {
			if transition.AfterSeg+1 == i {
				transitionIn = float64(transition.Frames) / fps / speed
				break
			}
		}
		outputStart := outputEnd
		if transitionIn > 0 {
			outputStart -= transitionIn
		}
		outputEnd = outputStart + window.Dur/speed
		plan.Segments[i] = subtitlecue.SourceSegment{
			SourcePath: masterPath, SourceStart: window.Start, SourceEnd: window.Start + window.Dur,
			OutputStart: outputStart, OutputEnd: outputEnd, Speed: speed, TransitionIn: transitionIn, FPS: fps,
		}
	}
	plan.Duration = outputEnd
	return plan, nil
}
