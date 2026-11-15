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
	local.HighlightOverride = HighlightLocalOverrideCfg{
		MinHighlightsPerEpisode:  &two,
		CandidateMaxSec:          15,
		ScoringSelectionDisabled: true,
	}
	local.HighlightExportOverride = &HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}}
	core := DefaultCoreProfile()
	core.Highlight.Analysis.MinHighlightsPerEpisode = 1
	core.Highlight.Analysis.CandidateMaxSec = 120
	core.Highlight.Analysis.CandidateWorkers = 4
	merged := MergeCore(local, core)
	// 本地非零字段恒胜;未覆盖字段沿用服务器底值。
	if merged.Highlight.Analysis.MinHighlightsPerEpisode != 2 || merged.Highlight.Analysis.CandidateMaxSec != 15 {
		t.Fatalf("本地高光覆盖未恒胜: %+v", merged.Highlight.Analysis)
	}
	if merged.Highlight.Analysis.CandidateWorkers != 4 || merged.Highlight.Analysis.CandidateMinSec != core.Highlight.Analysis.CandidateMinSec {
		t.Fatalf("未覆盖字段应沿用服务器底值: %+v", merged.Highlight.Analysis)
	}
	if !merged.Highlight.Analysis.ScoringSelectionDisabled {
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
	if decoded.HighlightOverride.MinHighlightsPerEpisode == nil || *decoded.HighlightOverride.MinHighlightsPerEpisode != 2 || decoded.HighlightOverride.CandidateMaxSec != 15 || !decoded.HighlightOverride.ScoringSelectionDisabled {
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
	hl["analysis"] = map[string]any{
		"min_highlight_score":       0.1,
		"min_completeness_score":    0.2,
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
	if decoded.HighlightOverride.MinHighlightsPerEpisode == nil || *decoded.HighlightOverride.MinHighlightsPerEpisode != 2 {
		t.Fatalf("合法覆盖项丢失: %+v", decoded.HighlightOverride)
	}
	core := DefaultCoreProfile()
	core.Highlight.Analysis.MinHighlightScore = 0.7
	core.Highlight.Analysis.MinCompletenessScore = 0.8
	merged := MergeCore(decoded, core)
	if merged.Highlight.Analysis.MinHighlightScore != 0.7 || merged.Highlight.Analysis.MinCompletenessScore != 0.8 {
		t.Fatalf("门槛须恒用服务器值: %+v", merged.Highlight.Analysis)
	}
	out, err := MarshalLocal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "min_highlight_score") || strings.Contains(string(out), "min_completeness_score") {
		t.Fatalf("门槛不得落盘本地覆盖: %s", out)
	}
}

// 跳过评分开关由管理版下发，本地覆盖取或：服务器开启后本地关闭不撤销直裁，
// 服务器关闭时本地开启仍恒胜；本地未覆盖不得把服务器值写进本地投影。
func TestHighlightScoringSelectionDisabledServerDelivery(t *testing.T) {
	for _, c := range []struct{ server, local, want bool }{
		{false, false, false},
		{true, false, true},
		{false, true, true},
		{true, true, true},
	} {
		core := DefaultCoreProfile()
		core.Highlight.Analysis.ScoringSelectionDisabled = c.server
		local := DefaultLocal()
		local.HighlightOverride.ScoringSelectionDisabled = c.local
		merged := MergeCore(local, core)
		if merged.Highlight.Analysis.ScoringSelectionDisabled != c.want {
			t.Fatalf("server=%v local=%v 应得 %v: %+v", c.server, c.local, c.want, merged.Highlight.Analysis)
		}
		if !c.local {
			raw, err := MarshalLocal(merged)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "scoring_selection_disabled") {
				t.Fatalf("服务器下发值泄漏到本地投影: %s", raw)
			}
		}
	}
}

func TestHighlightLocalDefaultsAndLooseOverride(t *testing.T) {
	defaults := DefaultLocal()
	if defaults.Highlight.Local.TranscriptCacheDir != "highlight-cache" {
		t.Fatalf("默认转写缓存目录错误: %+v", defaults.Highlight.Local)
	}
	raw, err := MarshalLocal(defaults)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	highlight := object["highlight"].(map[string]any)
	// 本地投影含高光本地覆盖子集(analysis),但不得泄漏服务器 scoring 或完整 analysis。
	if _, exists := highlight["scoring"]; exists {
		t.Fatal("服务器 Scoring 泄漏到本地投影")
	}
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
	highlight["local"].(map[string]any)["whisper_threads"] = 7
	delete(highlight["local"].(map[string]any), "transcript_cache_dir")
	highlight["local"].(map[string]any)["future_local_field"] = "ignored"
	highlight["local"].(map[string]any)["secret_token"] = "must-not-survive"
	raw, _ = json.Marshal(object)
	decoded, err := DecodeLocal(raw)
	if err != nil {
		t.Fatalf("宽松本地覆盖被拒绝: %v", err)
	}
	if decoded.Highlight.Local.WhisperThreads != 7 || !decoded.Highlight.Local.SubtitleEnabled || decoded.Highlight.Local.SceneThreshold != 0.3 || decoded.Highlight.Local.TranscriptCacheDir != "highlight-cache" {
		t.Fatalf("默认值+覆盖错误: %+v", decoded.Highlight.Local)
	}
	roundtrip, _ := MarshalLocal(decoded)
	if strings.Contains(string(roundtrip), "must-not-survive") || strings.Contains(string(roundtrip), "future_local_field") {
		t.Fatalf("未知本地秘密材料被持久化: %s", roundtrip)
	}
}

