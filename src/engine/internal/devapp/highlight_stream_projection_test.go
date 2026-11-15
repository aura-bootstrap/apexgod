package devapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
)

type unusedStreamProjectionScorer struct{ t *testing.T }

func (s unusedStreamProjectionScorer) ScoreEvents(context.Context, scoring.CandidateInput) ([]*scoring.RawEvent, error) {
	s.t.Error("zero-episode fixture must not invoke scoring")
	return nil, errors.New("unexpected scoring")
}

type streamProjectionAnalyzer struct{ fakeHighlightAudioAnalyzer }

func (a *streamProjectionAnalyzer) AnalyzeWithOptions(ctx context.Context, prepared audio.PreparedAudio, _ audio.AnalysisOptions) (audio.AudioAnalysis, error) {
	return a.Analyze(ctx, prepared)
}

func TestHighlightStreamingCompletionBoundary(t *testing.T) {
	for _, scenario := range []string{"fresh_zero", "resumed_zero", "analysis_error", "actual_plan_error"} {
		t.Run(scenario, func(t *testing.T) {
			s := newHighlightTestServer(t)
			s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
			cfg := config.Default()
			cfg.SrcDir = t.TempDir()
			cfg.OutDir = filepath.Join(t.TempDir(), "output")
			cfg.Concurrency.AutomaticConcurrency.Enabled = false
			cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
			cfg.Encoding.AutomaticEncoding.Enabled = false
			cfg.Encoding.GPUColorPipeline.Enabled = false
			cfg.Encoding.Encoder.Codec = "libx264"
			cfg.Overlay.TemplateFusion.Enabled = false
			task := &store.Task{ID: 1, WorkDir: t.TempDir(), SrcDir: cfg.SrcDir, Target: 1}
			snapshot := localhighlight.DefaultConfig()
			snapshot.Local.WhisperStreamCLIPath = "unused-stream-cli.exe"
			snapshot.Local.WhisperModelPath = "unused-model.bin"
			execution := catalog.Execution{
				DevelopmentConfigVersion: 1, AnalysisChain: domain.AnalysisChainAudioTextStreamV1,
				AudioFeatureSchema: domain.AudioFeatureSchemaV1, PromptVersion: domain.AudioTextPromptV1,
				ModelExecution: domain.ModelExecutionLocal, ScoreRoute: domain.ScoreRouteLoopback,
				LocalConfigVersion: 1, LocalConfigSHA256: strings.Repeat("a", 64),
			}
			if scenario != "fresh_zero" {
				fingerprint, err := episode.Fingerprint([]domain.Episode{})
				if err != nil {
					t.Fatal(err)
				}
				streamStore := catalog.NewStreamStore(task.WorkDir)
				if _, err := streamStore.Create("1", fingerprint, execution); err != nil {
					t.Fatal(err)
				}
				if scenario != "analysis_error" {
					summary := domain.NewAnalysisSummary(0, snapshot.Analysis.MinHighlightScore, snapshot.Analysis.MinCompletenessScore)
					if err := streamStore.UpdateAnalysis(catalog.StreamAnalysisState{State: catalog.StreamStateExhausted, StopReason: "exhausted"}, summary); err != nil {
						t.Fatal(err)
					}
				}
			}
			dependencies := pipeline.Dependencies{
				Media: newFakeHighlightTaskMedia(), Scorer: unusedStreamProjectionScorer{t},
				AudioPreparer: &fakeHighlightAudioPreparer{}, AudioAnalyzer: &streamProjectionAnalyzer{},
			}
			if scenario == "analysis_error" {
				dependencies.AudioAnalyzer = nil
			}
			if scenario == "actual_plan_error" {
				s.taskDB.Close()
			}
			events := make(chan engine.Event, 256)
			err := s.runHighlightStreaming(context.Background(), task, cfg, nil, nil, events, engine.NewHighlightProgressEmitter(events), dependencies.Media.(highlightTaskMedia), execution, nil, dependencies, snapshot, nil, nil, nil)
			close(events)
			var collected []engine.Event
			for event := range events {
				collected = append(collected, event)
			}
			wantError := scenario == "analysis_error" || scenario == "actual_plan_error"
			if (err != nil) != wantError {
				t.Fatalf("error = %v, wantError = %v; events = %+v", err, wantError, collected)
			}
			if scenario == "analysis_error" && !strings.Contains(err.Error(), "streaming analysis requires audio preparation and analysis") {
				t.Fatalf("analysis failure was replaced: %v", err)
			}
			done := 0
			for index, event := range collected {
				if event.Type != engine.EvAllDone {
					continue
				}
				done++
				if wantError {
					t.Errorf("failed task emitted success: %+v", event)
				} else if index != len(collected)-1 || event.Msg != "完成 0/0" || event.OverallPct == nil || *event.OverallPct != 1 {
					t.Errorf("completion must be the final normalized event: %+v", collected)
				}
			}
			if !wantError && done != 1 {
				t.Fatalf("completion count = %d, want 1", done)
			}
			if !wantError {
				actual, exists, err := s.taskDB.ActualPlanTotal(task.ID)
				if err != nil || !exists || actual != 0 {
					t.Fatalf("actual plan = %d/%v, err = %v", actual, exists, err)
				}
			}
		})
	}
}

