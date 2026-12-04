package compose

import (
	"math"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/user/dedup"
)

func TestSubtitleCompositionPlanFullAndWindow(t *testing.T) {
	full, err := subtitleCompositionPlan(&dedup.Params{FullDuration: 12.5, Atempo: 2, FPS: "25"}, 3, "master.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if full.Duration != 6.25 || len(full.Segments) != 1 || full.Segments[0].SourceEnd != 12.5 || full.Segments[0].OutputEnd != 6.25 {
		t.Fatalf("full 计划错误: %+v", full)
	}
	window, err := subtitleCompositionPlan(&dedup.Params{HeadCut: 8, TargetDuration: 10, FPS: "30"}, 4, "master.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if window.Segments[0].SourceStart != 8 || window.Segments[0].SourceEnd != 18 || window.Duration != 10 {
		t.Fatalf("window 计划错误: %+v", window)
	}
}

func TestSubtitleCompositionPlanTransitionMapsWithoutDoubleCue(t *testing.T) {
	params := &dedup.Params{
		FPS: "25", Atempo: 2,
		Segments:    []dedup.Segment{{Start: 0, Dur: 10}, {Start: 10, Dur: 10}},
		Transitions: []dedup.Transition{{AfterSeg: 0, Kind: "fade", Frames: 25}},
	}
	plan, err := subtitleCompositionPlan(params, 1, "master.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(plan.Duration-10) > 1e-9 {
		t.Fatalf("转场改变总时长: %.6f", plan.Duration)
	}
	second := plan.Segments[1]
	if second.SourceStart != 9 || second.SourceEnd != 20 || second.OutputStart != 4.5 || second.OutputEnd != 10 || second.TransitionIn != 0.5 {
		t.Fatalf("转场窗口映射错误: %+v", second)
	}
	cues, err := subtitlecue.MapPlan([]subtitlecue.Cue{{
		ID: "cue", SourceStart: 9.5, SourceEnd: 10.5, SourceText: "交界", FinalText: "交界", Origin: subtitlecue.OriginSidecar,
	}}, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 2 || cues[0].End != 5 || cues[1].Start != 5 {
		t.Fatalf("交界字幕重影或断档: %+v", cues)
	}
}

func TestSubtitleCompositionPlanRejectsInvalidInput(t *testing.T) {
	for _, params := range []*dedup.Params{
		nil,
		{TargetDuration: 10, Atempo: -1},
		{TargetDuration: 0},
		{FPS: "25", Segments: []dedup.Segment{{Start: 0, Dur: 1}}, Transitions: []dedup.Transition{{AfterSeg: 1, Frames: 1}}},
	} {
		if _, err := subtitleCompositionPlan(params, 1, "master.mp4"); err == nil {
			t.Fatalf("非法计划未失败: %+v", params)
		}
	}
}
