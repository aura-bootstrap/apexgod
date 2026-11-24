package compose

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/shared/mediadur"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/diag"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/master"
)

// probeDuration ffprobe 取指定流(v:0/a:0)时长(秒)。
func probeDuration(t *testing.T, path, sel string) float64 {
	t.Helper()
	outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffprobe.exe`,
		"-v", "error", "-select_streams", sel, "-show_entries", "stream=duration",
		"-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", sel, err)
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(outp)), 64)
	if err != nil {
		t.Fatalf("解析时长失败 %q: %v", outp, err)
	}
	return d
}

func probeFrameRates(t *testing.T, path string) (string, string) {
	t.Helper()
	outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffprobe.exe`,
		"-v", "error", "-select_streams", "v:0", "-show_entries", "stream=r_frame_rate,avg_frame_rate",
		"-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe frame rates: %v", err)
	}
	parts := strings.Split(strings.TrimSpace(string(outp)), ",")
	if len(parts) != 2 {
		t.Fatalf("解析帧率失败 %q", outp)
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func TestGPUChainEndToEnd(t *testing.T) {
	// 无母带即跳过:CI 环境没有测试素材,本用例只在有真实素材的机器上跑
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func() *dedup.Params {
		return &dedup.Params{
			TargetDuration: 10, HeadCut: 5,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.05, Contrast: 1.02, Brightness: 0.01, Gamma: 1.01,
			Vibrance: 0.2, CurvesY0: 0.02, CurvesMid: 0.52, CurvesY1: 0.98,
			ColorbalanceStrength: 0.5, CBR: 0.03, CBG: -0.02, CBB: 0.01,
			ColorTemp: true, CtTemperature: 6800, CtMix: 0.3,
			Hue: 2, NoiseStrength: 2, Rotate: 0.5,
			BarTopWidth: 100, BarTopHeight: 40, BarTopColor: "green", BarTopAlpha: 0.5,
			BarBottomWidth: 100, BarBottomHeight: 40, BarBottomColor: "green", BarBottomAlpha: 0.5,
			Atempo: 1.0,
		}
	}
	run := func(t *testing.T, gpuChain bool, wantMarkers, notWant []string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = gpuChain
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(newParams(), cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		joined := strings.Join(args, " ")
		for _, want := range wantMarkers {
			if !strings.Contains(joined, want) {
				t.Fatalf("参数应含 %q: %s", want, joined)
			}
		}
		for _, nw := range notWant {
			if strings.Contains(joined, nw) {
				t.Fatalf("参数不应含 %q: %s", nw, joined)
			}
		}
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		st, err := os.Stat(out)
		if err != nil || st.Size() == 0 {
			t.Fatalf("产物无效: %v", err)
		}
		t.Logf("出片成功: %.2fMB", float64(st.Size())/1024/1024)
	}
	t.Run("GPU链开", func(t *testing.T) {
		run(t, true, []string{"program_opencl", "-hwaccel cuda"}, nil)
	})
	t.Run("GPU链关", func(t *testing.T) {
		run(t, false, nil, []string{"program_opencl", "-hwaccel cuda"})
	})
	t.Run("噪点关闭画面不黑", func(t *testing.T) {
		// 回归:噪点关闭时 kernel 常量 NOISE_HOT_D=0,noise_hot 内除零产生 NaN(0*Inf),
		// 曾导致整帧写 NaN 成全黑;合成段必须有 NOISE_AMP 守卫
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		p := newParams()
		p.NoiseStrength = 0
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = true
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		if !strings.Contains(strings.Join(args, " "), "program_opencl") {
			t.Fatalf("应走 GPU 链: %s", strings.Join(args, " "))
		}
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		bd, _ := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", out, "-vf", "blackdetect=d=0.5:pix_th=0.10", "-f", "null", "-").CombinedOutput()
		if strings.Contains(string(bd), "black_start") {
			t.Fatalf("噪点关闭产物出现 ≥0.5s 黑屏:\n%s", bd)
		}
	})
	t.Run("漂移零值逐帧确定", func(t *testing.T) {
		// 阶段1回归零差异(R16.2):DriftAmp=0 且 ZoomKeyframe=0 时 kernel 坐标变换
		// IEEE 精确恒等(零值守卫见 TestBuildGPUKernelDrift),同参数两次出片必须
		// framemd5 逐帧一致;开启漂移后产出必须不同(证明扰动确实落到像素上)。
		framemd5 := func(p *dedup.Params) string {
			dir := t.TempDir()
			out := filepath.Join(dir, "out_001.mp4")
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = true
			cfg.Encoding.Encoder.Codec = "h264_nvenc"
			cfg.Encoding.Encoder.Preset = "p4"
			args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
			if !strings.Contains(strings.Join(args, " "), "program_opencl") {
				t.Fatalf("应走 GPU 链: %s", strings.Join(args, " "))
			}
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
			cmd.Dir = dir
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("出片失败: %v\n%s", err, string(outp))
			}
			md, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
				"-i", out, "-map", "0:v", "-f", "framemd5", "-").Output()
			if err != nil {
				t.Fatalf("framemd5 失败: %v", err)
			}
			var b strings.Builder
			for _, line := range strings.Split(string(md), "\n") {
				if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
					continue
				}
				fields := strings.Fields(line)
				b.WriteString(fields[len(fields)-1])
				b.WriteByte('\n')
			}
			return b.String()
		}
		zero1, zero2 := framemd5(newParams()), framemd5(newParams())
		if zero1 != zero2 {
			t.Fatal("零漂移两次出片应逐帧一致(NVENC 同输入确定性)")
		}
		on := newParams()
		on.DriftAmp, on.DriftSpeed, on.DriftPath, on.DriftPhase = 0.8, 1.2, "lissajous", 0.5
		on.ZoomKeyframe, on.ZoomEase = 0.02, "ease_in_out"
		if framemd5(on) == zero1 {
			t.Fatal("开启漂移后产出应与零值版逐帧不同(扰动未生效)")
		}
	})
	t.Run("运动轨迹量化提升", func(t *testing.T) {
		// 4.9 效果量化:同窗口出「零漂移基线」与「开启漂移」两版,diag.Compare(基线, 漂移)
		// 的运动轨迹维度(光流幅度分布+ORB 跨帧匹配率)必须相对基线有可测距离。
		// 仪表在 32px 缩略图上采样(1px≈22 全分辨率像素),生产推荐档(幅度≤1.2px)
		// 远低于仪表分辨率——该不可见性正是观感无感的佐证;本用例用放大档
		// 验证漂移机制确实改变运动轨迹(两版内容窗口一致,差异只来自几何扰动)。
		render := func(p *dedup.Params) string {
			dir := t.TempDir()
			out := filepath.Join(dir, "out_001.mp4")
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = true
			cfg.Encoding.Encoder.Codec = "h264_nvenc"
			cfg.Encoding.Encoder.Preset = "p4"
			args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
			if !strings.Contains(strings.Join(args, " "), "program_opencl") {
				t.Fatalf("应走 GPU 链: %s", strings.Join(args, " "))
			}
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
			cmd.Dir = dir
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("出片失败: %v\n%s", err, string(outp))
			}
			return out
		}
		base := render(newParams())
		on := newParams()
		on.DriftAmp, on.DriftSpeed, on.DriftPath, on.DriftPhase = 45, 45, "linear", 0.5
		on.ZoomKeyframe, on.ZoomEase = 0.08, "ease_in_out"
		drift := render(on)

		runner := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
		report, err := diag.Compare(context.Background(), runner, base, drift)
		if err != nil {
			t.Fatalf("运动轨迹诊断失败: %v", err)
		}
		t.Logf("漂移版相对基线: 光流直方图距离=%.4f 光流均值距离=%.4f ORB跨帧匹配率=%.4f",
			report.Motion.OpticalFlowHistogramDistance, report.Motion.OpticalFlowMeanDistance, report.Motion.ORBMatchRate)
		if report.Motion.OpticalFlowHistogramDistance <= 0 {
			t.Fatal("光流幅度分布应与基线有可测距离")
		}
		if report.Motion.OpticalFlowMeanDistance <= 0 {
			t.Fatal("光流幅度均值应与基线有可测距离")
		}
		if report.Motion.ORBMatchRate >= 1 {
			t.Fatal("ORB 跨帧匹配率应低于基线自洽值 1")
		}
	})
	t.Run("生产档观感代理", func(t *testing.T) {
		// 4.10 观感验收的自动化代理:生产推荐档(亚像素漂移 0.8px+2% 时变缩放)
		// 与零漂移基线逐帧比 SSIM/PSNR,须高于实测不可察觉下界;产物另存
		// W:\QoderCN\fs-build\ 供实窗播放复核(实窗人眼验收由用户完成)。
		render := func(p *dedup.Params) string {
			dir := t.TempDir()
			out := filepath.Join(dir, "out_001.mp4")
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = true
			cfg.Encoding.Encoder.Codec = "h264_nvenc"
			cfg.Encoding.Encoder.Preset = "p4"
			args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
			cmd.Dir = dir
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("出片失败: %v\n%s", err, string(outp))
			}
			return out
		}
		base := render(newParams())
		on := newParams()
		on.DriftAmp, on.DriftSpeed, on.DriftPath, on.DriftPhase = 0.8, 1.2, "lissajous", 0.5
		on.ZoomKeyframe, on.ZoomEase = 0.02, "ease_in_out"
		drift := render(on)

		// 帧率口径不变(无 stutter/跳变的容器层证据)
		for _, path := range []string{base, drift} {
			r, avg := probeFrameRates(t, path)
			if r != "25/1" || avg != "25/1" {
				t.Fatalf("%s 帧率应为 25/1: r=%s avg=%s", path, r, avg)
			}
		}

		quality := func(filter, key string) float64 {
			outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
				"-i", drift, "-i", base, "-lavfi", "[0:v][1:v]"+filter, "-f", "null", "-").CombinedOutput()
			if err != nil {
				t.Fatalf("%s 失败: %v\n%s", filter, err, outp)
			}
			idx := strings.LastIndex(string(outp), key)
			if idx < 0 {
				t.Fatalf("%s 输出缺 %q:\n%s", filter, key, outp)
			}
			rest := string(outp)[idx+len(key):]
			end := strings.IndexAny(rest, " )\n")
			if end > 0 {
				rest = rest[:end]
			}
			v, err := strconv.ParseFloat(rest, 64)
			if err != nil {
				t.Fatalf("解析 %s %q 失败: %v", filter, rest, err)
			}
			return v
		}
		// 全局亚像素位移必然拉低对原片的 PSNR/SSIM(整数像素偏移同理),
		// 故这两项只留档+防崩坏下限,不可察觉判据是下方的黑帧/静帧/CFR 三连。
		ssim := quality("ssim", "All:")
		psnr := quality("psnr", "average:")
		t.Logf("生产档漂移 vs 基线: SSIM=%.6f PSNR=%.2fdB(位移类变换固有,仅存档)", ssim, psnr)
		if psnr < 20 {
			t.Fatalf("生产档漂移 PSNR %.2fdB 低于崩坏下限 20dB(疑似坏帧)", psnr)
		}

		badTime := func(path, filter, key string) float64 {
			outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
				"-i", path, "-vf", filter, "-f", "null", "-").CombinedOutput()
			if err != nil {
				t.Fatalf("%s %s 失败: %v\n%s", filter, path, err, outp)
			}
			total := 0.0
			for _, line := range strings.Split(string(outp), "\n") {
				idx := strings.LastIndex(line, key)
				if idx < 0 {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(line[idx+len(key):]), 64)
				if err == nil {
					total += v
				}
			}
			return total
		}
		if black := badTime(drift, "blackdetect=d=0.5:pix_th=0.10", "black_duration:"); black > 0 {
			t.Fatalf("生产档漂移引入 %.2fs 黑帧", black)
		}
		freezeBase := badTime(base, "freezedetect=n=0.003:d=0.5", "freeze_duration:")
		freezeDrift := badTime(drift, "freezedetect=n=0.003:d=0.5", "freeze_duration:")
		t.Logf("静帧时长: 基线=%.2fs 漂移=%.2fs", freezeBase, freezeDrift)
		if freezeDrift > freezeBase+0.01 {
			t.Fatalf("生产档漂移新增静帧/stutter: 基线 %.2fs → 漂移 %.2fs", freezeBase, freezeDrift)
		}

		// 另存产物供实窗播放复核
		keep := `W:\QoderCN\fs-build`
		for _, pair := range [][2]string{{base, "drift_base.mp4"}, {drift, "drift_prod.mp4"}} {
			data, err := os.ReadFile(pair[0])
			if err != nil {
				t.Fatalf("读 %s: %v", pair[0], err)
			}
			if err := os.WriteFile(filepath.Join(keep, pair[1]), data, 0o644); err != nil {
				t.Fatalf("另存 %s: %v", pair[1], err)
			}
		}
		t.Logf("实窗复核产物: %s\\drift_base.mp4 / drift_prod.mp4", keep)
	})
	t.Run("柔光实跑耗时与观感代理", func(t *testing.T) {
		// 5.8 耗时:tblend 与插值同在 CPU 前段,叠加须可加;tblend 本身 <2× 基线(实测口径 1.42×)。
		// 5.9 观感代理:tblend 产物 SSIM/PSNR 留档+无黑帧,实窗复核(细节/肤色/拖影)由用户完成。
		render := func(p *dedup.Params) (string, float64) {
			dir := t.TempDir()
			out := filepath.Join(dir, "out_001.mp4")
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = true
			cfg.Encoding.Encoder.Codec = "h264_nvenc"
			cfg.Encoding.Encoder.Preset = "p4"
			args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
			cmd.Dir = dir
			start := time.Now()
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("出片失败: %v\n%s", err, string(outp))
			}
			return out, time.Since(start).Seconds()
		}
		base, tBase := render(newParams())

		glow := newParams()
		glow.SoftGlow, glow.SoftGlowMode, glow.SoftGlowOpacity, glow.SoftGlowImpl = true, "softlight", 0.25, "tblend"
		glowOut, tGlow := render(glow)

		blur := newParams()
		blur.SoftGlow, blur.SoftGlowMode, blur.SoftGlowOpacity, blur.SoftGlowImpl, blur.SoftGlowSigma = true, "overlay", 0.2, "gblur", 4
		blurOut, tBlur := render(blur)

		interp := newParams()
		interp.FPS, interp.FPSInterp, interp.FPSInterpMode = "29.8", true, "blend"
		_, tInterp := render(interp)
		combo := newParams()
		combo.FPS, combo.FPSInterp, combo.FPSInterpMode = "29.8", true, "blend"
		combo.SoftGlow, combo.SoftGlowMode, combo.SoftGlowOpacity, combo.SoftGlowImpl = true, "softlight", 0.25, "tblend"
		_, tCombo := render(combo)

		t.Logf("耗时: 基线=%.2fs tblend=%.2fs gblur=%.2fs 插值=%.2fs 插值+tblend=%.2fs", tBase, tGlow, tBlur, tInterp, tCombo)
		if tGlow > tBase*2 {
			t.Fatalf("tblend 耗时 %.2fs 超基线 %.2fs 的 2 倍(口径 1.42×)", tGlow, tBase)
		}
		if tCombo > tInterp*2 {
			t.Fatalf("tblend+插值叠加 %.2fs 超插值 %.2fs 的 2 倍(应近似可加)", tCombo, tInterp)
		}

		// 观感代理:留档 + 无黑帧
		outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", glowOut, "-i", base, "-lavfi", "[0:v][1:v]ssim", "-f", "null", "-").CombinedOutput()
		if err != nil {
			t.Fatalf("ssim 失败: %v\n%s", err, outp)
		}
		if idx := strings.LastIndex(string(outp), "All:"); idx >= 0 {
			t.Logf("tblend vs 基线: %s", strings.TrimSpace(string(outp)[idx:strings.IndexAny(string(outp)[idx:], "\n")+idx]))
		}
		bd, _ := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", glowOut, "-vf", "blackdetect=d=0.5:pix_th=0.10", "-f", "null", "-").CombinedOutput()
		if strings.Contains(string(bd), "black_start") {
			t.Fatalf("tblend 产物出现黑屏:\n%s", bd)
		}
		keep := `W:\QoderCN\fs-build`
		for _, pair := range [][2]string{{glowOut, "glow_tblend.mp4"}, {blurOut, "glow_gblur.mp4"}} {
			data, err := os.ReadFile(pair[0])
			if err != nil {
				t.Fatalf("读 %s: %v", pair[0], err)
			}
			if err := os.WriteFile(filepath.Join(keep, pair[1]), data, 0o644); err != nil {
				t.Fatalf("另存 %s: %v", pair[1], err)
			}
		}
		t.Logf("实窗复核产物: %s\\glow_tblend.mp4 / glow_gblur.mp4", keep)
	})
	t.Run("GOP与元数据随机化", func(t *testing.T) {
		// 6.8:R5 效果量化走关键帧维度(I 帧位置序列)。GOP=50 与 GOP=250 两版间距
		// 分别≈2s/≈10s(25fps),diag 关键帧距离与数量差必须可测;零值跟随编码器默认。
		render := func(p *dedup.Params) string {
			dir := t.TempDir()
			out := filepath.Join(dir, "out_001.mp4")
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = true
			cfg.Encoding.Encoder.Codec = "h264_nvenc"
			cfg.Encoding.Encoder.Preset = "p4"
			args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
			cmd.Dir = dir
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("出片失败: %v\n%s", err, string(outp))
			}
			return out
		}
		keyPTS := func(path string) []float64 {
			outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffprobe.exe`,
				"-v", "error", "-select_streams", "v:0", "-skip_frame", "nokey",
				"-show_entries", "frame=pts_time", "-of", "csv=p=0", path).Output()
			if err != nil {
				t.Fatalf("ffprobe keyframes: %v", err)
			}
			var pts []float64
			for _, line := range strings.Split(strings.TrimSpace(string(outp)), "\n") {
				if v, err := strconv.ParseFloat(strings.TrimSpace(line), 64); err == nil {
					pts = append(pts, v)
				}
			}
			return pts
		}

		gopA := newParams()
		gopA.GopJitter = 50
		outA := render(gopA)
		gopB := newParams()
		gopB.GopJitter = 250
		outB := render(gopB)
		ksA, ksB := keyPTS(outA), keyPTS(outB)
		t.Logf("I 帧位置: GOP=50 → %v; GOP=250 → %v", ksA, ksB)
		if len(ksA) < 4 || len(ksB) > 2 {
			t.Fatalf("GOP 间距不符: GOP=50 应≈2s 一个 I 帧(≥4 个), GOP=250 应≈10s(≤2 个): %d/%d", len(ksA), len(ksB))
		}
		if len(ksA) >= 2 && math.Abs(ksA[1]-ksA[0]-2.0) > 0.2 {
			t.Fatalf("GOP=50 的 I 帧间距应为 2s: %v", ksA)
		}
		runner := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
		report, err := diag.Compare(context.Background(), runner, outA, outB)
		if err != nil {
			t.Fatalf("关键帧诊断失败: %v", err)
		}
		t.Logf("关键帧维度: 距离=%.4f 平均PTS差=%.4f 数量差=%d(%d vs %d)",
			report.Keyframe.Distance, report.Keyframe.MeanAbsPTS, report.Keyframe.CountDifference, report.Keyframe.MasterCount, report.Keyframe.OutputCount)
		if report.Keyframe.Distance <= 0 || report.Keyframe.CountDifference <= 0 {
			t.Fatal("GOP 不同必须产生 I 帧位置序列差异")
		}
		// 零值:跟随编码器默认,参数串不得出现 GOP 三参
		zero := newParams()
		cfgZero := configfixture.FullConfig()
		cfgZero.Encoding.GPUColorPipeline.Enabled = true
		zeroArgs := strings.Join(buildArgs(zero, cfgZero, "h264_nvenc", "p4", master, master, filepath.Join(t.TempDir(), "o.mp4"), t.TempDir(), TextLayers{}), " ")
		if strings.Contains(zeroArgs, "-sc_threshold") || strings.Contains(zeroArgs, "-keyint_min") {
			t.Fatalf("GopJitter=0 须完全跟随编码器默认: %s", zeroArgs)
		}

		// 6.5 元数据伪装:creation_time/comment 经 ffmpeg 落容器;encoder 被 n8.0 muxer
		// 强制覆盖为 Lavf 串,须由出产后 PatchEncoder 等长改写(与 runRender 钩子同路径)
		meta := newParams()
		meta.MetadataJitter = true
		meta.MetaEncoder = "DJI Pocket 3"
		meta.MetaCreation = "2025-03-08T09:30:00.000000Z"
		outM := render(meta)
		tags := func(path string) string {
			outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffprobe.exe`,
				"-v", "error", "-show_entries", "format_tags", "-of", "default=nw=1", path).Output()
			if err != nil {
				t.Fatalf("ffprobe tags: %v", err)
			}
			return string(outp)
		}
		tg := tags(outM)
		for _, want := range []string{"TAG:creation_time=2025-03-08T09:30:00.000000Z", "TAG:comment=DJI Osmo Pocket 3"} {
			if !strings.Contains(tg, want) {
				t.Fatalf("容器元数据缺 %q:\n%s", want, tg)
			}
		}
		if !strings.Contains(tg, "TAG:encoder=Lavf") {
			t.Fatalf("改写出产前 encoder 应为 muxer 默认 Lavf 串(-metadata encoder= 已证实无效):\n%s", tg)
		}
		if err := mediadur.PatchEncoder(outM, "DJI Pocket 3"); err != nil {
			t.Fatalf("encoder 标签改写失败: %v", err)
		}
		tg = tags(outM)
		if !strings.Contains(tg, "TAG:encoder=DJI Pocket 3") || strings.Contains(tg, "Lavf") {
			t.Fatalf("PatchEncoder 后默认 Lavf 串须被伪装覆盖且其余 tags 完好:\n%s", tg)
		}
		for _, want := range []string{"TAG:creation_time=2025-03-08T09:30:00.000000Z", "TAG:comment=DJI Osmo Pocket 3"} {
			if !strings.Contains(tg, want) {
				t.Fatalf("PatchEncoder 不得破坏 %q:\n%s", want, tg)
			}
		}
		if zeroTags := tags(render(newParams())); !strings.Contains(zeroTags, "TAG:encoder=Lavf") {
			t.Fatalf("关闭档应保留 ffmpeg 默认 Lavf 串(证明伪装确实改写):\n%s", zeroTags)
		}

		// 6.6 与 mediadur 共存:声明时长改写是出产后二进制补丁(mvhd/tkhd/mdhd),
		// 不触碰 tags;改写后元数据须完好、容器声明时长字段须全部等于目标秒。
		// (ffprobe 按 stts 推导真实时长,对元数据层声明改写无感,不作判据)
		if _, err := mediadur.PatchFile(outM, 12345); err != nil {
			t.Fatalf("声明时长改写失败: %v", err)
		}
		if tg2 := tags(outM); !strings.Contains(tg2, "TAG:encoder=DJI Pocket 3") || !strings.Contains(tg2, "TAG:comment=DJI Osmo Pocket 3") {
			t.Fatalf("mediadur 改写不得破坏元数据 tags:\n%s", tg2)
		}
		patched, err := os.ReadFile(outM)
		if err != nil {
			t.Fatalf("回读产物: %v", err)
		}
		fields, err := mediadur.FindDurationFields(patched)
		if err != nil || len(fields) == 0 {
			t.Fatalf("声明时长字段解析失败: %v", err)
		}
		for _, f := range fields {
			if sec := f.Seconds(); math.Abs(sec-12345) > 0.001 {
				t.Fatalf("声明时长未改写到 12345 秒: %+v", f)
			}
		}
	})
	t.Run("分段CPU插值精确CFR", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		p := newParams()
		p.FPS = "29.8"
		p.FPSInterp = true
		p.FPSInterpMode = "linear"
		p.Segments = []dedup.Segment{{Start: 5, Dur: 6}, {Start: 20, Dur: 4}}
		listPath := filepath.Join(dir, "segments.ffconcat")
		if err := writeSegmentList(listPath, master, p.Segments); err != nil {
			t.Fatal(err)
		}
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = false
		cfg.Encoding.Encoder.Codec = "libx264"
		cfg.Encoding.Encoder.Preset = "veryfast"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, listPath, out, dir, TextLayers{})
		joined := strings.Join(args, " ")
		for _, want := range []string{"select=concatdec_select", "framerate=fps=29.8"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("参数应含 %q: %s", want, joined)
			}
		}
		if strings.Contains(joined, "program_opencl") {
			t.Fatalf("CPU 分段链不应含 program_opencl: %s", joined)
		}
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("CPU 分段插值出片失败: %v\n%s", err, string(outp))
		}
		r, avg := probeFrameRates(t, out)
		if r != "149/5" || avg != "149/5" {
			t.Fatalf("CPU 分段插值非精确 CFR: r=%s avg=%s", r, avg)
		}
	})
	t.Run("分段GPU链", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		p := newParams()
		p.FPS = "29.8"
		p.FPSInterp = true
		p.FPSInterpMode = "linear"
		p.Segments = []dedup.Segment{{Start: 5, Dur: 6}, {Start: 20, Dur: 4}}
		listPath := filepath.Join(dir, "segments.ffconcat")
		if err := writeSegmentList(listPath, master, p.Segments); err != nil {
			t.Fatal(err)
		}
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = true
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, listPath, out, dir, TextLayers{})
		joined := strings.Join(args, " ")
		for _, want := range []string{"program_opencl", "select=concatdec_select", "framerate=fps=29.8", "concat=n=2:v=0:a=1"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("参数应含 %q: %s", want, joined)
			}
		}
		if strings.Contains(joined, "aselect") {
			t.Fatalf("aselect 在内置 ffmpeg 上失效,不应再用: %s", joined)
		}
		if strings.Contains(joined, "-hwaccel cuda") {
			t.Fatalf("分段模式不应开 CUDA 硬解: %s", joined)
		}
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		st, err := os.Stat(out)
		if err != nil || st.Size() == 0 {
			t.Fatalf("产物无效: %v", err)
		}
		t.Logf("分段出片成功: %.2fMB", float64(st.Size())/1024/1024)
		// 音画时长一致(±0.3s):aselect 失效期 audio 会比 video 长 段数×~0.6s;
		// 容差下限是 video 侧 fps 帧量化的固有偏移(短素材上实测 +0.16s)
		vd, ad := probeDuration(t, out, "v:0"), probeDuration(t, out, "a:0")
		if math.Abs(vd-ad) > 0.3 {
			t.Fatalf("音画时长不一致: video=%.3f audio=%.3f", vd, ad)
		}
		r, avg := probeFrameRates(t, out)
		if r != "149/5" || avg != "149/5" {
			t.Fatalf("GPU 分段插值非精确 CFR: r=%s avg=%s", r, avg)
		}
	})
	t.Run("分段进度帧数口径", func(t *testing.T) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		p := newParams()
		p.Segments = []dedup.Segment{{Start: 5, Dur: 6}, {Start: 20, Dur: 4}}
		listPath := filepath.Join(dir, "segments.ffconcat")
		if err := writeSegmentList(listPath, master, p.Segments); err != nil {
			t.Fatal(err)
		}
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = true
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
		build := func(codec, preset string, allowGPUColor bool) []string {
			args, _ := buildArgsWithGPU(p, cfg, codec, preset, master, listPath, out, dir, TextLayers{}, allowGPUColor)
			return args
		}
		var pcts []float64
		err := r.RunEncode(context.Background(), cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, build, nil,
			float64(p.TargetDuration), segmentTotalFrames(p),
			func(pct float64) { pcts = append(pcts, pct) },
			filepath.Join(dir, "progress.log"), out, nil)
		if err != nil {
			t.Fatalf("出片失败: %v", err)
		}
		t.Logf("进度序列: %v", pcts)
		if len(pcts) < 3 {
			t.Fatalf("进度回调次数 %d 过少(copyts 下 out_time 口径会长期无回调)", len(pcts))
		}
		for i := 1; i < len(pcts); i++ {
			if pcts[i] < pcts[i-1] {
				t.Fatalf("进度回退: %v", pcts)
			}
		}
		if pcts[0] >= 0.7 || pcts[len(pcts)-1] != 1 {
			t.Fatalf("进度应从低位爬到 1: 首=%v 末=%v(out_time 口径首值即 0.5 起步并提前撞 1)",
				pcts[0], pcts[len(pcts)-1])
		}
	})
	t.Run("插帧新档与减帧音画同步", func(t *testing.T) {
		render := func(t *testing.T, p *dedup.Params, wantMarkers, notWant []string) string {
			dir := t.TempDir()
			out := filepath.Join(dir, "out_001.mp4")
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = true
			cfg.Encoding.Encoder.Codec = "h264_nvenc"
			cfg.Encoding.Encoder.Preset = "p4"
			args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
			joined := strings.Join(args, " ")
			for _, want := range wantMarkers {
				if !strings.Contains(joined, want) {
					t.Fatalf("参数应含 %q: %s", want, joined)
				}
			}
			for _, nw := range notWant {
				if strings.Contains(joined, nw) {
					t.Fatalf("参数不应含 %q: %s", nw, joined)
				}
			}
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
			cmd.Dir = dir
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("出片失败: %v\n%s", err, string(outp))
			}
			return out
		}
		probe := func(t *testing.T, out, wantR string) {
			// 音画同步:视频/音频时长差≤0.3s(帧量化固有偏移实测 +0.16s),总时长不漂移
			vd, ad := probeDuration(t, out, "v:0"), probeDuration(t, out, "a:0")
			if math.Abs(vd-ad) > 0.3 {
				t.Fatalf("音画时长不一致: video=%.3f audio=%.3f", vd, ad)
			}
			if math.Abs(vd-10) > 0.5 {
				t.Fatalf("时长漂移: video=%.3f want=10", vd)
			}
			r, avg := probeFrameRates(t, out)
			if r != wantR || avg != wantR {
				t.Fatalf("非精确 CFR %s: r=%s avg=%s", wantR, r, avg)
			}
		}
		t.Run("重复帧", func(t *testing.T) {
			p := newParams()
			p.FPS = "29.8"
			p.FPSInterp = true
			p.FPSInterpMode = "duplicate"
			out := render(t, p, []string{"minterpolate=mi_mode=dup:fps=29.8"}, []string{"framerate="})
			probe(t, out, "149/5")
		})
		t.Run("黑屏帧", func(t *testing.T) {
			p := newParams()
			p.FPS = "25"
			p.FPSInterp = true
			p.FPSInterpMode = "black"
			p.BlackRatio = 0.02
			p.BlackSeed = 777
			out := render(t, p,
				[]string{"fps=25", "drawbox=x=0:y=0:w=iw:h=ih:color=black:t=fill:enable='lt(random(n+777)"},
				[]string{"framerate=", "minterpolate="})
			probe(t, out, "25/1")
			// 黑帧在整链末尾整帧刷黑(盖色带),blackdetect 默认阈值即可检出
			bd, _ := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
				"-i", out, "-vf", "blackdetect=d=0.02:pix_th=0.10", "-f", "null", "-").CombinedOutput()
			if !strings.Contains(string(bd), "black_start") {
				t.Fatalf("黑屏帧产物未检出黑帧:\n%s", bd)
			}
		})
		t.Run("减帧", func(t *testing.T) {
			p := newParams()
			p.FPS = "18.5"
			p.FPSDrop = true
			out := render(t, p, []string{"fps=18.5"}, []string{"framerate=", "minterpolate="})
			probe(t, out, "37/2")
		})
	})
}

