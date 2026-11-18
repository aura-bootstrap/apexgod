package highlight

import (
	"context"
	"encoding/json"
	"strings"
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

// 每集保底 0(不保底)必须穿过落盘与回读:quality.min_highlights_per_episode
// 不带 omitempty,序列化一旦省略显式 0,用户设的不保底就被静默改回保底 1。
func TestZeroEpisodeMinimumSurvivesStoredRoundTrip(t *testing.T) {
	ctx := context.Background()
	for _, base := range []Config{validStreamTestConfig(), savedAudioTextV1TestConfig()} {
		t.Run(base.AnalysisChain, func(t *testing.T) {
			manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
			base.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode = 0
			if err := base.Validate(); err != nil {
				t.Fatalf("保底 0 被校验拒绝: %v", err)
			}
			raw, err := json.Marshal(base)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"min_highlights_per_episode":0`) {
				t.Fatalf("落盘字节省略了显式 0: %s", raw)
			}
			seedManagerConfig(t, manager, raw)
			loaded, _, err := manager.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode != 0 {
				t.Fatalf("回读把保底 0 补成 %d", loaded.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode)
			}
			if loaded.Ref() != base.Ref() {
				t.Fatalf("保底 0 的公开身份漂移:\n got=%+v\nwant=%+v", loaded.Ref(), base.Ref())
			}
		})
	}
}
