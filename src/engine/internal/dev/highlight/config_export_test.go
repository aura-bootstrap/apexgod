package highlight

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

func TestExportDefaultsAndValidation(t *testing.T) {
	config := DefaultConfig()
	if config.Export == nil || *config.Export != DefaultExportConfig() {
		t.Fatalf("全新安装默认导出策略须为 3/60/default=max: %+v", config.Export)
	}
	if got := (domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}); config.Export.ExportDurationSeconds != got {
		t.Fatalf("导出默认值不符管理版: %+v", config.Export.ExportDurationSeconds)
	}
	if err := config.Export.Validate(); err != nil {
		t.Fatalf("默认导出策略必须合法: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*ExportConfig)
		field  string
	}{
		{"min below floor", func(e *ExportConfig) { e.ExportDurationSeconds.Min = 2 }, "export.export_duration_seconds"},
		{"min above default", func(e *ExportConfig) { e.ExportDurationSeconds.Min = 40; e.ExportDurationSeconds.Default = 30 }, "export.export_duration_seconds"},
		{"default above max", func(e *ExportConfig) { e.ExportDurationSeconds.Default = 61 }, "export.export_duration_seconds"},
		{"max above ceiling", func(e *ExportConfig) { e.ExportDurationSeconds.Max = 901; e.ExportDurationSeconds.Default = 901 }, "export.export_duration_seconds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := DefaultConfig()
			tc.mutate(candidate.Export)
			err := candidate.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error=%v, want field %s", err, tc.field)
			}
		})
	}
	edge := DefaultConfig()
	edge.Export = &ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 3, Default: 3}}
	if err := edge.Validate(); err != nil {
		t.Fatalf("合法导出边界值被拒绝: %v", err)
	}
	edge.Export = &ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 900, Default: 900}}
	if err := edge.Validate(); err != nil {
		t.Fatalf("900 秒导出上限被拒绝: %v", err)
	}
	// 旧配置（无导出域）仍然合法：指针为空时跳过校验。
	old := DefaultConfig()
	old.Export = nil
	if err := old.Validate(); err != nil {
		t.Fatalf("无导出域的旧配置必须仍然合法: %v", err)
	}
}

func TestExportHashStabilityAndSnapshotNormalization(t *testing.T) {
	ctx := context.Background()
	// 升级前保存的旧配置不含 export：canonical 字节与公开 Ref() 哈希不变。
	old := savedAudioTextV1TestConfig()
	old.Export = nil
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"export"`) {
		t.Fatalf("nil 导出域进入旧配置 canonical 字节: %s", raw)
	}
	baseline := old.Ref().SHA256
	restored := old
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Export != nil || restored.Ref().SHA256 != baseline {
		t.Fatalf("旧配置导出域往返破坏哈希: %+v", restored.Export)
	}
	// 显式导出域进入公开哈希（新配置身份）。
	withExport := old
	export := DefaultExportConfig()
	withExport.Export = &export
	if withExport.Ref().SHA256 == baseline {
		t.Fatal("导出域未纳入公开 Ref() 哈希")
	}

	// 保存归一 default=max（镜像管理版），快照冻结导出域。
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	incoming := validStreamTestConfig()
	incoming.Export = &ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 30, Default: 12}}
	saved, _, err := manager.Save(ctx, incoming, "")
	if err != nil {
		t.Fatalf("保存导出策略失败: %v", err)
	}
	if saved.Export == nil || saved.Export.ExportDurationSeconds.Default != 30 {
		t.Fatalf("保存未把 default 归一到 max: %+v", saved.Export)
	}
	snapshot, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Export == nil || *snapshot.Export != *saved.Export {
		t.Fatalf("任务快照未冻结导出域: %+v", snapshot.Export)
	}
	// 重载保留归一后的导出域。
	loaded, _, err := manager.Load(ctx)
	if err != nil || loaded.Export == nil || loaded.Export.ExportDurationSeconds.Default != 30 {
		t.Fatalf("重载导出域丢失: %+v %v", loaded.Export, err)
	}
}

func TestAnalysisDefaultsAlignAdminTable(t *testing.T) {
	// 权威表：admin highlight_params.dart / billing params_defaults.json。
	legacy := LegacyAnalysisDefaults()
	if legacy.Quality.MinHighlightScore != 0.60 || legacy.Quality.MinCompletenessScore != 0.70 ||
		legacy.Window.CandidateMinSec != 10 || legacy.Window.CandidateTargetSec != 12 || legacy.Window.CandidateMaxSec != 15 ||
		legacy.Window.LongShotStepSec != 10 || legacy.Window.MinCandidateStartGapSec != 5 ||
		legacy.Quality.MaxHighlightsPerEpisode != 5 || legacy.Quality.MinHighlightsPerEpisode != 1 || legacy.Quality.CandidateWorkers != 2 {
		t.Fatalf("legacy 候选默认值未对齐管理版: %+v", legacy)
	}
	if legacy.Window.StatementPauseSec != 0.6 || legacy.Window.MaxContextExpansionSec != 8 || legacy.Window.MaxEventDurationSec != 136 ||
		legacy.Window.MaxLeadSec != 0.12 || legacy.Window.MaxTrailSec != 0.20 ||
		legacy.Window.MinMeanWordProbability != 0.5 || legacy.Window.MinBoundaryWordProbability != 0.35 || legacy.Window.DuplicateOverlapRatio != 0.5 {
		t.Fatalf("legacy 安全边界默认值漂移: %+v", legacy)
	}
	// legacy 链不携带流式字段（零值 + omitempty 保旧哈希）。
	if legacy.Stream.StreamWindowSec != 0 || legacy.Stream.StreamStableRounds != 0 || legacy.LocalAudio.VADNoiseFloorPercentile != 0 || legacy.Quality.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("legacy 默认值携带流式字段: %+v", legacy)
	}
	stream := StreamAnalysisDefaults()
	if stream.Quality.MinHighlightScore != 0.60 || stream.Quality.MinCompletenessScore != 0.70 || stream.Quality.MaxHighlightsPerEpisode != 5 ||
		stream.Window.CandidateMinSec != 10 || stream.Window.CandidateTargetSec != 12 || stream.Window.CandidateMaxSec != 15 {
		t.Fatalf("流式默认值未继承管理版候选表: %+v", stream)
	}
	if stream.Stream.StreamWindowSec != 30 || stream.Stream.StreamStepSec != 2 || stream.Stream.StreamStableRounds != 2 ||
		stream.Stream.StreamTimestampToleranceSec != 0.20 || stream.Stream.StreamFinalizeDelaySec != 2 || stream.Quality.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("流式窗口默认值漂移: %+v", stream)
	}
	// 新默认值必须通过各自链的完整校验。
	batch := DefaultConfig()
	batch.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	batch.HighlightAnalysisCfg = legacy
	if err := batch.Validate(); err != nil {
		t.Fatalf("管理版 legacy 默认值未通过批处理链校验: %v", err)
	}
	streamCfg := DefaultConfig()
	if err := streamCfg.Validate(); err != nil {
		t.Fatalf("管理版流式默认值未通过流式链校验: %v", err)
	}
}
