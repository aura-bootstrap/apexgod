package devapp

// 高光双模式回归(tasks 7.1-7.9):跳过评分(直裁)与完整评分两条路径都必须能
// 跑通。直裁语义来自共享 pipeline(ScoringSelectionDisabled):不评分、全部候选
// 入选、忽略每集上限与全局目标;完整评分语义:门槛→安全切点→达标即停。
// 开发版与用户版共用同一 pipeline,故本文件用本地链跑完整管线,中心链另验
// 投影(导出区间→候选上下限派生、绑定门禁、export_override)。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/scoring/scoringtest"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/dev/config"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
)

// dualModeAudioTextConfig 把快照钉在本地音频文本批处理链:模拟夹具的转写/音频
// 钩子只覆盖批处理链,流式链需要真实 whisper-stream CLI(由实测覆盖)。
func dualModeAudioTextConfig(skipScoring bool) func(*localhighlight.Config) {
	return func(cfg *localhighlight.Config) {
		cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
		cfg.PromptVersion = domain.AudioTextPromptV1
		cfg.ModelExecution = string(domain.ModelExecutionLocal)
		cfg.ScoreRoute = string(domain.ScoreRouteLoopback)
		cfg.Analysis.CandidateMinSec = 5
		cfg.Analysis.CandidateTargetSec = 10
		cfg.Analysis.CandidateMaxSec = 30
		cfg.Analysis.LongShotStepSec = 10
		cfg.Analysis.MinCandidateStartGapSec = 5
		cfg.Analysis.MaxEventDurationSec = 40
		cfg.Analysis.CandidateWorkers = 1
		cfg.Analysis.MinHighlightsPerEpisode = 1
		cfg.Analysis.MaxHighlightsPerEpisode = 1
		cfg.Analysis.ScoringSelectionDisabled = skipScoring
	}
}

