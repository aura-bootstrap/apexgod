package engine

// 任务 10.6:user flavor debug 源头丢弃 / EvError 级别归一 / internal 放行。

import (
	"testing"

	"fengshen-slicer/engine/internal/shared/build"
)

func TestEmitDebugDroppedInUserFlavor(t *testing.T) {
	ch := make(chan Event, 4)
	emit(ch, Event{Type: EvLog, Level: LevelDebug, Msg: "诊断"})
	if len(ch) != 0 {
		t.Fatal("user flavor 应在 emit 源头丢弃 debug 事件")
	}
	emit(ch, Event{Type: EvLog, Level: LevelInfo, Msg: "正常"})
	if len(ch) != 1 {
		t.Fatal("info 事件应保留")
	}

	old := build.Flavor
	build.Flavor = "internal"
	defer func() { build.Flavor = old }()
	emit(ch, Event{Type: EvLog, Level: LevelDebug, Msg: "诊断"})
	if len(ch) != 2 {
		t.Fatal("internal flavor 应保留 debug 事件")
	}
}

func TestEmitEvErrorLevel(t *testing.T) {
	ch := make(chan Event, 1)
	emit(ch, Event{Type: EvError, Msg: "炸"})
	ev := <-ch
	if ev.Level != LevelError {
		t.Fatalf("EvError 应归一为 error 级: %q", ev.Level)
	}
}