// 7.7 转场时长守恒:转场启用 vs 关闭两次出片。转场路径逐帧精确,补偿后产物
// 总时长贴合名义总长(±1 帧)、音画流时长差 <0.1s(音画同步红线);demuxer 路径
// 既有 B 帧尾刷过读(每段 +3~5 帧),两侧总时长差须在其过读余量内。
func TestTransitionEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func(transitions []dedup.Transition) *dedup.Params {
		return &dedup.Params{
			HeadCut: 0, TargetDuration: 24,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.02, Contrast: 1.0, Brightness: 0, Gamma: 1.0,
			Atempo:      1.0,
			Segments:    []dedup.Segment{{Start: 5, Dur: 8}, {Start: 15, Dur: 8}, {Start: 25, Dur: 8}},
			Transitions: transitions,
		}
	}
	render := func(t *testing.T, p *dedup.Params) (string, string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		input := master
		if len(p.Segments) > 0 && len(p.Transitions) == 0 {
			// 无转场分段走 concat demuxer:清单由 runRender 落盘,e2e 直跑须自写
			input = filepath.Join(dir, "segments.ffconcat")
			if err := writeSegmentList(input, master, p.Segments); err != nil {
				t.Fatal(err)
			}
		}
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, input, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " ")
	}
	off, argsOff := render(t, newParams(nil))
	on, argsOn := render(t, newParams([]dedup.Transition{
		{AfterSeg: 0, Kind: "fade", Frames: 6},
		{AfterSeg: 1, Kind: "dissolve", Frames: 4},
	}))
	// 参数级:关闭走 concat demuxer 原路径;启用走 xfade/acrossfade 拼接,offset=累计名义时长-转场时长
	if !strings.Contains(argsOff, "concatdec_select") || strings.Contains(argsOff, "xfade") {
		t.Fatalf("关闭转场应走 demuxer 原路径: %s", argsOff)
	}
	for _, want := range []string{
		"xfade=transition=fade:duration=0.24:offset=7.76",
		"xfade=transition=dissolve:duration=0.16:offset=15.84",
		"acrossfade=d=0.24", "acrossfade=d=0.16",
	} {
		if !strings.Contains(argsOn, want) {
			t.Fatalf("转场参数缺失 %q: %s", want, argsOn)
		}
	}
	dOffV, dOffA := probeDuration(t, off, "v:0"), probeDuration(t, off, "a:0")
	dOnV, dOnA := probeDuration(t, on, "v:0"), probeDuration(t, on, "a:0")
	t.Logf("关闭转场 v=%.3f a=%.3f;启用转场 v=%.3f a=%.3f", dOffV, dOffA, dOnV, dOnA)
	// 转场路径逐帧精确:补偿后总时长必须贴合名义总长(±1 帧),证明转场不吃时长
	if math.Abs(dOnV-24) > 0.05 || math.Abs(dOnA-24) > 0.05 {
		t.Fatalf("转场产物应贴合名义 24s: v=%.3f a=%.3f", dOnV, dOnA)
	}
	// 音画同步红线:转场产物音画流时长差 <0.1s
	if math.Abs(dOnV-dOnA) > 0.1 {
		t.Fatalf("转场产物音画流时长差超限: %.3f", dOnV-dOnA)
	}
	// demuxer 路径既有 B 帧重排尾刷过读(实测每段 +3~5 帧,锁定路径本阶段不改):
	// 关闭 vs 启用总时长差上限按 段数×0.2s 给余量;音频两侧同为精确 -ss/-t 输入,应逐字一致
	if math.Abs(dOffV-dOnV) > 0.25 {
		t.Fatalf("转场引入的时长漂移超 demuxer 过读余量: off=%.3f on=%.3f", dOffV, dOnV)
	}
	if math.Abs(dOffA-dOnA) > 0.05 {
		t.Fatalf("音频总时长不应因转场改变: off=%.3f on=%.3f", dOffA, dOnA)
	}

	// 硬切+转场混合(仅交界 0 有转场):concat 输出时基被改写为 1/1000000、源片分段
	// 输入是容器 tbn,xfade 又强制两侧一致——曾整图 -22 全链失败;每段 settb 归一后
	// 与纯转场同样逐帧精确、音画流时长差 <0.1s(音画同步红线)。
	mix, argsMix := render(t, newParams([]dedup.Transition{{AfterSeg: 0, Kind: "fade", Frames: 6}}))
	if !strings.Contains(argsMix, "xfade=transition=fade") || !strings.Contains(argsMix, "[x1][v2]concat=n=2:v=1:a=0") {
		t.Fatalf("混合链应同时含 xfade 与 concat 拼接: %s", argsMix)
	}
	dMixV, dMixA := probeDuration(t, mix, "v:0"), probeDuration(t, mix, "a:0")
	t.Logf("混合链 v=%.3f a=%.3f", dMixV, dMixA)
	if math.Abs(dMixV-24) > 0.05 || math.Abs(dMixA-24) > 0.05 {
		t.Fatalf("混合链产物应贴合名义 24s: v=%.3f a=%.3f", dMixV, dMixA)
	}
	if math.Abs(dMixV-dMixA) > 0.1 {
		t.Fatalf("混合链音画流时长差超限: %.3f", dMixV-dMixA)
	}
}

