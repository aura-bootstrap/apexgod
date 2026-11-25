package config

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/user/store"
)

func TestHighlightLocalOverrideSubsetMerge(t *testing.T) {
	local := DefaultLocal()
	two := 2
	fastMode := true
	local.HighlightOverride = HighlightLocalOverrideCfg{
		Quality: HighlightQualityOverrideCfg{MinHighlightsPerEpisode: &two, ScoringSelectionDisabled: &fastMode},
		Window:  HighlightWindowOverrideCfg{CandidateMaxSec: 15},
	}
	local.HighlightExportOverride = &HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}}
	core := DefaultCoreProfile()
	core.Highlight.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode = 1
	core.Highlight.HighlightAnalysisCfg.Window.CandidateMaxSec = 120
	core.Highlight.HighlightAnalysisCfg.Quality.CandidateWorkers = 4
	merged := MergeCore(local, core)
	// 本地非零字段恒胜;未覆盖字段沿用服务器底值。
	if merged.Highlight.Quality.MinHighlightsPerEpisode != 2 || merged.Highlight.Window.CandidateMaxSec != 15 {
		t.Fatalf("本地高光覆盖未恒胜: %+v", merged.Highlight.HighlightAnalysisCfg)
	}
	if merged.Highlight.Quality.CandidateWorkers != 4 || merged.Highlight.Window.CandidateMinSec != core.Highlight.HighlightAnalysisCfg.Window.CandidateMinSec {
		t.Fatalf("未覆盖字段应沿用服务器底值: %+v", merged.Highlight.HighlightAnalysisCfg)
	}
	if !merged.Highlight.Quality.ScoringSelectionDisabled {
		t.Fatal("本地评分开关覆盖丢失")
	}
	if merged.HighlightExportOverride == nil || merged.HighlightExportOverride.ExportDurationSeconds.Max != 15 {
		t.Fatalf("本地成片时长覆盖丢失: %+v", merged.HighlightExportOverride)
	}
	// 本地投影往返:覆盖子集落盘,服务器完整 analysis 不泄漏。
	raw, err := MarshalLocal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "candidate_workers") || strings.Contains(string(raw), "stream_window_sec") {
		t.Fatalf("服务器 analysis 泄漏到本地投影: %s", raw)
	}
	decoded, err := DecodeLocal(raw)
	if err != nil {
		t.Fatalf("本地覆盖投影解码失败: %v", err)
	}
	if decoded.HighlightOverride.Quality.MinHighlightsPerEpisode == nil || *decoded.HighlightOverride.Quality.MinHighlightsPerEpisode != 2 || decoded.HighlightOverride.Window.CandidateMaxSec != 15 || decoded.HighlightOverride.Quality.ScoringSelectionDisabled == nil || !*decoded.HighlightOverride.Quality.ScoringSelectionDisabled {
		t.Fatalf("覆盖子集往返丢失: %+v", decoded.HighlightOverride)
	}
	if decoded.HighlightExportOverride == nil || decoded.HighlightExportOverride.ExportDurationSeconds.Max != 15 {
		t.Fatalf("成片时长覆盖往返丢失: %+v", decoded.HighlightExportOverride)
	}
	// 零覆盖不改变既有本地投影字节(哈希稳定)。
	plain := DefaultLocal()
	plainRaw, _ := MarshalLocal(plain)
	if strings.Contains(string(plainRaw), "min_highlights_per_episode") {
		t.Fatalf("零覆盖不应落盘 analysis 字段: %s", plainRaw)
	}
}

