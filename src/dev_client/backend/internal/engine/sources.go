package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/highlight/workspace"
	"fengshen-slicer/internal/autoconc"
	"fengshen-slicer/internal/compose"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/master"
	"fengshen-slicer/internal/sysinfo"
	"fengshen-slicer/internal/timbre"
)

// SourceVersion 把一个传统版本固定映射到独立母版及其高光来源。
// HighlightID 在普通来源中为空；SourcePath/SourceStart/SourceEnd 只用于目录与清单，不改变传统裁剪。
type SourceVersion struct {
	Seq         int
	HighlightID string
	Path        string
	Duration    float64
	SourcePath  string
	SourceStart float64
	SourceEnd   float64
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
	return withTraditionalSourceCleanup(workDir, func() error {
		return runSources(ctx, cfg, r, workDir, batch, vf, taskInfo, events, sources, opts)
	})
}

func withTraditionalSourceCleanup(workDir string, run func() error) (returnErr error) {
	defer func() {
		returnErr = errors.Join(returnErr, workspace.CleanupTraditionalSourceDirs(workDir))
	}()
	return run()
}

func runSources(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, sources []SourceVersion, opts SourceOptions) error {
	if vf != nil {
		core, ver, err := vf.Fetch(ctx, taskInfo)
		if err != nil {
			emit(events, Event{Type: EvError, Msg: "授权校验失败(参数下发): " + err.Error()})
			return err
		}
		logDbg(events, "参数包已下发(param_version=%d)", ver)
		cfg = config.MergeCore(cfg, core)
		*core = config.CoreProfile{}
		defer cfg.ZeroizeCore()
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		err := fmt.Errorf("运行配置校验失败: %v", errs)
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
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
		return err
	}
	var finishingErr error
	ctx, finishingErr = compose.PrepareFinishing(ctx, cfg)
	if finishingErr != nil {
		emit(events, Event{Type: EvError, Msg: finishingErr.Error()})
		return finishingErr
	}
	logEv(events, "项目=%s 任务并发=%d 版本并发=%d 目标=%d", cfg.Project,
		cfg.Concurrency.TaskScheduling.WorkerCount, cfg.Concurrency.TaskScheduling.VersionsPerTask, len(sources))
	logEv(events, "输出目录: %s (相对路径按素材目录为根)", cfg.OutDir)
	emit(events, Event{Type: EvStage, Msg: "高光母版"})
	emit(events, Event{Type: EvStage, Msg: "出片准备"})
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "去重库打开失败: " + err.Error()})
		return err
	}
	return runSourceVersionQueue(ctx, cfg, r, workDir, batch, vf, events, sources, opts, st, defaultSourceVersionOperations())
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
	prepared.cfg = &sourceCfg
	if sourceCfg.Dedup.AudioTimbre.Enabled {
		emit(events, Event{Type: EvStage, Msg: "音色处理"})
		stageProgress(events, -1)
		sourceDir, err := workspace.CreateSourceDir(workDir, fmt.Sprintf("source_%d", source.Seq))
		if err != nil {
			return prepared, SourceStagePrepare, err
		}
		var report timbre.Report
		prepared.source.Path, report = timbre.Process(ctx, r, sourceCfg.Dedup.AudioTimbre, prepared.source.Path,
			sourceDir, sourceCfg.Spec.OutputSpec.AudioBitrate,
			func(msg string, args ...any) { logEv(events, msg, args...) })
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
	// raw 由目录/重导出钩子管理，传统校验失败时引擎绝不删除它。
	if err := ops.validateMaster(ctx, r, prepared.source.Path, minDur); err != nil {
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

func runSourceVersionQueue(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, events chan<- Event, sources []SourceVersion, opts SourceOptions, st sourceVersionStore, ops sourceVersionOperations) error {
	bySeq := make([]SourceVersion, len(sources)+1)
	seen := make([]bool, len(sources)+1)
	for _, source := range sources {
		if source.Seq < 1 || source.Seq > len(sources) || seen[source.Seq] {
			err := fmt.Errorf("高光版本 seq 必须是不重复的 1..%d: %d", len(sources), source.Seq)
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return err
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
		emit(events, Event{Type: EvAllDone, Msg: "无待处理版本"})
		return nil
	}
	workerCount := cfg.Concurrency.TaskScheduling.VersionsPerTask
	if workerCount > len(pending) {
		workerCount = len(pending)
	}
	if strings.HasSuffix(cfg.Encoding.Encoder.Codec, "_nvenc") && workerCount > 0 {
		if slots := r.ProbeEncodeSessions(ctx, cfg.Encoding.Encoder.Codec, workerCount,
			func(done, total int) { stageProgress(events, float64(done)/float64(total)) }); slots > 0 {
			if slots < workerCount {
				logEv(events, "NVENC 会话余量 %d 路 < 版本并发 %d:超出版本排队等 GPU 槽位,不降级软编", slots, workerCount)
			}
			r.SetHardwareEncodeSlots(slots)
		}
		r.SetCPUIdleProbe(func() bool { return sysinfo.CPUUsageOnce() < 80 })
	}
	emit(events, Event{Type: EvStage, Msg: "出片", Workers: workerCount})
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
				if vf != nil {
					if err := vf.Check(ctx); err != nil {
						if ctx.Err() != nil {
							return
						}
						logEv(events, "版本 %d 授权校验失败: %v", source.Seq, err)
						if setAbortErr(err) {
							emit(events, Event{Type: EvError, Msg: "授权校验失败,任务中止: " + err.Error()})
						}
						return
					}
				}
				if ctx.Err() != nil {
					return
				}
				emit(events, Event{Type: EvTaskStart, TaskID: source.Seq, Msg: fmt.Sprintf("版本 %d 开始", source.Seq)})

				fail := func(failed SourceVersion, stage SourceFailureStage, failure error) {
					if ctx.Err() != nil {
						logEv(events, "版本 %d 中断:暂停,断点保留可续跑", failed.Seq)
						emit(events, Event{Type: EvTaskDone, TaskID: failed.Seq, Msg: "中断"})
						return
					}
					logWarn(events, "版本 %d %s 失败: %v", failed.Seq, stage, failure)
					if opts.OnFailure != nil {
						opts.OnFailure(ctx, failed, stage, failure)
					}
					if err := st.MarkSkipped(failed.Seq); err != nil {
						logWarn(events, "版本 %d Skipped 保存失败: %v", failed.Seq, err)
						if opts.OnFailure != nil && stage != SourceStageSave {
							opts.OnFailure(ctx, failed, SourceStageSave, err)
						}
					}
					emit(events, Event{Type: EvTaskDone, TaskID: failed.Seq, Msg: "失败: " + failure.Error()})
					incrementDone()
				}

				prepared, stage, err := prepareSourceVersion(ctx, cfg, r, workDir, source, opts, ops, events)
				if err != nil {
					fail(prepared.source, stage, err)
					continue
				}
				source = prepared.source
				params, err := st.ReserveWithScan(source.Seq, source.Duration, prepared.cfg, prepared.shots, prepared.bads,
					func(format string, args ...any) { logEv(events, format, args...) })
				if err != nil {
					fail(source, SourceStageReserve, err)
					continue
				}
				var outPath string
				err = ffmpeg.RunWithMinRetry(ctx, func(attemptCtx context.Context) error {
					var attemptErr error
					outPath, attemptErr = ops.composeVersion(attemptCtx, r, params, source.Seq, "xx", batch, prepared.cfg, source.Path, workDir,
						func(msg string) {
							logEv(events, "[%d] %s", source.Seq, msg)
							emit(events, Event{Type: EvTaskProgress, TaskID: source.Seq, Pct: -1, Msg: msg})
						},
						func(msg string) {
							emit(events, Event{Type: EvTaskProgress, TaskID: source.Seq, Pct: -1, Msg: msg})
						},
						func(pct float64) {
							emit(events, Event{Type: EvTaskProgress, TaskID: source.Seq, Pct: pct})
						})
					return attemptErr
				}, func(n int, firstErr error) {
					logWarn(events, "版本 %d 第 %d 次生成失败,以最低并发重试: %v", source.Seq, n, firstErr)
				})
				if err != nil {
					fail(source, SourceStageCompose, err)
					continue
				}
				if outPath == "" {
					fail(source, SourceStageOutput, fmt.Errorf("传统生成未返回成片路径"))
					continue
				}
				if opts.ValidateOutput != nil {
					if err := opts.ValidateOutput(ctx, source, outPath); err != nil {
						_ = os.Remove(outPath)
						fail(source, SourceStageOutput, err)
						continue
					}
				}
				if opts.OnOutput != nil {
					if err := opts.OnOutput(ctx, source, outPath); err != nil {
						fail(source, SourceStageSave, err)
						continue
					}
				}
				if err := st.MarkDone(source.Seq); err != nil {
					logWarn(events, "版本 %d 完成状态保存失败,保留待续跑: %v", source.Seq, err)
					if opts.OnFailure != nil {
						opts.OnFailure(ctx, source, SourceStageSave, err)
					}
					emit(events, Event{Type: EvTaskDone, TaskID: source.Seq, Msg: "失败: " + err.Error()})
					incrementDone()
					if setAbortErr(err) {
						emit(events, Event{Type: EvError, Msg: "完成状态保存失败,任务中止: " + err.Error()})
					}
					continue
				}
				emit(events, Event{Type: EvTaskDone, TaskID: source.Seq, Pct: 1, Msg: "成功"})
				incrementDone()
			}
		}(i)
	}
	workers.Wait()
	abortMu.Lock()
	aErr := abortErr
	abortMu.Unlock()
	if aErr != nil {
		return aErr
	}
	emit(events, Event{Type: EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", doneCnt, len(pending))})
	return nil
}
