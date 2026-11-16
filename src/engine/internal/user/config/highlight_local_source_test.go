package config

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

// writeHighlightArchive 落一份历史档案。archived 可以是当前 HighlightConfig,
// 也可以是只读历史线型 legacyHighlightConfigWire——两者都必须逐字进档案字节。
func writeHighlightArchive(t *testing.T, root string, archived any) {
	t.Helper()
	raw, err := json.Marshal(archived)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "highlight-config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func highlightLocalEnvFixture() HighlightLocalCfg {
	return HighlightLocalCfg{SubtitleEnabled: false, SceneThreshold: 0.42}
}

// 本机环境与成片时长覆盖只允许有一个真值源：config.json。档案里的历史副本既不
// 参与运行时取值，也不再写盘——否则同一字段又会有两个来源。
func TestHighlightLocalEnvReadsConfigJSONNotArchive(t *testing.T) {
	root := t.TempDir()
	local := DefaultLocal()
	local.Highlight.Local = highlightLocalEnvFixture()
	override := HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 40, Default: 40}}
	local.HighlightExportOverride = &override
	if err := local.Save(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}

	archived := validStreamHighlightConfig()
	archived.Local = DefaultHighlightLocal()
	stale := HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
	archived.Export = &stale
	writeHighlightArchive(t, root, archived)

	manager := NewHighlightConfigManager(root, newCountingHighlightSecretStore())
	loaded, err := manager.LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Local != local.Highlight.Local {
		t.Fatalf("本机环境未取 config.json: %+v", loaded.Local)
	}
	if loaded.Export == nil || *loaded.Export != override {
		t.Fatalf("成片时长覆盖未取 config.json: %+v", loaded.Export)
	}

	saved, _, err := manager.Save(context.Background(), loaded, "")
	if err != nil {
		t.Fatalf("读穿值回存失败: %v", err)
	}
	if saved.Local != local.Highlight.Local || saved.Export == nil || *saved.Export != override {
		t.Fatalf("保存响应丢失读穿值: %+v %+v", saved.Local, saved.Export)
	}
	// 档案已被一次性迁移删除;本机环境/成片时长的唯一真值源是 config.json 的
	// highlight.local / highlight.export,模型子域不得再携带它们的影子副本。
	if _, err := os.Stat(filepath.Join(root, "highlight-config.json")); !os.IsNotExist(err) {
		t.Fatalf("历史档案未被删除: %v", err)
	}
	stored, err := Load(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	if stored.HighlightModel == nil {
		t.Fatal("迁移后 config.json 缺少 highlight.model")
	}
	if stored.HighlightModel.Local != (HighlightLocalCfg{}) || stored.HighlightModel.Export != nil {
		t.Fatalf("模型子域仍携带本机环境/成片时长影子副本: %+v", stored.HighlightModel)
	}
	if stored.Highlight.Local != local.Highlight.Local {
		t.Fatalf("本机环境真值源被改写: %+v", stored.Highlight.Local)
	}
	if stored.HighlightExportOverride == nil || *stored.HighlightExportOverride != override {
		t.Fatalf("成片时长真值源被改写: %+v", stored.HighlightExportOverride)
	}
}

// 历史档案的本机环境一次性搬进 config.json；搬完用户再编辑，档案不得回写覆盖。
func TestHighlightArchiveMigratesLocalEnvIntoConfigJSONOnce(t *testing.T) {
	root := t.TempDir()
	if err := DefaultLocal().Save(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}
	archived := validStreamHighlightConfig()
	archived.Local = highlightLocalEnvFixture()
	migrated := HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 4, Max: 30, Default: 30}}
	archived.Export = &migrated
	writeHighlightArchive(t, root, archived)

	manager := NewHighlightConfigManager(root, newCountingHighlightSecretStore())
	if _, err := manager.LoadPublic(); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(filepath.Join(root, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Highlight.Local != archived.Local {
		t.Fatalf("历史本机环境未迁入 config.json: %+v", cfg.Highlight.Local)
	}
	if cfg.HighlightExportOverride == nil || *cfg.HighlightExportOverride != migrated {
		t.Fatalf("历史成片时长未迁入 config.json: %+v", cfg.HighlightExportOverride)
	}

	cfg.Highlight.Local.SceneThreshold = 0.55
	if err := cfg.Save(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}
	again, err := manager.LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	if again.Local.SceneThreshold != 0.55 {
		t.Fatalf("档案回写覆盖了用户显式编辑: %+v", again.Local)
	}
}

// config.json 已被用户编辑时，历史档案的值不得覆盖它——迁移只补空，不抢真值。
func TestHighlightArchiveMigrationKeepsExplicitConfigJSON(t *testing.T) {
	root := t.TempDir()
	local := DefaultLocal()
	local.Highlight.Local.SceneThreshold = 0.5
	explicit := HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 6, Max: 20, Default: 20}}
	local.HighlightExportOverride = &explicit
	if err := local.Save(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}
	archived := validStreamHighlightConfig()
	archived.Local = highlightLocalEnvFixture()
	stale := HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
	archived.Export = &stale
	writeHighlightArchive(t, root, archived)

	manager := NewHighlightConfigManager(root, newCountingHighlightSecretStore())
	loaded, err := manager.LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Local.SceneThreshold != 0.5 || !loaded.Local.SubtitleEnabled {
		t.Fatalf("档案覆盖了已编辑的 config.json: %+v", loaded.Local)
	}
	if loaded.Export == nil || *loaded.Export != explicit {
		t.Fatalf("档案覆盖了已编辑的成片时长: %+v", loaded.Export)
	}
}

