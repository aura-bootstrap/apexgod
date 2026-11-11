package userapp

// 任务 10.6:SSE level 透传 + hub 兜底(user flavor 丢 debug、EvError 归一)。

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/engine"
)

func TestSSEEventLevel(t *testing.T) {
	out := sseEvent{Type: "log", Level: engine.LevelWarn, Msg: "m", Ts: "12:00:00"}
	data, _ := json.Marshal(out)
	if !strings.Contains(string(data), `"level":"warn"`) {
		t.Fatalf("SSE 应透传 level: %s", data)
	}
	// 空 level 不输出(非日志事件不带 level 字段)
	out2 := sseEvent{Type: "stage", Msg: "扫描剧集", Ts: "12:00:00"}
	data2, _ := json.Marshal(out2)
	if strings.Contains(string(data2), "level") {
		t.Fatalf("非日志事件不应带 level: %s", data2)
	}
}

func TestHubNormalize(t *testing.T) {
	h := newEventHub()
	ch := make(chan engine.Event, 4)
	h.clients[ch] = struct{}{}

	h.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelDebug, Msg: "诊断"})
	if len(ch) != 0 {
		t.Fatal("hub 应丢弃 user flavor 的 debug 事件")
	}
	h.publish(engine.Event{Type: engine.EvError, Msg: "炸"})
	ev := <-ch
	if ev.Level != engine.LevelError {
		t.Fatalf("hub 应把 EvError 归一为 error 级: %q", ev.Level)
	}
}
