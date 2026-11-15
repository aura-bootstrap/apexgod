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

	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/internal/user/timbre"
	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	highlightepisode "fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/plan"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/highlightapi"
)

const highlightURLEnv = "FENGSHEN_HIGHLIGHT_API_URL"

type highlightTaskMedia interface {
	media.Client
	Probe(context.Context, string) (media.Info, error)
	VerifySource(context.Context, string, float64) (media.Info, error)
}

type highlightRunSourcesFunc func(context.Context, *config.Config, *ffmpeg.Runner, string, string, engine.Verifier, json.RawMessage, chan<- engine.Event, []engine.SourceVersion, engine.SourceOptions) error

type highlightRequestEnvelopeFactory func(context.Context, string) (json.RawMessage, error)
type highlightScorerFactoryFunc func(context.Context, string, config.HighlightExecutionSnapshot, *highlightapi.Client, highlightRequestEnvelopeFactory) (scoring.Scorer, error)

func newHighlightAPIClient() (*highlightapi.Client, error) {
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

// newHighlightScorer is the sole user-client scoring route factory. New local
// snapshots never receive a Highlight API client; direct provider routing is not
// representable in this client and is rejected before any secret or model call.
func (s *server) newHighlightScorer(ctx context.Context, taskID string, snapshot config.HighlightExecutionSnapshot, client *highlightapi.Client, envelopeFor highlightRequestEnvelopeFactory) (scoring.Scorer, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if s.highlightScorerFactory != nil {
		return s.highlightScorerFactory(ctx, taskID, snapshot, client, envelopeFor)
	}
	if config.IsLegacyHighlightExecution(snapshot) {
		if client == nil {
			return nil, fmt.Errorf("legacy 高光续跑缺少 Highlight API 客户端")
		}
		return &highlightapi.RemoteScorer{
			Client: client, TaskID: taskID, ClientVersion: appVersion,
			ConfigRef: highlightapi.ConfigRef(snapshot.ConfigRef), RequestEnvelopeFactory: envelopeFor,
		}, nil
	}
	if err := domain.ValidateExecutionRoute(domain.ExecutionClientUser, domain.ModelExecution(snapshot.ModelExecution), domain.ScoreRoute(snapshot.ScoreRoute)); err != nil {
		return nil, err
	}
	switch domain.ScoreRoute(snapshot.ScoreRoute) {
	case domain.ScoreRouteLoopback:
		plaintext, err := s.highlightManager().ResolveSecret(ctx, snapshot.ModelConfig())
		if err != nil {
			return nil, err
		}
		defer clear(plaintext)
		return scoring.NewService(scoring.Config{
			Provider: snapshot.Scoring.Provider, BaseURL: snapshot.Scoring.BaseURL,
			APIKey: string(plaintext), Model: snapshot.Scoring.Model,
			TimeoutSec: snapshot.Scoring.TimeoutSec, VisionEnabled: snapshot.Scoring.VisionEnabled,
		})
	case domain.ScoreRouteHighlightAPI:
		if client == nil {
			return nil, fmt.Errorf("云端高光任务缺少 Highlight API 客户端")
		}
		return &highlightapi.RemoteScorer{
			Client: client, TaskID: taskID, ClientVersion: appVersion,
			ConfigRef: highlightapi.ConfigRef(snapshot.ConfigRef), RequestEnvelopeFactory: envelopeFor,
		}, nil
	default:
		return nil, fmt.Errorf("用户版禁止 direct 高光评分路由")
	}
}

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
	if centerExecution != nil {
		return s.runCenterHighlightTask(ctx, tk, cfg, vf, taskInfo, events, progress, *centerExecution)
	}
	execution, err := config.HighlightExecutionFromTask(tk.ParamsJSON)
	if err != nil {
		return fmt.Errorf("任务 %d 高光执行快照损坏: %w", tk.ID, err)
	}
	persistExecution := func(updated string) (*config.HighlightExecutionSnapshot, error) {
		if err := s.taskDB.UpdateParamsJSON(tk.ID, updated); err != nil {
			return nil, err
		}
		tk.ParamsJSON = updated
		frozen, err := config.HighlightExecutionFromTask(updated)
		if err != nil || frozen == nil {
			return nil, fmt.Errorf("高光执行快照落库后不可读")
		}
		return frozen, nil
	}
	baseTaskInfo := map[string]any{}
	if err := json.Unmarshal(taskInfo, &baseTaskInfo); err != nil || baseTaskInfo == nil {
		return fmt.Errorf("高光授权 task_info 无效")
	}
	baseTaskInfo["task_id"] = fmt.Sprint(tk.ID)
	// Local first-run execution freezes identity and credentials from the saved
	// archive, but analysis tunables come from the server/code base plus the
	// config.json override — the archive is no longer a tuning source.
	var current config.HighlightConfig
	if execution == nil {
		current, err = s.highlightManager().Snapshot(ctx)
		if err != nil {
			return err
		}
		baseInfo, err := json.Marshal(baseTaskInfo)
		if err != nil {
			return err
		}
		if current.ModelExecution == string(domain.ModelExecutionLocal) {
			current.Analysis = s.highlightAnalysisBase(ctx, fmt.Sprint(tk.ID), baseInfo)
			current = s.applyLocalHighlightOverlay(current)
			updated, err := config.WithLocalHighlightExecution(tk.ParamsJSON, current)
			if err != nil {
				return err
			}
			execution, err = persistExecution(updated)
			if err != nil {
				return err
			}
		}
	}
	var client *highlightapi.Client
	if execution == nil || config.IsLegacyHighlightExecution(*execution) || execution.ScoreRoute == string(domain.ScoreRouteHighlightAPI) {
		client, err = newHighlightAPIClient()
		if err != nil {
			return err
		}
	}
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
		public = s.applyLocalHighlightOverlay(public)
		ref := config.HighlightConfigRef(resolved.ConfigRef)
		updated, err := config.WithCloudHighlightExecution(tk.ParamsJSON, public, current.Local, ref)
		if err != nil {
			return err
		}
		execution, err = persistExecution(updated)
		if err != nil {
			return err
		}
	}
	scorer, err := s.newHighlightScorer(ctx, fmt.Sprint(tk.ID), *execution, client, envelopeFor)
	if err != nil {
		return err
	}
	var localVision *scoring.LocalVisionClient
	if execution.LocalVision.Enabled {
		plaintext, err := s.highlightManager().ResolveLocalVisionSecret(ctx, execution.ModelConfig())
		if err != nil {
			return err
		}
		localVision, err = scoring.NewLocalVisionClient(scoring.LocalVisionConfig{
			BaseURL: execution.LocalVision.BaseURL, APIKey: string(plaintext),
			Model: execution.LocalVision.Model, TimeoutSec: execution.LocalVision.TimeoutSec,
		})
		clear(plaintext)
		if err != nil {
			return err
		}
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
	catalogExecution := userHighlightCatalogExecution(*execution)
	audioPreparer, audioAnalyzer := s.highlightAudio(ffmpegPath, ffprobePath, domain.AnalysisChain(execution.AnalysisChain))
	dependencies := pipeline.Dependencies{
		Scorer: scorer, VisionEnabled: execution.Scoring.VisionEnabled, Media: mediaClient,
		LocalVision: localVision, AudioPreparer: audioPreparer, AudioAnalyzer: audioAnalyzer,
		TranscriberFactory: func(workDir string) transcript.Transcriber {
			return s.highlightTranscriber(execution.Local, ffmpegPath, workDir)
		},
		StageProgress: func(stage pipeline.Stage, message string, percent int) {
			progress.Analysis(string(stage), message, percent)
		},
		Log: func(message string) {
			events <- engine.Event{Type: engine.EvLog, Msg: message}
		},
	}
	return s.runPreparedHighlight(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, *execution, nil, nil, nil)
}