func TestHighlightCoreMergeZeroizeAndStrictSchema(t *testing.T) {
	local := DefaultLocal()
	local.Highlight.Local.WhisperModelPath = `W:\models\whisper.bin`
	core := DefaultCoreProfile()
	core.Highlight.Analysis.CandidateWorkers = 4
	core.Highlight.Scoring.Model = "public-model"
	core.Highlight.Local.WhisperModelPath = "server-must-not-win"
	merged := MergeCore(local, core)
	if merged.Highlight.Local.WhisperModelPath != local.Highlight.Local.WhisperModelPath || merged.Highlight.Analysis.CandidateWorkers != 4 || merged.Highlight.Scoring.Model != "public-model" {
		t.Fatalf("高光合并域错误: %+v", merged.Highlight)
	}
	if merged.CoreEmpty() {
		t.Fatal("服务器高光域应计入 CoreEmpty")
	}
	merged.ZeroizeCore()
	if merged.Highlight.Local.WhisperModelPath != local.Highlight.Local.WhisperModelPath || !merged.Highlight.Analysis.IsZero() || merged.Highlight.Scoring != (HighlightScoringCfg{}) || !merged.CoreEmpty() {
		t.Fatalf("ZeroizeCore 未正确分域: %+v", merged.Highlight)
	}
	raw, _ := MarshalLocal(merged)
	if strings.Contains(string(raw), "public-model") || strings.Contains(string(raw), "candidate_workers") {
		t.Fatalf("服务器公开执行参数写回本地: %s", raw)
	}

	serverJSON, _ := json.Marshal(core)
	var object map[string]any
	_ = json.Unmarshal(serverJSON, &object)
	object["highlight"].(map[string]any)["scoring"].(map[string]any)["api_key"] = "must-not-survive"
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
	if decoded.Highlight.Analysis.CandidateWorkers != 2 || decoded.Highlight.Analysis.MinHighlightsPerEpisode != 1 || decoded.Highlight.Scoring.TimeoutSec != 120 {
		t.Fatalf("高光默认未补齐: %+v", decoded.Highlight)
	}

	raw, _ = json.Marshal(core)
	var withHighlight map[string]any
	_ = json.Unmarshal(raw, &withHighlight)
	analysis := withHighlight["highlight"].(map[string]any)["analysis"].(map[string]any)
	delete(analysis, "min_highlights_per_episode")
	raw, _ = json.Marshal(withHighlight)
	decoded = CoreProfile{}
	if err := DecodeStrict(raw, &decoded); err != nil {
		t.Fatalf("旧 CoreProfile 缺少每集保底字段时应升级: %v", err)
	}
	if decoded.Highlight.Analysis.MinHighlightsPerEpisode != 1 {
		t.Fatalf("每集最少高光数默认未补齐: %+v", decoded.Highlight.Analysis)
	}
}

