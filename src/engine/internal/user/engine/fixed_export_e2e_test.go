package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func TestFixedExportEngineEndToEnd(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for isolated engine fixed export media regression")
	}
	r := ffmpeg.NewRunner(binDir)
	for _, path := range []string{r.FFmpeg, r.FFprobe} {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			t.Fatalf("sandbox executable %q unavailable: %v", path, err)
		}
	}
	client := media.NewClient(r.FFmpeg, r.FFprobe, media.ExecRunner{Timeout: 30 * time.Second})
	for _, tc := range []struct {
		target     int
		fps        string
		wantFPS    float64
		sampleRate int
		extra      float64
		drop       bool
	}{
		{20, "25", 25, 48000, 0, false},
		{37, "24000/1001", 24000.0 / 1001, 44100, 0.04, false},
		{60, "18.5", 18.5, 48000, 0, true},
		{120, "25", 25, 48000, 0, false},
	} {
		t.Run(fmt.Sprintf("%ds", tc.target), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			dir := t.TempDir()
			master := filepath.Join(dir, "master.mp4")
			duration := float64(tc.target) + tc.extra
			args := []string{"-hide_banner", "-loglevel", "error", "-y",
				"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=160x120:rate=25:duration=%.6f", duration),
				"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:sample_rate=48000:duration=%.6f", duration),
				"-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-pix_fmt", "yuv420p",
				"-c:a", "aac", master}
			if out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, args...).CombinedOutput(); err != nil {
				t.Fatalf("generate fixture: %v\n%s", err, out)
			}
			verifyEngineFixedExport(t, ctx, client, "master", master, tc.target)
			if _, err := client.VerifyExport(ctx, master, tc.target+1); !errors.Is(err, media.ErrInvalidExport) {
				t.Fatalf("wrong-target negative control was not rejected: %v", err)
			}

			cfg := fixedExportConflictConfig()
			cfg.SrcDir, cfg.OutDir, cfg.OutName = dir, dir, "fixed-{seq:03d}.mp4"
			cfg.Env = config.EnvCfg{}
			cfg.Overlay = config.OverlayCfg{TemplateFusion: config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: 1, Opacity: 0.5}}
			cfg.Clip.Bookends.IntroPath, cfg.Clip.Bookends.OutroPath = master, master
			cfg.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: -0.5, Max: -0.5}
			before := *cfg
			core := config.DefaultCoreProfile()
			core.Clip = cfg.Clip
			core.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 8, Max: 9}
			core.Dedup = cfg.Dedup
			core.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 777, Max: 888}
			core.Dedup.AudioAdjustment.TempoJitterRatio = 0.1
			core.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: 0.5, Max: 0.5}
			core.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{tc.fps}
			core.Dedup.TemporalProcessing.DropProbability = 0
			if tc.drop {
				core.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
				core.Dedup.TemporalProcessing.DropProbability = 1
				core.Dedup.TemporalProcessing.DropCandidatesFPS = []string{tc.fps}
			}
			core.Dedup.EncodingVariation.CRFCandidates = []int{23}
			core.Encoding = cfg.Encoding
			core.Encoding.Encoder.Preset, core.Encoding.Encoder.TimeoutSec = "ultrafast", 150
			core.Spec = cfg.Spec
			core.Spec.OutputSpec.MinimumFileSizeMB = 0
			core.Spec.OutputSpec.AudioSampleRateHz = tc.sampleRate
			core.Concurrency = config.DefaultConcurrency()
			core.Concurrency.FFmpegThreads.EncoderThreads = 2
			// fakeVerifier tests only the authorized Core merge boundary, not real business authorization.
			vf := &fakeVerifier{core: core}
			run, err := prepareSourceRun(ctx, cfg, r, dir, vf, nil, make(chan Event, 128), 1, SourceOptions{FixedExportDurationSec: tc.target})
			if err != nil {
				t.Fatal(err)
			}
			defer run.cleanup()
			if vf.fetchCalls != 1 || !core.IsZero() || !reflect.DeepEqual(*cfg, before) {
				t.Fatal("Core fetch/zeroization or caller config isolation failed")
			}
			probedDuration, err := r.ProbeDuration(run.ctx, master)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateFixedExportMaster(run.cfg, probedDuration); err != nil {
				t.Fatal(err)
			}
			p := dedup.GenParams(rand.New(rand.NewSource(7)), run.cfg, probedDuration, nil, nil, nil)
			if p.TargetDuration != tc.target || p.FullDuration != probedDuration || p.Atempo != 1 || p.HeadCut != 0 || p.Segments != nil || p.Transitions != nil {
				t.Fatalf("fixed runtime params not constrained: %+v", p)
			}
			if p.FPS != tc.fps || p.FPSDrop != tc.drop || p.PitchSemitone != 0.5 || p.Asetrate <= 0 || p.Aresample != tc.sampleRate {
				t.Fatalf("server Core FPS/pitch/sample rate not applied: %+v", p)
			}
			reserved := *p
			out, err := compose.Version(run.ctx, r, p, 1, "", "fixed", run.cfg, master, dir, func(s string) { t.Log(s) }, nil, nil)
			if err != nil {
				logs, _ := filepath.Glob(filepath.Join(dir, "*.log*"))
				for _, path := range logs {
					b, _ := os.ReadFile(path)
					t.Logf("%s\n%s", path, b)
				}
				t.Fatal(err)
			}
			info := verifyEngineFixedExport(t, run.ctx, client, "export", out, tc.target)
			if math.Abs(info.FPS-tc.wantFPS) > 0.000001 || info.SampleRate != tc.sampleRate {
				t.Fatalf("unexpected export FPS/sample rate: %+v", info)
			}
			after := *p
			after.CBR, after.CBG, after.CBB = reserved.CBR, reserved.CBG, reserved.CBB
			if !reflect.DeepEqual(after, reserved) || !reflect.DeepEqual(*cfg, before) {
				t.Fatal("compose mutated reserved parameters or caller config")
			}
		})
	}
}

func verifyEngineFixedExport(t *testing.T, ctx context.Context, client *media.FFmpegClient, label, path string, target int) media.ExportInfo {
	t.Helper()
	info, err := client.VerifyExport(ctx, path, target)
	startDrift := math.Abs(info.VideoStartSec - info.AudioStartSec)
	durationDrift := math.Abs(info.VideoDurationSec - info.AudioDurationSec)
	endDrift := math.Abs(info.VideoStartSec + info.VideoDurationSec - info.AudioStartSec - info.AudioDurationSec)
	t.Logf("%s target=%d measured=%+v AV(start/duration/end)=%.6f/%.6f/%.6f error=%v", label, target, info, startDrift, durationDrift, endDrift, err)
	if err != nil {
		t.Fatalf("%s failed strict export verification: %v", label, err)
	}
	if startDrift >= 0.1 || durationDrift >= 0.1 || endDrift >= 0.1 {
		t.Fatalf("%s A/V drift must be strictly below 0.1s", label)
	}
	for _, end := range []float64{
		info.ContainerStartSec + info.ContainerDurationSec,
		info.VideoStartSec + info.VideoDurationSec,
		info.AudioStartSec + info.AudioDurationSec,
	} {
		if math.Abs(end-float64(target)) > info.ToleranceSec+0.000001 {
			t.Fatalf("%s end %.6f outside target %d +/- %.6f", label, end, target, info.ToleranceSec)
		}
	}
	return info
}