// 直裁与完整评分跑同一夹具、同一素材、同一目标数,只有执行模式开关不同。
func TestHighlightDualModeLocalAudioTextPipeline(t *testing.T) {
	for _, mode := range []struct {
		name        string
		skipScoring bool
	}{
		{"direct_cut", true},
		{"full_scoring", false},
	} {
		t.Run(mode.name, func(t *testing.T) {
			sim := newHighlightTaskSimulation(t, scoringtest.Options{Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
			saved := sim.saveConfigWith(t, localhighlight.ProviderLocal, "local-audio-text", scoringtest.TestAPIKey, false,
				dualModeAudioTextConfig(mode.skipScoring))
			if saved.Analysis.ScoringSelectionDisabled != mode.skipScoring {
				t.Fatalf("执行模式开关未落快照: %+v", saved.Analysis)
			}
			episode := writeDualModeEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
			sim.media.duration = 150
			task := sim.createTask(t, "dual-mode", "full", 1, episode)
			events, err := sim.run(context.Background(), task)
			if err != nil {
				t.Fatalf("%s 运行失败: %v; events=%+v", mode.name, err, events)
			}
			catalogValue := readHighlightCatalog(t, task)
			manifest := readHighlightManifest(t, task)
			if len(catalogValue.Selected) == 0 || len(manifest.Highlights) != len(catalogValue.Selected) {
				t.Fatalf("%s 未出片: selected=%d manifest=%d", mode.name, len(catalogValue.Selected), len(manifest.Highlights))
			}
			if catalogValue.Execution.AnalysisChain != domain.AnalysisChainAudioTextV1 ||
				catalogValue.Execution.ScoreRoute != domain.ScoreRouteLoopback {
				t.Fatalf("%s 执行身份漂移: %+v", mode.name, catalogValue.Execution)
			}
			// 转写与音频分析在两种模式下都必须执行(直裁只跳过评分,不跳过转写)。
			if len(sim.audio.requests) == 0 || len(sim.analyzer.prepared) == 0 {
				t.Fatalf("%s 转写/音频分析被跳过: prepare=%d analyze=%d", mode.name, len(sim.audio.requests), len(sim.analyzer.prepared))
			}
			if sim.traditional.invocationCount() == 0 || len(sim.media.exports) == 0 {
				t.Fatalf("%s 出片链未执行: traditional=%d exports=%d", mode.name, sim.traditional.invocationCount(), len(sim.media.exports))
			}
			for _, export := range sim.media.exports {
				if export.EndSec <= export.StartSec {
					t.Fatalf("%s 导出区间非法: %+v", mode.name, export)
				}
			}
			assertHighlightSourcesRemoved(t, task)
			assertNoHighlightSecrets(t, sim)

			records := sim.mock.records()
			if mode.skipScoring {
				// 直裁:零评分调用,但数量策略与评分路径一致(目标 1/每集上限 1)。
				if len(records) != 0 {
					t.Fatalf("直裁仍调用评分: %+v", records)
				}
				if len(catalogValue.Selected) != 1 {
					t.Fatalf("直裁应受全局目标与每集上限约束,selected=%d", len(catalogValue.Selected))
				}
				if summary := readHighlightSummary(t, task, len(catalogValue.Selected)); summary.TargetShortfall != 0 {
					t.Fatalf("直裁不应记目标缺口: %+v", summary)
				}
				return
			}
			// 完整评分:必须真的评分,且达标即停(目标 1 → 只选 1 条)。
			if len(records) == 0 {
				t.Fatal("完整评分未调用评分")
			}
			for _, record := range records {
				if record.Model != "local-audio-text" {
					t.Fatalf("评分模型漂移: %+v", record)
				}
			}
			if len(catalogValue.Selected) != 1 {
				t.Fatalf("完整评分应达标即停,selected=%d", len(catalogValue.Selected))
			}
			assertActualPlan(t, sim, task, 1, 1)
		})
	}
}

// 直裁模式下评分器缺失也必须放行并照常转写(pipeline.go:304 语义);
// 完整评分缺失则记 ai_unavailable、不转写、不导出未经审核的候选。
func TestHighlightDualModeScorerRequirement(t *testing.T) {
	for _, skipScoring := range []bool{true, false} {
		media := newFakeHighlightTaskMedia()
		media.duration = 150
		transcriber := &fakeTaskTranscriber{}
		episodePath := writeDualModeEpisode(t, t.TempDir(), 1)
		options := pipeline.Options{
			SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
			CandidateWorkers:         1,
			ScoringSelectionDisabled: skipScoring,
			Analysis:                 developmentAnalysisOptions(dualModeAnalysis(skipScoring)),
		}
		dependencies := pipeline.Dependencies{
			Media: media, AudioPreparer: &fakeHighlightAudioPreparer{}, AudioAnalyzer: &fakeHighlightAudioAnalyzer{},
			TranscriberFactory: func(string) transcript.Transcriber { return transcriber },
		}
		result, err := pipeline.Analyze(context.Background(),
			[]domain.Episode{{EpisodeNumber: 1, VideoPath: episodePath}}, options, dependencies)
		if err != nil {
			t.Fatalf("skip=%v analyze: %v", skipScoring, err)
		}
		if skipScoring {
			if result.Summary.PreparationFailure != "" {
				t.Fatalf("直裁缺评分器不应判准备失败: %+v", result.Summary)
			}
			if len(transcriber.calls) != 1 {
				t.Fatalf("直裁仍须转写: calls=%v", transcriber.calls)
			}
			return
		}
		if result.Summary.PreparationFailure != "ai_unavailable" {
			t.Fatalf("完整评分缺评分器须判 ai_unavailable: %+v", result.Summary)
		}
		if len(transcriber.calls) != 0 || len(media.exports) != 0 {
			t.Fatalf("完整评分缺评分器不得转写/导出: calls=%v exports=%d", transcriber.calls, len(media.exports))
		}
		if len(result.Selected) != 0 {
			t.Fatalf("完整评分缺评分器不得入选: %+v", result.Selected)
		}
	}
}

// dualModeAnalysis 是与 dualModeAudioTextConfig 同源的分析参数(不经过配置保存)。
func dualModeAnalysis(skipScoring bool) localhighlight.AnalysisConfig {
	cfg := localhighlight.DefaultConfig()
	dualModeAudioTextConfig(skipScoring)(&cfg)
	return cfg.Analysis
}

// writeDualModeEpisode 写一集 150 秒、四句分散台词的素材:候选窗口足够多,
// 才能证明直裁忽略了每集上限与全局目标(两句集中素材只会产出一个候选)。
func writeDualModeEpisode(t *testing.T, directory string, number int) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, fmt.Sprintf("第%d集.mp4", number))
	if err := os.WriteFile(path, []byte(fmt.Sprintf("episode-%d", number)), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecar := "1\n00:00:05,000 --> 00:00:15,000\n第一句。\n\n" +
		"2\n00:00:35,000 --> 00:00:45,000\n第二句。\n\n" +
		"3\n00:01:05,000 --> 00:01:15,000\n第三句。\n\n" +
		"4\n00:01:35,000 --> 00:01:45,000\n第四句。\n"
	if err := os.WriteFile(strings.TrimSuffix(path, ".mp4")+".srt", []byte(sidecar), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// 中心链投影:导出区间派生候选上下限与目标(normalizeOptions 规则),直裁开关
// 原样透传;两种模式共用同一投影,不得因模式不同而改变导出上下限。
func TestHighlightDualModeCenterProjection(t *testing.T) {
	for _, skipScoring := range []bool{true, false} {
		snapshot := centerRunSnapshot(t)
		snapshot.Analysis.ScoringSelectionDisabled = skipScoring
		options := pipeline.Options{
			SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
			CandidateWorkers:         snapshot.Analysis.CandidateWorkers,
			MinHighlightScore:        snapshot.Analysis.MinHighlightScore,
			MinCompletenessScore:     snapshot.Analysis.MinCompletenessScore,
			Analysis:                 developmentAnalysisOptions(snapshot.Analysis),
			ScoringSelectionDisabled: snapshot.Analysis.ScoringSelectionDisabled,
			Stream:                   developmentStreamOptions(snapshot.Analysis),
			AudioAnalysis:            developmentAudioAnalysisOptions(snapshot.Analysis),
		}
		applyCenterPipelineOptions(&options, snapshot)
		if options.ExportMinDurationSec != 3 || options.ExportMaxDurationSec != 60 {
			t.Fatalf("skip=%v 导出上下限: %+v", skipScoring, options)
		}
		if options.ScoringSelectionDisabled != skipScoring {
			t.Fatalf("skip=%v 直裁开关未透传", skipScoring)
		}
		if options.ExportFPS.Num != 30 || options.ExportFPS.Den != 1 {
			t.Fatalf("skip=%v 导出帧率: %+v", skipScoring, options.ExportFPS)
		}
		normalized, err := pipeline.NormalizeOptions(options)
		if err != nil {
			t.Fatalf("skip=%v 归一化失败: %v", skipScoring, err)
		}
		if normalized.Analysis.CandidateMinSec != 3 || normalized.Analysis.CandidateMaxSec != 60 ||
			normalized.Analysis.CandidateTargetSec != 60 {
			t.Fatalf("skip=%v 候选窗口未由导出区间派生: %+v", skipScoring, normalized.Analysis)
		}
		if normalized.Analysis.LongShotStepSec > 60 || normalized.Analysis.MinCandidateStartGapSec > 60 ||
			normalized.Analysis.MaxEventDurationSec < 60 {
			t.Fatalf("skip=%v 连带钳制缺失: %+v", skipScoring, normalized.Analysis)
		}
		if normalized.ScoringSelectionDisabled != skipScoring {
			t.Fatalf("skip=%v 归一化后直裁开关丢失", skipScoring)
		}
	}
}

// 中心创建绑定门禁与用户版逐字一致:两种模式都要求 whisper + llama 绑定。
// 直裁只是运行期不评分,冻结期仍登记 highlight.score(不得为直裁放宽门禁)。
func TestHighlightDualModeCenterBindingGate(t *testing.T) {
	for _, skipScoring := range []bool{true, false} {
		s, policy, caps := centerCreateFixture(t)
		public, err := s.highlightManager().LoadPublic()
		if err != nil {
			t.Fatal(err)
		}
		public.Analysis.ScoringSelectionDisabled = skipScoring
		timbre := centerTimbreSelection(config.Default().Dedup.AudioTimbre)
		if _, code := freezeCenterHighlight(public, policy, 60, caps, timbre); code != "" {
			t.Fatalf("skip=%v 齐备绑定被拒: %s", skipScoring, code)
		}
		// 去掉 llama 绑定:两种模式都必须拒绝(与用户版同口径)。
		withoutScore := caps
		withoutScore.Capabilities = nil
		for _, capability := range caps.Capabilities {
			if capability.Scene != "highlight.score" {
				withoutScore.Capabilities = append(withoutScore.Capabilities, capability)
			}
		}
		if _, code := freezeCenterHighlight(public, policy, 60, withoutScore, timbre); code != "center_binding_missing" {
			t.Fatalf("skip=%v 缺评分绑定未拒: %s", skipScoring, code)
		}
		// 去掉 whisper 绑定:两种模式都必须拒绝。
		withoutTranscribe := caps
		withoutTranscribe.Capabilities = nil
		for _, capability := range caps.Capabilities {
			if capability.Scene != "highlight.transcribe" {
				withoutTranscribe.Capabilities = append(withoutTranscribe.Capabilities, capability)
			}
		}
		if _, code := freezeCenterHighlight(public, policy, 60, withoutTranscribe, timbre); code != "center_binding_missing" {
			t.Fatalf("skip=%v 缺转写绑定未拒: %s", skipScoring, code)
		}
	}
}

// export_override 存在时,两种模式的导出上下限都取 override 而非策略默认。
func TestHighlightDualModeExportOverride(t *testing.T) {
	for _, skipScoring := range []bool{true, false} {
		snapshot := centerRunSnapshot(t)
		snapshot.Analysis.ScoringSelectionDisabled = skipScoring
		override := domain.ExportDurationSeconds{Min: 5, Max: 15, Default: 15}
		snapshot.ExportOverride = &override
		options := pipeline.Options{SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), Analysis: developmentAnalysisOptions(snapshot.Analysis)}
		applyCenterPipelineOptions(&options, snapshot)
		if options.ExportMinDurationSec != 5 || options.ExportMaxDurationSec != 15 {
			t.Fatalf("skip=%v override 未生效: %+v", skipScoring, options)
		}
		normalized, err := pipeline.NormalizeOptions(options)
		if err != nil {
			t.Fatalf("skip=%v 归一化: %v", skipScoring, err)
		}
		if normalized.Analysis.CandidateMinSec != 5 || normalized.Analysis.CandidateMaxSec != 15 ||
			normalized.Analysis.CandidateTargetSec != 15 {
			t.Fatalf("skip=%v override 未派生候选窗口: %+v", skipScoring, normalized.Analysis)
		}
	}
}

// 流式尾窗规则由共享 pipeline 持有;开发版投影必须把流式参数原样交给它,
// 否则尾窗暂缓/Flush 语义会在开发版漂移。
func TestHighlightDualModeStreamProjection(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	if !strings.Contains(string(snapshot.AnalysisChain), "stream") {
		t.Fatalf("开发版默认链应为流式: %s", snapshot.AnalysisChain)
	}
	options := pipeline.Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
		Analysis:      developmentAnalysisOptions(snapshot.Analysis),
		Stream:        developmentStreamOptions(snapshot.Analysis),
		AudioAnalysis: developmentAudioAnalysisOptions(snapshot.Analysis),
	}
	applyCenterPipelineOptions(&options, snapshot)
	normalized, err := pipeline.NormalizeOptions(options)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Stream.WindowSec != snapshot.Analysis.StreamWindowSec ||
		normalized.Stream.StepSec != snapshot.Analysis.StreamStepSec ||
		normalized.Stream.StableRounds != snapshot.Analysis.StreamStableRounds {
		t.Fatalf("流式窗口参数未原样投影: %+v vs %+v", normalized.Stream, snapshot.Analysis)
	}
	if err := normalized.Stream.Validate(); err != nil {
		t.Fatalf("投影后的流式参数须可被流式后端直接消费: %v", err)
	}
}