// 10.6/10.7 微裁端到端:full 模式连续窗口拆 3 段、2 处各删 1~2 帧(25fps 0.04/0.08s),
// 产物总时长守恒=TargetDuration。无转场走 concat demuxer(B 帧尾刷过读按段数×0.2s 给余量,
// 音频独立 -ss/-t 精确);带转场走 xfade 精确路径,总时长贴合名义值且音画流时长差 <0.1s 红线。
func TestMicroCutEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func(segs []dedup.Segment, transitions []dedup.Transition) *dedup.Params {
		return &dedup.Params{
			HeadCut: 5, TargetDuration: 24,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.02, Contrast: 1.0, Brightness: 0, Gamma: 1.0,
			Atempo:      1.0,
			Segments:    segs,
			Transitions: transitions,
		}
	}
	render := func(t *testing.T, p *dedup.Params) (string, string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		input := master
		if len(p.Segments) > 0 && len(p.Transitions) == 0 {
			input = filepath.Join(dir, "segments.ffconcat")
			if err := writeSegmentList(input, master, p.Segments); err != nil {
				t.Fatal(err)
			}
		}
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, input, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " ")
	}
	// 连续读窗口 [5, 29.12] 拆 3 段:交界各删 0.04s(1 帧)与 0.08s(2 帧),段时长之和=24
	microSegs := []dedup.Segment{{Start: 5, Dur: 8}, {Start: 13.04, Dur: 8}, {Start: 21.12, Dur: 8}}

	offOut, _ := render(t, newParams(nil, nil))
	microOut, argsMicro := render(t, newParams(microSegs, nil))
	// 参数级:微裁走分段 demuxer 通路;禁 select/aselect 丢帧(10.3)
	if !strings.Contains(argsMicro, "concatdec_select") {
		t.Fatalf("微裁应走 concat demuxer 分段通路: %s", argsMicro)
	}
	if strings.Contains(argsMicro, "aselect") {
		t.Fatalf("aselect 在内置 ffmpeg 上失效,不应再用: %s", argsMicro)
	}
	dOffV, dOffA := probeDuration(t, offOut, "v:0"), probeDuration(t, offOut, "a:0")
	dMicV, dMicA := probeDuration(t, microOut, "v:0"), probeDuration(t, microOut, "a:0")
	t.Logf("无微裁 v=%.3f a=%.3f;微裁 v=%.3f a=%.3f", dOffV, dOffA, dMicV, dMicA)
	// 时长守恒:微裁产物音频精确贴合 24s;视频侧 demuxer 过读余量 3 段×0.2s
	if math.Abs(dMicA-24) > 0.05 {
		t.Fatalf("微裁产物音频应精确贴合名义 24s: %.3f", dMicA)
	}
	if math.Abs(dMicV-dOffV) > 0.65 {
		t.Fatalf("微裁引入的时长漂移超 demuxer 过读余量: off=%.3f micro=%.3f", dOffV, dMicV)
	}

	// 微裁+转场合并(AC7):xfade 精确路径,总时长贴合名义值,音画流时长差 <0.1s 红线
	trOut, argsTr := render(t, newParams(microSegs, []dedup.Transition{
		{AfterSeg: 0, Kind: "fade", Frames: 4},
		{AfterSeg: 1, Kind: "fade", Frames: 4},
	}))
	if !strings.Contains(argsTr, "xfade=transition=fade") || !strings.Contains(argsTr, "acrossfade") {
		t.Fatalf("微裁+转场应走 xfade/acrossfade 拼接: %s", argsTr)
	}
	dTrV, dTrA := probeDuration(t, trOut, "v:0"), probeDuration(t, trOut, "a:0")
	t.Logf("微裁+转场 v=%.3f a=%.3f", dTrV, dTrA)
	if math.Abs(dTrV-24) > 0.05 || math.Abs(dTrA-24) > 0.05 {
		t.Fatalf("微裁+转场产物应贴合名义 24s: v=%.3f a=%.3f", dTrV, dTrA)
	}
	if math.Abs(dTrV-dTrA) > 0.1 {
		t.Fatalf("微裁+转场产物音画流时长差超限: %.3f", dTrV-dTrA)
	}
}

