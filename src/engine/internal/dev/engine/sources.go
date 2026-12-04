package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/internal/dev/autoconc"
	"fengshen-slicer/engine/internal/dev/compose"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/master"
	"fengshen-slicer/engine/internal/dev/timbre"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/shared/sysinfo"
)

// SourceVersion 把一个传统版本固定映射到独立母版及其高光来源。
// SourcePath/SourceStart/SourceEnd 用于目录与清单；高光队列不再对它们做传统二次裁剪。
type SourceVersion struct {
	Seq            int
	HighlightID    string
	Path           string
	Duration       float64
	SourcePath     string
	SourceStart    float64
	SourceEnd      float64
	SourceCut      *domain.SourceCutEvidence
	SourceIdentity string // Shared size:mtime version, not a content hash.
	// SubtitleTranscript is an immutable snapshot of this episode's real analysis
	// product. SourceCues use the exported raw clip's local timeline.
	SubtitleTranscript *domain.Transcript
	SourceCues         []subtitlecue.Cue
	// CandidateFallback marks an unscored guarantee clip exempt from center cut evidence.
	CandidateFallback bool
}

// SourceFailureStage 标识被隔离在单个 SourceVersion 内的失败阶段。
type SourceFailureStage string

const (
	SourceStagePrepare  SourceFailureStage = "prepare"
	SourceStageValidate SourceFailureStage = "validate"
	SourceStageReserve  SourceFailureStage = "reserve"
	SourceStageCompose  SourceFailureStage = "compose"
	SourceStageOutput   SourceFailureStage = "output"
	SourceStageSave     SourceFailureStage = "save"
)

// SourceOptions 是多母版执行的可选扩展点。
// PrepareSource 可重导出 raw 并返回修正后的来源；ValidateSource 用于高光母版附加媒体复查。
// ValidateOutput 通过后才调用 OnOutput；OnOutput 应原子保存实际成片路径，例如更新高光清单。
// OnOutput/OnFailure 可能由不同版本 worker 并发调用，实现须自行同步。
type SourceOptions struct {
	RequireCenterModels bool
	TimbreModels        timbre.Models
	BeforeSourceCleanup func() error
	// GPUContentionAware 标记本队列与高光选片(llama/whisper GPU)并发争用显卡:
	// 启用 VRAM 硬护栏(封顶 NVENC 会话)与 OpenCL 色彩 SM 退避。仅流式高光出片队列置 true;
	// 传统/非流式任务保持 false,出片行为逐字不变。
	GPUContentionAware bool
	Subtitles          SubtitleOptions
	subtitleProcessor  *subtitleproc.Processor

	PrepareConfig  func(*config.Config) *config.Config
	PrepareSource  func(context.Context, SourceVersion) (SourceVersion, error)
	ValidateSource func(context.Context, SourceVersion) error
	ValidateOutput func(context.Context, SourceVersion, string) error
	OnOutput       func(context.Context, SourceVersion, string) error
	OnFailure      func(context.Context, SourceVersion, SourceFailureStage, error)
}

type sourceVersionStore interface {
	Pending(int) []int
	ReserveWithScan(int, float64, *config.Config, []dedup.ShotBoundary, []dedup.BadInterval, func(string, ...any)) (*dedup.Params, error)
	MarkDone(int) error
	MarkSkipped(int) error
}

type sourceVersionOperations struct {
	validateMaster   func(context.Context, *ffmpeg.Runner, string, float64) error
	probeDuration    func(context.Context, *ffmpeg.Runner, string) (float64, error)
	analyze          func(context.Context, *ffmpeg.Runner, string, float64, master.BadDetect) (*master.Analysis, error)
	composeVersion   func(context.Context, *ffmpeg.Runner, *dedup.Params, int, string, string, *config.Config, string, string, func(string), func(string), func(float64)) (string, error)
	composeSubtitles func(context.Context, *ffmpeg.Runner, *dedup.Params, int, string, string, *config.Config, string, string, func(string), func(string), func(float64), *subtitleproc.Processor, []subtitlecue.Cue) (string, error)
}

func defaultSourceVersionOperations() sourceVersionOperations {
	return sourceVersionOperations{
		validateMaster: master.ValidateExternal,
		probeDuration: func(ctx context.Context, r *ffmpeg.Runner, path string) (float64, error) {
			return r.ProbeDuration(ctx, path)
		},
		analyze:        master.Analyze,
		composeVersion: compose.Version,
		composeSubtitles: func(ctx context.Context, r *ffmpeg.Runner, p *dedup.Params, seq int, prefix, batch string, cfg *config.Config, masterPath, workDir string, onLog, onPhase func(string), onProgress func(float64), processor *subtitleproc.Processor, sourceCues []subtitlecue.Cue) (string, error) {
			return compose.VersionWithSubtitles(ctx, r, p, seq, prefix, batch, cfg, masterPath, workDir, onLog, onPhase, onProgress, processor, sourceCues)
		},
	}
}