// 质量/完整度门槛不下放用户版:旧配置残留的本地覆盖值在解码时被丢弃,
// 运行时恒用服务器底值(管理版值),且不再落盘。
func TestHighlightScoreThresholdsNotUserOverridable(t *testing.T) {
	base, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(base, &obj); err != nil {
		t.Fatal(err)
	}
	hl := obj["highlight"].(map[string]any)
	hl["quality"] = map[string]any{
		"min_highlight_score":        0.1,
		"min_completeness_score":     0.2,
		"min_highlights_per_episode": 2,
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeLocal(raw)
	if err != nil {
		t.Fatalf("含残留门槛覆盖的旧配置应可解码: %v", err)
	}
	if decoded.HighlightOverride.Quality.MinHighlightsPerEpisode == nil || *decoded.HighlightOverride.Quality.MinHighlightsPerEpisode != 2 {
		t.Fatalf("合法覆盖项丢失: %+v", decoded.HighlightOverride)
	}
	core := DefaultCoreProfile()
	core.Highlight.HighlightAnalysisCfg.Quality.MinHighlightScore = 0.7
	core.Highlight.HighlightAnalysisCfg.Quality.MinCompletenessScore = 0.8
	merged := MergeCore(decoded, core)
	if merged.Highlight.Quality.MinHighlightScore != 0.7 || merged.Highlight.Quality.MinCompletenessScore != 0.8 {
		t.Fatalf("门槛须恒用服务器值: %+v", merged.Highlight.HighlightAnalysisCfg)
	}
	out, err := MarshalLocal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "min_highlight_score") || strings.Contains(string(out), "min_completeness_score") {
		t.Fatalf("门槛不得落盘本地覆盖: %s", out)
	}
}

// 快速模式本地默认关闭:未设置时不受服务器开启值影响,显式 true/false 均恒胜;
// 服务器值与未覆盖字段不得落进本地投影。
func TestHighlightScoringSelectionDisabledServerDelivery(t *testing.T) {
	for _, server := range []bool{false, true} {
		core := DefaultCoreProfile()
		core.Highlight.Quality.ScoringSelectionDisabled = server
		local := DefaultLocal()
		local.HighlightOverride.Quality.ScoringSelectionDisabled = nil // 模拟历史稀疏配置；新出厂显式 false 另由 UI schema 测试覆盖。
		if got := MergeCore(local, core).Highlight.Quality.ScoringSelectionDisabled; got {
			t.Fatalf("未覆盖时须默认关闭,server=%v 得到 %v", server, got)
		}
		raw, err := MarshalLocal(MergeCore(local, core))
		if err != nil || strings.Contains(string(raw), "scoring_selection_disabled") {
			t.Fatalf("服务器值不得落盘: %s err=%v", raw, err)
		}
		for _, override := range []bool{false, true} {
			local.HighlightOverride.Quality.ScoringSelectionDisabled = &override
			merged := MergeCore(local, core)
			if got := merged.Highlight.Quality.ScoringSelectionDisabled; got != override {
				t.Fatalf("server=%v override=%v 得到 %v", server, override, got)
			}
			raw, err = MarshalLocal(merged)
			if err != nil || !strings.Contains(string(raw), `"scoring_selection_disabled":`+map[bool]string{false: "false", true: "true"}[override]) {
				t.Fatalf("显式覆盖 %v 未稀疏落盘: %s err=%v", override, raw, err)
			}
		}
	}
}

func TestHighlightLocalDefaultsAndLooseOverride(t *testing.T) {
	defaults := DefaultLocal()
	if defaults.Highlight.Local != DefaultHighlightLocal() {
		t.Fatalf("运行时高光默认值丢失: %+v", defaults.Highlight.Local)
	}
	raw, err := MarshalLocal(defaults)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	highlight := object["highlight"].(map[string]any)
	if _, exists := highlight["local"]; exists {
		t.Fatalf("高光内部环境不应进入出厂 JSON: %s", raw)
	}
	// 本地投影含高光本地覆盖子集(analysis),但不得泄漏服务器完整 analysis。
	if analysis, exists := highlight["analysis"]; exists {
		am, ok := analysis.(map[string]any)
		if !ok {
			t.Fatalf("本地高光覆盖层须为对象: %v", analysis)
		}
		for _, serverKey := range []string{"candidate_workers", "stream_window_sec", "vad_enter_frames", "long_shot_step_sec"} {
			if _, leaked := am[serverKey]; leaked {
				t.Fatalf("服务器 Analysis 字段泄漏到本地投影: %s", serverKey)
			}
		}
	}
	highlight["unknown_future_group"] = map[string]any{"api_key": "must-not-survive"}
	highlight["local"] = map[string]any{"subtitle_enabled": true} // 历史非默认 local 仍按原路径读取。
	delete(highlight["local"].(map[string]any), "subtitle_enabled")
	highlight["local"].(map[string]any)["scene_threshold"] = 0.42
	highlight["local"].(map[string]any)["future_local_field"] = "ignored"
	highlight["local"].(map[string]any)["secret_token"] = "must-not-survive"
	raw, _ = json.Marshal(object)
	decoded, err := DecodeLocal(raw)
	if err != nil {
		t.Fatalf("宽松本地覆盖被拒绝: %v", err)
	}
	if !decoded.Highlight.Local.SubtitleEnabled || decoded.Highlight.Local.SceneThreshold != 0.42 {
		t.Fatalf("默认值+覆盖错误: %+v", decoded.Highlight.Local)
	}
	roundtrip, _ := MarshalLocal(decoded)
	if strings.Contains(string(roundtrip), "must-not-survive") || strings.Contains(string(roundtrip), "future_local_field") {
		t.Fatalf("未知本地秘密材料被持久化: %s", roundtrip)
	}
}