// 8.7 局部扰动回归零差异与窗口选择性:glitch 关闭两次出片逐帧一致(NVENC 同输入
// 确定性 + GLITCH_N=0 常量折叠);开启后窗口前(B 帧参考窗余量外)逐帧一致、
// 窗口内帧必须变化;帧数/时长/音画差不变(只改窗口内块像素,不动时长/帧率/音频)。
// CPU 链嵌图(8.5)另跑一次证明 filtergraph 可解析出片且帧数不变。
func TestBlockGlitchEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func(glitches []dedup.BlockGlitch) *dedup.Params {
		return &dedup.Params{
			TargetDuration: 10, HeadCut: 5,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.05, Contrast: 1.02, Brightness: 0.01, Gamma: 1.01,
			Vibrance: 0.2, CurvesY0: 0.02, CurvesMid: 0.52, CurvesY1: 0.98,
			ColorTemp: true, CtTemperature: 6800, CtMix: 0.3,
			Hue: 2, NoiseStrength: 2, Rotate: 0.5,
			Atempo:        1.0,
			BlockGlitches: glitches,
		}
	}
	render := func(t *testing.T, p *dedup.Params, gpu bool) (string, string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = gpu
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " ")
	}
	framemd5 := func(t *testing.T, path string) []string {
		md, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:v", "-f", "framemd5", "-").Output()
		if err != nil {
			t.Fatalf("framemd5 失败: %v", err)
		}
		var frames []string
		for _, line := range strings.Split(string(md), "\n") {
			if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
				continue
			}
			fields := strings.Fields(line)
			frames = append(frames, fields[len(fields)-1])
		}
		return frames
	}

	// 窗口1=帧[50,52)(T=2.0×25fps),窗口2=帧[150,153);均在 10s/250 帧产物内
	glitches := []dedup.BlockGlitch{
		{T: 2.0, Frames: 2, X: 0.3, Y: 0.3, W: 0.06, H: 0.06, Amp: 0.4, Mode: "mosaic"},
		{T: 6.0, Frames: 3, X: 0.5, Y: 0.5, W: 0.05, H: 0.05, Amp: 0.4, Mode: "bright"},
	}
	offPath, argsOff := render(t, newParams(nil), true)
	off2Path, _ := render(t, newParams(nil), true)
	onPath, argsOn := render(t, newParams(glitches), true)
	if !strings.Contains(argsOn, "program_opencl") || !strings.Contains(argsOff, "program_opencl") {
		t.Fatalf("应走 GPU 链: %s", argsOn)
	}
	offFrames, off2Frames := framemd5(t, offPath), framemd5(t, off2Path)
	if len(offFrames) != 250 {
		t.Fatalf("10s@25fps 应产出 250 帧: %d", len(offFrames))
	}
	for i := range offFrames {
		if offFrames[i] != off2Frames[i] {
			t.Fatalf("零 glitch 两次出片应逐帧一致,帧 %d 不同", i)
		}
	}
	onFrames := framemd5(t, onPath)
	if len(onFrames) != len(offFrames) {
		t.Fatalf("glitch 不得改变帧数: off=%d on=%d", len(offFrames), len(onFrames))
	}
	// 窗口前逐帧一致留出 B 帧参考窗余量:NVENC 默认带 B 帧,窗口前的 B 帧可前向
	// 参考窗内重建帧(实测帧 49 会变化);窗口后帧因 GOP 内参考级联不作逐字断言。
	for i := 0; i < 46; i++ {
		if offFrames[i] != onFrames[i] {
			t.Fatalf("窗口前帧 %d(B 帧余量外)应逐字一致", i)
		}
	}
	diff := 0
	for _, i := range []int{50, 51, 150, 151, 152} {
		if offFrames[i] != onFrames[i] {
			diff++
		}
	}
	if diff == 0 {
		t.Fatal("glitch 窗口内帧必须变化(扰动未落到像素上)")
	}
	t.Logf("窗口内 5 帧中 %d 帧已变化", diff)
	dOffV, dOffA := probeDuration(t, offPath, "v:0"), probeDuration(t, offPath, "a:0")
	dOnV, dOnA := probeDuration(t, onPath, "v:0"), probeDuration(t, onPath, "a:0")
	if math.Abs(dOffV-dOnV) > 0.05 || math.Abs(dOffA-dOnA) > 0.05 {
		t.Fatalf("glitch 不得改变时长: off=%.3f/%.3f on=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA)
	}
	if math.Abs(dOnV-dOnA) > 0.1 {
		t.Fatalf("glitch 产物音画流时长差超限: %.3f", dOnV-dOnA)
	}

	// CPU 链(8.5 嵌图):filtergraph 可解析、出片成功、帧数不变
	cpuPath, cpuArgs := render(t, newParams(glitches), false)
	if strings.Contains(cpuArgs, "program_opencl") {
		t.Fatalf("GPU 色彩关闭时不应走 kernel: %s", cpuArgs)
	}
	for _, want := range []string{"pixelize=w=8:h=8:mode=avg", "between(t\\,2\\,2.08)", "eq=brightness=0.2", "between(t\\,6\\,6.12)"} {
		if !strings.Contains(cpuArgs, want) {
			t.Fatalf("CPU 链 glitch 段缺失 %q: %s", want, cpuArgs)
		}
	}
	if got := len(framemd5(t, cpuPath)); got != 250 {
		t.Fatalf("CPU 链 glitch 不得改变帧数: %d", got)
	}
	dCpuV, dCpuA := probeDuration(t, cpuPath, "v:0"), probeDuration(t, cpuPath, "a:0")
	if math.Abs(dCpuV-dCpuA) > 0.1 {
		t.Fatalf("CPU 链 glitch 产物音画流时长差超限: %.3f", dCpuV-dCpuA)
	}
}

