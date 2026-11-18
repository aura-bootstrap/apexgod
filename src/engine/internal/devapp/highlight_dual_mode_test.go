package devapp

// 高光双模式回归:跳过评分(直裁)与完整评分两条路径都必须能跑通。直裁语义来自
// 共享 pipeline(ScoringSelectionDisabled):不评分、全部候选入选、忽略每集上限与
// 全局目标;完整评分语义:门槛→安全切点→达标即停。开发版与用户版共用同一
// pipeline,故本文件直接跑管线验双模式,中心链另验投影(导出区间→候选上下限派生、
// 绑定门禁、export_override)。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
)

// dualModeAudioTextConfig 把快照钉在中心音频文本批处理链:模拟夹具的转写/音频
// 钩子只覆盖批处理链,流式链需要真实 whisper-stream CLI(由实测覆盖)。
func dualModeAudioTextConfig(skipScoring bool) func(*localhighlight.Config) {
	return func(cfg *localhighlight.Config) {
		cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
		cfg.PromptVersion = domain.AudioTextPromptV1
		cfg.ModelExecution = string(domain.ModelExecutionCenter)
		cfg.ScoreRoute = string(domain.ScoreRouteCenter)
		cfg.HighlightAnalysisCfg.Window.CandidateMinSec = 5
		cfg.HighlightAnalysisCfg.Window.CandidateTargetSec = 10
		cfg.HighlightAnalysisCfg.Window.CandidateMaxSec = 30
		cfg.HighlightAnalysisCfg.Window.LongShotStepSec = 10
		cfg.HighlightAnalysisCfg.Window.MinCandidateStartGapSec = 5
		cfg.HighlightAnalysisCfg.Window.MaxEventDurationSec = 40
		cfg.HighlightAnalysisCfg.Quality.CandidateWorkers = 1
		cfg.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode = 1
		cfg.HighlightAnalysisCfg.Quality.MaxHighlightsPerEpisode = 1
		cfg.HighlightAnalysisCfg.Quality.ScoringSelectionDisabled = skipScoring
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
			Analysis:                 testDevelopmentAnalysisOptions(dualModeAnalysis(skipScoring)),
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
func dualModeAnalysis(skipScoring bool) localhighlight.HighlightAnalysisCfg {
	cfg := localhighlight.DefaultConfig()
	dualModeAudioTextConfig(skipScoring)(&cfg)
	return cfg.HighlightAnalysisCfg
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
		snapshot.Analysis.Quality.ScoringSelectionDisabled = skipScoring
		options := pipeline.Options{
			SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
			CandidateWorkers:         snapshot.Analysis.Quality.CandidateWorkers,
			MinHighlightScore:        snapshot.Analysis.Quality.MinHighlightScore,
			MinCompletenessScore:     snapshot.Analysis.Quality.MinCompletenessScore,
			Analysis:                 testDevelopmentAnalysisOptions(snapshot.Analysis),
			ScoringSelectionDisabled: snapshot.Analysis.Quality.ScoringSelectionDisabled,
			Stream:                   testDevelopmentStreamOptions(snapshot.Analysis),
			AudioAnalysis:            testDevelopmentAudioAnalysisOptions(snapshot.Analysis),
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
		public.HighlightAnalysisCfg.Quality.ScoringSelectionDisabled = skipScoring
		timbre := centerTimbreSelection(configfixture.FullConfig().Dedup.AudioTimbre)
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
		snapshot.Analysis.Quality.ScoringSelectionDisabled = skipScoring
		override := domain.ExportDurationSeconds{Min: 5, Max: 15, Default: 15}
		snapshot.ExportOverride = &override
		options := pipeline.Options{SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), Analysis: testDevelopmentAnalysisOptions(snapshot.Analysis)}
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
		Analysis:      testDevelopmentAnalysisOptions(snapshot.Analysis),
		Stream:        testDevelopmentStreamOptions(snapshot.Analysis),
		AudioAnalysis: testDevelopmentAudioAnalysisOptions(snapshot.Analysis),
	}
	applyCenterPipelineOptions(&options, snapshot)
	normalized, err := pipeline.NormalizeOptions(options)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Stream.WindowSec != snapshot.Analysis.Stream.StreamWindowSec ||
		normalized.Stream.StepSec != snapshot.Analysis.Stream.StreamStepSec ||
		normalized.Stream.StableRounds != snapshot.Analysis.Stream.StreamStableRounds {
		t.Fatalf("流式窗口参数未原样投影: %+v vs %+v", normalized.Stream, snapshot.Analysis)
	}
	if err := normalized.Stream.Validate(); err != nil {
		t.Fatalf("投影后的流式参数须可被流式后端直接消费: %v", err)
	}
}
