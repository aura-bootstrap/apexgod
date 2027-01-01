package devapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/plan"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	"fengshen-slicer/engine/internal/dev/timbre"
)

type highlightTaskMedia interface {
	highlightmedia.Client
	Probe(context.Context, string) (highlightmedia.Info, error)
	VerifySource(context.Context, string, float64) (highlightmedia.Info, error)
}

type highlightTaskHooks struct {
	newMedia   func(ffmpegPath, ffprobePath string, sceneThreshold float64) highlightTaskMedia
	audio      func(ffmpegPath, ffprobePath string) (audio.AudioPreparer, audio.Analyzer)
	runSources func(context.Context, *config.Config, *ffmpeg.Runner, string, string, engine.Verifier, json.RawMessage, chan<- engine.Event, []engine.SourceVersion, engine.SourceOptions) error
}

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
	if s.highlightHooks != nil && s.highlightHooks.newMedia != nil {
		return s.highlightHooks.newMedia(ffmpegPath, ffprobePath, sceneThreshold)
	}
	media := highlightmedia.NewClient(ffmpegPath, ffprobePath, highlightmedia.ExecRunner{})
	media.SceneThreshold = sceneThreshold
	return media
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
	if centerRaw == nil {
		return fmt.Errorf("%w: %s", ErrHighlightLegacySnapshotUnsupported, highlightLegacySnapshotMessage)
	}
	centerExecution, derr := localhighlight.DecodeFrozenCenterExecution(centerRaw)
	if derr != nil {
		return fmt.Errorf("任务 %d 中心执行快照无效: %w", tk.ID, derr)
	}
	return s.runCenterHighlightTask(ctx, tk, cfg, vf, taskInfo, events, progress, centerExecution)
}

func (s *server) runPreparedHighlight(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, snapshot localhighlight.Config,
	center localhighlight.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	return s.runPreparedHighlightWithSubtitles(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, snapshot, center, models, cleanupGuard, engine.SubtitleOptions{})
}

func (s *server) runPreparedHighlightWithSubtitles(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, snapshot localhighlight.Config,
	center localhighlight.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
	subtitles engine.SubtitleOptions,
) error {
	catalogStore := catalog.NewStore(tk.WorkDir)
	_, catalogBeforeErr := os.Lstat(catalogStore.Path)
	catalogExisted := catalogBeforeErr == nil
	if maxPerEpisode := snapshot.Quality.MaxHighlightsPerEpisode; maxPerEpisode > 0 && tk.Target > len(episodes)*maxPerEpisode {
		events <- engine.Event{Type: engine.EvLog, Level: engine.LevelWarn, Msg: fmt.Sprintf(
			"高光目标理论上限提示：%d 集、每集最多 %d 条，理论上限 %d 条；当前目标 %d 条，实际将按不重复合格内容结算",
			len(episodes), maxPerEpisode, len(episodes)*maxPerEpisode, tk.Target,
		)}
	}

	if domain.AnalysisChain(snapshot.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
		return s.runHighlightStreamingWithSubtitles(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, snapshot, center, models, cleanupGuard, subtitles)
	}

	analysisOptions := pipeline.Options{
		CandidateWorkers:        snapshot.Quality.CandidateWorkers,
		MinHighlightScore:       snapshot.Quality.MinHighlightScore,
		MinCompletenessScore:    snapshot.Quality.MinCompletenessScore,
		MinHighlightsPerEpisode: snapshot.Quality.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode: snapshot.Quality.MaxHighlightsPerEpisode,
		MaxCandidatesPerEpisode: snapshot.Quality.MaxCandidatesPerEpisode,
		Analysis: analysis.Options{
			CandidateMinSec: snapshot.Window.CandidateMinSec, CandidateTargetSec: snapshot.Window.CandidateTargetSec,
			CandidateMaxSec: snapshot.Window.CandidateMaxSec, LongShotStepSec: snapshot.Window.LongShotStepSec,
			MinCandidateStartGapSec: snapshot.Window.MinCandidateStartGapSec, StatementPauseSec: snapshot.Window.StatementPauseSec,
			MaxContextExpansionSec: snapshot.Window.MaxContextExpansionSec, MaxEventDurationSec: snapshot.Window.MaxEventDurationSec,
			MaxLeadSec: snapshot.Window.MaxLeadSec, MaxTrailSec: snapshot.Window.MaxTrailSec,
			MinMeanWordProbability:     snapshot.Window.MinMeanWordProbability,
			MinBoundaryWordProbability: snapshot.Window.MinBoundaryWordProbability,
			DuplicateOverlapRatio:      snapshot.Window.DuplicateOverlapRatio,
		},
		ScoringSelectionDisabled: snapshot.Quality.ScoringSelectionDisabled,
	}
	applyCenterPipelineOptions(&analysisOptions, center)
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
	runErr := s.runHighlightSources(ctx, cfg, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, sources, options)
	close(sourceEvents)
	<-forwarded
	return finishCenterHighlight(tk, cfg.OutDir, progress, events, result.Catalog.AnalysisSummary, len(result.Selected), runErr)
}