// 9.10 恒定几何补充(R8)开启侧实证:镜像/非对称四边裁切/暗角/旋转过扫全开后
// GPU 与 CPU 双链出片成功、帧数与音画时长差不变、扰动确实落到像素上。
// 全关闭 → 逐帧一致的零差异回归由 TestBlockGlitchEndToEnd 等既有用例覆盖
// (R8 四字段零值时链路与 kernel 逐字恒等,见 TestBuildVideoChainConstGeometry)。
func TestConstGeometryEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func(on bool) *dedup.Params {
		p := &dedup.Params{
			TargetDuration: 10, HeadCut: 5,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.05, Contrast: 1.02, Brightness: 0.01, Gamma: 1.01,
			Vibrance: 0.2, CurvesY0: 0.02, CurvesMid: 0.52, CurvesY1: 0.98,
			ColorTemp: true, CtTemperature: 6800, CtMix: 0.3,
			Hue: 2, NoiseStrength: 2, Rotate: 1.0,
			Atempo: 1.0,
		}
		if on {
			p.Mirror = true
			p.CropOffset = [4]int{10, 2, 1, 9}
			p.Vignette = 0.12
			p.RotateOverscan = 1.04
		}
		return p
	}
	render := func(t *testing.T, p *dedup.Params, gpu bool) (string, string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = gpu
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " ")
	}
	framemd5 := func(t *testing.T, path string) []string {
		md, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:v", "-f", "framemd5", "-").Output()
		if err != nil {
			t.Fatalf("framemd5 失败: %v", err)
		}
		var frames []string
		for _, line := range strings.Split(string(md), "\n") {
			if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
				continue
			}
			fields := strings.Fields(line)
			frames = append(frames, fields[len(fields)-1])
		}
		return frames
	}

	offPath, _ := render(t, newParams(false), true)
	onPath, onArgs := render(t, newParams(true), true)
	if !strings.Contains(onArgs, "program_opencl") {
		t.Fatalf("应走 GPU 链: %s", onArgs)
	}
	for _, want := range []string{"crop=iw-9-2:ih-10-1:9:10", "scale=trunc(iw*sar*1.040000/2)*2", "vignette=angle=PI*0.12", "crop=w='trunc(iw/1.04/2)*2'"} {
		if !strings.Contains(onArgs, want) {
			t.Fatalf("GPU 链 R8 段缺失 %q: %s", want, onArgs)
		}
	}
	if strings.Contains(onArgs, ",hflip") {
		t.Fatalf("GPU 链镜像应由 kernel 承担,不得出现 CPU hflip: %s", onArgs)
	}
	offFrames, onFrames := framemd5(t, offPath), framemd5(t, onPath)
	if len(onFrames) != 250 || len(offFrames) != 250 {
		t.Fatalf("10s@25fps 应产出 250 帧: off=%d on=%d", len(offFrames), len(onFrames))
	}
	same := 0
	for i := range onFrames {
		if onFrames[i] == offFrames[i] {
			same++
		}
	}
	if same == len(onFrames) {
		t.Fatal("R8 全开后产出必须与关闭态不同(扰动未落到像素上)")
	}
	dOffV, dOffA := probeDuration(t, offPath, "v:0"), probeDuration(t, offPath, "a:0")
	dOnV, dOnA := probeDuration(t, onPath, "v:0"), probeDuration(t, onPath, "a:0")
	if math.Abs(dOffV-dOnV) > 0.05 || math.Abs(dOffA-dOnA) > 0.05 {
		t.Fatalf("R8 不得改变时长: off=%.3f/%.3f on=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA)
	}
	if math.Abs(dOnV-dOnA) > 0.1 {
		t.Fatalf("R8 产物音画流时长差超限: %.3f", dOnV-dOnA)
	}

	// CPU 链:hflip 在 rotate 之后色带之前、过扫裁回在 rotate 之后
	cpuPath, cpuArgs := render(t, newParams(true), false)
	if strings.Contains(cpuArgs, "program_opencl") {
		t.Fatalf("GPU 色彩关闭时不应走 kernel: %s", cpuArgs)
	}
	ri, hi, ci := strings.Index(cpuArgs, "rotate="), strings.Index(cpuArgs, ",hflip"), strings.Index(cpuArgs, "crop=w='trunc(iw/1.04/2)*2'")
	if ri < 0 || hi < 0 || ci < 0 || !(ri < ci && ci < hi) {
		t.Fatalf("CPU 链须 rotate→过扫裁回→hflip: %s", cpuArgs)
	}
	if got := len(framemd5(t, cpuPath)); got != 250 {
		t.Fatalf("CPU 链 R8 不得改变帧数: %d", got)
	}
	dCpuV, dCpuA := probeDuration(t, cpuPath, "v:0"), probeDuration(t, cpuPath, "a:0")
	if math.Abs(dCpuV-dCpuA) > 0.1 {
		t.Fatalf("CPU 链 R8 产物音画流时长差超限: %.3f", dCpuV-dCpuA)
	}
}

