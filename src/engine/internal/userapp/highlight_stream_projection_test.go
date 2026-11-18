package userapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
)

// TestHighlightStreamingPartialOutputIsNotComplete 锁住流式总进度分母:选片数
// 在运行结束前未知,只能取任务目标。目标 2、仅 1 个版本出片(离线队列必然失败)
// 时总进度必须停在 80%,不得被 sourceFraction(done,0)=1 顶到 100%。
func TestHighlightStreamingPartialOutputIsNotComplete(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("task database unavailable")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	s.runner = ffmpeg.NewRunner(filepath.Join(root, "bin"))
	cfg := config.Default()
	cfg.SrcDir = t.TempDir()
	cfg.OutDir = filepath.Join(t.TempDir(), "output")
	cfg.Concurrency.AutomaticConcurrency.Enabled = false
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
	cfg.Encoding.AutomaticEncoding.Enabled = false
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Encoding.Encoder.Codec = "libx264"
	cfg.Overlay.TemplateFusion.Enabled = false
	cfg.Overlay.TopBand.Enabled = false
	cfg.Overlay.BottomBand.Enabled = false
	task := &store.Task{ID: 1, WorkDir: t.TempDir(), SrcDir: cfg.SrcDir, Target: 2}
	execution := config.HighlightExecutionSnapshot{
		AnalysisChain:      string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:      domain.AudioTextPromptV1,
		ModelExecution:     string(domain.ModelExecutionCenter),
		ScoreRoute:         string(domain.ScoreRouteCenter),
		Analysis:           config.DefaultHighlightStreamAnalysis(config.DefaultHighlightCore().HighlightAnalysisCfg),
	}
	centerSnapshot := centerResumeSnapshot(t, domain.AnalysisChainAudioTextStreamV1)
	catalogExecution, err := centerCatalogExecution(centerSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	// 终态目录 + 一条已入选高光:走 restoreStreamOutputs,不触发转写与评分。
	fingerprint, err := episode.Fingerprint([]domain.Episode{})
	if err != nil {
		t.Fatal(err)
	}
	streamStore := catalog.NewStreamStore(task.WorkDir)
	if _, err := streamStore.Create("1", fingerprint, catalogExecution); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "episode.mp4")
	if err := os.WriteFile(source, []byte("offline-source"), 0o600); err != nil {
		t.Fatal(err)
	}
	version, err := media.SourceVersion(source)
	if err != nil {
		t.Fatal(err)
	}
	// 中心续跑要求已入选高光携带裁剪证据:无证据的 raw 一律 fail-closed。
	if _, err := streamStore.AppendSelected(catalog.Selected{
		EpisodeNumber: 1, SourcePath: source, StartSec: 0, EndSec: 5,
		Title: "标题", Reason: "理由", Score: 0.9,
		SourceCut: &domain.SourceCutEvidence{
			Schema: 1, SourceVersion: version, TimeBaseNum: 1, TimeBaseDen: 25,
			StartPTS: "0", EndPTS: "125", StartSeconds: 0, EndSeconds: 5,
			FrameSHA256: strings.Repeat("ab", 32),
		},
	}); err != nil {
		t.Fatal(err)
	}
	summary := domain.NewAnalysisSummary(0, execution.Analysis.Quality.MinHighlightScore, execution.Analysis.Quality.MinCompletenessScore)
	if err := streamStore.UpdateAnalysis(catalog.StreamAnalysisState{State: catalog.StreamStateExhausted, StopReason: "exhausted"}, summary); err != nil {
		t.Fatal(err)
	}
	dependencies := pipeline.Dependencies{
		Media: &highlightSimMedia{}, Scorer: unusedCenterStreamScorer{t},
		AudioPreparer: &highlightSimAudioPreparer{},
		AudioAnalyzer: centerStreamAnalyzer{&highlightSimAudioAnalyzer{}},
		StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber {
			t.Error("restored terminal catalog must not start transcription")
			return nil
		},
	}
	events := make(chan engine.Event, 256)
	err = s.runHighlightStreaming(context.Background(), task, cfg, nil, nil, events,
		engine.NewHighlightProgressEmitter(events), dependencies.Media.(highlightTaskMedia), catalogExecution,
		[]domain.Episode{}, dependencies, execution, centerSnapshot, nil, nil)
	close(events)
	dones, last := 0, 0.0
	var export []float64
	for event := range events {
		if event.Type == engine.EvAllDone {
			break // 收尾归一化到 100% 是合法的,只审中途进度
		}
		if event.Type == engine.EvTaskDone {
			dones++
		}
		if event.OverallPct == nil {
			continue
		}
		if *event.OverallPct > last {
			last = *event.OverallPct
		}
		if event.Type == engine.EvStageProgress && event.StageID == "highlight_source_export" && len(export) < 2 {
			export = append(export, *event.OverallPct)
		}
	}
	if dones == 0 {
		t.Fatalf("离线出片队列未产生版本完成事件: err=%v", err)
	}
	// 模拟环境缺 ffprobe,唯一终态版本是失败:失败不得计入总进度,
	// 母版导出也不占固定权重段,故无成功出片时中途总进度恒 0。
	if last != 0 {
		t.Fatalf("无成功出片但总进度=%v, 期望 0", last)
	}
	if len(export) != 2 || export[0] != 0 || export[1] != 0 {
		t.Fatalf("母版导出段总进度=%v, 期望 [0 0]", export)
	}
}

