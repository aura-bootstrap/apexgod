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
func TestLegacyFlatConfigMigratesOnceWithoutChangingValues(t *testing.T) {
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	want := DefaultConfig()
	want.Version = 10
	want.Local.SceneThreshold = 0.42
	want.Media.SceneThreshold = 0.42
	want.Quality.MinHighlightScore = 0.73
	legacy := legacyStoredConfig{
		Version: want.Version,
		Local: legacyStoredLocal{
			LocalConfig: want.Local, TranscriptCacheDir: "legacy-cache", WhisperThreads: 4,
		},
		Analysis: legacyStoredAnalysis{
			QualityConfig: want.Quality, WindowConfig: want.Window,
			StreamConfig: want.Stream, LocalAudioConfig: want.LocalAudio,
		},
		Export: want.Export, Scoring: json.RawMessage(`{"provider":"legacy"}`),
		SecretRevision: want.SecretRevision, AnalysisChain: want.AnalysisChain,
		AudioFeatureSchema: want.AudioFeatureSchema, PromptVersion: want.PromptVersion,
		ModelExecution: want.ModelExecution, ScoreRoute: want.ScoreRoute,
		LocalVision: json.RawMessage(`{"enabled":true}`),
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	seedManagerConfig(t, manager, raw)
	got, err := manager.LoadPublic()
	if err != nil {
		t.Fatalf("旧扁平配置自动迁移失败: %v", err)
	}
	if got.Ref() != want.Ref() || got.Local != want.Local || got.HighlightAnalysisCfg != want.HighlightAnalysisCfg {
		t.Fatalf("迁移改变了用户配置:\n got=%+v\nwant=%+v", got, want)
	}
	migrated := readManagerConfig(t, manager)
	if _, err := decodeStored(migrated); err != nil {
		t.Fatalf("迁移后仍不是当前嵌套结构: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(migrated, &top); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"analysis", "scoring", "local_vision"} {
		if _, ok := top[key]; ok {
			t.Fatalf("迁移后仍保留旧键 %s: %s", key, migrated)
		}
	}
	if _, err := manager.LoadPublic(); err != nil {
		t.Fatal(err)
	}
	if again := readManagerConfig(t, manager); string(again) != string(migrated) {
		t.Fatalf("重复读取不应再次改写:\n%s\n%s", migrated, again)
	}
}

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
