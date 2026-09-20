package compose

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
)

func finishTestRunner(t *testing.T) *ffmpeg.Runner {
	t.Helper()
	dir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if dir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for isolated video integration")
	}
	return ffmpeg.NewRunner(dir)
}
func finishTestCommand(t *testing.T, exe string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := ffmpeg.HiddenCommand(ctx, exe, args...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("media command failed: %v; args=%q", err, args)
	}
	return out
}
func makeFinishVideo(t *testing.T, r *ffmpeg.Runner, path, color, size string, duration float64, hz int) {
	t.Helper()
	a := []string{"-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("color=c=%s:s=%s:r=25:d=%g", color, size, duration)}
	if hz > 0 {
		a = append(a, "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000:duration=%g", hz, duration))
	}
	a = append(a, "-c:v", "libx264", "-preset", "ultrafast", "-crf", "18", "-pix_fmt", "yuv420p")
	if hz > 0 {
		a = append(a, "-c:a", "aac")
	}
	a = append(a, path)
	finishTestCommand(t, r.FFmpeg, a...)
}
func finishPixel(t *testing.T, r *ffmpeg.Runner, path string, sec float64, x, y, w int) [3]int {
	t.Helper()
	b := finishTestCommand(t, r.FFmpeg, "-v", "error", "-ss", fmt.Sprint(sec), "-i", path, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1")
	i := (y*w + x) * 3
	if len(b) < i+3 {
		t.Fatal("decoded frame too short")
	}
	return [3]int{int(b[i]), int(b[i+1]), int(b[i+2])}
}
func finishAudio(t *testing.T, r *ffmpeg.Runner, path string, sec float64) (float64, int) {
	t.Helper()
	b := finishTestCommand(t, r.FFmpeg, "-v", "error", "-ss", fmt.Sprint(sec), "-i", path, "-t", "0.25", "-vn", "-ac", "1", "-ar", "48000", "-f", "s16le", "pipe:1")
	cross, peak, previous := 0, 0, 0
	for i := 0; i+1 < len(b); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(b[i:])))
		if previous <= 0 && v > 0 {
			cross++
		}
		if absFinish(v) > peak {
			peak = absFinish(v)
		}
		previous = v
	}
	return float64(cross) * 4, peak
}
func absFinish(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
func finishTestConfig(dir string) (*config.Config, *dedup.Params) {
	cfg := config.Default()
	cfg.OutDir = dir
	cfg.OutName = "result-{seq:03d}.mp4"
	cfg.Encoding.Encoder.Codec = "libx264"
	cfg.Encoding.Encoder.Preset = "ultrafast"
	cfg.Encoding.Encoder.TimeoutSec = 90
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
	p := &dedup.Params{FullDuration: 3.24, TargetDuration: 3, FPS: "25", ScaleFactor: 1, Saturation: 1, Contrast: 1, Gamma: 1, Atempo: 1, CRF: 18}
	return cfg, p
}

func TestFinishingEndToEnd(t *testing.T) {
	r := finishTestRunner(t)
	dir := t.TempDir()
	body, intro, outro := filepath.Join(dir, "body.mp4"), filepath.Join(dir, "intro.mp4"), filepath.Join(dir, "outro.mp4")
	makeFinishVideo(t, r, body, "blue", "320x240", 3.24, 600)
	makeFinishVideo(t, r, intro, "red", "120x240", 1, 300)
	makeFinishVideo(t, r, outro, "green", "400x200", 1.4, 0)
	templates := filepath.Join(dir, "templates")
	os.Mkdir(templates, 0700)
	// Two color phases verify that the template starts at frame zero after
	// the delay (not just hidden during the first N seconds), then loops.
	finishTestCommand(t, r.FFmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "color=red@0.5:s=80x60:r=25:d=0.2,format=argb",
		"-f", "lavfi", "-i", "color=green@0.5:s=80x60:r=25:d=0.2,format=argb",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0[v]", "-map", "[v]", "-c:v", "qtrle", "-pix_fmt", "argb", filepath.Join(templates, "alpha.mov"))
	cfg, p := finishTestConfig(dir)
	cfg.Clip.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: intro, OutroEnabled: true, OutroPath: outro}
	cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: 0.6, Opacity: 0.5}
	ctx, err := prepareFinishingAt(context.Background(), cfg, installTestTemplates(t, cfg, templates))
	if err != nil {
		t.Fatal(err)
	}
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
	var progress []float64
	out, err := Version(ctx, r, p, 1, "", "test", cfg, body, dir, func(msg string) { t.Log(msg) }, nil, func(v float64) { progress = append(progress, v) })
	if err != nil {
		logs, _ := filepath.Glob(filepath.Join(dir, "*.log*"))
		for _, name := range logs {
			b, _ := os.ReadFile(name)
			t.Logf("%s\n%s", name, b)
		}
		t.Fatal(err)
	}
	info, err := probeFinishMedia(ctx, r, out)
	if err != nil || math.Abs(info.duration-5.64) > 0.05 || info.width != 320 || info.height != 240 || !info.audio {
		t.Fatalf("output=%+v err=%v", info, err)
	}
	check := func(label string, sec float64, condition func([3]int) bool) {
		got := finishPixel(t, r, out, sec, 160, 120, 320)
		if !condition(got) {
			t.Fatalf("%s pixel=%v at %g", label, got, sec)
		}
	}
	check("intro", 0.32, func(p [3]int) bool { return p[0] > 200 && p[1] < 30 && p[2] < 30 })
	check("body before delay", 1.2, func(p [3]int) bool { return p[0] < 25 && p[1] < 25 && p[2] > 210 })
	check("template first red frame", 1.64, func(p [3]int) bool { return p[0] > 40 && p[0] < 90 && p[1] < 25 && p[2] > 160 })
	check("template second green phase", 1.84, func(p [3]int) bool { return p[0] < 25 && p[1] > 20 && p[2] > 160 })
	check("template loop", 2.04, func(p [3]int) bool { return p[0] > 40 && p[1] < 25 && p[2] > 160 })
	check("outro untouched", 4.6, func(p [3]int) bool { return p[0] < 25 && p[1] > 90 && p[2] < 25 })
	edge := finishPixel(t, r, out, 0.32, 5, 120, 320)
	if edge[0]+edge[1]+edge[2] > 30 {
		t.Fatalf("intro should be letterboxed: %v", edge)
	}
	f0, _ := finishAudio(t, r, out, 0.3)
	f1, _ := finishAudio(t, r, out, 1.3)
	_, silent := finishAudio(t, r, out, 4.6)
	if math.Abs(f0-300) > 12 || math.Abs(f1-600) > 12 || silent > 20 {
		t.Fatalf("audio intro=%v body=%v silent=%v", f0, f1, silent)
	}
	for i := 1; i < len(progress); i++ {
		if progress[i]+0.001 < progress[i-1] {
			t.Fatalf("progress regressed: %v", progress)
		}
	}
	if len(progress) == 0 || progress[len(progress)-1] < 0.99 {
		t.Fatalf("progress=%v", progress)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".fengshen-finish-*.mp4"))
	if len(left) != 0 {
		t.Fatalf("temporary outputs left: %v", left)
	}
}

