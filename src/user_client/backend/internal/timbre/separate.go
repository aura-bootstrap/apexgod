package timbre

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/ffmpeg"
)

// separate 调 Demucs 分离人声/伴奏,返回两轨路径与实际使用设备。
func separate(ctx context.Context, sc *sidecar, r *ffmpeg.Runner, cfg config.StemSeparationCfg, srcWAV, dir string, logf func(string, ...any)) (vocals, bgm, device string, err error) {
	device = resolveDevice(ctx, cfg.Device)
	if cfg.Device == "auto" && device == "cpu" {
		logf("音色处理: 未探测到 NVIDIA GPU,分离回落 cpu(耗时显著增加)")
	}
	outDir := filepath.Join(dir, "stems")
	dur, _, _ := probeWAV(ctx, r.FFprobe, srcWAV)
	args := []string{"--model", cfg.Model, "--device", device, "--in", srcWAV, "--outdir", outDir}
	if err = sc.run(ctx, "run_demucs.py", args, sidecarTimeout(dur, 4)); err != nil {
		return "", "", device, err
	}
	vocals = filepath.Join(outDir, "vocals.wav")
	bgm = filepath.Join(outDir, "accompaniment.wav")
	for _, f := range []string{vocals, bgm} {
		d, _, perr := probeWAV(ctx, r.FFprobe, f)
		if perr != nil || d <= 0 {
			return "", "", device, fmt.Errorf("分离产物校验失败 %s: %v", f, perr)
		}
		if abs(d-dur) >= 0.1 {
			return "", "", device, fmt.Errorf("分离产物时长 %.3fs 与源 %.3fs 偏差超限", d, dur)
		}
	}
	return vocals, bgm, device, nil
}

// resolveDevice auto 时探测 NVIDIA GPU(nvidia-smi -L 通即判有)。
func resolveDevice(ctx context.Context, device string) string {
	if device != "auto" {
		return device
	}
	if err := ffmpeg.HiddenCommand(ctx, "nvidia-smi", "-L").Run(); err == nil {
		return "cuda"
	}
	return "cpu"
}

// convert 调 Seed-VC 零样本转换人声音色;输出时长与输入偏差 ≥0.1s 判失败(AC4.3)。
func convert(ctx context.Context, sc *sidecar, r *ffmpeg.Runner, srcWAV, refWAV, outWAV string, pitchShift float64, logf func(string, ...any)) error {
	dur, _, err := probeWAV(ctx, r.FFprobe, srcWAV)
	if err != nil {
		return fmt.Errorf("人声轨探测失败: %v", err)
	}
	args := []string{"--source", srcWAV, "--target", refWAV, "--out", outWAV}
	if pitchShift != 0 {
		args = append(args, "--pitch", trimFloat(pitchShift))
	}
	if err := sc.run(ctx, "run_seedvc.py", args, sidecarTimeout(dur, 4)); err != nil {
		return err
	}
	out, _, err := probeWAV(ctx, r.FFprobe, outWAV)
	if err != nil {
		return fmt.Errorf("VC 产物探测失败: %v", err)
	}
	if abs(out-dur) >= 0.1 {
		return fmt.Errorf("VC 产物时长 %.3fs 与输入 %.3fs 偏差 ≥0.1s", out, dur)
	}
	return nil
}

// trimFloat 去尾零浮点格式(与 compose 包同风格,避免跨包依赖)。
func trimFloat(v float64) string {
	s := strings.TrimRight(strings.TrimRight(fmtFloat(v), "0"), ".")
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

func fmtFloat(v float64) string {
	return fmt.Sprintf("%.6f", v)
}
