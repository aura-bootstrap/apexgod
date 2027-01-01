package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	highlightepisode "fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/plan"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/internal/user/timbre"
)

const highlightURLEnv = "FENGSHEN_HIGHLIGHT_API_URL"

type highlightTaskMedia interface {
	media.Client
	Probe(context.Context, string) (media.Info, error)
	VerifySource(context.Context, string, float64) (media.Info, error)
}

type highlightRunSourcesFunc func(context.Context, *config.Config, *ffmpeg.Runner, string, string, engine.Verifier, json.RawMessage, chan<- engine.Event, []engine.SourceVersion, engine.SourceOptions) error

func disableTraditionalEditingForHighlight(cfg *config.Config) *config.Config {
	out := *cfg
	out.Master = cfg.Master
	out.Master.Bookends = config.BookendsCfg{}
	out.Master.Cropping.Mode = "full"
	out.Master.Cropping.MaxHeadTrimSec = 0
	out.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
	out.Master.Transition.Probability = 0
	out.Master.ShotAlignment.ShuffleAlignShot = false
	out.Master.BadFrameAvoidance.AvoidBadFrames = false
	return &out
}

func withHighlightSourceConfig(opts engine.SourceOptions) engine.SourceOptions {
	opts.PrepareConfig = disableTraditionalEditingForHighlight
	return opts
}

func (s *server) highlightMedia(ffmpegPath, ffprobePath string, sceneThreshold float64) highlightTaskMedia {
	if s.highlightMediaFactory != nil {
		return s.highlightMediaFactory(ffmpegPath, ffprobePath, sceneThreshold)
	}
	client := media.NewClient(ffmpegPath, ffprobePath, media.ExecRunner{})
	client.SceneThreshold = sceneThreshold
	return client
}

func (s *server) highlightAudio(ffmpegPath, ffprobePath string, chain domain.AnalysisChain) (audio.AudioPreparer, audio.Analyzer) {
	if !domain.IsAudioTextAnalysis(chain) {
		return nil, nil
	}
	if s.highlightAudioFactory != nil {
		return s.highlightAudioFactory(ffmpegPath, ffprobePath)
	}
	return audio.NewFFmpegPreparer(ffmpegPath, ffprobePath, media.ExecRunner{}), audio.NewSignalAnalyzer()
}

func (s *server) runHighlightTask(ctx context.Context, tk *store.Task, cfg *config.Config, vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event) (returnErr error) {
	defer func() {
		returnErr = errors.Join(returnErr, workspace.CleanupSourceDir(tk.WorkDir, filepath.Join(tk.WorkDir, "highlight_sources")))
	}()
	progress := engine.NewHighlightProgressEmitter(events)
	progress.Analysis(string(pipeline.StagePrepare), "高光准备", 0)
	if s.guard == nil {
		return fmt.Errorf("高光任务需要有效的设备授权")
	}
	centerExecution, err := config.CenterHighlightExecutionFromTask(tk.ParamsJSON)
	if err != nil {
		return fmt.Errorf("任务 %d 高光执行快照损坏: %w", tk.ID, err)
	}
	if centerExecution == nil {
		return fmt.Errorf("%w: %s", ErrHighlightLegacySnapshotUnsupported, highlightLegacySnapshotMessage)
	}
	return s.runCenterHighlightTask(ctx, tk, cfg, vf, taskInfo, events, progress, *centerExecution)
}

func (s *server) runPreparedHighlight(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, execution config.HighlightExecutionSnapshot,
	center config.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	return s.runPreparedHighlightWithSubtitles(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, execution, center, models, cleanupGuard, engine.SubtitleOptions{})
}