// 档案缺失(全新安装)时本机环境同样取 config.json，而不是结构体零值。
func TestHighlightLocalEnvWithoutArchive(t *testing.T) {
	root := t.TempDir()
	local := DefaultLocal()
	local.Highlight.Local = highlightLocalEnvFixture()
	if err := local.Save(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}
	manager := NewHighlightConfigManager(root, newCountingHighlightSecretStore())
	loaded, _, err := manager.LoadStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Local != local.Highlight.Local {
		t.Fatalf("无档案时本机环境未取 config.json: %+v", loaded.Local)
	}
	if loaded.Export != nil {
		t.Fatalf("无覆盖时不得凭空产生成片时长: %+v", loaded.Export)
	}
}

// 本机媒体开关与场景阈值同属本机环境：config.json 必须无损往返，
// 历史档案里的值也要能迁进来(投影不得把它们丢弃)。
func TestHighlightLocalMediaRoundTripsConfigJSON(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config.json")
	local := DefaultLocal()
	local.Highlight.Local = highlightLocalEnvFixture()
	if err := local.Save(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Highlight.Local != local.Highlight.Local {
		t.Fatalf("本机媒体设置未无损往返: %+v", reloaded.Highlight.Local)
	}

	archived := validStreamHighlightConfig()
	archived.Local = local.Highlight.Local
	fresh := t.TempDir()
	if err := DefaultLocal().Save(filepath.Join(fresh, "config.json")); err != nil {
		t.Fatal(err)
	}
	writeHighlightArchive(t, fresh, archived)
	manager := NewHighlightConfigManager(fresh, newCountingHighlightSecretStore())
	if _, err := manager.LoadPublic(); err != nil {
		t.Fatal(err)
	}
	migrated, err := Load(filepath.Join(fresh, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Highlight.Local != archived.Local {
		t.Fatalf("历史本机媒体设置未迁入 config.json: %+v", migrated.Highlight.Local)
	}
}

// 历史线型里的 whisper 路径/线程/缓存目录与 scoring/local_vision 只供解码兼容:
// 投影后必须整体消失,不得借迁移回流到 config.json。
func TestHighlightArchiveProjectionDropsDeletedFields(t *testing.T) {
	root := t.TempDir()
	if err := DefaultLocal().Save(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}
	legacy := legacyHighlightConfigDefaults()
	legacy.Version = 3
	legacy.Local.WhisperCLIPath = `W:\private\whisper-cli.exe`
	legacy.Local.WhisperStreamCLIPath = `W:\private\whisper-stream-cli.exe`
	legacy.Local.WhisperModelPath = `W:\private\ggml.bin`
	legacy.Local.VADModelPath = `W:\private\silero.bin`
	legacy.Local.TranscriptCacheDir = "legacy-cache"
	legacy.Local.WhisperThreads = 9
	legacy.Local.SubtitleEnabled = false
	legacy.Local.SceneThreshold = 0.42
	writeHighlightArchive(t, root, legacy)

	manager := NewHighlightConfigManager(root, newCountingHighlightSecretStore())
	loaded, err := manager.LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Local != (HighlightLocalCfg{SubtitleEnabled: false, SceneThreshold: 0.42}) {
		t.Fatalf("已删本机字段回流到可运行配置: %+v", loaded.Local)
	}
	raw, err := os.ReadFile(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{
		`"whisper_cli_path"`, `"whisper_stream_cli_path"`, `"whisper_model_path"`,
		`"vad_model_path"`, `"transcript_cache_dir"`, `"whisper_threads"`,
		`"scoring"`, `"local_vision"`,
	} {
		if strings.Contains(string(raw), gone) {
			t.Fatalf("已删字段 %s 被写回 config.json: %s", gone, raw)
		}
	}
}
