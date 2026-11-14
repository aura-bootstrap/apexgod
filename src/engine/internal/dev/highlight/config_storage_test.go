package highlight

import (
	"encoding/json"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
)

// seedManagerConfig 把一份高光执行档 JSON 作为 config.json 的 highlight 域落盘
// (测试夹具)。档案文件类型已废止,唯一本地落点是 config.json。
func seedManagerConfig(t *testing.T, m *ConfigManager, raw []byte) {
	t.Helper()
	cfg := config.DefaultLocal()
	cfg.Highlight = json.RawMessage(raw)
	if err := config.SaveLocal(m.Path(), cfg); err != nil {
		t.Fatal(err)
	}
}

// readManagerConfig 读回 config.json 的 highlight 域原始字节。
func readManagerConfig(t *testing.T, m *ConfigManager) []byte {
	t.Helper()
	cfg, _, err := config.LoadLocalWithReport(m.Path())
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Highlight
}
