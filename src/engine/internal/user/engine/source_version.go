package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"

	"fengshen-slicer/engine/internal/shared/sysinfo"
)

type sourceVersionFatal struct {
	err     error
	message string
}

// 百分比驱动调度的显存/算力护栏常量(仅 GPUContentionAware 的高光出片队列启用)。
const (
	// vramPerSessionMB 单路 NVENC 会话显存 footprint(1080p,保守取 200;
	// 与 autoconc 实测"12 路约 2GB"≈170/路 同量级,留约 18% 余量)。
	vramPerSessionMB = 200
	// vramReserveMB 显存硬余量:留给 OpenCL 色彩缓冲、选片模型(llama/whisper)增长
	// 与瞬时峰值。VRAM 是选片与出片并发时唯一的硬护栏,打满即 OOM。
	vramReserveMB = 2048
	// smBackoffThreshold SM 占用退避阈值:>=此值判算力饱和,OpenCL 色彩退避 CPU 滤镜,
	// 把 SM 让给 llama prefill/whisper;NVENC 独立 ASIC 不退避。
	smBackoffThreshold = 90.0
)

// vramSessionCap 按显存余量给 NVENC 会话数封顶,防选片(llama+whisper)与出片并发 OOM。
// 调用方保证 headroomMB>0(已探测)。余量极紧时至少留 1 路:超出版本排队或 CPU 软编辅助,
// 而非零产出。返回值恒 >=1。
func vramSessionCap(headroomMB int64) int {
	avail := headroomMB - vramReserveMB
	if avail < vramPerSessionMB {
		return 1
	}
	return int(avail / vramPerSessionMB)
}

// configureSourceVersionWorkers is shared by fixed and dynamic queues so both
// retain the existing NVENC session limit and CPU-assist behavior.
// gpuContentionAware 仅高光流式出片队列置 true(选片与出片并发争用 GPU):
// 此时按显存余量给 NVENC 会话封顶(VRAM 硬护栏)。传统/非流式任务置 false,行为逐字不变。
func configureSourceVersionWorkers(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, events chan<- Event, workerCount int, gpuContentionAware bool) {
	if strings.HasSuffix(cfg.Encoding.Encoder.Codec, "_nvenc") && workerCount > 0 {
		if slots := r.ProbeEncodeSessions(ctx, cfg.Encoding.Encoder.Codec, workerCount,
			func(done, total int) { stageProgress(events, float64(done)/float64(total)) }); slots > 0 {
			if gpuContentionAware {
				if stat := sysinfo.GPUStatOnce(); stat.OK && stat.VRAMTotalMB > 0 {
					headroom := stat.VRAMHeadroomMB()
					if cap := vramSessionCap(headroom); cap < slots {
						logEv(events, "显存余量 %dMB 护栏:NVENC 会话 %d→%d 路,防选片/出片并发 OOM", headroom, slots, cap)
						slots = cap
					}
				}
			}
			if slots < workerCount {
				logEv(events, "NVENC 会话余量 %d 路 < 版本并发 %d:超出版本排队等 GPU 槽位,不降级软编", slots, workerCount)
			}
			r.SetHardwareEncodeSlots(slots)
		}
		r.SetCPUIdleProbe(func() bool { return sysinfo.CPUUsageOnce() < 80 })
	}
	emit(events, Event{Type: EvStage, Msg: "出片", Workers: workerCount})
}

