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

// configureSourceVersionWorkers is shared by fixed and dynamic queues so both
// retain the existing NVENC session limit and CPU-assist behavior.
func configureSourceVersionWorkers(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, events chan<- Event, workerCount int) {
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
	params, err := st.ReserveWithScan(source.Seq, source.Duration, prepared.cfg, prepared.shots, prepared.bads,
		func(format string, args ...any) { logEv(events, format, args...) })
	if err != nil {
		return fail(source, SourceStageReserve, err, nil), nil
	}
	started := time.Now()
	var outPath string
	validated := false
	err = ffmpeg.RunWithMinRetry(ctx, func(attemptCtx context.Context) error {
		validated = false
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