// RunSources 按 sources 的实际数量建立传统版本队列，每个 seq 只生成一个版本。
// 它跳过整剧扫描/拼接/重叠检测和传统剪辑，保留来源区间、母版校验、参数预约、
// compose.Version 独立后处理、Done/Skipped 续跑和授权闸门。
// 空 sources 是合法的零产出；普通单母版 N 版本仍由原 Run 入口执行。
func RunSources(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, sources []SourceVersion, opts SourceOptions) error {
	return runSources(ctx, cfg, r, workDir, batch, vf, taskInfo, events, sources, opts)
}

func runFixedSourcesWithCleanup(workDir string, beforeCleanup func() error, events chan<- Event, run func() (string, error)) error {
	var completion string
	err := withTraditionalSourceCleanup(workDir, beforeCleanup, func() error {
		var err error
		completion, err = run()
		return err
	})
	if err == nil {
		emit(events, Event{Type: EvAllDone, Msg: completion})
	}
	return err
}

func withTraditionalSourceCleanup(workDir string, beforeCleanup func() error, run func() error) (returnErr error) {
	defer func() {
		if beforeCleanup != nil {
			if err := beforeCleanup(); err != nil {
				returnErr = errors.Join(returnErr, err)
				return
			}
		}
		returnErr = errors.Join(returnErr, workspace.CleanupTraditionalSourceDirs(workDir))
	}()
	return run()
}

func runSources(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, sources []SourceVersion, opts SourceOptions) error {
	return runFixedSourcesWithCleanup(workDir, opts.BeforeSourceCleanup, events, func() (string, error) {
		run, err := prepareSourceRun(ctx, cfg, r, workDir, vf, taskInfo, events, len(sources), opts)
		if err != nil {
			return "", err
		}
		defer run.cleanup()
		opts.subtitleProcessor = run.subtitleProcessor
		return runSourceVersionQueue(run.ctx, run.cfg, r, workDir, batch, vf, events, sources, opts, run.store, defaultSourceVersionOperations())
	})
}

type preparedSourceRun struct {
	ctx               context.Context
	cfg               *config.Config
	store             *dedup.Store
	subtitleProcessor *subtitleproc.Processor
	cleanup           func()
}