// 11.6/11.7/11.8 时变色彩漂移(R10)实证:零值两次出片逐帧一致;漂移开启后
// 颜色统计维度(逐帧亮度均值 YAVG)呈时变振荡,显著大于恒定色彩偏移仅抬整体、
// 不增时变方差的基线;CPU/GPU 两链均出片成功、帧数与音画时长差不变;耗时记录日志。
func TestColorDriftEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func() *dedup.Params {
		return &dedup.Params{
			TargetDuration: 10, HeadCut: 5,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.0, Contrast: 1.0, Brightness: 0, Gamma: 1.0,
			Vibrance: 0.2, // 保证 off 态也走 GPU 链
			Atempo:   1.0,
		}
	}
	render := func(t *testing.T, p *dedup.Params, gpu bool) (string, string, time.Duration) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.GPUColorPipeline.Enabled = gpu
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		start := time.Now()
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " "), time.Since(start)
	}
	framemd5 := func(t *testing.T, path string) []string {
		md, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:v", "-f", "framemd5", "-").Output()
		if err != nil {
			t.Fatalf("framemd5 失败: %v", err)
		}
		var frames []string
		for _, line := range strings.Split(string(md), "\n") {
			if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
				continue
			}
			fields := strings.Fields(line)
			frames = append(frames, fields[len(fields)-1])
		}
		return frames
	}
	// 颜色统计维度:逐帧亮度均值(signalstats YAVG)
	yavg := func(t *testing.T, path string) []float64 {
		outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:v", "-vf", "signalstats,metadata=mode=print", "-f", "null", "-").CombinedOutput()
		if err != nil {
			t.Fatalf("signalstats 失败: %v\n%s", err, string(outp))
		}
		var ys []float64
		for _, line := range strings.Split(string(outp), "\n") {
			i := strings.Index(line, "lavfi.signalstats.YAVG=")
			if i < 0 {
				continue
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(line[i+len("lavfi.signalstats.YAVG="):]), 64)
			if err != nil {
				t.Fatalf("YAVG 解析失败: %q", line)
			}
			ys = append(ys, v)
		}
		return ys
	}
	std := func(xs []float64) float64 {
		var m float64
		for _, x := range xs {
			m += x
		}
		m /= float64(len(xs))
		var v float64
		for _, x := range xs {
			v += (x - m) * (x - m)
		}
		return math.Sqrt(v / float64(len(xs)))
	}

	// 11.6 零值回归:三字段全零 → 常量折叠,两次出片逐帧一致
	offPath, offArgs, offCost := render(t, newParams(), true)
	off2Path, _, _ := render(t, newParams(), true)
	if !strings.Contains(offArgs, "program_opencl") {
		t.Fatalf("应走 GPU 链: %s", offArgs)
	}
	offFrames, off2Frames := framemd5(t, offPath), framemd5(t, off2Path)
	if len(offFrames) != 250 {
		t.Fatalf("10s@25fps 应产出 250 帧: %d", len(offFrames))
	}
	for i := range offFrames {
		if offFrames[i] != off2Frames[i] {
			t.Fatalf("零值漂移两次出片应逐帧一致,帧 %d 不同", i)
		}
	}

	// 开启:曝光 ±0.05、色相 ±5°、周期 4s(10s 窗口含 2.5 个周期)
	on := newParams()
	on.ExposureDrift, on.HueDrift, on.DriftPeriod = 0.05, 5, 4
	onPath, onArgs, onCost := render(t, on, true)
	if !strings.Contains(onArgs, "program_opencl") {
		t.Fatalf("漂移开启应走 GPU 链: %s", onArgs)
	}
	onFrames := framemd5(t, onPath)
	if len(onFrames) != len(offFrames) {
		t.Fatalf("漂移不得改变帧数: off=%d on=%d", len(offFrames), len(onFrames))
	}
	same := 0
	for i := range onFrames {
		if onFrames[i] == offFrames[i] {
			same++
		}
	}
	if same == len(onFrames) {
		t.Fatal("漂移开启后产出必须与关闭态不同(扰动未落到像素上)")
	}
	dOffV, dOffA := probeDuration(t, offPath, "v:0"), probeDuration(t, offPath, "a:0")
	dOnV, dOnA := probeDuration(t, onPath, "v:0"), probeDuration(t, onPath, "a:0")
	if math.Abs(dOffV-dOnV) > 0.05 || math.Abs(dOffA-dOnA) > 0.05 {
		t.Fatalf("漂移不得改变时长: off=%.3f/%.3f on=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA)
	}
	if math.Abs(dOnV-dOnA) > 0.1 {
		t.Fatalf("漂移产物音画流时长差超限: %.3f", dOnV-dOnA)
	}

	// 11.7 效果量化:恒定色彩偏移(brightness 常量 +0.05)只抬整体均值,
	// 逐帧 YAVG 标准差与关闭态同量级;时变漂移注入正弦,标准差须显著增大。
	constP := newParams()
	constP.Brightness = 0.05
	constPath, _, _ := render(t, constP, true)
	yOff, yConst, yOn := yavg(t, offPath), yavg(t, constPath), yavg(t, onPath)
	if len(yOff) != 250 || len(yConst) != 250 || len(yOn) != 250 {
		t.Fatalf("YAVG 序列应为 250 帧: %d/%d/%d", len(yOff), len(yConst), len(yOn))
	}
	sOff, sConst, sOn := std(yOff), std(yConst), std(yOn)
	t.Logf("颜色统计维度 YAVG 标准差: 关闭=%.3f 恒定偏移=%.3f 时变漂移=%.3f", sOff, sConst, sOn)
	if sConst > sOff*1.3+0.3 {
		t.Fatalf("恒定偏移不应显著增加时变方差: off=%.3f const=%.3f", sOff, sConst)
	}
	if sOn < sConst*1.5 && sOn < sConst+2.0 {
		t.Fatalf("时变漂移的颜色统计增量不显著: const=%.3f drift=%.3f", sConst, sOn)
	}

	// CPU 链:eq/hue 正弦表达式生效,出片成功、帧数不变
	cpuPath, cpuArgs, cpuCost := render(t, on, false)
	if strings.Contains(cpuArgs, "program_opencl") {
		t.Fatalf("GPU 色彩关闭时不应走 kernel: %s", cpuArgs)
	}
	for _, want := range []string{"brightness='0+0.05*sin(2*PI*t/4)'", "eval=frame", "hue=h='0+5*sin(2*PI*t/4)'"} {
		if !strings.Contains(cpuArgs, want) {
			t.Fatalf("CPU 链漂移段缺失 %q: %s", want, cpuArgs)
		}
	}
	if got := len(framemd5(t, cpuPath)); got != 250 {
		t.Fatalf("CPU 链漂移不得改变帧数: %d", got)
	}
	dCpuV, dCpuA := probeDuration(t, cpuPath, "v:0"), probeDuration(t, cpuPath, "a:0")
	if math.Abs(dCpuV-dCpuA) > 0.1 {
		t.Fatalf("CPU 链漂移产物音画流时长差超限: %.3f", dCpuV-dCpuA)
	}
	yCpu := yavg(t, cpuPath)
	t.Logf("CPU 链 YAVG 标准差=%.3f", std(yCpu))
	if std(yCpu) < sConst*1.5 && std(yCpu) < sConst+2.0 {
		t.Fatalf("CPU 链时变漂移的颜色统计增量不显著: %.3f", std(yCpu))
	}

	// 11.8 出片耗时记录(单路 10s 窗口;12 路吞吐口径由任务 1.7 实测结论锁定)
	t.Logf("出片耗时: GPU关闭=%v GPU漂移=%v CPU漂移=%v", offCost, onCost, cpuCost)
}

