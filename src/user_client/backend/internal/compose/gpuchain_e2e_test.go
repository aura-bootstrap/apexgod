package compose

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
)

// probeDuration ffprobe 取指定流(v:0/a:0)时长(秒)。
func probeDuration(t *testing.T, path, sel string) float64 {
	t.Helper()
	outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffprobe.exe`,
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
	outp, err := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffprobe.exe`,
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
		cfg := config.Default()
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
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`, args...)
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
		cfg := config.Default()
		cfg.Encoding.GPUColorPipeline.Enabled = true
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		args := buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, master, master, out, dir, TextLayers{})
		if !strings.Contains(strings.Join(args, " "), "program_opencl") {
			t.Fatalf("应走 GPU 链: %s", strings.Join(args, " "))
		}
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`, args...)
		cmd.Dir = dir
		if outp, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("出片失败: %v\n%s", err, string(outp))
		}
		bd, _ := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`,
			"-i", out, "-vf", "blackdetect=d=0.5:pix_th=0.10", "-f", "null", "-").CombinedOutput()
		if strings.Contains(string(bd), "black_start") {
			t.Fatalf("噪点关闭产物出现 ≥0.5s 黑屏:\n%s", bd)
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
		cfg := config.Default()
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
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`, args...)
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
		cfg := config.Default()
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
		cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`, args...)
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
		cfg := config.Default()
		cfg.Encoding.GPUColorPipeline.Enabled = true
		cfg.Encoding.Encoder.Codec = "h264_nvenc"
		cfg.Encoding.Encoder.Preset = "p4"
		r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin`)
		build := func(codec, preset string, allowGPUColor bool) []string {
			return buildArgsWithGPU(p, cfg, codec, preset, master, listPath, out, dir, TextLayers{}, allowGPUColor)
		}
		var pcts []float64
		err := r.RunEncode(context.Background(), cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, build,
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
			cfg := config.Default()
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
			cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`, args...)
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
			bd, _ := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`,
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
