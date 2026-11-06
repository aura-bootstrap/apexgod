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
	scorer, err := scoring.NewService(scoring.Config{
		Provider: snapshot.Scoring.Provider, BaseURL: snapshot.Scoring.BaseURL,
		APIKey: string(plaintext), Model: snapshot.Scoring.Model,
		TimeoutSec: snapshot.Scoring.TimeoutSec, VisionEnabled: snapshot.Scoring.VisionEnabled,
	})
	clear(plaintext)
	if err != nil {
		return err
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
	}
	dependencies := pipeline.Dependencies{
		Scorer: scorer, VisionEnabled: snapshot.Scoring.VisionEnabled, Media: media,
		TranscriberFactory: func(workDir string) transcript.Transcriber {
			return s.highlightTranscriber(*snapshot, ffmpegPath, workDir)
		},
		StageProgress: func(stage pipeline.Stage, message string, percent int) {
			progress.Analysis(string(stage), message, percent)
		},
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
