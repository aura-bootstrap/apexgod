package compose

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// Opt in with FENGSHEN_TEST_FFMPEG_DIR pointing to an existing sandbox pair.
// No models, user media or installed resources are used; all files use t.TempDir.
func TestFixedExportEndToEnd(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for isolated fixed export media regression")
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
		pitch      float64
		extra      float64
		drop       bool
	}{
		{20, "25", 25, 48000, 0.5, 0, false},
		{37, "24000/1001", 24000.0 / 1001, 44100, 0.5, 0.04, false},
		{60, "18.5", 18.5, 48000, 0.5, 0, true},
		{120, "25", 25, 48000, 0.5, 0, false},
	} {
		t.Run(fmt.Sprintf("%ds", tc.target), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			dir := t.TempDir()
			master := filepath.Join(dir, "master.mp4")
			duration := float64(tc.target) + tc.extra
			// Only fixture generation is handwritten; export uses Version/buildArgs.
			fixedExportCommand(t, ctx, r.FFmpeg, "-hide_banner", "-loglevel", "error", "-y",
				"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=160x120:rate=25:duration=%.6f", duration),
				"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:sample_rate=48000:duration=%.6f", duration),
				"-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-pix_fmt", "yuv420p",
				"-c:a", "aac", master)
			fixedExportVerify(t, ctx, client, "master", master, tc.target)
			// A real probe must reject a definitely wrong target, not just return JSON.
			if _, err := client.VerifyExport(ctx, master, tc.target+1); !errors.Is(err, media.ErrInvalidExport) {
				t.Fatalf("wrong-target negative control was not rejected: %v", err)
			}

			cfg := config.Default()
			cfg.OutDir, cfg.OutName = dir, "fixed-{seq:03d}.mp4"
			cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset = "libx264", "ultrafast"
			cfg.Encoding.Encoder.TimeoutSec = 150
			cfg.Encoding.GPUColorPipeline.Enabled = false
			cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
			cfg.Spec.OutputSpec.AudioSampleRateHz = tc.sampleRate
			// Isolate timing from unrelated visual randomization and model DSP.
			cfg.Dedup = config.DedupCfg{}
			cfg.Overlay = config.OverlayCfg{}
			cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{tc.fps}
			if tc.drop {
				cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
				cfg.Dedup.TemporalProcessing.DropProbability = 1
				cfg.Dedup.TemporalProcessing.DropCandidatesFPS = []string{tc.fps}
			}
			cfg.Dedup.EncodingVariation.CRFCandidates = []int{23}
			cfg.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: tc.pitch, Max: tc.pitch}
			cfg.Clip.Cropping.Mode = "window"
			cfg.Clip.Cropping.WindowDurationSec = config.RangeF{Min: 3, Max: 9}
			cfg.Clip.Cropping.MaxHeadTrimSec = 2
			cfg.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 3, Max: 4}
			cfg.Clip.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: master, OutroEnabled: true, OutroPath: master}
			cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: 1, Opacity: 0.5}
			cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 777, Max: 888}
			cfg.Dedup.AudioAdjustment.TempoJitterRatio = 0.1

			// Match engine.fixedExportConfig before GenParams/finishing. This test
			// does not claim to test that unexported engine configuration boundary.
			cfg.FixedExportDurationSec = tc.target
			cfg.Clip.Cropping.Mode = "full"
			cfg.Clip.Cropping.MaxHeadTrimSec = 0
			cfg.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
			cfg.Clip.Bookends.IntroEnabled, cfg.Clip.Bookends.OutroEnabled = false, false
			cfg.Overlay.TemplateFusion.Enabled = false
			cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
			cfg.Dedup.AudioAdjustment.TempoJitterRatio = 0

			p := dedup.GenParams(rand.New(rand.NewSource(7)), cfg, duration, nil, nil, nil)
			if p.TargetDuration != tc.target || p.FullDuration != duration || p.Atempo != 1 || p.HeadCut != 0 || p.Segments != nil || p.Transitions != nil {
				t.Fatalf("fixed runtime params not constrained: %+v", p)
			}
			if p.FPS != tc.fps || p.FPSDrop != tc.drop || p.PitchSemitone != tc.pitch || p.Asetrate <= 0 || p.Aresample != tc.sampleRate {
				t.Fatalf("FPS/pitch coverage missing: %+v", p)
			}
			af := BuildAudioChain(p)
			if !strings.Contains(af, "asetrate=") || strings.Count(af, "atempo=") != 1 || !strings.Contains(af, "atempo="+trimFloat(float64(p.Aresample)/p.Asetrate, 6)) {
				t.Fatalf("duration-neutral pitch compensation missing: %s", af)
			}
			t.Logf("target=%d fps=%s pitch=%g audio=%s chunkCount=%d", tc.target, p.FPS, p.PitchSemitone, af, ffmpeg.ChunkCount(p.Duration()))
			if tc.target == 20 {
				// Demonstrate a real failing duration gate using the legacy product
				// tempo path, not an unnormalized fixed-runtime bookend configuration.
				legacy := *cfg
				legacy.FixedExportDurationSec = 0
				legacy.Dedup.AudioAdjustment.TempoJitterRatio = 0.1
				control := dedup.GenParams(rand.New(rand.NewSource(7)), &legacy, duration, nil, nil, nil)
				if math.Abs(control.Atempo-1) < 0.01 {
					t.Fatalf("negative control requires a clearly non-neutral tempo: %g", control.Atempo)
				}
				path := filepath.Join(dir, "legacy-tempo-control.mp4")
				fixedExportCommand(t, ctx, r.FFmpeg, BuildArgs(control, &legacy, master, path, dir, TextLayers{})...)
				measured, err := client.VerifyExport(ctx, path, tc.target)
				t.Logf("legacy tempo negative control atempo=%g measured=%+v error=%v", control.Atempo, measured, err)
				if !errors.Is(err, media.ErrInvalidExport) || math.Abs(measured.VideoDurationSec-float64(tc.target)) <= measured.ToleranceSec {
					t.Fatalf("legacy tempo output must fail the strict duration gate: %+v, %v", measured, err)
				}
			}
			before := *p
			ctx, err := PrepareFinishing(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
			out, err := Version(ctx, r, p, 1, "", "fixed", cfg, master, dir, func(s string) { t.Log(s) }, nil, nil)
			if err != nil {
				logs, _ := filepath.Glob(filepath.Join(dir, "*.log*"))
				for _, path := range logs {
					b, _ := os.ReadFile(path)
					t.Logf("%s\n%s", path, b)
				}
				t.Fatal(err)
			}
			info := fixedExportVerify(t, ctx, client, "export", out, tc.target)
			if math.Abs(info.FPS-tc.wantFPS) > 0.000001 || info.SampleRate != tc.sampleRate {
				t.Fatalf("unexpected export FPS/sample rate: %+v", info)
			}
			if !reflect.DeepEqual(*p, before) {
				t.Fatal("compose mutated reserved parameters")
			}
		})
	}
}