func (s *server) runHighlightStreaming(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage,
	events chan<- engine.Event, progress *engine.HighlightProgressEmitter,
	mediaClient highlightTaskMedia, catalogExecution catalog.Execution,
	episodes []domain.Episode, dependencies pipeline.Dependencies,
	snapshot localhighlight.Config,
	center localhighlight.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	return s.runHighlightStreamingWithSubtitles(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, snapshot, center, models, cleanupGuard, engine.SubtitleOptions{})
}

func (s *server) runHighlightStreamingWithSubtitles(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage,
	events chan<- engine.Event, progress *engine.HighlightProgressEmitter,
	mediaClient highlightTaskMedia, catalogExecution catalog.Execution,
	episodes []domain.Episode, dependencies pipeline.Dependencies,
	snapshot localhighlight.Config,
	center localhighlight.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
	subtitles engine.SubtitleOptions,
) error {
	options := pipeline.Options{
		CandidateWorkers:        snapshot.Quality.CandidateWorkers,
		MinHighlightScore:       snapshot.Quality.MinHighlightScore,
		MinCompletenessScore:    snapshot.Quality.MinCompletenessScore,
		MinHighlightsPerEpisode: snapshot.Quality.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode: snapshot.Quality.MaxHighlightsPerEpisode,
		MaxCandidatesPerEpisode: snapshot.Quality.MaxCandidatesPerEpisode,
		Analysis: analysis.Options{
			CandidateMinSec: snapshot.Window.CandidateMinSec, CandidateTargetSec: snapshot.Window.CandidateTargetSec,
			CandidateMaxSec: snapshot.Window.CandidateMaxSec, LongShotStepSec: snapshot.Window.LongShotStepSec,
			MinCandidateStartGapSec: snapshot.Window.MinCandidateStartGapSec, StatementPauseSec: snapshot.Window.StatementPauseSec,
			MaxContextExpansionSec: snapshot.Window.MaxContextExpansionSec, MaxEventDurationSec: snapshot.Window.MaxEventDurationSec,
			MaxLeadSec: snapshot.Window.MaxLeadSec, MaxTrailSec: snapshot.Window.MaxTrailSec,
			MinMeanWordProbability:     snapshot.Window.MinMeanWordProbability,
			MinBoundaryWordProbability: snapshot.Window.MinBoundaryWordProbability,
			DuplicateOverlapRatio:      snapshot.Window.DuplicateOverlapRatio,
		},
		ScoringSelectionDisabled: snapshot.Quality.ScoringSelectionDisabled,
		Stream: transcript.StreamOptions{
			WindowSec: snapshot.Stream.StreamWindowSec, StepSec: snapshot.Stream.StreamStepSec,
			StableRounds: snapshot.Stream.StreamStableRounds, TimestampToleranceSec: snapshot.Stream.StreamTimestampToleranceSec,
			FinalizeDelaySec: snapshot.Stream.StreamFinalizeDelaySec,
		},
		AudioAnalysis: audio.AnalysisOptions{
			VAD: audio.VADOptions{
				NoiseFloorPercentile: snapshot.LocalAudio.VADNoiseFloorPercentile,
				EnterOffsetDB:        snapshot.LocalAudio.VADEnterOffsetDB,
				ExitOffsetDB:         snapshot.LocalAudio.VADExitOffsetDB,
				AbsoluteEnterDBFS:    snapshot.LocalAudio.VADAbsoluteEnterDBFS,
				AbsoluteExitDBFS:     snapshot.LocalAudio.VADAbsoluteExitDBFS,
				EnterFrames:          snapshot.LocalAudio.VADEnterFrames,
				ExitFrames:           snapshot.LocalAudio.VADExitFrames,
				MinSpeechDurationSec: snapshot.LocalAudio.VADMinSpeechDurationSec,
				MergeSpeechGapSec:    snapshot.LocalAudio.VADMergeSpeechGapSec,
				PauseThresholdSec:    snapshot.LocalAudio.VADPauseThresholdSec,
			},
			Pitch: audio.PitchOptions{
				MinHz: snapshot.LocalAudio.PitchMinHz, MaxHz: snapshot.LocalAudio.PitchMaxHz,
				MinRMS: snapshot.LocalAudio.PitchMinRMS, MinConfidence: snapshot.LocalAudio.PitchMinConfidence,
				MaxZeroCrossingRate: snapshot.LocalAudio.PitchMaxZeroCrossingRate,
			},
			Overlap: audio.ConservativeOverlapDetector{
				MinConsecutiveFrames: snapshot.LocalAudio.OverlapMinConsecutiveFrames,
				MinConfidence:        snapshot.LocalAudio.OverlapMinConfidence,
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
		HasOutputState: func(context.Context) (bool, error) {
			return highlightOutputState(tk, cfg.OutDir)
		},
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
// store directory before catalog creation (highlightOutputState treats it as output).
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

func highlightEpisodes(tk *store.Task) ([]domain.Episode, error) {
	return highlightEpisodesForRun(tk, false)
}

func highlightEpisodesForRun(tk *store.Task, streaming bool) ([]domain.Episode, error) {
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

func highlightOutputState(tk *store.Task, outDir string) (bool, error) {
	if tk.Done != 0 || tk.Failed != 0 {
		return true, nil
	}
	for _, path := range []string{
		filepath.Join(tk.WorkDir, "store"),
		filepath.Join(tk.WorkDir, "highlight_sources"),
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
