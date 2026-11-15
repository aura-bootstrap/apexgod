package devapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	"fengshen-slicer/engine/internal/dev/timbre"
	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	highlightepisode "fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/plan"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
)

type highlightTaskMedia interface {
	highlightmedia.Client
	Probe(context.Context, string) (highlightmedia.Info, error)
	VerifySource(context.Context, string, float64) (highlightmedia.Info, error)
}

type highlightTaskHooks struct {
	newMedia    func(ffmpegPath, ffprobePath string, sceneThreshold float64) highlightTaskMedia
	transcriber func(snapshot localhighlight.Config, ffmpegPath, workDir string) transcript.Transcriber
	audio       func(ffmpegPath, ffprobePath string) (audio.AudioPreparer, audio.Analyzer)
	runSources  func(context.Context, *config.Config, *ffmpeg.Runner, string, string, engine.Verifier, json.RawMessage, chan<- engine.Event, []engine.SourceVersion, engine.SourceOptions) error
}

func (s *server) highlightMedia(ffmpegPath, ffprobePath string, sceneThreshold float64) highlightTaskMedia {
	if s.highlightHooks != nil && s.highlightHooks.newMedia != nil {
		return s.highlightHooks.newMedia(ffmpegPath, ffprobePath, sceneThreshold)
	}
	media := highlightmedia.NewClient(ffmpegPath, ffprobePath, highlightmedia.ExecRunner{})
	media.SceneThreshold = sceneThreshold
	return media
}

func (s *server) highlightTranscriber(snapshot localhighlight.Config, ffmpegPath, workDir string) transcript.Transcriber {
	if s.highlightHooks != nil && s.highlightHooks.transcriber != nil {
		return s.highlightHooks.transcriber(snapshot, ffmpegPath, workDir)
	}
	return developmentTranscriber(snapshot, ffmpegPath, workDir)
}

func (s *server) highlightAudio(ffmpegPath, ffprobePath string, chain domain.AnalysisChain) (audio.AudioPreparer, audio.Analyzer) {
	if !domain.IsAudioTextAnalysis(chain) {
		return nil, nil
	}
	if s.highlightHooks != nil && s.highlightHooks.audio != nil {
		return s.highlightHooks.audio(ffmpegPath, ffprobePath)
	}
	return audio.NewFFmpegPreparer(ffmpegPath, ffprobePath, highlightmedia.ExecRunner{}), audio.NewSignalAnalyzer()
}

func (s *server) runHighlightSources(ctx context.Context, cfg *config.Config, workDir, batch string, vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event, sources []engine.SourceVersion, options engine.SourceOptions) error {
	if s.highlightHooks != nil && s.highlightHooks.runSources != nil {
		return s.highlightHooks.runSources(ctx, cfg, s.runner, workDir, batch, vf, taskInfo, events, sources, options)
	}
	return engine.RunSources(ctx, cfg, s.runner, workDir, batch, vf, taskInfo, events, sources, options)
}