func (s *server) runPreparedHighlight(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, execution config.HighlightExecutionSnapshot,
	center *config.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	catalogStore := catalog.NewStore(tk.WorkDir)
	_, catalogBeforeErr := os.Lstat(catalogStore.Path)
	catalogExisted := catalogBeforeErr == nil

	if domain.AnalysisChain(execution.AnalysisChain) == domain.AnalysisChainAudioTextStreamV1 {
		return s.runHighlightStreaming(ctx, tk, cfg, vf, taskInfo, events, progress, mediaClient, catalogExecution, episodes, dependencies, execution, center, models, cleanupGuard)
	}

	analysisOptions := pipeline.Options{
		CandidateWorkers:         execution.Analysis.CandidateWorkers,
		MinHighlightScore:        execution.Analysis.MinHighlightScore,
		MinCompletenessScore:     execution.Analysis.MinCompletenessScore,
		MinHighlightsPerEpisode:  execution.Analysis.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode:  execution.Analysis.MaxHighlightsPerEpisode,
		LocalVisionAvailable:     execution.LocalVision.Enabled,
		Analysis:                 userAnalysisOptions(execution.Analysis),
		ScoringSelectionDisabled: execution.Analysis.ScoringSelectionDisabled,
	}
	if center != nil {
		applyCenterPipelineOptions(&analysisOptions, *center)
	}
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
	runSources := s.highlightRunSources
	if runSources == nil {
		runSources = engine.RunSources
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
	runErr := runSources(ctx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), vf, taskInfo, sourceEvents, sources, options)
	close(sourceEvents)
	<-forwarded
	if center != nil {
		return finishCenterHighlight(tk, cfg.OutDir, progress, events, runErr)
	}
	return runErr
}

