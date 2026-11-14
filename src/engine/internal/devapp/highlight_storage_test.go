package devapp

import (
	"encoding/json"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/highlight"
)

// seedHighlightConfigJSON 把一份高光执行档 JSON 作为 config.json 的 highlight 域
// 落盘(测试夹具)。档案文件类型已废止,唯一本地落点是 config.json。
func seedHighlightConfigJSON(t *testing.T, s *server, raw []byte) {
	t.Helper()
	cfg := config.DefaultLocal()
	cfg.Highlight = json.RawMessage(raw)
	if err := config.SaveLocal(s.highlightManager().Path(), cfg); err != nil {
		t.Fatal(err)
	}
}

// readHighlightConfigJSON 读回 config.json 的 highlight 域原始字节。
func readHighlightConfigJSON(t *testing.T, s *server) []byte {
	t.Helper()
	cfg, _, err := config.LoadLocalWithReport(s.highlightManager().Path())
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Highlight
}

// snapshotHighlightConfig 把任务快照里的高光执行档原始 JSON 解码为执行配置。
func snapshotHighlightConfig(t *testing.T, cfg *config.Config) highlight.Config {
	t.Helper()
	var exec highlight.Config
	if err := json.Unmarshal(cfg.Highlight, &exec); err != nil {
		t.Fatal(err)
	}
	return exec
}