// TestHighlightStreamingPartialOutputIsNotComplete 锁住流式总进度分母:选片数
// 在运行结束前未知,只能取任务目标。目标 2、仅 1 个版本出片(离线队列必然失败)
// 时总进度必须停在 80%,不得被 sourceFraction(done,0)=1 顶到 100%。
func TestHighlightStreamingPartialOutputIsNotComplete(t *testing.T) {
	s := newHighlightTestServer(t)
	s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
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
	snapshot := localhighlight.DefaultConfig()
	snapshot.Local.WhisperStreamCLIPath = "unused-stream-cli.exe"
	snapshot.Local.WhisperModelPath = "unused-model.bin"
	execution := catalog.Execution{
		DevelopmentConfigVersion: 1, AnalysisChain: domain.AnalysisChainAudioTextStreamV1,
		AudioFeatureSchema: domain.AudioFeatureSchemaV1, PromptVersion: domain.AudioTextPromptV1,
		ModelExecution: domain.ModelExecutionLocal, ScoreRoute: domain.ScoreRouteLoopback,
		LocalConfigVersion: 1, LocalConfigSHA256: strings.Repeat("a", 64),
	}
	// 终态目录 + 一条已入选高光:走 restoreStreamOutputs,不触发转写与评分。
	fingerprint, err := episode.Fingerprint([]domain.Episode{})
	if err != nil {
		t.Fatal(err)
	}
	streamStore := catalog.NewStreamStore(task.WorkDir)
	if _, err := streamStore.Create("1", fingerprint, execution); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "episode.mp4")
	if err := os.WriteFile(source, []byte("offline-source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := streamStore.AppendSelected(catalog.Selected{
		EpisodeNumber: 1, SourcePath: source, StartSec: 0, EndSec: 5,
		Title: "标题", Reason: "理由", Score: 0.9,
	}); err != nil {
		t.Fatal(err)
	}
	summary := domain.NewAnalysisSummary(0, snapshot.Analysis.MinHighlightScore, snapshot.Analysis.MinCompletenessScore)
	if err := streamStore.UpdateAnalysis(catalog.StreamAnalysisState{State: catalog.StreamStateExhausted, StopReason: "exhausted"}, summary); err != nil {
		t.Fatal(err)
	}
	dependencies := pipeline.Dependencies{
		Media: newFakeHighlightTaskMedia(), Scorer: unusedStreamProjectionScorer{t},
		AudioPreparer: &fakeHighlightAudioPreparer{}, AudioAnalyzer: &streamProjectionAnalyzer{},
	}
	events := make(chan engine.Event, 256)
	err = s.runHighlightStreaming(context.Background(), task, cfg, nil, nil, events,
		engine.NewHighlightProgressEmitter(events), dependencies.Media.(highlightTaskMedia), execution,
		[]domain.Episode{}, dependencies, snapshot, nil, nil, nil)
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
	if want := 0.6 + 0.4*(float64(1)/float64(2)); last != want {
		t.Fatalf("1/2 出片总进度=%v, 期望 %v", last, want)
	}
	// 母版导出段同样按目标折算:0/2 起于 50%,1/2 到 55%,不得因分母 0 直接满段。
	if len(export) != 2 || export[0] != 0.5 || export[1] != 0.5+0.1*(float64(1)/float64(2)) {
		t.Fatalf("母版导出段总进度=%v, 期望 [0.5 0.55]", export)
	}
}

// TestDevelopmentStreamProjectionHelpers 验证冻结任务快照中的流式参数经
// developmentStreamOptions / developmentAudioAnalysisOptions 投影为任务
// 10/11 可直接消费的入参：默认投影通过各自 Validate，显式数值（含合法零值）
// 逐字段原样保留，legacy 链投影保持零值。
func TestDevelopmentStreamProjectionHelpers(t *testing.T) {
	analysis := localhighlight.StreamAnalysisDefaults()

	options := developmentStreamOptions(analysis)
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
	custom.StreamWindowSec = 45
	custom.StreamStepSec = 3
	custom.StreamStableRounds = 4
	custom.StreamTimestampToleranceSec = 0
	custom.StreamFinalizeDelaySec = 0
	options = developmentStreamOptions(custom)
	if options.WindowSec != 45 || options.StepSec != 3 || options.StableRounds != 4 ||
		options.TimestampToleranceSec != 0 || options.FinalizeDelaySec != 0 {
		t.Fatalf("显式流式参数（含零值）未被原样投影: %+v", options)
	}
	if err := options.Validate(); err != nil {
		t.Fatalf("含零容差/零延迟的流式参数应通过校验: %v", err)
	}

	projected := developmentAudioAnalysisOptions(analysis)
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
	legacyAnalysis := localhighlight.LegacyAnalysisDefaults()
	if got := developmentStreamOptions(legacyAnalysis); got != (transcript.StreamOptions{}) {
		t.Fatalf("legacy 配置的流式窗口投影必须为零值: %+v", got)
	}
	legacy := developmentAudioAnalysisOptions(legacyAnalysis)
	if legacy != (audio.AnalysisOptions{}) {
		t.Fatalf("legacy 配置的音频分析投影必须为零值: %+v", legacy)
	}
	if legacy.WithDefaults() != audio.DefaultAnalysisOptions() {
		t.Fatalf("零值投影应回退到默认分析选项")
	}
}

