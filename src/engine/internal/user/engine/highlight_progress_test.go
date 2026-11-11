package engine

import "testing"

func TestHighlightProgressEmitterStagesAndMonotonicOverall(t *testing.T) {
	events := make(chan Event, 128)
	progress := NewHighlightProgressEmitter(events)
	progress.Analysis("highlight_prepare", "准备", 0)
	progress.Analysis("highlight_transcribe", "转写", 40)
	progress.Analysis("highlight_recall", "召回", 20)
	progress.Analysis("highlight_score", "评分", 80)
	progress.Select()
	progress.StartSourceExport(2)
	progress.SourceDone(2, 2)
	progress.Forward(Event{Type: EvStage, Msg: "出片"}, 2)
	progress.Forward(Event{Type: EvTaskProgress, TaskID: 1, Pct: 0.4}, 2)
	progress.Forward(Event{Type: EvTaskDone, TaskID: 1, Msg: "中断"}, 2)
	progress.Forward(Event{Type: EvTaskDone, TaskID: 2, Msg: "成功"}, 2)
	progress.SourceDone(1, 2)
	progress.Forward(Event{Type: EvTaskDone, TaskID: 1, Msg: "失败: injected"}, 2)
	progress.Forward(Event{Type: EvAllDone, Msg: "完成 2/2"}, 2)
	close(events)

	stages := make(map[string]bool)
	last := 0.0
	overallEvents := 0
	versionProgressChecked := false
	for ev := range events {
		if ev.StageID != "" {
			stages[ev.StageID] = true
		}
		if ev.OverallPct != nil {
			overallEvents++
			if *ev.OverallPct < last {
				t.Fatalf("总进度回退: %v -> %v", last, *ev.OverallPct)
			}
			last = *ev.OverallPct
		}
		if ev.Type == EvTaskProgress {
			versionProgressChecked = true
			if ev.Pct != 0.4 || ev.OverallPct != nil {
				t.Fatalf("旧版本卡进度被改写: %+v", ev)
			}
		}
	}
	for _, stage := range []string{
		"highlight_prepare", "highlight_transcribe", "highlight_recall", "highlight_score",
		"highlight_select", "highlight_source_export", HighlightStageTraditional,
	} {
		if !stages[stage] {
			t.Fatalf("缺少阶段 %s: %v", stage, stages)
		}
	}
	if !versionProgressChecked || overallEvents == 0 || last != 1 {
		t.Fatalf("进度事件不完整: version=%v overall=%d last=%v", versionProgressChecked, overallEvents, last)
	}
}
