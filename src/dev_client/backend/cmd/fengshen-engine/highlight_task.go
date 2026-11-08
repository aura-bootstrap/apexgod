package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/highlight/analysis"
	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
	highlightepisode "fengshen-slicer/generation_server/highlight/episode"
	"fengshen-slicer/generation_server/highlight/finalize"
	highlightmedia "fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/pipeline"
	"fengshen-slicer/generation_server/highlight/plan"
	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/generation_server/highlight/transcript"
	"fengshen-slicer/generation_server/highlight/workspace"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/ffmpeg"
	localhighlight "fengshen-slicer/internal/highlight"
	"fengshen-slicer/internal/store"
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

func (s *server) runHighlightSources(ctx context.Context, cfg *config.Config, workDir, batch string, events chan<- engine.Event, sources []engine.SourceVersion, options engine.SourceOptions) error {
	if s.highlightHooks != nil && s.highlightHooks.runSources != nil {
		return s.highlightHooks.runSources(ctx, cfg, s.runner, workDir, batch, nil, nil, events, sources, options)
	}
	return engine.RunSources(ctx, cfg, s.runner, workDir, batch, nil, nil, events, sources, options)
}

func (s *server) runHighlightTask(ctx context.Context, tk *store.Task, cfg *config.Config, events chan<- engine.Event) (returnErr error) {
	defer func() {
		returnErr = errors.Join(returnErr, workspace.CleanupSourceDir(tk.WorkDir, filepath.Join(tk.WorkDir, "highlight_sources")))
	}()
	progress := engine.NewHighlightProgressEmitter(events)
	progress.Analysis(string(pipeline.StagePrepare), "高光准备", 0)
	snapshot := cfg.Highlight
	if snapshot == nil {
		return fmt.Errorf("任务 %d 缺少高光执行快照", tk.ID)
	}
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
	}
	// 注意：audio_text_stream_v1 快照走流式入口 RunStreaming；批处理链继续
	// 使用 plan.Run。
	if domain.AnalysisChain(snapshot.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
		return s.runHighlightStreaming(ctx, tk, cfg, events, progress, media, execution, episodes, dependencies, *snapshot)
	}
	result, err := plan.Run(ctx, plan.Request{
		TaskID: fmt.Sprint(tk.ID), WorkDir: tk.WorkDir, SourceFolder: tk.SrcDir, Target: tk.Target,
		Execution: execution, Episodes: episodes,
		Options: pipeline.Options{
			CandidateWorkers:        snapshot.Analysis.CandidateWorkers,
			MinHighlightScore:       snapshot.Analysis.MinHighlightScore,
			MinCompletenessScore:    snapshot.Analysis.MinCompletenessScore,
			MaxHighlightsPerEpisode: snapshot.Analysis.MaxHighlightsPerEpisode,
			Analysis:                developmentAnalysisOptions(snapshot.Analysis),
			LocalVisionAvailable:    snapshot.LocalVision.Enabled,
		},
		Dependencies: dependencies,
		HasOutputState: func(context.Context) (bool, error) {
			return highlightOutputState(tk, cfg.OutDir)
		},
	})
	if err != nil {
		return err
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
		})
	}
	if _, err := workspace.CreateSourceDir(tk.WorkDir, "highlight_sources"); err != nil {
		return err
	}
	sourceEvents := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	go func() {
		for ev := range sourceEvents {
			progress.Forward(ev, len(sources))
		}
		close(forwarded)
	}()
	options := engine.SourceOptions{
		PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
			progress.StartSourceExport(len(sources))
			if _, err := media.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); err == nil {
				progress.SourceDone(source.Seq, len(sources))
				return source, nil
			}
			if err := media.ExportClip(ctx, highlightmedia.ExportRequest{
				SourcePath: source.SourcePath, OutputPath: source.Path,
				StartSec: source.SourceStart, EndSec: source.SourceEnd,
			}); err != nil {
				return source, err
			}
			if _, err := media.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); err != nil {
				return source, err
			}
			progress.SourceDone(source.Seq, len(sources))
			return source, nil
		},
		ValidateSource: func(ctx context.Context, source engine.SourceVersion) error {
			_, err := media.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart)
			return err
		},
		ValidateOutput: func(ctx context.Context, _ engine.SourceVersion, output string) error {
			_, err := media.Probe(ctx, output)
			return err
		},
		OnOutput: func(ctx context.Context, source engine.SourceVersion, output string) error {
			return manifest.Record(ctx, source.Seq, output)
		},
	}
	runErr := s.runHighlightSources(ctx, cfg, tk.WorkDir, fmt.Sprint(tk.ID), sourceEvents, sources, options)
	close(sourceEvents)
	<-forwarded
	return runErr
}

func (s *server) runHighlightStreaming(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	events chan<- engine.Event, progress *engine.HighlightProgressEmitter,
	media highlightTaskMedia, catalogExecution catalog.Execution,
	episodes []domain.Episode, dependencies pipeline.Dependencies,
	snapshot localhighlight.Config,
) error {
	streamer := developmentStreamingTranscriber(snapshot)
	if streamer == nil {
		return fmt.Errorf("流式高光任务需要配置 whisper_stream_cli_path 和 whisper_model_path")
	}
	dependencies.StreamingTranscriberFactory = func(string) transcript.StreamingTranscriber {
		return streamer
	}
	options := pipeline.Options{
		CandidateWorkers:        snapshot.Analysis.CandidateWorkers,
		MinHighlightScore:       snapshot.Analysis.MinHighlightScore,
		MinCompletenessScore:    snapshot.Analysis.MinCompletenessScore,
		MaxHighlightsPerEpisode: snapshot.Analysis.MaxHighlightsPerEpisode,
		Analysis:                developmentAnalysisOptions(snapshot.Analysis),
		LocalVisionAvailable:    snapshot.LocalVision.Enabled,
		Stream:                  developmentStreamOptions(snapshot.Analysis),
		AudioAnalysis:           developmentAudioAnalysisOptions(snapshot.Analysis),
	}
	if _, err := workspace.CreateSourceDir(tk.WorkDir, "highlight_sources"); err != nil {
		return err
	}
	sourceEvents := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	go func() {
		for ev := range sourceEvents {
			progress.Forward(ev, 0)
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
			opts := engine.SourceOptions{
				PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
					progress.StartSourceExport(0)
					if _, verifyErr := media.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); verifyErr == nil {
						progress.SourceDone(source.Seq, 0)
						return source, nil
					}
					if exportErr := media.ExportClip(ctx, highlightmedia.ExportRequest{
						SourcePath: source.SourcePath, OutputPath: source.Path,
						StartSec: source.SourceStart, EndSec: source.SourceEnd,
					}); exportErr != nil {
						return source, exportErr
					}
					if _, verifyErr := media.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); verifyErr != nil {
						return source, verifyErr
					}
					progress.SourceDone(source.Seq, 0)
					return source, nil
				},
				ValidateSource: func(ctx context.Context, source engine.SourceVersion) error {
					_, verifyErr := media.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart)
					return verifyErr
				},
				ValidateOutput: func(ctx context.Context, _ engine.SourceVersion, output string) error {
					_, probeErr := media.Probe(ctx, output)
					return probeErr
				},
				OnOutput: func(ctx context.Context, source engine.SourceVersion, output string) error {
					return manifest.Record(ctx, source.Seq, output)
				},
			}
			queue, queueErr := engine.NewDynamicSourceQueue(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), nil, nil, sourceEvents, opts, capacity)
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
		progress.Forward(engine.Event{Type: engine.EvAllDone, Msg: "完成 0/0"}, 0)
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
	return nil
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