func TestHighlightCoreMergeZeroizeAndStrictSchema(t *testing.T) {
	local := DefaultLocal()
	local.Highlight.Local.SceneThreshold = 0.42
	core := DefaultCoreProfile()
	core.Highlight.HighlightAnalysisCfg.Quality.CandidateWorkers = 4
	core.Highlight.HighlightAnalysisCfg.Window.CandidateTargetSec = 45
	core.Highlight.Local.SceneThreshold = 0.9
	core.Highlight.Export = &HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 20, Default: 20}}
	merged := MergeCore(local, core)
	if merged.Highlight.Local.SceneThreshold != local.Highlight.Local.SceneThreshold || merged.Highlight.Quality.CandidateWorkers != 4 || merged.Highlight.Window.CandidateTargetSec != 45 || merged.Highlight.Export == nil || merged.Highlight.Export.ExportDurationSeconds.Max != 20 {
		t.Fatalf("高光合并域错误: %+v", merged.Highlight)
	}
	if merged.CoreEmpty() {
		t.Fatal("服务器高光域应计入 CoreEmpty")
	}
	merged.ZeroizeCore()
	if merged.Highlight.Local.SceneThreshold != local.Highlight.Local.SceneThreshold || !merged.Highlight.HighlightAnalysisCfg.IsZero() || merged.Highlight.Export != nil || !merged.CoreEmpty() {
		t.Fatalf("ZeroizeCore 未正确分域: %+v", merged.Highlight)
	}
	raw, _ := MarshalLocal(merged)
	if strings.Contains(string(raw), "candidate_workers") || strings.Contains(string(raw), "candidate_target_sec") || strings.Contains(string(raw), "export_duration_seconds") {
		t.Fatalf("服务器公开执行参数写回本地: %s", raw)
	}

	serverJSON, _ := json.Marshal(core)
	if err := RequireFullSchema(serverJSON); err != nil {
		t.Fatalf("服务器嵌套 export 未通过完整 schema: %v", err)
	}
	var roundtrip CoreProfile
	if err := json.Unmarshal(serverJSON, &roundtrip); err != nil || roundtrip.Highlight.Export == nil || roundtrip.Highlight.Export.ExportDurationSeconds != core.Highlight.Export.ExportDurationSeconds {
		t.Fatalf("服务器 export 原路径往返丢失: %+v err=%v", roundtrip.Highlight.Export, err)
	}
	var object map[string]any
	_ = json.Unmarshal(serverJSON, &object)
	object["highlight"].(map[string]any)["quality"].(map[string]any)["api_key"] = "must-not-survive"
	serverJSON, _ = json.Marshal(object)
	var decoded CoreProfile
	if err := DecodeStrict(serverJSON, &decoded); err == nil || !strings.Contains(err.Error(), "api_key") || strings.Contains(err.Error(), "must-not-survive") {
		t.Fatalf("服务器未知秘密字段未严格拒绝或错误泄漏值: %v", err)
	}
}