func (s *server) runPreparedHighlightWithSubtitles(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, execution config.HighlightExecutionSnapshot,
	center config.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
	subtitles engine.SubtitleOptions,
) error {
	catalogStore := catalog.NewStore(tk.WorkDir)
	_, catalogBeforeErr := os.Lstat(catalogStore.Path)
	catalogExisted := catalogBeforeErr == nil
	if maxPerEpisode := execution.Analysis.Quality.MaxHighlightsPerEpisode; maxPerEpisode > 0 && tk.Target > len(episodes)*maxPerEpisode {
		events <- engine.Event{Type: engine.EvLog, Level: engine.LevelWarn, Msg: fmt.Sprintf(
			"高光目标理论上限提示：%d 集、每集最多 %d 条，理论上限 %d 条；当前目标 %d 条，实际将按不重复合格内容结算",
			len(episodes), maxPerEpisode, len(episodes)*maxPerEpisode, tk.Target,
		)}
	}

	if domain.AnalysisChain(execution.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
		return s.runHighlightStreamingWithSubtitles(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, execution, center, models, cleanupGuard, subtitles)
	}

	analysisOptions := pipeline.Options{
		CandidateWorkers:        execution.Analysis.Quality.CandidateWorkers,
		MinHighlightScore:       execution.Analysis.Quality.MinHighlightScore,
		MinCompletenessScore:    execution.Analysis.Quality.MinCompletenessScore,
		MinHighlightsPerEpisode: execution.Analysis.Quality.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode: execution.Analysis.Quality.MaxHighlightsPerEpisode,
		MaxCandidatesPerEpisode: execution.Analysis.Quality.MaxCandidatesPerEpisode,
		Analysis: analysis.Options{
			CandidateMinSec: execution.Analysis.Window.CandidateMinSec, CandidateTargetSec: execution.Analysis.Window.CandidateTargetSec,
			CandidateMaxSec: execution.Analysis.Window.CandidateMaxSec, LongShotStepSec: execution.Analysis.Window.LongShotStepSec,
			MinCandidateStartGapSec: execution.Analysis.Window.MinCandidateStartGapSec, StatementPauseSec: execution.Analysis.Window.StatementPauseSec,
			MaxContextExpansionSec: execution.Analysis.Window.MaxContextExpansionSec, MaxEventDurationSec: execution.Analysis.Window.MaxEventDurationSec,
			MaxLeadSec: execution.Analysis.Window.MaxLeadSec, MaxTrailSec: execution.Analysis.Window.MaxTrailSec,
			MinMeanWordProbability:     execution.Analysis.Window.MinMeanWordProbability,
			MinBoundaryWordProbability: execution.Analysis.Window.MinBoundaryWordProbability,
			DuplicateOverlapRatio:      execution.Analysis.Window.DuplicateOverlapRatio,
		},
		ScoringSelectionDisabled: execution.Analysis.Quality.ScoringSelectionDisabled,
	}
	applyCenterPipelineOptions(&analysisOptions, center)
	result, err := plan.Run(ctx, plan.Request{
		TaskID: fmt.Sprint(tk.ID), WorkDir: tk.WorkDir, SourceFolder: tk.SrcDir, Target: tk.Target,
		Execution: catalogExecution, Episodes: episodes,
		Options:        analysisOptions,
		Dependencies:   dependencies,
		HasOutputState: func(context.Context) (bool, error) { return userHighlightOutputState(tk, cfg.OutDir) },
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
	if err := s.taskDB.SetPlannedTotal(tk.ID, len(result.Selected)); err != nil {
		return err
	}
	s.mu.Lock()
	if run := s.runs[tk.ID]; run != nil {
		run.total = len(result.Selected)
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
		return finishCenterHighlight(tk, cfg.OutDir, progress, events, result.Catalog.AnalysisSummary, len(result.Selected), nil)
	}
	sources := make([]engine.SourceVersion, 0, len(result.Selected))
	for _, selected := range result.Selected {
		sources = append(sources, subtitles.AttachSource(engine.SourceVersion{
			Seq: selected.Seq, HighlightID: selected.HighlightID,
			Path:       filepath.Join(tk.WorkDir, filepath.FromSlash(selected.RawRelativePath)),
			Duration:   selected.EndSec - selected.StartSec,
			SourcePath: selected.SourcePath, SourceStart: selected.StartSec, SourceEnd: selected.EndSec,
			SourceCut: selected.SourceCut, SourceIdentity: fmt.Sprintf("%d:%d", selected.SourceSize, selected.SourceMTimeNS),
			CandidateFallback: selected.CandidateFallback,
		}))
	}
	if _, err := workspace.CreateSourceDir(tk.WorkDir, "highlight_sources"); err != nil {
		return err
	}
	runSources := s.highlightRunSources
	if runSources == nil {
		runSources = engine.RunSources
	}
	sourceEvents := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	go func() {
		for ev := range sourceEvents {
			if ev.Type != engine.EvAllDone {
				progress.Forward(ev)
			}
		}
		close(forwarded)
	}()
	options := engine.SourceOptions{
		Subtitles:           subtitles,
		BeforeSourceCleanup: cleanupGuard,
		PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
			progress.StartSourceExport(len(sources))
			prepared, err := prepareHighlightSource(ctx, mediaClient, source)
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
	options = withHighlightSourceConfig(options)
	options.RequireCenterModels = true
	options.TimbreModels = models
	runErr := runSources(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, sources, options)
	close(sourceEvents)
	<-forwarded
	return finishCenterHighlight(tk, cfg.OutDir, progress, events, result.Catalog.AnalysisSummary, len(result.Selected), runErr)
}

func (s *server) runHighlightStreaming(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, execution config.HighlightExecutionSnapshot,
	center config.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	return s.runHighlightStreamingWithSubtitles(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, execution, center, models, cleanupGuard, engine.SubtitleOptions{})
}

func (s *server) runHighlightStreamingWithSubtitles(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, execution config.HighlightExecutionSnapshot,
	center config.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
	subtitles engine.SubtitleOptions,
) error {
	options := pipeline.Options{
		CandidateWorkers:        execution.Analysis.Quality.CandidateWorkers,
		MinHighlightScore:       execution.Analysis.Quality.MinHighlightScore,
		MinCompletenessScore:    execution.Analysis.Quality.MinCompletenessScore,
		MinHighlightsPerEpisode: execution.Analysis.Quality.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode: execution.Analysis.Quality.MaxHighlightsPerEpisode,
		MaxCandidatesPerEpisode: execution.Analysis.Quality.MaxCandidatesPerEpisode,
		Analysis: analysis.Options{
			CandidateMinSec: execution.Analysis.Window.CandidateMinSec, CandidateTargetSec: execution.Analysis.Window.CandidateTargetSec,
			CandidateMaxSec: execution.Analysis.Window.CandidateMaxSec, LongShotStepSec: execution.Analysis.Window.LongShotStepSec,
			MinCandidateStartGapSec: execution.Analysis.Window.MinCandidateStartGapSec, StatementPauseSec: execution.Analysis.Window.StatementPauseSec,
			MaxContextExpansionSec: execution.Analysis.Window.MaxContextExpansionSec, MaxEventDurationSec: execution.Analysis.Window.MaxEventDurationSec,
			MaxLeadSec: execution.Analysis.Window.MaxLeadSec, MaxTrailSec: execution.Analysis.Window.MaxTrailSec,
			MinMeanWordProbability:     execution.Analysis.Window.MinMeanWordProbability,
			MinBoundaryWordProbability: execution.Analysis.Window.MinBoundaryWordProbability,
			DuplicateOverlapRatio:      execution.Analysis.Window.DuplicateOverlapRatio,
		},
		ScoringSelectionDisabled: execution.Analysis.Quality.ScoringSelectionDisabled,
		Stream: transcript.StreamOptions{
			WindowSec: execution.Analysis.Stream.StreamWindowSec, StepSec: execution.Analysis.Stream.StreamStepSec,
			StableRounds: execution.Analysis.Stream.StreamStableRounds, TimestampToleranceSec: execution.Analysis.Stream.StreamTimestampToleranceSec,
			FinalizeDelaySec: execution.Analysis.Stream.StreamFinalizeDelaySec,
		},
		AudioAnalysis: audio.AnalysisOptions{
			VAD: audio.VADOptions{
				NoiseFloorPercentile: execution.Analysis.LocalAudio.VADNoiseFloorPercentile,
				EnterOffsetDB:        execution.Analysis.LocalAudio.VADEnterOffsetDB,
				ExitOffsetDB:         execution.Analysis.LocalAudio.VADExitOffsetDB,
				AbsoluteEnterDBFS:    execution.Analysis.LocalAudio.VADAbsoluteEnterDBFS,
				AbsoluteExitDBFS:     execution.Analysis.LocalAudio.VADAbsoluteExitDBFS,
				EnterFrames:          execution.Analysis.LocalAudio.VADEnterFrames,
				ExitFrames:           execution.Analysis.LocalAudio.VADExitFrames,
				MinSpeechDurationSec: execution.Analysis.LocalAudio.VADMinSpeechDurationSec,
				MergeSpeechGapSec:    execution.Analysis.LocalAudio.VADMergeSpeechGapSec,
				PauseThresholdSec:    execution.Analysis.LocalAudio.VADPauseThresholdSec,
			},
			Pitch: audio.PitchOptions{
				MinHz: execution.Analysis.LocalAudio.PitchMinHz, MaxHz: execution.Analysis.LocalAudio.PitchMaxHz,
				MinRMS: execution.Analysis.LocalAudio.PitchMinRMS, MinConfidence: execution.Analysis.LocalAudio.PitchMinConfidence,
				MaxZeroCrossingRate: execution.Analysis.LocalAudio.PitchMaxZeroCrossingRate,
			},
			Overlap: audio.ConservativeOverlapDetector{
				MinConsecutiveFrames: execution.Analysis.LocalAudio.OverlapMinConsecutiveFrames,
				MinConfidence:        execution.Analysis.LocalAudio.OverlapMinConfidence,
			},
		},
	}
	applyCenterPipelineOptions(&options, center)
	sourceEvents := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	go func() {
		for ev := range sourceEvents {
			if ev.Type != engine.EvAllDone {
				progress.Forward(ev)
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
				Subtitles:           subtitles,
				BeforeSourceCleanup: cleanupGuard,
				// 流式高光:选片(转写/评分)与出片并发争用 GPU,启用 VRAM 硬护栏与
				// OpenCL 色彩 SM 退避(传统/非流式出片不启用,行为不变)。
				GPUContentionAware: true,
				PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
					progress.StartSourceExport(tk.Target)
					prepared, prepareErr := prepareHighlightSource(ctx, mediaClient, source)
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
			opts = withHighlightSourceConfig(opts)
			opts.RequireCenterModels = true
			opts.TimbreModels = models
			queue, queueErr := engine.NewDynamicSourceQueue(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, opts, capacity)
			if queueErr != nil {
				queueConstructionErr = queueErr
				return nil
			}
			return engine.NewStreamOutputAdapterWithSubtitles(queue, tk.WorkDir, subtitles)
		},
		HasOutputState:       func(context.Context) (bool, error) { return userHighlightOutputState(tk, cfg.OutDir) },
		PendingSelectionSeqs: pendingSelectionSeqsFunc(tk.WorkDir),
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
		if result.Catalog.TaskID == "" {
			return err
		}
		return finishCenterHighlight(tk, cfg.OutDir, progress, events, result.Summary, result.PlannedTotal, err)
	}
	progress.Select()
	if err := s.taskDB.SetPlannedTotal(tk.ID, result.PlannedTotal); err != nil {
		return err
	}
	s.mu.Lock()
	if run := s.runs[tk.ID]; run != nil {
		run.total = result.PlannedTotal
	}
	s.mu.Unlock()
	return finishCenterHighlight(tk, cfg.OutDir, progress, events, result.Summary, result.PlannedTotal, nil)
}

// pendingSelectionSeqsFunc resolves pending seqs lazily and never creates the
// store directory before catalog creation (HasOutputState treats it as output).
func pendingSelectionSeqsFunc(workDir string) func(int) (map[int]bool, error) {
	var once sync.Once
	var dedupStore *dedup.Store
	var openErr error
	return func(maxSeq int) (map[int]bool, error) {
		storeDir := filepath.Join(workDir, "store")
		if _, err := os.Lstat(storeDir); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		once.Do(func() { dedupStore, openErr = dedup.OpenStore(storeDir) })
		if openErr != nil {
			return nil, openErr
		}
		pending := dedupStore.Pending(maxSeq)
		out := make(map[int]bool, len(pending))
		for _, seq := range pending {
			out[seq] = true
		}
		return out, nil
	}
}

// Read persisted Done independently of manifest records and worker events.
func finishCenterHighlight(tk *store.Task, outDir string, progress *engine.HighlightProgressEmitter, events chan<- engine.Event, summary domain.AnalysisSummary, plannedTotal int, runErr error) error {
	completed, err := centerHighlightCompleted(tk, outDir)
	if err != nil {
		return errors.Join(runErr, err)
	}
	shortfall := tk.Target - completed
	if shortfall < 0 {
		shortfall = 0
	}
	message := fmt.Sprintf("高光成片：完成 %d/%d，目标缺口 %d 条", completed, tk.Target, shortfall)
	summaryMessage := highlightTaskSummaryMessage(summary, completed, tk.Target)
	level := engine.LevelInfo
	if shortfall > 0 || summary.EpisodeFailures > 0 || summary.CandidateFailures["ai_error"] > 0 {
		level = engine.LevelWarn
	}
	emitSummary := func() {
		events <- engine.Event{Type: engine.EvLog, Level: level, Msg: summaryMessage}
	}
	if runErr != nil {
		emitSummary()
		if shortfall > 0 {
			return errors.Join(runErr, fmt.Errorf("highlight_output_shortfall: %s", message))
		}
		return runErr
	}
	if plannedTotal < completed || tk.Target > 0 && completed >= tk.Target {
		plannedTotal = completed
	}
	if completed < plannedTotal || shortfall > 0 {
		if completed == 0 {
			emitSummary()
			return fmt.Errorf("highlight_output_shortfall: %s", message)
		}
		progress.Forward(engine.Event{Type: engine.EvPartialDone, Level: engine.LevelWarn, Msg: summaryMessage})
		return nil
	}
	progress.Forward(engine.Event{Type: engine.EvAllDone, Msg: summaryMessage})
	return nil
}

func highlightTaskSummaryMessage(summary domain.AnalysisSummary, completed, target int) string {
	return fmt.Sprintf(
		"高光任务总结：处理成功 %d 集，失败 %d 集，成片 %d/%d 条",
		summary.ProcessedEpisodes, summary.EpisodeFailures, completed, target,
	)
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

func publicHighlightAnalysis(public highlightapi.PublicConfig) config.HighlightAnalysisCfg {
	return config.HighlightAnalysisCfg{
		Quality: config.HighlightQualityCfg{
			MinHighlightScore:        public.Quality.MinHighlightScore,
			MinCompletenessScore:     public.Quality.MinCompletenessScore,
			MinHighlightsPerEpisode:  public.Quality.MinHighlightsPerEpisode,
			MaxHighlightsPerEpisode:  public.Quality.MaxHighlightsPerEpisode,
			MaxCandidatesPerEpisode:  public.Quality.MaxCandidatesPerEpisode,
			CandidateWorkers:         public.Quality.CandidateWorkers,
			ScoringSelectionDisabled: public.Quality.ScoringSelectionDisabled,
		},
		Window:     config.HighlightWindowCfg(public.Window),
		Stream:     config.HighlightStreamCfg(public.Stream),
		LocalAudio: config.HighlightLocalAudioCfg(public.LocalAudio),
	}
}

// highlightConfigClient 只服务调参解析(/v1/highlight-config/resolve)。模型推理
// 一律经客户端模型中心,这里不再构造任何评分或视觉传输客户端。
func highlightConfigClient() (*highlightapi.Client, error) {
	client, err := highlightapi.NewClient(strings.TrimSpace(os.Getenv(highlightURLEnv)))
	if err != nil {
		return nil, err
	}
	if parsed, parseErr := url.Parse(client.BaseURL); parseErr == nil && cardkey.IsTestRuntime() {
		host := parsed.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			client.AllowInsecure = true
		}
	}
	return client, nil
}

// highlightServerBase 取创建时冻结记录的高光调参与媒体 base：服务器下发优先，
// 离线或解析失败回落代码默认流式档。档案不再作为调参或媒体真值源；执行身份与
// scoring 由渠道代码常量决定。服务器若仍下发批处理档分析值，只取其共享调参项并
// 补齐流式指标。运行时调参与媒体不以此为准:applyRuntimeHighlightOverrides 每次
// 运行按 verify-task 全量下发重新叠加本地覆盖层。
func (s *server) highlightServerBase(ctx context.Context, taskID string, info json.RawMessage) (config.HighlightAnalysisCfg, config.HighlightMediaCfg) {
	defaults := config.DefaultHighlightConfig()
	base, media := defaults.HighlightAnalysisCfg, defaults.Media
	if s.guard == nil {
		return base, media
	}
	client, err := highlightConfigClient()
	if err != nil {
		return base, media
	}
	resolved, err := client.Resolve(ctx, taskID, appVersion, nil, func(ctx context.Context) (json.RawMessage, error) {
		return s.guard.HighlightEnvelope(ctx, info)
	})
	if err != nil {
		return base, media
	}
	analysis := publicHighlightAnalysis(resolved.Config)
	if resolved.Config.Media != (domain.CenterMediaConfig{}) {
		media = config.HighlightMediaCfg{SubtitleEnabled: resolved.Config.Media.SubtitleEnabled, SceneThreshold: resolved.Config.Media.SceneThreshold}
	}
	if domain.AnalysisChain(resolved.Config.AnalysisChain) != domain.AnalysisChainAudioTextStreamV1 {
		return config.DefaultHighlightStreamAnalysis(analysis), media
	}
	return analysis, media
}

func userHighlightEpisodes(tk *store.Task) ([]domain.Episode, error) {
	return userHighlightEpisodesForRun(tk, false)
}

func userHighlightEpisodesForRun(tk *store.Task, streaming bool) ([]domain.Episode, error) {
	allowMissing := false
	if streaming {
		if _, err := os.Lstat(catalog.NewStreamStore(tk.WorkDir).Path); err == nil {
			allowMissing = true
		}
	}
	if strings.TrimSpace(tk.EpisodeFiles) != "" {
		var files []string
		if err := json.Unmarshal([]byte(tk.EpisodeFiles), &files); err != nil {
			return nil, fmt.Errorf("任务剧集清单损坏: %w", err)
		}
		if len(files) > 0 {
			if allowMissing {
				return highlightepisode.FromFilesExisting(files)
			}
			return highlightepisode.FromFiles(files)
		}
	}
	if strings.TrimSpace(tk.EpisodeRegex) != "" {
		episodes, _, err := highlightepisode.ScanMatching(tk.SrcDir, tk.EpisodeRegex)
		if allowMissing && err != nil && strings.Contains(err.Error(), "无匹配") {
			return []domain.Episode{}, nil
		}
		return episodes, err
	}
	episodes, _, err := highlightepisode.Scan(tk.SrcDir)
	return episodes, err
}

func userHighlightOutputState(tk *store.Task, outDir string) (bool, error) {
	if tk.Done != 0 || tk.Failed != 0 {
		return true, nil
	}
	for _, path := range []string{
		filepath.Join(tk.WorkDir, "store"), filepath.Join(tk.WorkDir, "highlight_sources"),
	} {
		if _, err := os.Lstat(path); err == nil {
			return true, nil
		} else if !os.IsNotExist(err) {
			return false, err
		}
	}
	manifestPath := filepath.Join(outDir, "highlights.json")
	raw, err := os.ReadFile(manifestPath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var identity struct {
		TaskID string `json:"task_id"`
	}
	if json.Unmarshal(raw, &identity) != nil || strings.TrimSpace(identity.TaskID) == "" {
		// Unknown state must stay blocking rather than risk overwriting it.
		return true, nil
	}
	return identity.TaskID == fmt.Sprint(tk.ID), nil
}

var highlightErrorDiagnostics = map[highlightapi.ErrorCode]string{
	highlightapi.CodeInvalidRequest:         "高光请求无效，请重新运行任务；若仍失败，请更新客户端",
	highlightapi.CodeUnauthorized:           "高光服务授权失败，请检查账号授权后重试",
	highlightapi.CodeForbidden:              "当前账号或设备无权使用高光服务",
	highlightapi.CodeQuotaExceeded:          "高光分析配额不足或已用尽，请检查账户配额",
	highlightapi.CodeConfigInvalid:          "高光配置无效，请重新获取配置后重试",
	highlightapi.CodeConfigNotFound:         "未找到高光配置，请重新运行任务以获取配置",
	highlightapi.CodeConfigChanged:          "高光配置已变更，请重新运行任务",
	highlightapi.CodeProviderTimeout:        "高光模型服务响应超时，请稍后重试",
	highlightapi.CodeProviderUnavailable:    "高光模型服务暂时不可用，请稍后重试",
	highlightapi.CodeProviderResponse:       "高光模型服务返回了无效响应，请稍后重试",
	highlightapi.CodeProviderFailure:        "高光模型服务处理失败，请稍后重试",
	highlightapi.CodeRateLimited:            "高光服务请求过于频繁，请稍后重试",
	highlightapi.CodeTemporarilyUnavailable: "高光授权服务暂时不可用，请稍后重试",
	highlightapi.CodeInternal:               "高光服务内部错误，请稍后重试",
}

func highlightErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var apiError *highlightapi.Error
	if errors.As(err, &apiError) {
		if diagnostic, ok := highlightErrorDiagnostics[apiError.Code]; ok {
			return fmt.Sprintf("%s（%s）", diagnostic, apiError.Code)
		}
		if direct, ok := err.(*highlightapi.Error); ok {
			return fmt.Sprintf("%s (%s)", direct.Message, direct.Code)
		}
	}
	return err.Error()
}