// prepareSourceRun performs the same one-time setup for fixed and dynamic source
// queues. target is only descriptive: a dynamic queue does not know its total.
func prepareSourceRun(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, target any, opts SourceOptions) (run preparedSourceRun, returnErr error) {
	run.cleanup = func() {}
	defer func() {
		if returnErr != nil {
			run.cleanup()
		}
	}()
	if vf != nil {
		core, ver, err := vf.Fetch(ctx, taskInfo)
		if err != nil {
			emit(events, Event{Type: EvError, Msg: "授权校验失败(参数下发): " + err.Error()})
			return run, err
		}
		logDbg(events, "参数包已下发(param_version=%d)", ver)
		merged := config.MergeCore(cfg, core)
		cfg = merged
		*core = config.CoreProfile{}
		run.cleanup = func() {
			merged.ZeroizeCore()
			if cfg != merged {
				cfg.ZeroizeCore()
			}
		}
	}
	if opts.PrepareConfig != nil {
		cfg = opts.PrepareConfig(cfg)
	}
	if errs := cfg.ValidateForHighlight(); len(errs) > 0 {
		msg := "运行配置校验失败: " + errs[0].Field + " " + errs[0].Msg
		err := fmt.Errorf("%s", msg)
		emit(events, Event{Type: EvError, Msg: msg})
		return run, err
	}
	run.subtitleProcessor, returnErr = opts.Subtitles.resolve(cfg, r, workDir)
	if returnErr != nil {
		emit(events, Event{Type: EvError, Msg: "字幕处理初始化失败: " + returnErr.Error()})
		return run, returnErr
	}
	// 与普通 Run 相同，先固化本机自动并发/自动编码结果，再把同一快照传给每个来源。
	autoConc := cfg.Concurrency.AutomaticConcurrency.Enabled
	autoEnc := cfg.Encoding.AutomaticEncoding.Enabled
	if autoConc || autoEnc {
		h := sysinfo.Collect(ctx)
		h.Encoder = encoderTier(r, cfg.Encoding.Encoder.Codec)
		if h.Encoder == "" {
			r.ResolveEncode(ctx, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset)
			h.Encoder = encoderTier(r, cfg.Encoding.Encoder.Codec)
		}
		h.OpenCL = r.ProbeOpenCL(ctx)
		if h.Encoder == autoconc.EncoderNVENC {
			h.NVENCSessions = r.ProbeEncodeSessions(ctx, r.ActualCodec(cfg.Encoding.Encoder.Codec), nvencSessionProbeMax, nil)
		}
		c := *cfg
		conc, plan := autoconc.Assign(h, cfg.Overlay.TopBand.Enabled || cfg.Overlay.BottomBand.Enabled)
		if autoConc {
			c.Concurrency = conc
			c.Concurrency.AutomaticConcurrency.Enabled = true
		}
		if autoEnc && plan.Codec != "" {
			c.Encoding.Encoder.Codec = plan.Codec
			c.Encoding.Encoder.Preset = plan.Preset
		}
		if autoEnc {
			c.Encoding.GPUColorPipeline.Enabled = plan.GPUChain
		}
		c.Encoding.Encoder.TimeoutSec = autoconc.TimeoutForWorkers(c.Concurrency.TaskScheduling.VersionsPerTask)
		cfg = &c
		logEv(events, "自动指派硬件: CPU=%s %.0f%%(中位 %.0f%%) GPU=%s %.0f%% 剩余内存=%dMB 编码器=%s 自动并发=%v 自动编码=%v",
			h.CPUModel, h.CPUUsage, h.CPUUsageAvg, h.GPUModel, h.GPUUsage, h.MemFreeMB,
			encoderLabel(h.Encoder), autoConc, autoEnc)
	}
	if cfg.Encoding.GPUColorPipeline.Enabled && !r.ProbeOpenCL(ctx) {
		logWarn(events, "GPU 色彩流水线已开启但 OpenCL 不可用,本次回退 CPU 滤镜链")
		c := *cfg
		c.Encoding.GPUColorPipeline.Enabled = false
		cfg = &c
	}
	logConcurrency(events, autoConc, cfg.Concurrency)
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{
		Decoder:       cfg.Concurrency.FFmpegThreads.DecoderThreads,
		Filter:        cfg.Concurrency.FFmpegThreads.FilterThreads,
		FilterComplex: cfg.Concurrency.FFmpegThreads.ComplexFilterThreads,
		Encoder:       cfg.Concurrency.FFmpegThreads.EncoderThreads,
	})
	var finishingErr error
	ctx, finishingErr = compose.PrepareFinishing(ctx, cfg)
	if finishingErr != nil {
		emit(events, Event{Type: EvError, Msg: finishingErr.Error()})
		return run, finishingErr
	}
	logEv(events, "项目=%s 任务并发=%d 版本并发=%d 目标=%v", cfg.Project,
		cfg.Concurrency.TaskScheduling.WorkerCount, cfg.Concurrency.TaskScheduling.VersionsPerTask, target)
	logEv(events, "输出目录: %s (相对路径按素材目录为根)", cfg.OutDir)
	emit(events, Event{Type: EvStage, Msg: "高光母版"})
	emit(events, Event{Type: EvStage, Msg: "出片准备"})
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "去重库打开失败: " + err.Error()})
		return run, err
	}
	run.ctx, run.cfg, run.store = ctx, cfg, st
	return run, nil
}

type preparedSourceVersion struct {
	source SourceVersion
	cfg    *config.Config
}

