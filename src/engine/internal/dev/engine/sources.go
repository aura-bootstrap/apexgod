package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"fengshen-slicer/engine/internal/dev/autoconc"
	"fengshen-slicer/engine/internal/dev/compose"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/master"
	"fengshen-slicer/engine/internal/dev/timbre"
	"fengshen-slicer/engine/internal/shared/sysinfo"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/workspace"
)

// SourceVersion 把一个传统版本固定映射到独立母版及其高光来源。
// HighlightID 在普通来源中为空；SourcePath/SourceStart/SourceEnd 只用于目录与清单，不改变传统裁剪。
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
	// Zero preserves legacy behavior; 1..600 requires a matching whole master.
	FixedExportDurationSec       int
	FixedExportDurationForSource func(SourceVersion) int
	RequireCenterModels          bool
	TimbreModels                 timbre.Models
	BeforeSourceCleanup          func() error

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
	validateMaster func(context.Context, *ffmpeg.Runner, string, float64) error
	probeDuration  func(context.Context, *ffmpeg.Runner, string) (float64, error)
	analyze        func(context.Context, *ffmpeg.Runner, string, float64, master.BadDetect) (*master.Analysis, error)
	composeVersion func(context.Context, *ffmpeg.Runner, *dedup.Params, int, string, string, *config.Config, string, string, func(string), func(string), func(float64)) (string, error)
}

func defaultSourceVersionOperations() sourceVersionOperations {
	return sourceVersionOperations{
		validateMaster: master.ValidateExternal,
		probeDuration: func(ctx context.Context, r *ffmpeg.Runner, path string) (float64, error) {
			return r.ProbeDuration(ctx, path)
		},
		analyze:        master.Analyze,
		composeVersion: compose.Version,
	}
}

// RunSources 按 sources 的实际数量建立传统版本队列，每个 seq 只生成一个版本。
// 它跳过整剧扫描/拼接/重叠检测，但保留配置、片头片尾、母版校验、参数预约、
// full/window/shuffle、compose.Version 全部后处理、Done/Skipped 续跑和授权闸门。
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
		return runSourceVersionQueue(run.ctx, run.cfg, r, workDir, batch, vf, events, sources, opts, run.store, defaultSourceVersionOperations())
	})
}

type preparedSourceRun struct {
	ctx     context.Context
	cfg     *config.Config
	store   *dedup.Store
	cleanup func()
}

// prepareSourceRun performs the same one-time setup for fixed and dynamic source
// queues. target is only descriptive: a dynamic queue does not know its total.
func prepareSourceRun(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, target any, opts SourceOptions) (run preparedSourceRun, returnErr error) {
	run.cleanup = func() {}
	if err := validateFixedExportDuration(opts.FixedExportDurationSec); err != nil || opts.FixedExportDurationSec > 0 && opts.FixedExportDurationForSource != nil {
		if err == nil {
			err = fmt.Errorf("fixed export duration and per-source duration are mutually exclusive")
		}
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return run, err
	}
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
		cfg = config.MergeCore(cfg, core)
		*core = config.CoreProfile{}
		run.cleanup = cfg.ZeroizeCore
	}
	if opts.FixedExportDurationSec > 0 || opts.FixedExportDurationForSource != nil {
		seconds := opts.FixedExportDurationSec
		if seconds == 0 {
			seconds = 3
		}
		cfg = fixedExportConfig(cfg, seconds)
		if vf != nil {
			run.cleanup = cfg.ZeroizeCore
		}
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		err := fmt.Errorf("运行配置校验失败: %v", errs)
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return run, err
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
	if err := compose.ValidateBookendMedia(ctx, r, cfg); err != nil {
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return run, err
	}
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
	shots  []dedup.ShotBoundary
	bads   []dedup.BadInterval
}

