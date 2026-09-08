package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 编码双向保底:最终配置中的编码器始终优先执行；h264_nvenc 与 libx264
// 任一真跑失败时清理半成品，再用参数兼容的配对编码器重跑一次。
// 硬编在启动期先以 lavfi 真编码探测，不可用时直接走 CPU；手动暂停不回退，
// 两种编码都失败则保留完整错误语义上抛。

// CPUCodec/CPUPreset 与 GPUCodec/GPUPreset 是服务端可下发的两套配对编码方案。
const (
	CPUCodec  = "libx264"
	CPUPreset = "veryfast"
	GPUCodec  = "h264_nvenc"
	GPUPreset = "p6"
)

// IsHardwareCodec 报告编码器是否厂商硬编(Windows 目标平台:nvenc/qsv/amf)。
// 只有硬编才有回退意义;纯软编(libx264 等)失败不重试。
func IsHardwareCodec(codec string) bool {
	for _, suf := range []string{"_nvenc", "_qsv", "_amf"} {
		if strings.HasSuffix(codec, suf) {
			return true
		}
	}
	return false
}

// CodecUsable 实测编码器在本机的可用性,结果按编码器名缓存(每引擎进程一探)。
func (r *Runner) CodecUsable(ctx context.Context, codec string) bool {
	r.mu.Lock()
	if r.codecCap == nil {
		r.codecCap = map[string]bool{}
	}
	ok, hit := r.codecCap[codec]
	r.mu.Unlock()
	if hit {
		return ok
	}
	ok = r.probeCodec(ctx, codec)
	r.mu.Lock()
	r.codecCap[codec] = ok
	r.mu.Unlock()
	return ok
}

// probeCodec 探针:lavfi 纯黑源真编码 0.2s 到临时文件,退出码正常且产物非空=可用。
// 尺寸用 256x256 而非极小尺寸:nvenc 有最小帧尺寸限制,64x64 在有 N 卡的机器上
// 也会报 "Frame Dimension less than the minimum supported value" 误判不可用(实测)。
// 失败时 ffmpeg 可能留下 0 字节空壳产物,故须再验尺寸。
func (r *Runner) probeCodec(ctx context.Context, codec string) bool {
	if r.probeFn != nil {
		return r.probeFn(ctx, codec)
	}
	tmp := filepath.Join(os.TempDir(), "fengshen_probe_"+codec+".mp4")
	defer os.Remove(tmp)
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := ThreadArgs(tctx, []string{
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "color=size=256x256:duration=0.2:rate=10",
		"-c:v", codec, "-pix_fmt", "yuv420p", tmp,
	})
	err := HiddenCommand(tctx, r.FFmpeg, args...).Run()
	if err != nil {
		return false
	}
	st, serr := os.Stat(tmp)
	return serr == nil && st.Size() > 0
}

// ResolveEncode 判定编码模式:源编码器是硬编时,探测不可用(或此前真跑失败被置否)
// 则落 CPU 软编;软编原样返回。判定结果按源编码器名缓存(codecCap),
// 同进程后续调用直读缓存——启动检查(--version 自检)通过后由引擎显式调一次
// 完成「判定+记录使用模式」,之后所有转码经 RunEncode 统一走此模式。
// 返回 (实际编码器, 实际档位, 是否回落到 CPU)。
func (r *Runner) ResolveEncode(ctx context.Context, codec, preset string) (string, string, bool) {
	if !IsHardwareCodec(codec) {
		// 软编不认 nvenc 的 pN 档位(配置残留或手填):归一到软编档位,否则编码必败
		if isNvencPreset(preset) {
			return codec, CPUPreset, false
		}
		return codec, preset, false
	}
	if r.CodecUsable(ctx, codec) {
		return codec, preset, false
	}
	return CPUCodec, CPUPreset, true
}

// isNvencPreset 判定 p0~p9 形式的 nvenc 档位(x264 等软编无此命名)。
func isNvencPreset(preset string) bool {
	if len(preset) != 2 || preset[0] != 'p' {
		return false
	}
	return preset[1] >= '0' && preset[1] <= '9'
}