// 14.6/14.8/14.9 R12 变调端到端:变调启用产物总时长不变(R12.4)、音频流确实被扰动、
// 视频流逐帧不变(音频侧改动不得触碰画面)、零值回归两次出片逐样本一致(R12.8)、
// atempo=1 与 atempo≠1 两档音画流时长差 <0.1s 红线(14.9)。
func TestPitchEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func() *dedup.Params {
		return &dedup.Params{
			TargetDuration: 10, HeadCut: 5,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.0, Contrast: 1.0, Brightness: 0, Gamma: 1.0,
			Atempo: 1.0,
		}
	}
	render := func(t *testing.T, p *dedup.Params) (string, string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " ")
	}
	audioMD5 := func(t *testing.T, path string) string {
		outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:a", "-f", "md5", "-").Output()
		if err != nil {
			t.Fatalf("音频 md5 失败: %v", err)
		}
		return strings.TrimSpace(string(outp))
	}
	videoMD5 := func(t *testing.T, path string) string {
		outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:v", "-f", "md5", "-").Output()
		if err != nil {
			t.Fatalf("视频 md5 失败: %v", err)
		}
		return strings.TrimSpace(string(outp))
	}

	// 14.8 零值回归:变调零值两次出片音频逐样本一致
	offPath, offArgs := render(t, newParams())
	off2Path, _ := render(t, newParams())
	if strings.Contains(offArgs, "asetrate") || strings.Contains(offArgs, "async") {
		t.Fatalf("零值变调不得出现 asetrate/async: %s", offArgs)
	}
	if audioMD5(t, offPath) != audioMD5(t, off2Path) {
		t.Fatal("零值变调两次出片音频应逐样本一致")
	}
	dOffV, dOffA := probeDuration(t, offPath, "v:0"), probeDuration(t, offPath, "a:0")

	// 14.6 变调启用:+0.3 半音,产物总时长不变,音频流改变,视频流逐帧不变
	on := newParams()
	on.PitchSemitone, on.Asetrate, on.Aresample = 0.3, 44871, 44100
	onPath, onArgs := render(t, on)
	if !strings.Contains(onArgs, "aresample=44100,asetrate=44871,aresample=44100,atempo=") {
		t.Fatalf("变调链不符定式: %s", onArgs)
	}
	if strings.Contains(onArgs, "async") {
		t.Fatalf("不得使用 aresample async(n8.0 已移除): %s", onArgs)
	}
	dOnV, dOnA := probeDuration(t, onPath, "v:0"), probeDuration(t, onPath, "a:0")
	if math.Abs(dOffV-dOnV) > 0.05 || math.Abs(dOffA-dOnA) > 0.05 {
		t.Fatalf("变调不得改变总时长: off=%.3f/%.3f on=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA)
	}
	if math.Abs(dOnV-dOnA) > 0.1 {
		t.Fatalf("变调产物音画流时长差超限: %.3f", dOnV-dOnA)
	}
	if audioMD5(t, offPath) == audioMD5(t, onPath) {
		t.Fatal("变调启用后音频流必须改变(扰动未落到样本上)")
	}
	if videoMD5(t, offPath) != videoMD5(t, onPath) {
		t.Fatal("音频侧变调不得触碰视频流(画面应逐帧不变)")
	}

	// 14.9 atempo≠1 档:微变速×变调叠加,两流时长仍同系数缩放、音画差不超限
	p2 := newParams()
	p2.Atempo = 1.001
	p2.PitchSemitone, p2.Asetrate, p2.Aresample = 0.3, 44871, 44100
	p2Path, p2Args := render(t, p2)
	if strings.Count(p2Args, "atempo=") != 1 {
		t.Fatalf("全链只允许一组 atempo: %s", p2Args)
	}
	if !strings.Contains(p2Args, "setpts=PTS/1.001") {
		t.Fatalf("视频 setpts 只补偿微变速: %s", p2Args)
	}
	dP2V, dP2A := probeDuration(t, p2Path, "v:0"), probeDuration(t, p2Path, "a:0")
	if math.Abs(dP2V-dOffV/1.001) > 0.05 || math.Abs(dP2A-dOffA/1.001) > 0.05 {
		t.Fatalf("微变速×变调两流应同系数缩放: off=%.3f/%.3f p2=%.3f/%.3f", dOffV, dOffA, dP2V, dP2A)
	}
	if math.Abs(dP2V-dP2A) > 0.1 {
		t.Fatalf("微变速×变调产物音画流时长差超限: %.3f", dP2V-dP2A)
	}
	t.Logf("时长: off=%.3f/%.3f pitch=%.3f/%.3f pitch+atempo=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA, dP2V, dP2A)
}

// 15.x R11 多点均衡+立体声宽度端到端:零值逐样本回归、开启档出片与链参数、
// 音频流改变/视频流零触碰、时长与音画红线。
func TestStereoEqEndToEnd(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	newParams := func() *dedup.Params {
		return &dedup.Params{
			TargetDuration: 10, HeadCut: 5,
			PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
			Saturation: 1.0, Contrast: 1.0, Brightness: 0, Gamma: 1.0,
			Atempo: 1.0,
		}
	}
	render := func(t *testing.T, p *dedup.Params) (string, string) {
		dir := t.TempDir()
		out := filepath.Join(dir, "out_001.mp4")
		cfg := configfixture.FullConfig()
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out, strings.Join(args, " ")
	}
	audioMD5 := func(t *testing.T, path string) string {
		outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:a", "-f", "md5", "-").Output()
		if err != nil {
			t.Fatalf("音频 md5 失败: %v", err)
		}
		return strings.TrimSpace(string(outp))
	}
	videoMD5 := func(t *testing.T, path string) string {
		outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
			"-i", path, "-map", "0:v", "-f", "md5", "-").Output()
		if err != nil {
			t.Fatalf("视频 md5 失败: %v", err)
		}
		return strings.TrimSpace(string(outp))
	}

	// 零值回归:立体声/均衡零值两次出片音频逐样本一致,链中不出现 equalizer/extrastereo
	offPath, offArgs := render(t, newParams())
	off2Path, _ := render(t, newParams())
	if strings.Contains(offArgs, "equalizer") || strings.Contains(offArgs, "extrastereo") {
		t.Fatalf("零值不得出现 equalizer/extrastereo: %s", offArgs)
	}
	if audioMD5(t, offPath) != audioMD5(t, off2Path) {
		t.Fatal("零值两次出片音频应逐样本一致")
	}
	dOffV, dOffA := probeDuration(t, offPath, "v:0"), probeDuration(t, offPath, "a:0")

	// 开启:宽度 1.1 + 两个频点注入增益,出片成功、时长不变、音频变、视频逐帧不变
	on := newParams()
	on.StereoWidth = 1.1
	on.EqBands = []int{80, 250, 800, 2500, 8000}
	on.EqGains = []float64{1.5, 0, -2, 0, 0}
	onPath, onArgs := render(t, on)
	for _, want := range []string{"equalizer=f=80:width_type=q:w=1:g=1.5", "equalizer=f=800:width_type=q:w=1:g=-2", "extrastereo=m=1.1"} {
		if !strings.Contains(onArgs, want) {
			t.Fatalf("开启档链缺失 %q: %s", want, onArgs)
		}
	}
	if strings.Contains(onArgs, "equalizer=f=250") {
		t.Fatalf("零增益频点不得出链: %s", onArgs)
	}
	dOnV, dOnA := probeDuration(t, onPath, "v:0"), probeDuration(t, onPath, "a:0")
	if math.Abs(dOffV-dOnV) > 0.05 || math.Abs(dOffA-dOnA) > 0.05 {
		t.Fatalf("均衡/宽度不得改变总时长: off=%.3f/%.3f on=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA)
	}
	if math.Abs(dOnV-dOnA) > 0.1 {
		t.Fatalf("产物音画流时长差超限: %.3f", dOnV-dOnA)
	}
	if audioMD5(t, offPath) == audioMD5(t, onPath) {
		t.Fatal("开启后音频流必须改变(扰动未落到样本上)")
	}
	if videoMD5(t, offPath) != videoMD5(t, onPath) {
		t.Fatal("音频侧均衡/宽度不得触碰视频流(画面应逐帧不变)")
	}

	// 恒等点:m=1 不出链,仅均衡段生效
	eq := newParams()
	eq.StereoWidth = 1.0
	eq.EqBands = []int{250}
	eq.EqGains = []float64{1.2}
	eqPath, eqArgs := render(t, eq)
	if strings.Contains(eqArgs, "extrastereo") {
		t.Fatalf("m=1 恒等点须跳过 extrastereo: %s", eqArgs)
	}
	if !strings.Contains(eqArgs, "equalizer=f=250:width_type=q:w=1:g=1.2") {
		t.Fatalf("单点均衡链缺失: %s", eqArgs)
	}
	dEqV, dEqA := probeDuration(t, eqPath, "v:0"), probeDuration(t, eqPath, "a:0")
	if math.Abs(dEqV-dEqA) > 0.1 {
		t.Fatalf("单点均衡产物音画流时长差超限: %.3f", dEqV-dEqA)
	}
	t.Logf("时长: off=%.3f/%.3f on=%.3f/%.3f eq-only=%.3f/%.3f", dOffV, dOffA, dOnV, dOnA, dEqV, dEqA)
}

// 12.7/12.8 R9 镜头吸附端到端:真实母带单轮扫描出边界(耗时可观测),
// GenParams 吸附抽参(至少一段两端落在边界上),走既有 .ffconcat 通路出片,
// 音画流时长差 <0.1s 红线 + 总时长贴合名义值(demuxer B 帧尾刷过读按段数×0.2s 给余量)。
func TestShotAlignEndToEnd(t *testing.T) {
	masterPath := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(masterPath); err != nil {
		t.Skip("无测试母带")
	}
	r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
	ctx := context.Background()
	masterDur := probeDuration(t, masterPath, "v:0")

	t0 := time.Now()
	an, err := master.Analyze(ctx, r, masterPath, 0.3, master.BadDetect{})
	if err != nil {
		t.Fatalf("镜头扫描失败: %v", err)
	}
	t.Logf("镜头扫描: %d 个边界,耗时 %.2fs(母带 %.1fs)", len(an.Shots), time.Since(t0).Seconds(), masterDur)
	if len(an.Shots) == 0 {
		t.Fatal("clip45 应检出镜头边界")
	}

	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 3, Max: 3}
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 30, Max: 30}
	cfg.Master.ShotAlignment.ShuffleAlignShot = true
	cfg.Master.ShotAlignment.SceneThreshold = 0.3
	cfg.Master.Transition.Probability = 0 // 走 concat demuxer 既有通路

	onBoundary := func(v float64) bool {
		for _, s := range an.Shots {
			if math.Abs(v-s.T) < 0.051 {
				return true
			}
		}
		return false
	}
	var p *dedup.Params
	snapped, seed := 0, 0
	for i := 0; i < 40; i++ {
		cand := dedup.GenParams(rand.New(rand.NewSource(int64(i))), cfg, masterDur, an.Shots, nil, nil)
		n := 0
		for _, s := range cand.Segments {
			if onBoundary(s.Start) && onBoundary(s.Start+s.Dur) {
				n++
			}
		}
		if n > snapped {
			p, snapped, seed = cand, n, i
		}
		if snapped >= 2 {
			break
		}
	}
	if p == nil || snapped == 0 {
		t.Fatal("40 个种子内无任何吸附段")
	}
	t.Logf("吸附段 %d/%d(seed %d): %+v", snapped, len(p.Segments), seed, p.Segments)

	render := func(p *dedup.Params, name string) string {
		dir := t.TempDir()
		out := filepath.Join(dir, name)
		listPath := filepath.Join(dir, "segments.ffconcat")
		if err := writeSegmentList(listPath, masterPath, p.Segments); err != nil {
			t.Fatal(err)
		}
		enc := configfixture.FullConfig()
		enc.Encoding.Encoder.Codec = "h264_nvenc"
		enc.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, enc, enc.Encoding.Encoder.Codec, enc.Encoding.Encoder.Preset, masterPath, listPath, out, dir, TextLayers{})
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		return out
	}
	// 同种子关闭档:demuxer 路径基线(既有 B 帧重排尾刷过读,阶段4 实测每段 +3~5 帧已登记)
	offCfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	offCfg.Master.Cropping.Mode = "shuffle"
	offCfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 3, Max: 3}
	offCfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 30, Max: 30}
	offCfg.Master.Transition.Probability = 0
	off := dedup.GenParams(rand.New(rand.NewSource(int64(seed))), offCfg, masterDur, an.Shots, nil, nil)

	outOn, outOff := render(p, "shotalign_on.mp4"), render(off, "shotalign_off.mp4")
	dv, da := probeDuration(t, outOn, "v:0"), probeDuration(t, outOn, "a:0")
	ov, oa := probeDuration(t, outOff, "v:0"), probeDuration(t, outOff, "a:0")
	actual := 0.0
	for _, s := range p.Segments {
		actual += s.Dur
	}
	t.Logf("吸附 v=%.3f a=%.3f 实际总长 %.2f;关闭档 v=%.3f a=%.3f", dv, da, actual, ov, oa)
	// demuxer 路径既有 B 帧重排尾刷过读(阶段4 实测每段 +3~5 帧,本阶段不改):
	// 音画差全部来自视频过读,余量按段数×0.2s;吸附只改段边界位置,不新增机制
	margin := float64(len(p.Segments)) * 0.2
	if math.Abs(dv-da) > margin {
		t.Fatalf("吸附产物音画差超 demuxer 过读余量(%.2fs): %.3f", margin, dv-da)
	}
	// 音频走独立 -ss/-t 精确通路:必须贴合实际段总长(±0.05s),吸附不得使其漂移
	if math.Abs(da-actual) > 0.05 {
		t.Fatalf("吸附产物音频总时长漂移: a=%.3f 实际 %.2f", da, actual)
	}
}