func prepareSourceVersion(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir string, source SourceVersion, opts SourceOptions, ops sourceVersionOperations, events chan<- Event) (preparedSourceVersion, SourceFailureStage, error) {
	prepared := preparedSourceVersion{source: source}
	if opts.PrepareSource != nil {
		updated, err := opts.PrepareSource(ctx, source)
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		prepared.source = updated
	}
	// 每个母版的音色中间文件隔离，且 fallback=original 只影响本版本配置副本。
	sourceCfg := *cfg
	if opts.FixedExportDurationForSource != nil {
		seconds := opts.FixedExportDurationForSource(prepared.source)
		if err := validateFixedExportDuration(seconds); err != nil || seconds == 0 {
			if err == nil {
				err = fmt.Errorf("per-source fixed export duration must be 1..600 seconds")
			}
			return prepared, SourceStagePrepare, err
		}
		sourceCfg = *fixedExportConfig(&sourceCfg, seconds)
	}
	prepared.cfg = &sourceCfg
	if sourceCfg.Dedup.AudioTimbre.Enabled {
		emit(events, Event{Type: EvStage, Msg: "音色处理"})
		stageProgress(events, -1)
		sourceDir, err := workspace.CreateSourceDir(workDir, fmt.Sprintf("source_%d", source.Seq))
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		var report timbre.Report
		logf := func(msg string, args ...any) { logEv(events, msg, args...) }
		if opts.RequireCenterModels {
			prepared.source.Path, report, err = timbre.ProcessWithModels(ctx, r, sourceCfg.Dedup.AudioTimbre, prepared.source.Path,
				sourceDir, sourceCfg.Spec.OutputSpec.AudioBitrate, logf, opts.TimbreModels)
			if err != nil {
				return prepared, SourceStagePrepare, err
			}
		} else {
			prepared.source.Path, report = timbre.Process(ctx, r, sourceCfg.Dedup.AudioTimbre, prepared.source.Path,
				sourceDir, sourceCfg.Spec.OutputSpec.AudioBitrate, logf)
		}
		if report.Fallback != "" {
			logWarn(events, "版本 %d 音色处理回落: 策略=%s 环节=%s", source.Seq, report.Fallback, report.Stage)
			if report.Fallback == "original" {
				sourceCfg.Dedup.AudioTimbre = config.AudioTimbreCfg{}
			}
		}
	}

	emit(events, Event{Type: EvStage, Msg: "母带校验"})
	stageProgress(events, -1)
	minDur := sourceCfg.Clip.Cropping.MaxHeadTrimSec + 1
	if sourceCfg.Clip.Cropping.Mode == "window" {
		minDur = float64(sourceCfg.Clip.Cropping.WindowDurationSec.Max)
	}
	if sourceCfg.FixedExportDurationSec > 0 {
		minDur = float64(sourceCfg.FixedExportDurationSec) - fixedExportTolerance(&sourceCfg)
	}
	// raw 由目录/重导出钩子管理，传统校验失败时引擎绝不删除它。
	if err := ops.validateMaster(ctx, r, prepared.source.Path, minDur); err != nil {
		return prepared, SourceStageValidate, err
	}
	duration, err := ops.probeDuration(ctx, r, prepared.source.Path)
	if err != nil {
		return prepared, SourceStageValidate, fmt.Errorf("母带时长读取失败: %w", err)
	}
	if err := validateFixedExportMaster(&sourceCfg, duration); err != nil {
		return prepared, SourceStageValidate, err
	}
	prepared.source.Duration = duration
	if opts.ValidateSource != nil {
		if err := opts.ValidateSource(ctx, prepared.source); err != nil {
			return prepared, SourceStageValidate, err
		}
	}
	logEv(events, "版本 %d 母带就绪: %.0fs", source.Seq, duration)
	prepared.shots, prepared.bads = scanSourceVersion(ctx, r, prepared.cfg, prepared.source.Path, duration, ops, events)
	return prepared, "", nil
}

// scanSourceVersion 与普通 Run 使用相同的 shuffle 扫描和三级降级，但所有输入均来自当前母版。
func scanSourceVersion(ctx context.Context, r *ffmpeg.Runner, cfg *config.Config, masterPath string, masterDur float64, ops sourceVersionOperations, events chan<- Event) ([]dedup.ShotBoundary, []dedup.BadInterval) {
	var shots []dedup.ShotBoundary
	var bads []dedup.BadInterval
	if cfg.Clip.Cropping.Mode != "shuffle" || (!cfg.Clip.ShuffleAlignShot && !cfg.Clip.AvoidBadFrames) {
		return shots, bads
	}
	emit(events, Event{Type: EvStage, Msg: "母带扫描"})
	stageProgress(events, -1)
	t0 := time.Now()
	bd := master.BadDetect{
		Enable:       cfg.Clip.AvoidBadFrames,
		BlackMinDur:  cfg.Clip.BlackMinDur,
		BlackPixTh:   cfg.Clip.BlackPixTh,
		FreezeMinDur: cfg.Clip.FreezeMinDur,
	}
	analysis, err := ops.analyze(ctx, r, masterPath, cfg.Clip.SceneThreshold, bd)
	if err != nil {
		logEv(events, "母带扫描失败,回退段级乱序: %v", err)
		return shots, bads
	}
	shots = analysis.Shots
	bads = analysis.Bads
	nBlack, nFreeze := 0, 0
	for _, bad := range bads {
		if bad.Kind == "black" {
			nBlack++
		} else {
			nFreeze++
		}
	}
	logEv(events, "母带扫描: %d 个镜头边界,黑帧区间 %d 处,静帧区间 %d 处,耗时 %.1fs",
		len(shots), nBlack, nFreeze, time.Since(t0).Seconds())
	if cfg.Clip.AvoidBadFrames && len(dedup.BlackIntervals(bads)) > 0 {
		need := cfg.Clip.Cropping.WindowDurationSec.Min
		if !dedup.AvoidFeasible(masterDur, bads, need) {
			logEv(events, "帧缺陷避开降级 L1: 扣黑帧后剩余区间不足 %.0fs,放宽 black_pix_th %.2f→0.06 重扫", need, cfg.Clip.BlackPixTh)
			bd.BlackPixTh = 0.06
			if rescanned, scanErr := ops.analyze(ctx, r, masterPath, cfg.Clip.SceneThreshold, bd); scanErr != nil {
				logEv(events, "L1 重扫失败,沿用原缺陷清单: %v", scanErr)
			} else {
				bads = rescanned.Bads
			}
		}
		if !dedup.AvoidFeasible(masterDur, bads, need) {
			var dropped int
			bads, dropped = dedup.DropShortBlack(bads, cfg.Clip.BlackMinDur)
			logEv(events, "帧缺陷避开降级 L2: 允许短黑帧区间入段(剔除 %d 处 Dur<%.1fs)", dropped, cfg.Clip.BlackMinDur)
		}
		if !dedup.AvoidFeasible(masterDur, bads, need) {
			logEv(events, "帧缺陷避开降级 L3: 仍凑不出目标时长,已放弃避开")
			bads = nil
		}
	}
	return shots, bads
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
	configureSourceVersionWorkers(ctx, cfg, r, events, workerCount)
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