func TestHighlightValidationFieldPaths(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Config)
		field  string
	}{
		{"score", func(c *Config) { c.Highlight.Analysis.MinHighlightScore = 1.1 }, "highlight.analysis.min_highlight_score"},
		{"candidate order", func(c *Config) { c.Highlight.Analysis.CandidateTargetSec = 10 }, "highlight.analysis.candidate_target_sec"},
		{"workers", func(c *Config) { c.Highlight.Analysis.CandidateWorkers = 5 }, "highlight.analysis.candidate_workers"},
		{"minimum negative", func(c *Config) { c.Highlight.Analysis.MinHighlightsPerEpisode = -1 }, "highlight.analysis.min_highlights_per_episode"},
		{"minimum above range", func(c *Config) { c.Highlight.Analysis.MinHighlightsPerEpisode = 10000 }, "highlight.analysis.min_highlights_per_episode"},
		{"minimum exceeds maximum", func(c *Config) {
			c.Highlight.Analysis.MinHighlightsPerEpisode = c.Highlight.Analysis.MaxHighlightsPerEpisode + 1
		}, "highlight.analysis.min_highlights_per_episode"},
		{"provider", func(c *Config) { c.Highlight.Scoring.Provider = "other" }, "highlight.scoring.provider"},
		{"timeout", func(c *Config) { c.Highlight.Scoring.TimeoutSec = 0 }, "highlight.scoring.timeout_sec"},
		{"vision", func(c *Config) { c.Highlight.Scoring.Provider = "deepseek"; c.Highlight.Scoring.VisionEnabled = true }, "highlight.scoring.vision_enabled"},
		{"local threads", func(c *Config) { c.Highlight.Local.WhisperThreads = 65 }, "highlight.local.whisper_threads"},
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
		{name: "negative", set: true, minimum: -1, wantField: "highlight.analysis.min_highlights_per_episode"},
		{name: "above range", set: true, minimum: 10000, wantField: "highlight.analysis.min_highlights_per_episode"},
		{name: "exceeds maximum", set: true, minimum: 4, maximum: 3, wantField: "highlight.analysis.min_highlights_per_episode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Default()
			if test.set {
				minimum := test.minimum
				cfg.HighlightOverride.MinHighlightsPerEpisode = &minimum
			}
			cfg.HighlightOverride.MaxHighlightsPerEpisode = test.maximum
			errs := cfg.Validate()
			if test.wantField == "" {
				if hasField(errs, "highlight.analysis.min_highlights_per_episode") {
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
		threads   int
		threshold float64
		wantField string
	}{
		{"automatic threads", 0, 0.3, ""},
		{"maximum threads", 64, 0.3, ""},
		{"minimum scene threshold", 4, 0.05, ""},
		{"maximum scene threshold", 4, 0.95, ""},
		{"negative threads", -1, 0.3, "highlight.local.whisper_threads"},
		{"threads above maximum", 65, 0.3, "highlight.local.whisper_threads"},
		{"scene threshold below minimum", 4, 0.049999, "highlight.local.scene_threshold"},
		{"scene threshold above maximum", 4, 0.950001, "highlight.local.scene_threshold"},
		{"zero scene threshold", 4, 0, "highlight.local.scene_threshold"},
		{"one scene threshold", 4, 1, "highlight.local.scene_threshold"},
		{"NaN scene threshold", 4, math.NaN(), "highlight.local.scene_threshold"},
		{"infinite scene threshold", 4, math.Inf(1), "highlight.local.scene_threshold"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Default()
			cfg.Highlight.Local.WhisperThreads = test.threads
			cfg.Highlight.Local.SceneThreshold = test.threshold
			errs := cfg.Validate()
			if test.wantField == "" {
				if hasField(errs, "highlight.local.whisper_threads") || hasField(errs, "highlight.local.scene_threshold") {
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
		{SubtitleEnabled: true, TranscriptCacheDir: "highlight-cache", WhisperThreads: 0, SceneThreshold: 0.05},
		{SubtitleEnabled: true, TranscriptCacheDir: "highlight-cache", WhisperThreads: 64, SceneThreshold: 0.95},
	} {
		core := DefaultHighlightCore()
		snapshot := HighlightExecutionSnapshot{
			Local: local, Analysis: core.Analysis, Scoring: core.Scoring,
			ConfigRef: HighlightConfigRef{Track: "traditional", Version: 1, SHA256: strings.Repeat("ab", 32), SecretRevision: "revision-1"},
		}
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

	invalid := HighlightExecutionSnapshot{
		Local:    HighlightLocalCfg{SubtitleEnabled: true, TranscriptCacheDir: "highlight-cache", WhisperThreads: 4, SceneThreshold: 0.01},
		Analysis: DefaultHighlightCore().Analysis, Scoring: DefaultHighlightCore().Scoring,
		ConfigRef: HighlightConfigRef{Track: "traditional", Version: 1, SHA256: strings.Repeat("ab", 32), SecretRevision: "revision-1"},
	}
	raw, err := json.Marshal(invalid)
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
	ref := HighlightConfigRef{Track: "traditional", Version: 3, SHA256: strings.Repeat("ab", 32), SecretRevision: "revision-7"}
	updated, err := WithHighlightExecution(string(params), DefaultHighlightCore(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(updated, "min_highlights_per_episode") {
		t.Fatalf("旧视觉执行快照不得包含音频文本保底字段: %s", updated)
	}
	execution, err := HighlightExecutionFromTask(updated)
	if err != nil || execution == nil || execution.ConfigRef != ref || execution.Analysis.CandidateWorkers != 2 {
		t.Fatalf("执行快照往返: %+v err=%v", execution, err)
	}
	badRef := ref
	badRef.Track = "v3"
	if _, err := WithHighlightExecution(updated, DefaultHighlightCore(), badRef); err == nil {
		t.Fatal("V3 引用不得与传统高光互认")
	}
	afterBad, _ := HighlightExecutionFromTask(updated)
	if afterBad == nil || afterBad.ConfigRef != ref {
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