func (s *server) runHighlightTask(ctx context.Context, tk *store.Task, cfg *config.Config, vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event) (returnErr error) {
	defer func() {
		returnErr = errors.Join(returnErr, workspace.CleanupSourceDir(tk.WorkDir, filepath.Join(tk.WorkDir, "highlight_sources")))
	}()
	progress := engine.NewHighlightProgressEmitter(events)
	progress.Analysis(string(pipeline.StagePrepare), "高光准备", 0)
	centerRaw, err := config.CenterHighlightExecutionFromTask(tk.ParamsJSON)
	if err != nil {
		return fmt.Errorf("任务 %d 高光执行快照损坏: %w", tk.ID, err)
	}
	if centerRaw != nil {
		centerExecution, derr := localhighlight.DecodeFrozenCenterExecution(centerRaw)
		if derr != nil {
			return fmt.Errorf("任务 %d 中心执行快照无效: %w", tk.ID, derr)
		}
		return s.runCenterHighlightTask(ctx, tk, cfg, vf, taskInfo, events, progress, centerExecution)
	}
	if len(cfg.Highlight) == 0 {
		return fmt.Errorf("任务 %d 缺少高光执行快照", tk.ID)
	}
	var execCfg localhighlight.Config
	if err := json.Unmarshal(cfg.Highlight, &execCfg); err != nil {
		return fmt.Errorf("任务 %d 高光执行快照无效: %w", tk.ID, err)
	}
	snapshot := &execCfg
	if err := snapshot.Validate(); err != nil {
		return err
	}
	plaintext, err := s.highlightManager().ResolveSecret(ctx, *snapshot)
	if err != nil {
		return err
	}
	defer clear(plaintext)
	scorer, err := localhighlight.NewScorer(*snapshot, plaintext)
	clear(plaintext)
	if err != nil {
		return err
	}
	var localVision scoring.Scorer
	if snapshot.LocalVision.Enabled {
		visionPlaintext, err := s.highlightManager().ResolveLocalVisionSecret(ctx, *snapshot)
		if err != nil {
			return err
		}
		localVision, err = scoring.NewLocalVisionClient(scoring.LocalVisionConfig{
			BaseURL: snapshot.LocalVision.BaseURL, APIKey: string(visionPlaintext),
			Model: snapshot.LocalVision.Model, TimeoutSec: snapshot.LocalVision.TimeoutSec,
		})
		clear(visionPlaintext)
		if err != nil {
			return err
		}
	}
	ffmpegPath, ffprobePath, source := s.runner.Snapshot()
	if source == "" {
		return fmt.Errorf("ffmpeg 尚未就绪")
	}
	media := s.highlightMedia(ffmpegPath, ffprobePath, snapshot.Local.SceneThreshold)
	if media == nil {
		return fmt.Errorf("高光媒体适配器未配置")
	}
	episodes, err := highlightEpisodes(tk)
	if err != nil {
		return err
	}
	execution := catalog.Execution{
		DevelopmentConfigVersion: snapshot.Version,
		SecretRevision:           snapshot.SecretRevision,
		AnalysisChain:            domain.AnalysisChain(snapshot.AnalysisChain),
		AudioFeatureSchema:       snapshot.AudioFeatureSchema,
		PromptVersion:            snapshot.PromptVersion,
		ModelExecution:           domain.ModelExecution(snapshot.ModelExecution),
		ScoreRoute:               domain.ScoreRoute(snapshot.ScoreRoute),
	}
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(snapshot.AnalysisChain)) {
		execution.LocalConfigVersion = snapshot.Version
		execution.LocalConfigSHA256 = snapshot.Ref().SHA256
	}
	if snapshot.LocalVision.Enabled {
		execution.LocalVision = &catalog.LocalVisionExecution{
			ConfigVersion: snapshot.Version, ConfigSHA256: snapshot.LocalVision.PublicSHA256(),
			Model: snapshot.LocalVision.Model, BaseURL: snapshot.LocalVision.BaseURL,
			SecretRevision: snapshot.LocalVision.SecretRevision,
		}
	}
	audioPreparer, audioAnalyzer := s.highlightAudio(ffmpegPath, ffprobePath, domain.AnalysisChain(snapshot.AnalysisChain))
	dependencies := pipeline.Dependencies{
		Scorer: scorer, LocalVision: localVision, VisionEnabled: snapshot.Scoring.VisionEnabled, Media: media,
		AudioPreparer: audioPreparer, AudioAnalyzer: audioAnalyzer,
		TranscriberFactory: func(workDir string) transcript.Transcriber {
			return s.highlightTranscriber(*snapshot, ffmpegPath, workDir)
		},
		StageProgress: func(stage pipeline.Stage, message string, percent int) {
			progress.Analysis(string(stage), message, percent)
		},
		Log: func(message string) {
			events <- engine.Event{Type: engine.EvLog, Msg: message}
		},
	}
	// 注意：audio_text_stream_v1 快照走流式入口 RunStreaming；批处理链继续
	// 使用 plan.Run。旧链沿用 RunSources(vf=nil) 的就地合并态语义。
	return s.runPreparedHighlight(ctx, tk, cfg, nil, nil, events, progress, media, execution, episodes, dependencies, *snapshot, nil, nil, nil)
}

