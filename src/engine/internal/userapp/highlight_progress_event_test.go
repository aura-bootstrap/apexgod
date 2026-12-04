package userapp

import (
	"encoding/json"
	"testing"
)

func TestHighlightProgressEventSchemaCompatibility(t *testing.T) {
	overall := 0.5
	data, err := json.Marshal(sseEvent{Type: "stage_progress", Pct: 0.8, StageID: "highlight_score", OverallPct: &overall})
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	if event["stageId"] != "highlight_score" || event["overallPct"] != 0.5 || event["pct"] != 0.8 {
		t.Fatalf("高光事件字段错误: %s", data)
	}
	legacy, err := json.Marshal(sseEvent{Type: "stage", Msg: "出片"})
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]any
	if err := json.Unmarshal(legacy, &old); err != nil {
		t.Fatal(err)
	}
	if _, exists := old["stageId"]; exists {
		t.Fatalf("旧事件不应新增空 stageId: %s", legacy)
	}
	if _, exists := old["overallPct"]; exists {
		t.Fatalf("旧事件不应新增空 overallPct: %s", legacy)
	}
}

func TestSubtitleProgressEventPreservesCountersAndExplicitZero(t *testing.T) {
	data, err := json.Marshal(sseEvent{
		Type: "stage_progress", TaskID: 7, StageID: "subtitle_transcribe", Pct: 0, StagePct: 0,
		Msg: "center_asr", FramesDone: 0, FramesTotal: 12, EventsDone: 3, EventsTotal: 9,
		CuesDone: 0, CuesTotal: 4, SegmentIndex: 0, SegmentCount: 2, CacheHit: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"taskId", "stageId", "pct", "stagePct", "framesDone", "framesTotal", "eventsDone", "eventsTotal", "cuesDone", "cuesTotal", "segmentIndex", "segmentCount", "cacheHit"} {
		if _, exists := event[field]; !exists {
			t.Errorf("显式零值字段 %s 被丢弃: %s", field, data)
		}
	}
	if event["taskId"] != float64(7) || event["eventsDone"] != float64(3) || event["framesTotal"] != float64(12) || event["cacheHit"] != false {
		t.Fatalf("字幕进度字段错配: %s", data)
	}
}
