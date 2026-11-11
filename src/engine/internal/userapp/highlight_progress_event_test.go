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