func TestFinishingActualCSJ(t *testing.T) {
	r := finishTestRunner(t)
	sample := os.Getenv("CSJ_FIXTURE")
	if sample == "" {
		t.Skip("set CSJ_FIXTURE to a copied sandbox sample")
	}
	dir := t.TempDir()
	templates := filepath.Join(dir, "templates")
	os.Mkdir(templates, 0700)
	data, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(templates, "sample.csj"), data, 0600); err != nil {
		t.Fatal(err)
	}
	body := filepath.Join(dir, "body.mp4")
	makeFinishVideo(t, r, body, "blue", "320x240", 3.24, 600)
	cfg, p := finishTestConfig(dir)
	cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: 0.6, Opacity: 0.5}
	ctx, err := prepareFinishingAt(context.Background(), cfg, installTestTemplates(t, cfg, templates))
	if err != nil {
		t.Fatal(err)
	}
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
	out, err := Version(ctx, r, p, 1, "", "test", cfg, body, dir, func(msg string) { t.Log(msg) }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := probeFinishMedia(ctx, r, out)
	if err != nil || math.Abs(info.duration-3.24) > 0.05 {
		t.Fatalf("output=%+v err=%v", info, err)
	}
	finishTestCommand(t, r.FFmpeg, "-v", "error", "-i", out, "-f", "null", "-")
	left, _ := filepath.Glob(filepath.Join(dir, "fusion-*"))
	if len(left) != 0 {
		t.Fatalf("decrypted temp not removed: %v", left)
	}
}

