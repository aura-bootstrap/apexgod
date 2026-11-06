package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/highlight/analysis"
	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
	highlightepisode "fengshen-slicer/generation_server/highlight/episode"
	"fengshen-slicer/generation_server/highlight/finalize"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/pipeline"
	"fengshen-slicer/generation_server/highlight/plan"
	"fengshen-slicer/generation_server/highlight/transcript"
	"fengshen-slicer/generation_server/highlight/workspace"
	"fengshen-slicer/generation_server/highlightapi"
	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/store"
)

const highlightURLEnv = "FENGSHEN_HIGHLIGHT_API_URL"

type highlightTaskMedia interface {
	media.Client
	Probe(context.Context, string) (media.Info, error)
	VerifySource(context.Context, string, float64) (media.Info, error)
}

type highlightRunSourcesFunc func(context.Context, *config.Config, *ffmpeg.Runner, string, string, engine.Verifier, json.RawMessage, chan<- engine.Event, []engine.SourceVersion, engine.SourceOptions) error

func (s *server) highlightMedia(ffmpegPath, ffprobePath string, sceneThreshold float64) highlightTaskMedia {
	if s.highlightMediaFactory != nil {
		return s.highlightMediaFactory(ffmpegPath, ffprobePath, sceneThreshold)
	}
	client := media.NewClient(ffmpegPath, ffprobePath, media.ExecRunner{})
	client.SceneThreshold = sceneThreshold
	return client
}

func (s *server) highlightTranscriber(local config.HighlightLocalCfg, ffmpegPath, workDir string) transcript.Transcriber {
	if s.highlightTranscriberFactory != nil {
		return s.highlightTranscriberFactory(local, ffmpegPath, workDir)
	}
	return userTranscriber(local, ffmpegPath, workDir)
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
	execution, err := config.HighlightExecutionFromTask(tk.ParamsJSON)
	if err != nil {
		return fmt.Errorf("任务 %d 高光执行快照损坏: %w", tk.ID, err)
	}
	client, err := highlightapi.NewClient(strings.TrimSpace(os.Getenv(highlightURLEnv)))
	if err != nil {
		return err
	}
	if parsed, parseErr := url.Parse(client.BaseURL); parseErr == nil && cardkey.IsTestRuntime() {
		host := parsed.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			client.AllowInsecure = true
		}
	}
	baseTaskInfo := map[string]any{}
	if err := json.Unmarshal(taskInfo, &baseTaskInfo); err != nil || baseTaskInfo == nil {
		return fmt.Errorf("高光授权 task_info 无效")
	}
	baseTaskInfo["task_id"] = fmt.Sprint(tk.ID)
	envelopeFor := func(ctx context.Context, requestID string) (json.RawMessage, error) {
		info := make(map[string]any, len(baseTaskInfo)+1)
		for key, value := range baseTaskInfo {
			info[key] = value
		}
		if requestID != "" {
			info["request_id"] = requestID
		}
		encoded, err := json.Marshal(info)
		if err != nil {
			return nil, err
		}
		return s.guard.HighlightEnvelope(ctx, encoded)
	}
	if execution == nil {
		resolved, err := client.Resolve(ctx, fmt.Sprint(tk.ID), appVersion, nil, func(ctx context.Context) (json.RawMessage, error) {
			return envelopeFor(ctx, "")
		})
		if err != nil {
			return fmt.Errorf("高光配置解析失败: %s", highlightErrorMessage(err))
		}
		public, err := publicHighlightConfig(resolved.Config)
		if err != nil {
			return err
		}
		ref := config.HighlightConfigRef(resolved.ConfigRef)
		updated, err := config.WithHighlightExecution(tk.ParamsJSON, public, ref)
		if err != nil {
			return err
		}
		if err := s.taskDB.UpdateParamsJSON(tk.ID, updated); err != nil {
			return err
		}
		tk.ParamsJSON = updated
		execution, err = config.HighlightExecutionFromTask(updated)
		if err != nil || execution == nil {
			return fmt.Errorf("高光执行快照落库后不可读")
		}
	}
	remoteRef := highlightapi.ConfigRef(execution.ConfigRef)
	scorer := &highlightapi.RemoteScorer{
		Client: client, TaskID: fmt.Sprint(tk.ID), ClientVersion: appVersion, ConfigRef: remoteRef,
		RequestEnvelopeFactory: envelopeFor,
	}
	ffmpegPath, ffprobePath, source := s.runner.Snapshot()
	if source == "" {
		return fmt.Errorf("ffmpeg 尚未就绪")
	}
	mediaClient := s.highlightMedia(ffmpegPath, ffprobePath, execution.Local.SceneThreshold)
	episodes, err := userHighlightEpisodes(tk)
	if err != nil {
		return err
	}
	catalogRef := catalog.ConfigRef(remoteRef)
	dependencies := pipeline.Dependencies{
		Scorer: scorer, VisionEnabled: execution.Scoring.VisionEnabled, Media: mediaClient,
		TranscriberFactory: func(workDir string) transcript.Transcriber {
			return s.highlightTranscriber(execution.Local, ffmpegPath, workDir)
		},
		StageProgress: func(stage pipeline.Stage, message string, percent int) {
			progress.Analysis(string(stage), message, percent)
		},
	}
	catalogStore := catalog.NewStore(tk.WorkDir)
	_, catalogBeforeErr := os.Lstat(catalogStore.Path)
	catalogExisted := catalogBeforeErr == nil
	result, err := plan.Run(ctx, plan.Request{
		TaskID: fmt.Sprint(tk.ID), WorkDir: tk.WorkDir, SourceFolder: tk.SrcDir, Target: tk.Target,
		Execution: catalog.Execution{ServerConfigRef: &catalogRef}, Episodes: episodes,
		Options: pipeline.Options{
			CandidateWorkers:        execution.Analysis.CandidateWorkers,
			MinHighlightScore:       execution.Analysis.MinHighlightScore,
			MinCompletenessScore:    execution.Analysis.MinCompletenessScore,
			MaxHighlightsPerEpisode: execution.Analysis.MaxHighlightsPerEpisode,
			Analysis:                userAnalysisOptions(execution.Analysis),
		},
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
	runSources := s.highlightRunSources
	if runSources == nil {
		runSources = engine.RunSources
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
			if _, err := mediaClient.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); err == nil {
				progress.SourceDone(source.Seq, len(sources))
				return source, nil
			}
			if err := mediaClient.ExportClip(ctx, media.ExportRequest{
				SourcePath: source.SourcePath, OutputPath: source.Path,
				StartSec: source.SourceStart, EndSec: source.SourceEnd,
			}); err != nil {
				return source, err
			}
			if _, err := mediaClient.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); err != nil {
				return source, err
			}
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
	runErr := runSources(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, sources, options)
	close(sourceEvents)
	<-forwarded
	return runErr
}

