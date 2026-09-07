package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 硬编两级保底(用户拍板 2026-09-02;ffmpeg 原生不做"按性能自动选 CPU/GPU",
// 选了不存在的硬编直接报错退出,智能选择只能是调用方做):
//
//	① 探测:启动检查(--version 自检)通过后用一次简单图像编码试跑
//	  (0.2s lavfi 探针)判定 GPU/CPU 并记录使用模式——--version 只走
//	  打印路径不碰编码器初始化,探不出 nvenc 在无 N 卡机器上的不可用;
//	  之后所有转码统一按记录的模式走(RunEncode);
//	② 切换:模式内真跑失败(驱动中途报错/显存不足/格式不受硬编支持都在
//	  真跑时才炸)则清半成品、切换 CPU 软编再跑一次,该硬编模式随即置否,
//	  后续直接用软编。软编自己也失败(如输入损坏)则错误原样上抛,不误报成功。

// CPUCodec/CPUPreset 兜底软编码器与档位(x264 不认 nvenc 的 p6 档位,须一并换)。
const (
	CPUCodec  = "libx264"
	CPUPreset = "veryfast"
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
	err := HiddenCommand(tctx, r.FFmpeg,
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "color=size=256x256:duration=0.2:rate=10",
		"-c:v", codec, "-pix_fmt", "yuv420p", tmp).Run()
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

// RunEncode 执行一次编码(带硬编→软编两级保底)。build(codec, preset) 组装完整参数。
// 流程:按 ResolveEncode 记录的编码模式选编码器(启动检查时已判定;未判定的路径
// 如 headless 在此惰性兜底)→ 真跑失败且用的是硬编 → 删半成品(防下轮断点复用
// 残片;防残片被当成功)→ 切换 CPU 软编重跑 → 软编也失败则上抛。
// 两次尝试的 stderr 分别在 stderrFile 与 stderrFile+".cpu"。
// 真跑失败过一次后,该硬编模式切换为 CPU(codecCap 置否),后续调用直接用软编。
// outPath 为产物路径(失败清理用,可空);回退发生与否经 onLog 告知(可空)。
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
	useCodec, usePreset, fellBack := r.ResolveEncode(ctx, codec, preset)
	if fellBack && onLog != nil {
		onLog(fmt.Sprintf("编码器 %s 不可用(探测或此前转码失败),改用 %s 软编", codec, CPUCodec))
	}
	err := run(useCodec, build(useCodec, usePreset), stderrFile)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		// 手动暂停掐断的进程失败不是编码器故障:
		// 不毒化 codecCap、不回退软编,原样上抛让上层按中断处理;
		// 半成品同样清掉,防续跑复用残片
		if outPath != "" {
			os.Remove(outPath)
		}
		return err
	}
	if !IsHardwareCodec(useCodec) {
		return err // 已是软编:失败原样上抛(输入损坏等),不做无谓重试
	}
	// 真跑失败过一次:本进程内不再尝试该硬编,后续分段/版本直接软编
	r.mu.Lock()
	if r.codecCap == nil {
		r.codecCap = map[string]bool{}
	}
	r.codecCap[useCodec] = false
	r.mu.Unlock()
	if r.OnModeChange != nil {
		r.OnModeChange(useCodec)
	}
	if onLog != nil {
		onLog(fmt.Sprintf("硬编 %s 转码失败,清理半成品后回退 %s 重跑(后续直接用软编)", useCodec, CPUCodec))
	}
	if outPath != "" {
		os.Remove(outPath)
	}
	if err2 := run(CPUCodec, build(CPUCodec, CPUPreset), stderrFile+".cpu"); err2 != nil {
		if outPath != "" {
			os.Remove(outPath)
		}
		return fmt.Errorf("硬编 %s 失败,回退 %s 仍失败: %v", useCodec, CPUCodec, err2)
	}
	if onLog != nil {
		onLog(fmt.Sprintf("回退 %s 软编完成", CPUCodec))
	}
	return nil
}