func fixedExportCommand(t *testing.T, ctx context.Context, executable string, args ...string) {
	t.Helper()
	if out, err := ffmpeg.HiddenCommand(ctx, executable, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %q failed: %v\n%s", executable, args, err, out)
	}
}

func fixedExportVerify(t *testing.T, ctx context.Context, client *media.FFmpegClient, label, path string, target int) media.ExportInfo {
	t.Helper()
	info, err := client.VerifyExport(ctx, path, target)
	startDrift := math.Abs(info.VideoStartSec - info.AudioStartSec)
	durationDrift := math.Abs(info.VideoDurationSec - info.AudioDurationSec)
	endDrift := math.Abs(info.VideoStartSec + info.VideoDurationSec - info.AudioStartSec - info.AudioDurationSec)
	t.Logf("%s target=%d container=%.6f/%.6f video=%.6f/%.6f audio=%.6f/%.6f fps=%.9f sr=%d tolerance=%.6f AV(start/duration/end)=%.6f/%.6f/%.6f error=%v",
		label, target, info.ContainerStartSec, info.ContainerDurationSec, info.VideoStartSec, info.VideoDurationSec,
		info.AudioStartSec, info.AudioDurationSec, info.FPS, info.SampleRate, info.ToleranceSec, startDrift, durationDrift, endDrift, err)
	if err != nil {
		t.Fatalf("%s failed strict export verification: %v", label, err)
	}
	if startDrift >= 0.1 || durationDrift >= 0.1 || endDrift >= 0.1 {
		t.Fatalf("%s A/V drift must be strictly below 0.1s", label)
	}
	// VerifyExport checks durations and starts; also bound each actual end.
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