func TestOldCoreProfileHighlightDefaults(t *testing.T) {
	core := DefaultCoreProfile()
	raw, _ := json.Marshal(core)
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	delete(object, "highlight")
	raw, _ = json.Marshal(object)
	var decoded CoreProfile
	if err := DecodeStrict(raw, &decoded); err != nil {
		t.Fatalf("旧 CoreProfile 缺省高光应升级: %v", err)
	}
	if decoded.Highlight.Quality.CandidateWorkers != 2 || decoded.Highlight.Quality.MinHighlightsPerEpisode != 1 {
		t.Fatalf("高光默认未补齐: %+v", decoded.Highlight)
	}

	raw, _ = json.Marshal(core)
	var withHighlight map[string]any
	_ = json.Unmarshal(raw, &withHighlight)
	quality := withHighlight["highlight"].(map[string]any)["quality"].(map[string]any)
	delete(quality, "min_highlights_per_episode")
	raw, _ = json.Marshal(withHighlight)
	decoded = CoreProfile{}
	if err := DecodeStrict(raw, &decoded); err != nil {
		t.Fatalf("缺少每集保底字段的 CoreProfile 应可解码: %v", err)
	}
	if decoded.Highlight.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("缺省每集保底不得被静默改写: %+v", decoded.Highlight.HighlightAnalysisCfg)
	}
}

func TestHighlightValidationFieldPaths(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Config)
		field  string
	}{
		{"score", func(c *Config) { c.Highlight.Quality.MinHighlightScore = 1.1 }, "highlight.quality.min_highlight_score"},
		{"candidate order", func(c *Config) { c.Highlight.Window.CandidateTargetSec = 10 }, "highlight.window.candidate_target_sec"},
		{"workers", func(c *Config) { c.Highlight.Quality.CandidateWorkers = 5 }, "highlight.quality.candidate_workers"},
		{"minimum negative", func(c *Config) { c.Highlight.Quality.MinHighlightsPerEpisode = -1 }, "highlight.quality.min_highlights_per_episode"},
		{"minimum above range", func(c *Config) { c.Highlight.Quality.MinHighlightsPerEpisode = 10000 }, "highlight.quality.min_highlights_per_episode"},
		{"minimum exceeds maximum", func(c *Config) {
			c.Highlight.Quality.MinHighlightsPerEpisode = c.Highlight.Quality.MaxHighlightsPerEpisode + 1
		}, "highlight.quality.min_highlights_per_episode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Default()
			test.mutate(cfg)
			errs := cfg.Validate()
			if !hasField(errs, test.field) {
				t.Fatalf("缺少唯一字段路径 %s: %v", test.field, errs)
			}
		})
	}
}

// 覆盖层保底用指针表达"已设":显式 0 合法(不保底),未设沿用底值,
// 负值/越界/大于本地每集上限仍须拒绝。
func TestHighlightOverrideEpisodeMinimumBounds(t *testing.T) {
	for _, test := range []struct {
		name      string
		set       bool
		minimum   int
		maximum   int
		wantField string
	}{
		{name: "unset"},
		{name: "explicit zero", set: true, minimum: 0},
		{name: "negative", set: true, minimum: -1, wantField: "highlight.quality.min_highlights_per_episode"},
		{name: "above range", set: true, minimum: 10000, wantField: "highlight.quality.min_highlights_per_episode"},
		{name: "exceeds maximum", set: true, minimum: 4, maximum: 3, wantField: "highlight.quality.min_highlights_per_episode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Default()
			if test.set {
				minimum := test.minimum
				cfg.HighlightOverride.Quality.MinHighlightsPerEpisode = &minimum
			}
			cfg.HighlightOverride.Quality.MaxHighlightsPerEpisode = test.maximum
			errs := cfg.Validate()
			if test.wantField == "" {
				if hasField(errs, "highlight.quality.min_highlights_per_episode") {
					t.Fatalf("合法保底覆盖被拒绝: %v", errs)
				}
				return
			}
			if !hasField(errs, test.wantField) {
				t.Fatalf("错误 %v 未指出字段 %s", errs, test.wantField)
			}
		})
	}
}

func TestHighlightLocalValidationBoundaries(t *testing.T) {
	for _, test := range []struct {
		name      string
		threshold float64
		wantField string
	}{
		{"minimum scene threshold", 0.05, ""},
		{"maximum scene threshold", 0.95, ""},
		{"scene threshold below minimum", 0.049999, "highlight.local.scene_threshold"},
		{"scene threshold above maximum", 0.950001, "highlight.local.scene_threshold"},
		{"zero scene threshold", 0, "highlight.local.scene_threshold"},
		{"one scene threshold", 1, "highlight.local.scene_threshold"},
		{"NaN scene threshold", math.NaN(), "highlight.local.scene_threshold"},
		{"infinite scene threshold", math.Inf(1), "highlight.local.scene_threshold"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Default()
			cfg.Highlight.Local.SceneThreshold = test.threshold
			errs := cfg.Validate()
			if test.wantField == "" {
				if hasField(errs, "highlight.local.scene_threshold") {
					t.Fatalf("合法本地边界值被拒绝: %v", errs)
				}
				return
			}
			if !hasField(errs, test.wantField) {
				t.Fatalf("错误 %v 未指出字段 %s", errs, test.wantField)
			}
		})
	}
}