// executeSourceVersion is the single-version traditional execution core. A
// completed result counts an isolated success or failure; fatal requires the
// queue to abort while preserving the store's pending state for resume.
func executeSourceVersion(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, events chan<- Event, source SourceVersion, opts SourceOptions, st sourceVersionStore, ops sourceVersionOperations) (completed bool, fatal *sourceVersionFatal) {
	if vf != nil {
		if err := vf.Check(ctx); err != nil {
			if ctx.Err() != nil {
				return false, nil
			}
			logEv(events, "版本 %d 授权校验失败: %v", source.Seq, err)
			return false, &sourceVersionFatal{err: err, message: "授权校验失败,任务中止: " + err.Error()}
		}
	}
	if ctx.Err() != nil {
		return false, nil
	}
	emit(events, Event{Type: EvTaskStart, TaskID: source.Seq, Msg: fmt.Sprintf("版本 %d 开始", source.Seq)})

	fail := func(failed SourceVersion, stage SourceFailureStage, failure error, stat *VersionStat) bool {
		if ctx.Err() != nil {
			logEv(events, "版本 %d 中断:暂停,断点保留可续跑", failed.Seq)
			emit(events, Event{Type: EvTaskDone, TaskID: failed.Seq, Msg: "中断"})
			return false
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
		emit(events, Event{Type: EvTaskDone, TaskID: failed.Seq, Msg: "失败: " + failure.Error(), Stat: stat})
		return true
	}

	prepared, stage, err := prepareSourceVersion(ctx, cfg, r, workDir, source, opts, ops, events)
	if err != nil {
		return fail(prepared.source, stage, err, nil), nil
	}
	source = prepared.source
	params, err := st.ReserveWithScan(source.Seq, source.Duration, prepared.cfg, nil, nil,
		func(format string, args ...any) { logEv(events, format, args...) })
	if err != nil {
		return fail(source, SourceStageReserve, err, nil), nil
	}
	started := time.Now()
	var outPath string
	validated := false
	err = ffmpeg.RunWithMinRetry(ctx, func(attemptCtx context.Context) error {
		validated = false
		attemptCtx = compose.WithTraditionalEditingSkipped(attemptCtx)
		attemptCtx = compose.WithStageDebug(attemptCtx, func(msg string) {
			logDbg(events, "[%d] %s", source.Seq, msg)
		})
		if opts.ValidateOutput != nil {
			attemptCtx = compose.WithOutputValidator(attemptCtx, func(validationCtx context.Context, path string) error {
				if err := opts.ValidateOutput(validationCtx, source, path); err != nil {
					return err
				}
				validated = true
				return nil
			})
		}
		var attemptErr error
		onLog := func(msg string) {
			logEv(events, "[%d] %s", source.Seq, msg)
			emit(events, Event{Type: EvTaskProgress, TaskID: source.Seq, Pct: -1, Msg: msg})
		}
		onPhase := func(msg string) {
			emit(events, Event{Type: EvTaskProgress, TaskID: source.Seq, Pct: -1, Msg: msg})
		}
		onProgress := func(pct float64) {
			emitTraditionalComposeProgress(events, source.Seq, pct, opts.subtitleProcessor != nil && ops.composeSubtitles != nil)
		}
		if opts.subtitleProcessor != nil && ops.composeSubtitles != nil {
			attemptCtx = subtitleProgressContext(attemptCtx, events, source.Seq)
			outPath, attemptErr = ops.composeSubtitles(attemptCtx, r, params, source.Seq, "xx", batch, prepared.cfg, source.Path, workDir, onLog, onPhase, onProgress, opts.subtitleProcessor, source.SourceCues)
		} else {
			outPath, attemptErr = ops.composeVersion(attemptCtx, r, params, source.Seq, "xx", batch, prepared.cfg, source.Path, workDir, onLog, onPhase, onProgress)
		}
		return attemptErr
	}, func(n int, firstErr error) {
		logWarn(events, "版本 %d 第 %d 次生成失败,以最低并发重试: %v", source.Seq, n, firstErr)
	})
	stat := func(ok bool) *VersionStat {
		return &VersionStat{
			Seq: source.Seq, Codec: r.ActualCodec(prepared.cfg.Encoding.Encoder.Codec),
			VersionWorkers:       cfg.Concurrency.TaskScheduling.VersionsPerTask,
			DecoderThreads:       cfg.Concurrency.FFmpegThreads.DecoderThreads,
			FilterThreads:        cfg.Concurrency.FFmpegThreads.FilterThreads,
			FilterComplexThreads: cfg.Concurrency.FFmpegThreads.ComplexFilterThreads,
			EncoderThreads:       cfg.Concurrency.FFmpegThreads.EncoderThreads,
			TargetSec:            int(params.TargetDuration),
			ElapsedMS:            time.Since(started).Milliseconds(),
			OK:                   ok,
		}
	}
	if err != nil {
		stage := SourceStageCompose
		if compose.IsOutputValidationError(err) {
			stage = SourceStageOutput
		}
		return fail(source, stage, err, stat(false)), nil
	}
	if outPath == "" {
		return fail(source, SourceStageOutput, fmt.Errorf("传统生成未返回成片路径"), stat(false)), nil
	}
	// Alternate compose implementations may not support the pre-publication hook.
	// Their returned paths have no proven ownership and must never be deleted here.
	if opts.ValidateOutput != nil && !validated {
		if err := opts.ValidateOutput(ctx, source, outPath); err != nil {
			return fail(source, SourceStageOutput, err, stat(false)), nil
		}
	}
	if opts.OnOutput != nil {
		if err := opts.OnOutput(ctx, source, outPath); err != nil {
			return fail(source, SourceStageSave, err, stat(false)), nil
		}
	}
	if err := st.MarkDone(source.Seq); err != nil {
		logWarn(events, "版本 %d 完成状态保存失败,保留待续跑: %v", source.Seq, err)
		if opts.OnFailure != nil {
			opts.OnFailure(ctx, source, SourceStageSave, err)
		}
		emit(events, Event{Type: EvTaskDone, TaskID: source.Seq, Msg: "失败: " + err.Error(), Stat: stat(false)})
		return true, &sourceVersionFatal{err: err, message: "完成状态保存失败,任务中止: " + err.Error()}
	}
	emit(events, Event{Type: EvTaskDone, TaskID: source.Seq, Pct: 1, Msg: "成功", Stat: stat(true)})
	return true, nil
}