func prepareSourceVersion(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir string, source SourceVersion, opts SourceOptions, ops sourceVersionOperations, events chan<- Event) (preparedSourceVersion, SourceFailureStage, error) {
	prepared := preparedSourceVersion{source: source}
	if cfg.Subtitle.ProcessorConfig().Mode == subtitleproc.ModeRemaster && opts.Subtitles.PrepareSubtitleSource != nil {
		updated, err := opts.Subtitles.PrepareSubtitleSource(ctx, prepared.source)
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		prepared.source = updated
		source = updated
	}
	if opts.PrepareSource != nil {
		updated, err := opts.PrepareSource(ctx, source)
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		prepared.source = updated
	}
	// 每个母版的音色中间文件隔离，且 fallback=original 只影响本版本配置副本。
	sourceCfg := *cfg
	prepared.cfg = &sourceCfg
	if sourceCfg.Dedup.AudioTimbre.Enabled {
		emit(events, Event{Type: EvStage, Msg: "音色处理"})
		stageProgress(events, -1)
		sourceDir, err := workspace.CreateSourceDir(workDir, fmt.Sprintf("source_%d", source.Seq))
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		logf := func(msg string, args ...any) { logEv(events, msg, args...) }
		previousPath := prepared.source.Path
		prepared.source.Path, _, err = timbre.ProcessWithModels(ctx, r, sourceCfg.Dedup, prepared.source.Path,
			sourceDir, sourceCfg.Spec.OutputSpec.AudioBitrate, logf, opts.TimbreModels)
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		if prepared.source.Path != previousPath {
			for i := range prepared.source.SourceCues {
				prepared.source.SourceCues[i].SourcePath = prepared.source.Path
			}
		}
	}

	emit(events, Event{Type: EvStage, Msg: "母带校验"})
	stageProgress(events, -1)
	// 高光区间已经确定，仅保留素材可读性与音画同步检查，不套用传统裁剪时长门禁。
	if err := ops.validateMaster(ctx, r, prepared.source.Path, 0); err != nil {
		return prepared, SourceStageValidate, err
	}
	duration, err := ops.probeDuration(ctx, r, prepared.source.Path)
	if err != nil {
		return prepared, SourceStageValidate, fmt.Errorf("母带时长读取失败: %w", err)
	}
	prepared.source.Duration = duration
	if opts.ValidateSource != nil {
		if err := opts.ValidateSource(ctx, prepared.source); err != nil {
			return prepared, SourceStageValidate, err
		}
	}
	logEv(events, "版本 %d 母带就绪: %.0fs", source.Seq, duration)
	return prepared, "", nil
}

// runSourceVersionQueue returns the completion message for publication after cleanup.
func runSourceVersionQueue(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, events chan<- Event, sources []SourceVersion, opts SourceOptions, st sourceVersionStore, ops sourceVersionOperations) (string, error) {
	bySeq := make([]SourceVersion, len(sources)+1)
	seen := make([]bool, len(sources)+1)
	for _, source := range sources {
		if source.Seq < 1 || source.Seq > len(sources) || seen[source.Seq] {
			err := fmt.Errorf("高光版本 seq 必须是不重复的 1..%d: %d", len(sources), source.Seq)
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return "", err
		}
		seen[source.Seq] = true
		bySeq[source.Seq] = source
	}

	ctx, abortCancel := context.WithCancel(ctx)
	defer abortCancel()
	var abortMu sync.Mutex
	var abortErr error
	setAbortErr := func(err error) bool {
		abortMu.Lock()
		first := abortErr == nil
		if first {
			abortErr = err
		}
		abortMu.Unlock()
		if first {
			abortCancel()
		}
		return first
	}

	pending := st.Pending(len(sources))
	logEv(events, "待处理: %d 个版本（目标 %d）", len(pending), len(sources))
	if len(pending) == 0 {
		return "无待处理版本", nil
	}
	workerCount := cfg.Concurrency.TaskScheduling.VersionsPerTask
	if workerCount > len(pending) {
		workerCount = len(pending)
	}
	configureSourceVersionWorkers(ctx, cfg, r, events, workerCount, opts.GPUContentionAware)
	var nextMu sync.Mutex
	next := 0
	nextVersion := func() (SourceVersion, bool) {
		nextMu.Lock()
		defer nextMu.Unlock()
		if ctx.Err() != nil || next >= len(pending) {
			return SourceVersion{}, false
		}
		source := bySeq[pending[next]]
		next++
		return source, true
	}
	var doneMu sync.Mutex
	doneCnt := 0
	incrementDone := func() {
		doneMu.Lock()
		doneCnt++
		doneMu.Unlock()
	}
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func(idx int) {
			defer workers.Done()
			if idx > 0 {
				select {
				case <-time.After(time.Duration(idx) * versionStartStagger):
				case <-ctx.Done():
					return
				}
			}
			for {
				source, ok := nextVersion()
				if !ok {
					return
				}
				completed, fatal := executeSourceVersion(ctx, cfg, r, workDir, batch, vf, events, source, opts, st, ops)
				if completed {
					incrementDone()
				}
				if fatal != nil {
					if setAbortErr(fatal.err) {
						emit(events, Event{Type: EvError, Msg: fatal.message})
					}
					return
				}
			}
		}(i)
	}
	workers.Wait()
	abortMu.Lock()
	aErr := abortErr
	abortMu.Unlock()
	if aErr != nil {
		return "", aErr
	}
	return fmt.Sprintf("完成 %d/%d", doneCnt, len(pending)), nil
}