// 13.9/13.10 R2.B 帧缺陷避开端到端:构造含中段黑场(28s 真实+2s 黑场+30s 真实)的母带,
// 单轮扫描检出缺陷区间 → GenParams 避开抽参(40 种子无一段相交,关闭档对照必撞)
// → 走既有 .ffconcat 通路出片 → 产物黑帧区间数 0 ≤ 母带 1(13.10),
// 音画流时长差按 demuxer 过读余量(段数×0.2s)、音频贴合实际段总长 ±0.05s(13.9)。
func TestAvoidBadFramesEndToEnd(t *testing.T) {
	src := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(src); err != nil {
		t.Skip("无测试母带")
	}
	r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
	ctx := context.Background()

	// 构造样本:28s 真实 + 2s 黑场 + 30s 真实 = 60s,配 440Hz 正弦音轨
	dir := t.TempDir()
	masterPath := filepath.Join(dir, "master_black.mp4")
	mk := ffmpeg.HiddenCommand(ctx, r.FFmpeg,
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:d=60",
		"-i", src,
		"-f", "lavfi", "-i", "color=black:s=320x576:r=25:d=2",
		"-filter_complex", "[1:v]trim=5:33,setpts=PTS-STARTPTS,scale=320:576,setsar=1[v1];[2:v]setsar=1[bk];[1:v]trim=5:35,setpts=PTS-STARTPTS,scale=320:576,setsar=1[v2];[v1][bk][v2]concat=n=3:v=1[out]",
		"-map", "[out]", "-map", "0:a", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "30", "-c:a", "aac", "-t", "60", masterPath)
	if out, err := mk.CombinedOutput(); err != nil {
		t.Fatalf("构造样本失败: %v\n%s", err, out)
	}
	masterDur := probeDuration(t, masterPath, "v:0")

	t0 := time.Now()
	an, err := master.Analyze(ctx, r, masterPath, 0.9, master.BadDetect{
		Enable: true, BlackMinDur: 0.5, BlackPixTh: 0.10, FreezeMinDur: 1.0,
	})
	if err != nil {
		t.Fatalf("母带扫描失败: %v", err)
	}
	blacks := dedup.BlackIntervals(an.Bads)
	t.Logf("母带扫描: 黑帧区间 %d 处 %+v,静帧 %d 处,耗时 %.2fs", len(blacks), blacks, len(an.Bads)-len(blacks), time.Since(t0).Seconds())
	if len(blacks) != 1 {
		t.Fatalf("样本应检出 1 处黑帧区间: %+v", blacks)
	}
	if math.Abs(blacks[0].Start-28) > 0.3 || math.Abs(blacks[0].End-30) > 0.3 {
		t.Fatalf("黑帧区间位置异常: %+v", blacks[0])
	}
	bk := blacks[0]
	intersects := func(s dedup.Segment) bool { return s.Start < bk.End && s.Start+s.Dur > bk.Start }

	mkCfg := func(avoid bool) *config.Config {
		cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
		cfg.Master.Cropping.Mode = "shuffle"
		cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 3, Max: 3}
		cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 18, Max: 18}
		cfg.Master.BadFrameAvoidance.AvoidBadFrames = avoid
		cfg.Master.Transition.Probability = 0 // 走 concat demuxer 既有通路
		return cfg
	}
	onCfg := mkCfg(true)
	var p *dedup.Params
	cleanSegs, totalSegs, fallbackLogs := 0, 0, 0
	for i := 0; i < 40; i++ {
		var logs []string
		logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		cand := dedup.GenParams(rand.New(rand.NewSource(int64(i))), onCfg, masterDur, nil, an.Bads, logf)
		clean := true
		for _, s := range cand.Segments {
			totalSegs++
			if intersects(s) {
				clean = false
			} else {
				cleanSegs++
			}
		}
		for _, l := range logs {
			if strings.Contains(l, "避开失败") {
				fallbackLogs++
			}
		}
		if clean && p == nil {
			p = cand
		}
	}
	t.Logf("避开命中: %d/%d 段干净,段级回退日志 %d 条", cleanSegs, totalSegs, fallbackLogs)
	if p == nil {
		t.Fatal("40 种子内无全干净参数组")
	}
	// 黑场居母带中段、可用窗远大于段长:重抽+平移必可行,应 100% 干净且零回退日志
	if cleanSegs != totalSegs {
		t.Fatalf("避开应 100%% 命中: %d/%d", cleanSegs, totalSegs)
	}
	if fallbackLogs != 0 {
		t.Fatalf("不应有段级回退: %d 条", fallbackLogs)
	}
	offHit := false
	for i := 0; i < 40; i++ {
		cand := dedup.GenParams(rand.New(rand.NewSource(int64(i))), mkCfg(false), masterDur, nil, nil, nil)
		for _, s := range cand.Segments {
			if intersects(s) {
				offHit = true
			}
		}
	}
	if !offHit {
		t.Fatal("对照组 40 种子无一撞黑帧区间,样本或断言设计失效")
	}

	// 出片(避开档 seed 0 参数)
	out := filepath.Join(dir, "avoid_on.mp4")
	listPath := filepath.Join(dir, "segments.ffconcat")
	if err := writeSegmentList(listPath, masterPath, p.Segments); err != nil {
		t.Fatal(err)
	}
	enc := configfixture.FullConfig()
	enc.Encoding.Encoder.Codec = "h264_nvenc"
	enc.Encoding.Encoder.Preset = "p4"
	args := buildArgs(p, enc, enc.Encoding.Encoder.Codec, enc.Encoding.Encoder.Preset, masterPath, listPath, out, dir, TextLayers{})
	cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`, args...)
	cmd.Dir = dir
	if outp, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("出片失败: %v\n%s", err, string(outp))
	}

	dv, da := probeDuration(t, out, "v:0"), probeDuration(t, out, "a:0")
	actual := 0.0
	for _, s := range p.Segments {
		actual += s.Dur
	}
	t.Logf("避开产物 v=%.3f a=%.3f 实际总长 %.2f", dv, da, actual)
	margin := float64(len(p.Segments)) * 0.2
	if math.Abs(dv-da) > margin {
		t.Fatalf("避开产物音画差超 demuxer 过读余量(%.2fs): %.3f", margin, dv-da)
	}
	if math.Abs(da-actual) > 0.05 {
		t.Fatalf("避开产物音频总时长漂移: a=%.3f 实际 %.2f", da, actual)
	}

	// 13.10 效果断言:产物黑帧区间数 ≤ 母带(此处应为 0,段全部避开黑场)
	bd, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg\ffmpeg.exe`,
		"-i", out, "-vf", "blackdetect=d=0.5:pix_th=0.10", "-an", "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("产物 blackdetect 失败: %v\n%s", err, bd)
	}
	if n := strings.Count(string(bd), "black_start"); n > len(blacks) {
		t.Fatalf("产物黑帧区间 %d 处 > 母带 %d 处", n, len(blacks))
	} else {
		t.Logf("产物黑帧区间 %d 处(母带 %d 处)", n, len(blacks))
	}
}