func TestHighlightExecutionSnapshotLocalBoundaries(t *testing.T) {
	for _, local := range []HighlightLocalCfg{
		{SubtitleEnabled: true, SceneThreshold: 0.05},
		{SubtitleEnabled: false, SceneThreshold: 0.95},
	} {
		config := validUserHighlightConfig()
		config.Version = 1
		config.Local = local
		snapshot := centerHighlightSnapshot(config)
		raw, err := MarshalHighlightExecution(snapshot)
		if err != nil {
			t.Fatalf("合法本地边界值无法写入快照: %+v: %v", local, err)
		}
		decoded, err := DecodeHighlightExecution(raw)
		if err != nil {
			t.Fatalf("合法本地边界值无法从快照解析: %+v: %v", local, err)
		}
		if decoded.Local != local {
			t.Fatalf("快照本地配置改变: got=%+v want=%+v", decoded.Local, local)
		}
	}

	invalid := validUserHighlightConfig()
	invalid.Version = 1
	invalid.Local = HighlightLocalCfg{SubtitleEnabled: true, SceneThreshold: 0.01}
	raw, err := json.Marshal(centerHighlightSnapshot(invalid))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeHighlightExecution(raw); err == nil || !strings.Contains(err.Error(), "highlight.local.scene_threshold") {
		t.Fatalf("快照未拒绝越界本地阈值: %v", err)
	}
}

func TestHighlightExecutionSnapshotAndSecretLeakScan(t *testing.T) {
	cfg := DefaultLocal()
	params, err := MarshalTaskSnapshot(cfg, store.TaskModeHighlight, 5)
	if err != nil {
		t.Fatal(err)
	}
	if mode, err := SnapshotTaskMode(params); err != nil || mode != store.TaskModeHighlight {
		t.Fatalf("快照模式: %s %v", mode, err)
	}
	standard, _ := MarshalTaskSnapshot(cfg, store.TaskModeStandard, 5)
	if strings.Contains(string(standard), "task_mode") || strings.Contains(string(standard), "task_target") {
		t.Fatalf("普通快照新增任务执行字段: %s", standard)
	}
	saved := validUserHighlightConfig()
	saved.Version = 3
	saved.SecretRevision = "revision-7"
	updated, err := WithCenterSnapshotHighlightExecution(string(params), saved)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updated, "min_highlights_per_episode") {
		t.Fatalf("音频文本执行快照缺少每集保底字段: %s", updated)
	}
	execution, err := HighlightExecutionFromTask(updated)
	if err != nil || execution == nil || execution.ConfigRef != saved.Ref() || execution.Analysis.Quality.CandidateWorkers != saved.Quality.CandidateWorkers {
		t.Fatalf("执行快照往返: %+v err=%v", execution, err)
	}
	if _, err := WithCenterHighlightExecution(updated, centerExecutionFixture(t)); err == nil {
		t.Fatal("中心 schema2 快照与传统执行档互认")
	}
	afterBad, _ := HighlightExecutionFromTask(updated)
	if afterBad == nil || afterBad.ConfigRef != saved.Ref() {
		t.Fatal("失败更新污染原执行引用")
	}

	tk := store.Task{Mode: store.TaskModeHighlight, Target: 5, ParamsJSON: updated}
	taskJSON, _ := json.Marshal(tk)
	for _, projection := range []string{updated, string(taskJSON)} {
		for _, forbidden := range []string{"SecretARN", "SecretVersionID", "api_key", "API Key", "must-not-survive"} {
			if strings.Contains(projection, forbidden) {
				t.Fatalf("公开投影包含秘密字段或材料 %q: %s", forbidden, projection)
			}
		}
	}
}