// TestDevelopmentStreamingTranscriberProjection 验证
// developmentStreamingTranscriber 用任务快照冻结的 whisper_stream_cli_path +
// whisper_model_path 构造固定流式后端；批处理 whisper_cli_path 不会被隐式
// 复用，Identity() 只随流式 CLI 与模型变化，供任务 10/11 的检查点恢复校验。
func TestDevelopmentStreamingTranscriberProjection(t *testing.T) {
	dir := t.TempDir()
	streamCLI := filepath.Join(dir, "whisper-stream-cli.exe")
	batchCLI := filepath.Join(dir, "whisper-cli.exe")
	model := filepath.Join(dir, "ggml-model.bin")
	vadModel := filepath.Join(dir, "ggml-vad.bin")
	if err := os.WriteFile(model, []byte("model-bytes"), 0o600); err != nil {
		t.Fatalf("写入模型占位文件失败: %v", err)
	}
	snapshotWith := func(local localhighlight.LocalConfig) localhighlight.Config {
		return localhighlight.Config{Local: local}
	}

	if got := developmentStreamingTranscriber(snapshotWith(localhighlight.LocalConfig{})); got != nil {
		t.Fatalf("空本机快照不得构造流式后端: %+v", got)
	}
	if got := developmentStreamingTranscriber(snapshotWith(localhighlight.LocalConfig{
		WhisperCLIPath: batchCLI, WhisperModelPath: model,
	})); got != nil {
		t.Fatalf("批处理 whisper_cli_path 不得被隐式复用为流式后端: %+v", got)
	}
	if got := developmentStreamingTranscriber(snapshotWith(localhighlight.LocalConfig{
		WhisperStreamCLIPath: streamCLI,
	})); got != nil {
		t.Fatalf("缺少模型路径不得构造流式后端: %+v", got)
	}

	local := localhighlight.LocalConfig{
		WhisperCLIPath: batchCLI, WhisperStreamCLIPath: streamCLI,
		WhisperModelPath: model, VADModelPath: vadModel, WhisperThreads: 6,
	}
	got := developmentStreamingTranscriber(snapshotWith(local))
	if got == nil {
		t.Fatal("流式 CLI 与模型路径齐备时应构造固定流式后端")
	}
	if got.CLIPath != streamCLI || got.ModelPath != model || got.Threads != 6 ||
		!got.VAD || got.VADModelPath != vadModel {
		t.Fatalf("流式后端字段与冻结快照不一致: %+v", got)
	}

	identity := got.Identity()
	if !strings.Contains(identity, streamCLI) || !strings.Contains(identity, model) {
		t.Fatalf("Identity 必须冻结流式 CLI 与模型身份: %q", identity)
	}
	if strings.Contains(identity, batchCLI) {
		t.Fatalf("Identity 不得包含批处理 CLI 路径: %q", identity)
	}
	if again := developmentStreamingTranscriber(snapshotWith(local)); again == nil || again.Identity() != identity {
		t.Fatal("同一冻结快照的流式身份必须稳定，检查点恢复才能校验通过")
	}

	batchRotated := local
	batchRotated.WhisperCLIPath = filepath.Join(dir, "whisper-cli-v2.exe")
	if rotated := developmentStreamingTranscriber(snapshotWith(batchRotated)); rotated == nil || rotated.Identity() != identity {
		t.Fatal("批处理 CLI 轮换不得影响流式后端身份")
	}
	streamRotated := local
	streamRotated.WhisperStreamCLIPath = filepath.Join(dir, "whisper-stream-cli-v2.exe")
	if rotated := developmentStreamingTranscriber(snapshotWith(streamRotated)); rotated == nil || rotated.Identity() == identity {
		t.Fatal("流式 CLI 轮换必须改变身份，使旧检查点恢复校验失败")
	}

	noVAD := local
	noVAD.VADModelPath = ""
	if without := developmentStreamingTranscriber(snapshotWith(noVAD)); without == nil || without.VAD || without.VADModelPath != "" {
		t.Fatalf("未配置 VAD 模型时流式后端不得启用 VAD: %+v", without)
	}
}