// TestUserStreamProjectionHelpers 验证冻结快照中的流式参数经
// testUserStreamOptions / testUserAudioAnalysisOptions 投影为任务 10/11 可直接消费
// 的入参：默认投影通过各自 Validate，显式数值（含合法零值）逐字段原样保留。
func TestUserStreamProjectionHelpers(t *testing.T) {
	analysis := config.DefaultHighlightStreamAnalysis(config.DefaultHighlightCore().HighlightAnalysisCfg)

	options := testUserStreamOptions(analysis)
	want := transcript.StreamOptions{
		WindowSec: 30, StepSec: 2, StableRounds: 2,
		TimestampToleranceSec: 0.20, FinalizeDelaySec: 2,
	}
	if options != want {
		t.Fatalf("默认流式窗口投影不符: got %+v want %+v", options, want)
	}
	if err := options.Validate(); err != nil {
		t.Fatalf("投影的 StreamOptions 应可被流式后端直接消费: %v", err)
	}

	custom := analysis
	custom.Stream.StreamWindowSec = 45
	custom.Stream.StreamStepSec = 3
	custom.Stream.StreamStableRounds = 4
	custom.Stream.StreamTimestampToleranceSec = 0
	custom.Stream.StreamFinalizeDelaySec = 0
	options = testUserStreamOptions(custom)
	if options.WindowSec != 45 || options.StepSec != 3 || options.StableRounds != 4 ||
		options.TimestampToleranceSec != 0 || options.FinalizeDelaySec != 0 {
		t.Fatalf("显式流式参数（含零值）未被原样投影: %+v", options)
	}
	if err := options.Validate(); err != nil {
		t.Fatalf("含零容差/零延迟的流式参数应通过校验: %v", err)
	}

	projected := testUserAudioAnalysisOptions(analysis)
	if err := projected.Validate(); err != nil {
		t.Fatalf("投影的 AnalysisOptions 应通过音频校验: %v", err)
	}
	if projected.VAD != (audio.VADOptions{
		NoiseFloorPercentile: 20, EnterOffsetDB: 10, ExitOffsetDB: 6,
		AbsoluteEnterDBFS: -50, AbsoluteExitDBFS: -55, EnterFrames: 2, ExitFrames: 3,
		MinSpeechDurationSec: 0.06, MergeSpeechGapSec: 0.20, PauseThresholdSec: 0.35,
	}) {
		t.Fatalf("VAD 投影不符: %+v", projected.VAD)
	}
	if projected.Pitch != (audio.PitchOptions{
		MinHz: 70, MaxHz: 350, MinRMS: 0.003,
		MinConfidence: 0.55, MaxZeroCrossingRate: 0.30,
	}) {
		t.Fatalf("音高投影不符: %+v", projected.Pitch)
	}
	if projected.Overlap != (audio.ConservativeOverlapDetector{MinConsecutiveFrames: 3, MinConfidence: 0.60}) {
		t.Fatalf("重叠说话投影不符: %+v", projected.Overlap)
	}

	// legacy 链的流式字段全为零：投影必须保持零值，audio 的零值语义会选择
	// 默认分析行为，任务 10/11 不会在批处理链上读到伪造的流式参数。
	legacyAnalysis := config.DefaultHighlightCore().HighlightAnalysisCfg
	if got := testUserStreamOptions(legacyAnalysis); got != (transcript.StreamOptions{}) {
		t.Fatalf("legacy 配置的流式窗口投影必须为零值: %+v", got)
	}
	legacy := testUserAudioAnalysisOptions(legacyAnalysis)
	if legacy != (audio.AnalysisOptions{}) {
		t.Fatalf("legacy 配置的音频分析投影必须为零值: %+v", legacy)
	}
	if legacy.WithDefaults() != audio.DefaultAnalysisOptions() {
		t.Fatalf("零值投影应回退到默认分析选项")
	}
}

func testUserStreamOptions(c config.HighlightAnalysisCfg) transcript.StreamOptions {
	return transcript.StreamOptions{
		WindowSec: c.Stream.StreamWindowSec, StepSec: c.Stream.StreamStepSec,
		StableRounds: c.Stream.StreamStableRounds, TimestampToleranceSec: c.Stream.StreamTimestampToleranceSec,
		FinalizeDelaySec: c.Stream.StreamFinalizeDelaySec,
	}
}

func testUserAudioAnalysisOptions(c config.HighlightAnalysisCfg) audio.AnalysisOptions {
	return audio.AnalysisOptions{
		VAD: audio.VADOptions{
			NoiseFloorPercentile: c.LocalAudio.VADNoiseFloorPercentile,
			EnterOffsetDB:        c.LocalAudio.VADEnterOffsetDB,
			ExitOffsetDB:         c.LocalAudio.VADExitOffsetDB,
			AbsoluteEnterDBFS:    c.LocalAudio.VADAbsoluteEnterDBFS,
			AbsoluteExitDBFS:     c.LocalAudio.VADAbsoluteExitDBFS,
			EnterFrames:          c.LocalAudio.VADEnterFrames,
			ExitFrames:           c.LocalAudio.VADExitFrames,
			MinSpeechDurationSec: c.LocalAudio.VADMinSpeechDurationSec,
			MergeSpeechGapSec:    c.LocalAudio.VADMergeSpeechGapSec,
			PauseThresholdSec:    c.LocalAudio.VADPauseThresholdSec,
		},
		Pitch: audio.PitchOptions{
			MinHz: c.LocalAudio.PitchMinHz, MaxHz: c.LocalAudio.PitchMaxHz,
			MinRMS: c.LocalAudio.PitchMinRMS, MinConfidence: c.LocalAudio.PitchMinConfidence,
			MaxZeroCrossingRate: c.LocalAudio.PitchMaxZeroCrossingRate,
		},
		Overlap: audio.ConservativeOverlapDetector{
			MinConsecutiveFrames: c.LocalAudio.OverlapMinConsecutiveFrames,
			MinConfidence:        c.LocalAudio.OverlapMinConfidence,
		},
	}
}