func (s *server) runHighlightStreaming(
	ctx context.Context, tk *store.Task, cfg *config.Config,
	vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event,
	progress *engine.HighlightProgressEmitter, mediaClient highlightTaskMedia,
	catalogExecution catalog.Execution, episodes []domain.Episode,
	dependencies pipeline.Dependencies, execution config.HighlightExecutionSnapshot,
	center *config.FrozenCenterExecution, models timbre.Models, cleanupGuard func() error,
) error {
	if center == nil {
		streamer := userStreamingTranscriber(execution.Local)
		if streamer == nil {
			return fmt.Errorf("流式高光任务需要配置 whisper_stream_cli_path 和 whisper_model_path")
		}
		dependencies.StreamingTranscriberFactory = func(string) transcript.StreamingTranscriber {
			return streamer
		}
	}
	options := pipeline.Options{
		CandidateWorkers:         execution.Analysis.CandidateWorkers,
		MinHighlightScore:        execution.Analysis.MinHighlightScore,
		MinCompletenessScore:     execution.Analysis.MinCompletenessScore,
		MinHighlightsPerEpisode:  execution.Analysis.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode:  execution.Analysis.MaxHighlightsPerEpisode,
		LocalVisionAvailable:     execution.LocalVision.Enabled,
		Analysis:                 userAnalysisOptions(execution.Analysis),
		ScoringSelectionDisabled: execution.Analysis.ScoringSelectionDisabled,
		Stream:                   userStreamOptions(execution.Analysis),
		AudioAnalysis:            userAudioAnalysisOptions(execution.Analysis),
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
		HasOutputState: func(context.Context) (bool, error) { return userHighlightOutputState(tk, cfg.OutDir) },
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
	if err := s.taskDB.SetPlannedTotal(tk.ID, result.SelectedCount); err != nil {
		return err
	}
	s.mu.Lock()
	if run := s.runs[tk.ID]; run != nil {
		run.total = result.SelectedCount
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

func userHighlightCatalogExecution(snapshot config.HighlightExecutionSnapshot) catalog.Execution {
	execution := catalog.Execution{
		AnalysisChain: domain.AnalysisChain(snapshot.AnalysisChain), AudioFeatureSchema: snapshot.AudioFeatureSchema,
		PromptVersion: snapshot.PromptVersion, ModelExecution: domain.ModelExecution(snapshot.ModelExecution),
		ScoreRoute: domain.ScoreRoute(snapshot.ScoreRoute), LocalConfigVersion: snapshot.LocalConfigVersion,
		LocalConfigSHA256: snapshot.LocalConfigSHA256,
	}
	if snapshot.ModelExecution == string(domain.ModelExecutionLocal) {
		execution.SecretRevision = snapshot.ConfigRef.SecretRevision
		if snapshot.LocalVision.Enabled {
			execution.LocalVision = &catalog.LocalVisionExecution{
				ConfigVersion: snapshot.LocalConfigVersion, ConfigSHA256: snapshot.LocalVision.PublicSHA256(),
				Model: snapshot.LocalVision.Model, BaseURL: snapshot.LocalVision.BaseURL,
				SecretRevision: snapshot.LocalVision.SecretRevision,
			}
		}
	} else {
		ref := catalog.ConfigRef(snapshot.ConfigRef)
		execution.ServerConfigRef = &ref
	}
	return execution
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

// userStreamOptions 将冻结快照中的流式窗口参数投影为
// transcript.StreamOptions。任务 10/11 的流式编排入口消费该投影；批处理
// 入口有意不读取这些字段。
func userStreamOptions(c config.HighlightAnalysisCfg) transcript.StreamOptions {
	return transcript.StreamOptions{
		WindowSec: c.StreamWindowSec, StepSec: c.StreamStepSec,
		StableRounds: c.StreamStableRounds, TimestampToleranceSec: c.StreamTimestampToleranceSec,
		FinalizeDelaySec: c.StreamFinalizeDelaySec,
	}
}

// userAudioAnalysisOptions 将快照中的 VAD、音高与重叠说话参数投影为
// audio.AnalysisOptions，供任务 10/11 在流式链上使用
// ConfigurableAnalyzer.AnalyzeWithOptions；audio_text_v1 继续使用默认
// Analyze 行为，不读取该投影。
func userAudioAnalysisOptions(c config.HighlightAnalysisCfg) audio.AnalysisOptions {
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

// userStreamingTranscriber 用任务快照冻结的本机路径构造固定流式后端
// （whisper_stream_cli_path 仅服务于 audio_text_stream_v1；批处理转写继续
// 使用 whisper_cli_path）。StreamingWhisperCPP.Identity() 提供检查点恢复
// 校验所需的流式后端与模型身份。任务 10/11 的流式编排入口负责实例化并
// 消费该后端；当前批处理链路不引用它。
func userStreamingTranscriber(local config.HighlightLocalCfg) *transcript.StreamingWhisperCPP {
	if local.WhisperStreamCLIPath == "" || local.WhisperModelPath == "" {
		return nil
	}
	return &transcript.StreamingWhisperCPP{
		CLIPath: local.WhisperStreamCLIPath, ModelPath: local.WhisperModelPath,
		Threads: local.WhisperThreads, VAD: local.VADModelPath != "",
		VADModelPath: local.VADModelPath,
	}
}

func publicHighlightConfig(public highlightapi.PublicConfig) (config.HighlightConfig, error) {
	encoded, err := json.Marshal(public)
	if err != nil {
		return config.HighlightConfig{}, err
	}
	var analysis config.HighlightAnalysisCfg
	if err := json.Unmarshal(encoded, &analysis); err != nil {
		return config.HighlightConfig{}, err
	}
	var scoringConfig config.HighlightScoringCfg
	if err := json.Unmarshal(encoded, &scoringConfig); err != nil {
		return config.HighlightConfig{}, err
	}
	promptVersion := ""
	if domain.IsAudioTextAnalysis(domain.AnalysisChain(public.AnalysisChain)) {
		promptVersion = domain.AudioTextPromptV1
	}
	return config.HighlightConfig{
		Analysis: analysis, Scoring: scoringConfig,
		AnalysisChain: public.AnalysisChain, AudioFeatureSchema: public.AudioFeatureSchema,
		PromptVersion: promptVersion, ModelExecution: string(domain.ModelExecutionCloud),
		ScoreRoute: string(domain.ScoreRouteHighlightAPI),
	}, nil
}

// highlightAnalysisBase 取高光调参项的唯一 base：服务器下发优先，离线或解析失败
// 回落代码默认流式档。档案不再作为调参源；执行身份与 scoring 由渠道代码常量决定。
// 服务器若仍下发批处理档分析值，只取其共享调参项并补齐流式指标。
func (s *server) highlightAnalysisBase(ctx context.Context, taskID string, info json.RawMessage) config.HighlightAnalysisCfg {
	base := config.DefaultHighlightConfig().Analysis
	if s.guard == nil {
		return base
	}
	client, err := newHighlightAPIClient()
	if err != nil {
		return base
	}
	resolved, err := client.Resolve(ctx, taskID, appVersion, nil, func(ctx context.Context) (json.RawMessage, error) {
		return s.guard.HighlightEnvelope(ctx, info)
	})
	if err != nil {
		return base
	}
	public, err := publicHighlightConfig(resolved.Config)
	if err != nil {
		return base
	}
	if domain.AnalysisChain(public.AnalysisChain) != domain.AnalysisChainAudioTextStreamV1 {
		return config.DefaultHighlightStreamAnalysis(public.Analysis)
	}
	return public.Analysis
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