// EncodeMode 报告源编码器当前已记录的使用模式:
// "gpu"=硬编判定可用;"cpu"=落软编(硬编探测失败/真跑失败置否,或源编码器本就是软编);
// ""=尚未判定(启动探针未跑完)。供 /api/ffmpeg/status 展示。
func (r *Runner) EncodeMode(codec string) string {
	if !IsHardwareCodec(codec) {
		return "cpu"
	}
	r.mu.Lock()
	ok, hit := r.codecCap[codec]
	r.mu.Unlock()
	if !hit {
		return ""
	}
	if ok {
		return "gpu"
	}
	return "cpu"
}

// fallbackEncode 返回当前编码器的配对备选及其兼容档位。
func fallbackEncode(codec string) (string, string, bool) {
	if codec == CPUCodec {
		return GPUCodec, GPUPreset, true
	}
	if IsHardwareCodec(codec) {
		return CPUCodec, CPUPreset, true
	}
	return "", "", false
}

func (r *Runner) markHardwareUnavailable(codec string) {
	if !IsHardwareCodec(codec) {
		return
	}
	r.mu.Lock()
	if r.codecCap == nil {
		r.codecCap = map[string]bool{}
	}
	r.codecCap[codec] = false
	r.mu.Unlock()
	if r.OnModeChange != nil {
		r.OnModeChange(codec)
	}
}

// RunEncode 先执行最终配置中的编码器，失败后仅尝试一次配对编码器。
func (r *Runner) RunEncode(ctx context.Context, codec, preset string,
	build func(codec, preset string) []string, totalSec float64, cb func(pct float64),
	stderrFile, outPath string, onLog func(msg string)) error {

	run := func(actualCodec string, args []string, logPath string) error {
		cpuLimited := !IsHardwareCodec(actualCodec)
		if r.runFn != nil {
			return r.runFn(ctx, args, totalSec, cb, logPath, cpuLimited)
		}
		return r.runWithProgress(ctx, args, totalSec, cb, logPath, cpuLimited)
	}
	cleanup := func() {
		if outPath != "" {
			os.Remove(outPath)
		}
	}

	useCodec, usePreset, preflightFallback := r.ResolveEncode(ctx, codec, preset)
	if preflightFallback && onLog != nil {
		onLog(fmt.Sprintf("编码器 %s 不可用(探测或此前转码失败),改用 %s 软编", codec, CPUCodec))
	}
	firstErr := run(useCodec, build(useCodec, usePreset), stderrFile)
	if firstErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		cleanup()
		return firstErr
	}
	cleanup()
	if preflightFallback {
		return fmt.Errorf("首选编码器 %s 不可用,备选 %s 编码仍失败: %v", codec, useCodec, firstErr)
	}

	fallbackCodec, fallbackPreset, ok := fallbackEncode(useCodec)
	if !ok {
		return firstErr
	}
	if IsHardwareCodec(fallbackCodec) && !r.CodecUsable(ctx, fallbackCodec) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("首选编码器 %s 失败: %v;备选编码器 %s 不可用", useCodec, firstErr, fallbackCodec)
	}
	if onLog != nil {
		onLog(fmt.Sprintf("首选编码器 %s 转码失败,清理半成品后改用 %s 重跑", useCodec, fallbackCodec))
	}
	fallbackErr := run(fallbackCodec, build(fallbackCodec, fallbackPreset), stderrFile+".fallback")
	if fallbackErr != nil {
		cleanup()
		if ctx.Err() != nil {
			return fallbackErr
		}
		return fmt.Errorf("首选编码器 %s 失败: %v;备选 %s 仍失败: %v", useCodec, firstErr, fallbackCodec, fallbackErr)
	}
	if IsHardwareCodec(useCodec) {
		r.markHardwareUnavailable(useCodec)
	}
	if onLog != nil {
		onLog(fmt.Sprintf("备选编码器 %s 转码完成", fallbackCodec))
	}
	return nil
}