func (s *server) runPreparedHighlight(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, snapshot localhighlight.Config,
	center *localhighlight.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	catalogStore := catalog.NewStore(tk.WorkDir)
	_, catalogBeforeErr := os.Lstat(catalogStore.Path)
	catalogExisted := catalogBeforeErr == nil

	if domain.AnalysisChain(snapshot.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
		return s.runHighlightStreaming(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, snapshot, center, models, cleanupGuard)
	}

	analysisOptions := pipeline.Options{
		CandidateWorkers:         snapshot.Analysis.CandidateWorkers,
		MinHighlightScore:        snapshot.Analysis.MinHighlightScore,
		MinCompletenessScore:     snapshot.Analysis.MinCompletenessScore,
		MinHighlightsPerEpisode:  snapshot.Analysis.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode:  snapshot.Analysis.MaxHighlightsPerEpisode,
		Analysis:                 developmentAnalysisOptions(snapshot.Analysis),
		LocalVisionAvailable:     snapshot.LocalVision.Enabled,
		ScoringSelectionDisabled: snapshot.Analysis.ScoringSelectionDisabled,
	}
	if center != nil {
		applyCenterPipelineOptions(&analysisOptions, *center)
	}
	result, err := plan.Run(ctx, plan.Request{
		TaskID: fmt.Sprint(tk.ID), WorkDir: tk.WorkDir, SourceFolder: tk.SrcDir, Target: tk.Target,
		Execution: catalogExecution, Episodes: episodes,
		Options:      analysisOptions,
		Dependencies: dependencies,
		HasOutputState: func(context.Context) (bool, error) {
			return highlightOutputState(tk, cfg.OutDir)
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if ctx.Err() != nil && !catalogExisted && len(result.Selected) == 0 {
		if removeErr := os.Remove(catalogStore.Path); removeErr != nil && !os.IsNotExist(removeErr) {
			return fmt.Errorf("取消后清理未生效的高光目录: %w", removeErr)
		}
		return ctx.Err()
	}
	progress.Select()
	if err := s.taskDB.SetActualPlanTotal(tk.ID, len(result.Selected)); err != nil {
		return err
	}
	s.mu.Lock()
	if run := s.runs[tk.ID]; run != nil {
		run.total = len(result.Selected)
		total := len(result.Selected)
		run.actualPlanTotal = &total
	}
	s.mu.Unlock()
	manifest, err := finalize.NewStore(fmt.Sprint(tk.ID), tk.WorkDir, cfg.OutDir, result.Selected)
	if err != nil {
		return err
	}
	if err := manifest.WriteSummary(result.Catalog.AnalysisSummary); err != nil {
		return err
	}
	if len(result.Selected) == 0 {
		events <- engine.Event{Type: engine.EvLog, Msg: "高光分析完成：没有符合门槛的内容，未创建空成片目录"}
		if center != nil {
			return finishCenterHighlight(tk, cfg.OutDir, progress, events, nil)
		}
		progress.Forward(engine.Event{Type: engine.EvAllDone, Msg: "完成 0/0"}, 0)
		return nil
	}
	sources := make([]engine.SourceVersion, 0, len(result.Selected))
	for _, selected := range result.Selected {
		sources = append(sources, engine.SourceVersion{
			Seq: selected.Seq, HighlightID: selected.HighlightID,
			Path:       filepath.Join(tk.WorkDir, filepath.FromSlash(selected.RawRelativePath)),
			Duration:   selected.EndSec - selected.StartSec,
			SourcePath: selected.SourcePath, SourceStart: selected.StartSec, SourceEnd: selected.EndSec,
			SourceCut: selected.SourceCut, SourceIdentity: fmt.Sprintf("%d:%d", selected.SourceSize, selected.SourceMTimeNS),
			CandidateFallback: selected.CandidateFallback,
		})
	}
	if _, err := workspace.CreateSourceDir(tk.WorkDir, "highlight_sources"); err != nil {
		return err
	}
	sourceEvents := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	go func() {
		for ev := range sourceEvents {
			if center == nil || ev.Type != engine.EvAllDone {
				progress.Forward(ev, len(sources))
			}
		}
		close(forwarded)
	}()
	options := engine.SourceOptions{
		BeforeSourceCleanup: cleanupGuard,
		PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
			progress.StartSourceExport(len(sources))
			prepared, err := prepareHighlightSource(ctx, mediaClient, source, center != nil)
			if err != nil {
				return source, err
			}
			source = prepared
			progress.SourceDone(source.Seq, len(sources))
			return source, nil
		},
		ValidateSource: func(ctx context.Context, source engine.SourceVersion) error {
			_, err := mediaClient.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart)
			return err
		},
		ValidateOutput: func(ctx context.Context, _ engine.SourceVersion, output string) error {
			_, err := mediaClient.Probe(ctx, output)
			return err
		},
		OnOutput: func(ctx context.Context, source engine.SourceVersion, output string) error {
			return manifest.Record(ctx, source.Seq, output)
		},
	}
	if center != nil {
		options.RequireCenterModels = true
		options.TimbreModels = models
	}
	runErr := s.runHighlightSources(ctx, cfg, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, sources, options)
	close(sourceEvents)
	<-forwarded
	if center != nil {
		return finishCenterHighlight(tk, cfg.OutDir, progress, events, runErr)
	}
	return runErr
}

func (s *server) runHighlightStreaming(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage,
	events chan<- engine.Event, progress *engine.HighlightProgressEmitter,
	mediaClient highlightTaskMedia, catalogExecution catalog.Execution,
	episodes []domain.Episode, dependencies pipeline.Dependencies,
	snapshot localhighlight.Config,
	center *localhighlight.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	if center == nil {
		streamer := developmentStreamingTranscriber(snapshot)
		if streamer == nil {
			return fmt.Errorf("流式高光任务需要配置 whisper_stream_cli_path 和 whisper_model_path")
		}
		dependencies.StreamingTranscriberFactory = func(string) transcript.StreamingTranscriber {
			return streamer
		}
	}
	options := pipeline.Options{
		CandidateWorkers:         snapshot.Analysis.CandidateWorkers,
		MinHighlightScore:        snapshot.Analysis.MinHighlightScore,
		MinCompletenessScore:     snapshot.Analysis.MinCompletenessScore,
		MinHighlightsPerEpisode:  snapshot.Analysis.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode:  snapshot.Analysis.MaxHighlightsPerEpisode,
		Analysis:                 developmentAnalysisOptions(snapshot.Analysis),
		LocalVisionAvailable:     snapshot.LocalVision.Enabled,
		ScoringSelectionDisabled: snapshot.Analysis.ScoringSelectionDisabled,
		Stream:                   developmentStreamOptions(snapshot.Analysis),
		AudioAnalysis:            developmentAudioAnalysisOptions(snapshot.Analysis),
	}
	if center != nil {
		applyCenterPipelineOptions(&options, *center)
	}
	sourceEvents := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	// 流式选片数在运行结束前未知,分母只能取任务目标:传 0 会被 sourceFraction
	// 判成「已全部完成」,首个成片就把总进度顶到 100% 并单调锁死。
	go func() {
		for ev := range sourceEvents {
			if ev.Type != engine.EvAllDone {
				progress.Forward(ev, tk.Target)
			}
		}
		close(forwarded)
	}()
	workers := cfg.Concurrency.TaskScheduling.VersionsPerTask
	if workers < 1 {
		workers = 1
	}
	capacity := workers * 2
	var queueConstructionErr error
	result, err := plan.RunStreaming(ctx, plan.StreamRequest{
		TaskID: fmt.Sprint(tk.ID), WorkDir: tk.WorkDir, SourceFolder: tk.SrcDir,
		OutputFolder: cfg.OutDir, Target: tk.Target,
		Execution: catalogExecution, Episodes: episodes, Options: options, Dependencies: dependencies,
		NewOutputQueue: func(manifest *finalize.StreamManifest) plan.StreamOutputQueue {
			if _, err := workspace.CreateSourceDir(tk.WorkDir, "highlight_sources"); err != nil {
				queueConstructionErr = err
				return nil
			}
			opts := engine.SourceOptions{
				BeforeSourceCleanup: cleanupGuard,
				// 流式高光:选片(转写/评分)与出片并发争用 GPU,启用 VRAM 硬护栏与
				// OpenCL 色彩 SM 退避(传统/非流式出片不启用,行为不变)。
				GPUContentionAware: true,
				PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
					progress.StartSourceExport(tk.Target)
					prepared, prepareErr := prepareHighlightSource(ctx, mediaClient, source, center != nil)
					if prepareErr != nil {
						return source, prepareErr
					}
					source = prepared
					progress.SourceDone(source.Seq, tk.Target)
					return source, nil
				},
				ValidateSource: func(ctx context.Context, source engine.SourceVersion) error {
					_, verifyErr := mediaClient.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart)
					return verifyErr
				},
				ValidateOutput: func(ctx context.Context, _ engine.SourceVersion, output string) error {
					_, probeErr := mediaClient.Probe(ctx, output)
					return probeErr
				},
				OnOutput: func(ctx context.Context, source engine.SourceVersion, output string) error {
					return manifest.Record(ctx, source.Seq, output)
				},
			}
			if center != nil {
				opts.RequireCenterModels = true
				opts.TimbreModels = models
			}
			queue, queueErr := engine.NewDynamicSourceQueue(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, opts, capacity)
			if queueErr != nil {
				queueConstructionErr = queueErr
				return nil
			}
			return engine.NewStreamOutputAdapter(queue, tk.WorkDir)
		},
		HasOutputState: func(context.Context) (bool, error) {
			return highlightOutputState(tk, cfg.OutDir)
		},
	})
	close(sourceEvents)
	<-forwarded
	if queueConstructionErr != nil {
		return queueConstructionErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if center != nil {
			return finishCenterHighlight(tk, cfg.OutDir, progress, events, err)
		}
		return err
	}
	progress.Select()
	if err := s.taskDB.SetActualPlanTotal(tk.ID, result.SelectedCount); err != nil {
		return err
	}
	s.mu.Lock()
	if run := s.runs[tk.ID]; run != nil {
		run.total = result.SelectedCount
		total := result.SelectedCount
		run.actualPlanTotal = &total
	}
	s.mu.Unlock()
	if result.SelectedCount == 0 && !result.Resumed {
		events <- engine.Event{Type: engine.EvLog, Msg: "高光分析完成：没有符合门槛的内容，未创建空成片目录"}
	}
	if center != nil {
		return finishCenterHighlight(tk, cfg.OutDir, progress, events, nil)
	}
	switch result.AnalysisState.State {
	case "target_reached":
		events <- engine.Event{Type: engine.EvLog, Msg: fmt.Sprintf("分析已达标（%d 条入选），全部成片已完成", result.SelectedCount)}
	case "exhausted":
		if result.Summary.TargetShortfall > 0 {
			events <- engine.Event{Type: engine.EvLog, Msg: fmt.Sprintf("分析已耗尽：入选 %d 条，目标缺口 %d 条", result.SelectedCount, result.Summary.TargetShortfall)}
		} else {
			events <- engine.Event{Type: engine.EvLog, Msg: fmt.Sprintf("分析已耗尽：入选 %d 条", result.SelectedCount)}
		}
	}
	progress.Forward(engine.Event{Type: engine.EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", result.SelectedCount, result.SelectedCount)}, result.SelectedCount)
	return nil
}

// Read persisted Done independently of manifest records and worker events.
func finishCenterHighlight(tk *store.Task, outDir string, progress *engine.HighlightProgressEmitter, events chan<- engine.Event, runErr error) error {
	completed, err := centerHighlightCompleted(tk, outDir)
	if err != nil {
		return errors.Join(runErr, err)
	}
	shortfall := tk.Target - completed
	if shortfall < 0 {
		shortfall = 0
	}
	message := fmt.Sprintf("高光成片：完成 %d/%d，目标缺口 %d 条", completed, tk.Target, shortfall)
	events <- engine.Event{Type: engine.EvLog, Msg: message}
	if shortfall > 0 {
		return errors.Join(runErr, fmt.Errorf("highlight_output_shortfall: %s", message))
	}
	if runErr != nil {
		return runErr
	}
	progress.Forward(engine.Event{Type: engine.EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", completed, tk.Target)}, tk.Target)
	return nil
}

func centerHighlightCompleted(tk *store.Task, outDir string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var manifest finalize.Manifest
	if err := domain.DecodeCenterJSON(raw, &manifest); err != nil {
		return 0, err
	}
	if manifest.TaskID != fmt.Sprint(tk.ID) {
		// A reused output directory can contain another task's manifest; only
		// this task's own persisted Done records count toward completion.
		return 0, nil
	}
	if manifest.SchemaVersion != catalog.SchemaVersion {
		return 0, errors.New("highlight_manifest_identity_invalid")
	}
	persisted, err := dedup.OpenStore(filepath.Join(tk.WorkDir, "store"))
	if err != nil {
		return 0, err
	}
	seen := make(map[int]bool)
	for _, output := range manifest.Highlights {
		if output.Seq < 1 || seen[output.Seq] {
			return 0, errors.New("highlight_manifest_sequence_invalid")
		}
		seen[output.Seq] = true
	}
	completed := 0
	for seq := range seen {
		if persisted.IsDone(seq) {
			completed++
		}
	}
	return completed, nil
}

func developmentAnalysisOptions(c localhighlight.AnalysisConfig) analysis.Options {
	return analysis.Options{
		CandidateMinSec: c.CandidateMinSec, CandidateTargetSec: c.CandidateTargetSec,
		CandidateMaxSec: c.CandidateMaxSec, LongShotStepSec: c.LongShotStepSec,
		MinCandidateStartGapSec: c.MinCandidateStartGapSec, StatementPauseSec: c.StatementPauseSec,
		MaxContextExpansionSec: c.MaxContextExpansionSec, MaxEventDurationSec: c.MaxEventDurationSec,
		MaxLeadSec: c.MaxLeadSec, MaxTrailSec: c.MaxTrailSec,
		MinMeanWordProbability:     c.MinMeanWordProbability,
		MinBoundaryWordProbability: c.MinBoundaryWordProbability,
		DuplicateOverlapRatio:      c.DuplicateOverlapRatio,
	}
}

// developmentStreamOptions 将冻结快照中的流式窗口参数投影为
// transcript.StreamOptions。任务 10/11 的流式编排入口消费该投影；批处理
// 入口有意不读取这些字段。
func developmentStreamOptions(c localhighlight.AnalysisConfig) transcript.StreamOptions {
	return transcript.StreamOptions{
		WindowSec: c.StreamWindowSec, StepSec: c.StreamStepSec,
		StableRounds: c.StreamStableRounds, TimestampToleranceSec: c.StreamTimestampToleranceSec,
		FinalizeDelaySec: c.StreamFinalizeDelaySec,
	}
}

// developmentAudioAnalysisOptions 将快照中的 VAD、音高与重叠说话参数投影为
// audio.AnalysisOptions，供任务 10/11 在流式链上使用
// ConfigurableAnalyzer.AnalyzeWithOptions；audio_text_v1 继续使用默认
// Analyze 行为，不读取该投影。
func developmentAudioAnalysisOptions(c localhighlight.AnalysisConfig) audio.AnalysisOptions {
	return audio.AnalysisOptions{
		VAD: audio.VADOptions{
			NoiseFloorPercentile: c.VADNoiseFloorPercentile,
			EnterOffsetDB:        c.VADEnterOffsetDB,
			ExitOffsetDB:         c.VADExitOffsetDB,
			AbsoluteEnterDBFS:    c.VADAbsoluteEnterDBFS,
			AbsoluteExitDBFS:     c.VADAbsoluteExitDBFS,
			EnterFrames:          c.VADEnterFrames,
			ExitFrames:           c.VADExitFrames,
			MinSpeechDurationSec: c.VADMinSpeechDurationSec,
			MergeSpeechGapSec:    c.VADMergeSpeechGapSec,
			PauseThresholdSec:    c.VADPauseThresholdSec,
		},
		Pitch: audio.PitchOptions{
			MinHz: c.PitchMinHz, MaxHz: c.PitchMaxHz,
			MinRMS: c.PitchMinRMS, MinConfidence: c.PitchMinConfidence,
			MaxZeroCrossingRate: c.PitchMaxZeroCrossingRate,
		},
		Overlap: audio.ConservativeOverlapDetector{
			MinConsecutiveFrames: c.OverlapMinConsecutiveFrames,
			MinConfidence:        c.OverlapMinConfidence,
		},
	}
}

// developmentStreamingTranscriber 用任务快照冻结的本机路径构造固定流式后端
// （whisper_stream_cli_path 仅服务于 audio_text_stream_v1；批处理转写继续
// 使用 whisper_cli_path）。StreamingWhisperCPP.Identity() 提供检查点恢复
// 校验所需的流式后端与模型身份。任务 10/11 的流式编排入口负责实例化并
// 消费该后端；当前批处理链路不引用它。
func developmentStreamingTranscriber(snapshot localhighlight.Config) *transcript.StreamingWhisperCPP {
	if snapshot.Local.WhisperStreamCLIPath == "" || snapshot.Local.WhisperModelPath == "" {
		return nil
	}
	return &transcript.StreamingWhisperCPP{
		CLIPath: snapshot.Local.WhisperStreamCLIPath, ModelPath: snapshot.Local.WhisperModelPath,
		Threads: snapshot.Local.WhisperThreads, VAD: snapshot.Local.VADModelPath != "",
		VADModelPath: snapshot.Local.VADModelPath,
	}
}

func developmentTranscriber(snapshot localhighlight.Config, ffmpegPath, workDir string) transcript.Transcriber {
	service := &transcript.Service{}
	if snapshot.Local.SubtitleEnabled {
		service.Sidecar = transcript.LoadSidecar
	}
	if snapshot.Local.TranscriptCacheDir != "" {
		service.Cache = &transcript.PersistentCache{Directory: snapshot.Local.TranscriptCacheDir}
	}
	if snapshot.Local.WhisperCLIPath != "" || snapshot.Local.WhisperModelPath != "" {
		service.Backend = &transcript.WhisperCPP{
			CLIPath: snapshot.Local.WhisperCLIPath, ModelPath: snapshot.Local.WhisperModelPath,
			FFmpegPath: ffmpegPath, WorkDir: filepath.Join(workDir, "whisper"),
			Threads: snapshot.Local.WhisperThreads, VAD: snapshot.Local.VADModelPath != "",
			VADModelPath: snapshot.Local.VADModelPath, Runner: highlightmedia.ExecRunner{},
		}
	}
	return service
}

func highlightEpisodes(tk *store.Task) ([]domain.Episode, error) {
	if strings.TrimSpace(tk.EpisodeFiles) != "" {
		var files []string
		if err := json.Unmarshal([]byte(tk.EpisodeFiles), &files); err != nil {
			return nil, fmt.Errorf("任务剧集清单损坏: %w", err)
		}
		if len(files) > 0 {
			return highlightepisode.FromFiles(files)
		}
	}
	if strings.TrimSpace(tk.EpisodeRegex) != "" {
		episodes, _, err := highlightepisode.ScanMatching(tk.SrcDir, tk.EpisodeRegex)
		return episodes, err
	}
	episodes, _, err := highlightepisode.Scan(tk.SrcDir)
	return episodes, err
}

func highlightOutputState(tk *store.Task, outDir string) (bool, error) {
	if tk.Done != 0 || tk.Failed != 0 {
		return true, nil
	}
	for _, path := range []string{
		filepath.Join(tk.WorkDir, "store"),
		filepath.Join(tk.WorkDir, "highlight_sources"),
		filepath.Join(outDir, "highlights.json"),
	} {
		if _, err := os.Lstat(path); err == nil {
			return true, nil
		} else if !os.IsNotExist(err) {
			return false, err
		}
	}
	return false, nil
}