func TestFinishingPreservesDisplayAspectAndAudioOffset(t *testing.T) {
	r := finishTestRunner(t)
	dir := t.TempDir()
	body, intro := filepath.Join(dir, "body.mp4"), filepath.Join(dir, "anamorphic.mp4")
	makeFinishVideo(t, r, body, "blue", "320x240", 3.24, 600)
	finishTestCommand(t, r.FFmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "color=red:s=720x576:r=25:d=2",
		"-itsoffset", "0.5", "-f", "lavfi", "-i", "sine=frequency=300:sample_rate=48000:duration=1.5",
		"-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=48000:duration=2",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-vf", "setsar=16/15", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", intro)
	cfg, p := finishTestConfig(dir)
	cfg.Clip.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: intro}
	ctx, err := PrepareFinishing(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
	out, err := Version(ctx, r, p, 1, "", "test", cfg, body, dir, func(s string) { t.Log(s) }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	edge := finishPixel(t, r, out, 0.1, 2, 120, 320)
	if edge[0] < 200 || edge[1] > 30 || edge[2] > 30 {
		t.Fatalf("4:3 display must fill 4:3 canvas, got side bar %v", edge)
	}
	_, earlyPeak := finishAudio(t, r, out, 0.1)
	freq, latePeak := finishAudio(t, r, out, 0.8)
	if earlyPeak > 20 || latePeak < 500 || math.Abs(freq-300) > 12 {
		t.Fatalf("audio offset lost: early=%d late=%d frequency=%g", earlyPeak, latePeak, freq)
	}
}

func installTestTemplates(t *testing.T, cfg *config.Config, templates string) string {
	t.Helper()
	root := t.TempDir()
	dst := filepath.Join(root, "data", "template_fusion", cfg.Overlay.TemplateFusion.Mode)
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(templates)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.Link(filepath.Join(templates, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestFinishingCancellationRemovesIntermediateOutput(t *testing.T) {
	r := finishTestRunner(t)
	dir := t.TempDir()
	body := filepath.Join(dir, "body.mp4")
	makeFinishVideo(t, r, body, "blue", "320x240", 3.24, 600)
	cfg, p := finishTestConfig(dir)
	cfg.Clip.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: body}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, err := PrepareFinishing(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	reached := false
	_, err = Version(ctx, r, p, 1, "", "cancel", cfg, body, dir, nil, func(phase string) {
		if phase == "融合与首尾拼接中…" {
			reached = true
			cancel()
		}
	}, nil)
	if !reached || err == nil {
		t.Fatalf("cancellation not observed: reached=%v err=%v", reached, err)
	}
	for _, pattern := range []string{"result-*.mp4", ".fengshen-finish-*.mp4", "fusion-*"} {
		files, _ := filepath.Glob(filepath.Join(dir, pattern))
		if len(files) != 0 {
			t.Fatalf("temporary or incomplete output remained: %v", files)
		}
	}
}