func userAnalysisOptions(c config.HighlightAnalysisCfg) analysis.Options {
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

func publicHighlightConfig(public highlightapi.PublicConfig) (config.HighlightCfg, error) {
	encoded, err := json.Marshal(public)
	if err != nil {
		return config.HighlightCfg{}, err
	}
	var analysis config.HighlightAnalysisCfg
	if err := json.Unmarshal(encoded, &analysis); err != nil {
		return config.HighlightCfg{}, err
	}
	var scoring config.HighlightScoringCfg
	if err := json.Unmarshal(encoded, &scoring); err != nil {
		return config.HighlightCfg{}, err
	}
	return config.HighlightCfg{Analysis: analysis, Scoring: scoring}, nil
}

func userTranscriber(local config.HighlightLocalCfg, ffmpegPath, workDir string) transcript.Transcriber {
	service := &transcript.Service{}
	if local.SubtitleEnabled {
		service.Sidecar = transcript.LoadSidecar
	}
	if local.TranscriptCacheDir != "" {
		service.Cache = &transcript.PersistentCache{Directory: local.TranscriptCacheDir}
	}
	if local.WhisperCLIPath != "" || local.WhisperModelPath != "" {
		service.Backend = &transcript.WhisperCPP{
			CLIPath: local.WhisperCLIPath, ModelPath: local.WhisperModelPath,
			FFmpegPath: ffmpegPath, WorkDir: filepath.Join(workDir, "whisper"),
			Threads: local.WhisperThreads, VAD: local.VADModelPath != "",
			VADModelPath: local.VADModelPath, Runner: media.ExecRunner{},
		}
	}
	return service
}

func userHighlightEpisodes(tk *store.Task) ([]domain.Episode, error) {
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

func userHighlightOutputState(tk *store.Task, outDir string) (bool, error) {
	if tk.Done != 0 || tk.Failed != 0 {
		return true, nil
	}
	for _, path := range []string{
		filepath.Join(tk.WorkDir, "store"), filepath.Join(tk.WorkDir, "highlight_sources"),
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
