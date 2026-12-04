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
	progress.Forward(Event{Type: EvStage, Msg: "出片"})
	progress.Forward(Event{Type: EvTaskProgress, TaskID: 1, Pct: 0.4})
	progress.Forward(Event{Type: EvTaskDone, TaskID: 1, Msg: "中断"})
	progress.Forward(Event{Type: EvTaskDone, TaskID: 2, Msg: "成功"})
	progress.SourceDone(1, 2)
	progress.Forward(Event{Type: EvTaskDone, TaskID: 1, Msg: "失败: injected"})
	progress.Forward(Event{Type: EvAllDone, Msg: "完成 2/2"})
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

func TestHighlightProgressPreservesSubtitleStageAndRunningCap(t *testing.T) {
	events := make(chan Event, 2)
	progress := NewHighlightProgressEmitter(events)
	progress.Analysis("highlight_prepare", "准备", 100)
	for index, wantType := range []EventType{EvStage, EvStageProgress} {
		event := <-events
		if event.Type != wantType || event.StageID != "highlight_prepare" || event.OverallPct == nil || *event.OverallPct != .99 {
			t.Fatalf("setup event %d=%+v", index, event)
		}
	}
	progress.Forward(Event{Type: EvStageProgress, TaskID: 3, StageID: "subtitle_detect", Pct: .5})
	event := <-events
	if event.StageID != "subtitle_detect" || event.TaskID != 3 || event.OverallPct == nil || *event.OverallPct != .99 {
		t.Fatalf("subtitle stage overwritten or reached 100%%: %+v", event)
	}
}

func TestHighlightProgressIndeterminateSubtitleAndTerminalCap(t *testing.T) {
	events := make(chan Event, 4)
	progress := NewHighlightProgressEmitter(events)
	progress.Analysis("highlight_prepare", "准备", 100)
	<-events
	<-events
	progress.Forward(Event{Type: EvStageProgress, TaskID: 4, StageID: "subtitle_render", Pct: -1})
	event := <-events
	if event.TaskID != 4 || event.StageID != "subtitle_render" || event.Pct != -1 || event.OverallPct == nil || *event.OverallPct != .99 {
		t.Fatalf("indeterminate subtitle progress was invented or reached 100%%: %+v", event)
	}
	progress.Forward(Event{Type: EvAllDone, Msg: "完成 1/1"})
	event = <-events
	if event.OverallPct == nil || *event.OverallPct != 1 {
		t.Fatalf("terminal event did not release 99%% running cap: %+v", event)
	}
}

func TestHighlightProgressOverallTracksEpisodeProgress(t *testing.T) {
	events := make(chan Event, 128)
	progress := NewHighlightProgressEmitter(events)
	progress.Analysis("highlight_transcribe", "第 1 集转写", 10)
	progress.Forward(Event{Type: EvTaskDone, TaskID: 1, Msg: "成功"})
	progress.Analysis("highlight_transcribe", "第 2 集转写", 20)
	progress.Forward(Event{Type: EvTaskDone, TaskID: 2, Msg: "失败: injected"})
	progress.Select()
	progress.StartSourceExport(10)
	progress.SourceDone(1, 10)
	progress.Forward(Event{Type: EvStage, Msg: "出片"})
	progress.Forward(Event{Type: EvTaskDone, TaskID: 3, Msg: "成功"})
	close(events)

	last := 0.0
	episodeOverall := make(map[string]float64)
	outputDone := 0
	for ev := range events {
		if ev.OverallPct == nil {
			continue
		}
		v := *ev.OverallPct
		if v < last {
			t.Fatalf("总进度回退: %v -> %v", last, v)
		}
		last = v
		if ev.Type == EvStageProgress && (ev.Msg == "第 1 集转写" || ev.Msg == "第 2 集转写") {
			episodeOverall[ev.Msg] = v
		}
		if ev.Type == EvTaskDone {
			outputDone++
			want := []float64{0.1, 0.2, 0.99}[outputDone-1]
			if v != want {
				t.Fatalf("第 %d 个出片终态把总进度改为 %v, 期望保持 %v", outputDone, v, want)
			}
		}
		if ev.StageID == "highlight_source_export" && v != 0.99 {
			t.Fatalf("母版导出改变了按集总进度: %v", v)
		}
	}
	if episodeOverall["第 1 集转写"] != 0.1 || episodeOverall["第 2 集转写"] != 0.2 {
		t.Fatalf("总进度未采用按集加权的分析进度: %v", episodeOverall)
	}
	if outputDone != 3 || last != 0.99 {
		t.Fatalf("运行中总进度应封顶 99%%: outputDone=%d last=%v", outputDone, last)
	}
}
