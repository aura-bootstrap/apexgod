//go:build integration

package devapp

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	highlightmedia "fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/scoring/scoringtest"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
)

func TestHighlightTaskRealFFmpegFullWindowShuffleIntegration(t *testing.T) {
	ffmpegPath := highlightIntegrationTool("MYCLIP_TEST_FFMPEG", "ffmpeg")
	ffprobePath := highlightIntegrationTool("MYCLIP_TEST_FFPROBE", "ffprobe")
	if ffmpegPath == "" || ffprobePath == "" {
		t.Skip("显式设置 MYCLIP_TEST_FFMPEG、MYCLIP_TEST_FFPROBE 或将工具放入 PATH 后执行")
	}

	source := filepath.Join(t.TempDir(), "第1集.mp4")
	generateCtx, generateCancel := context.WithTimeout(context.Background(), time.Minute)
	defer generateCancel()
	command := exec.CommandContext(generateCtx, ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=24:duration=24",
		"-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=16000:duration=24",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", source,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("生成真实高光测试媒体失败: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(source), "第1集.srt"), []byte("1\n00:00:02,000 --> 00:00:06,000\n真实媒体高光。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	key := "sk-real-ffmpeg-integration-only"
	sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	sim.server.runner = ffmpeg.NewRunner(filepath.Dir(ffmpegPath))
	sim.server.runner.FFmpeg = ffmpegPath
	sim.server.runner.FFprobe = ffprobePath
	sim.server.runner.Source = "integration"
	// 明确使用生产媒体、字幕转写与 engine.RunSources，不使用任务级传统 fake。
	sim.server.highlightHooks = nil
	sim.saveConfigWith(t, localhighlight.ProviderLocal, "local-real-ffmpeg-text", key, false, func(cfg *localhighlight.Config) {
		cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
		cfg.PromptVersion = domain.AudioTextPromptV1
		cfg.ModelExecution = string(domain.ModelExecutionLocal)
		cfg.ScoreRoute = string(domain.ScoreRouteLoopback)
		cfg.Analysis.CandidateMinSec = 2
		cfg.Analysis.CandidateTargetSec = 4
		cfg.Analysis.CandidateMaxSec = 8
		cfg.Analysis.LongShotStepSec = 4
		cfg.Analysis.MinCandidateStartGapSec = 2
		cfg.Analysis.MaxEventDurationSec = 10
	})
	media := highlightmedia.NewClient(ffmpegPath, ffprobePath, highlightmedia.ExecRunner{Timeout: 30 * time.Second})

	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			task := sim.createTaskWith(t, "real-"+mode, mode, 1, func(cfg *config.Config) {
				cfg.Master.Assembly.TargetDurationSec = 0
				cfg.Clip.Cropping.WindowDurationSec = config.RangeF{Min: 2, Max: 3}
				cfg.Clip.Cropping.MaxHeadTrimSec = 0
				cfg.Clip.Cropping.ShuffleSegmentCount = config.RangeF{Min: 1, Max: 1}
				cfg.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
				cfg.Clip.Transition.Probability = 0
				configureRealHighlightIntegrationConfig(cfg)
			}, source)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			runRealHighlightTask(t, ctx, sim, task)

			catalogValue := readHighlightCatalog(t, task)
			if len(catalogValue.Selected) != 1 || catalogValue.Selected[0].Seq != 1 {
				t.Fatalf("真实媒体目录选择错误: %+v", catalogValue)
			}
			selected := catalogValue.Selected[0]
			raw := filepath.Join(task.WorkDir, filepath.FromSlash(selected.RawRelativePath))
			if _, err := os.Stat(raw); !os.IsNotExist(err) {
				t.Fatalf("任务结束后临时高光母版应清理: %v", err)
			}
			manifest := readHighlightManifest(t, task)
			if len(manifest.Highlights) != 1 || manifest.Highlights[0].Seq != 1 {
				t.Fatalf("真实传统媒体清单错误: %+v", manifest)
			}
			output := filepath.Join(task.OutDir, filepath.FromSlash(manifest.Highlights[0].Path))
			info, err := media.Probe(ctx, output)
			if err != nil {
				t.Fatalf("真实最终成片探测失败: %v", err)
			}
			if !info.HasVideo || !info.HasAudio || math.Abs(info.StartSec) > 0.25 {
				t.Fatalf("真实最终成片流或起始时间错误: %+v", info)
			}
			if info.VideoDurationSec > 0 && info.AudioDurationSec > 0 && math.Abs(info.VideoDurationSec-info.AudioDurationSec) > 0.35 {
				t.Fatalf("真实最终成片音画时长漂移: %+v", info)
			}
			if mode != "full" {
				if info.DurationSec < 1.5 || info.DurationSec > 3.75 {
					t.Fatalf("%s 实际时长 %.3f 不在配置范围内: %+v", mode, info.DurationSec, info)
				}
			} else if math.Abs(info.DurationSec-(selected.EndSec-selected.StartSec)) > 1 {
				t.Fatalf("%s 实际时长 %.3f 与高光母版 %.3f 不一致", mode, info.DurationSec, selected.EndSec-selected.StartSec)
			}
			assertActualPlan(t, sim, task, 1, 1)
		})
	}
	if len(sim.mock.records()) != 3 {
		t.Fatalf("真实媒体任务评分次数错误: %+v", sim.mock.records())
	}
	assertNoHighlightSecrets(t, sim)
}

func configureRealHighlightIntegrationConfig(cfg *config.Config) {
	cfg.Encoding.Encoder.Preset = "ultrafast"
	cfg.Encoding.Encoder.TimeoutSec = 120
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	cfg.Dedup.GeometryTransform.PixelShiftPX = config.RangeF{}
	cfg.Dedup.GeometryTransform.ScaleJitterRatio = 0
	cfg.Dedup.GeometryTransform.RotationProbability = 0
	cfg.Dedup.GeometryTransform.DriftAmplitudePX = config.RangeF{}
	cfg.Dedup.GeometryTransform.DriftSpeedPXPerSec = config.RangeF{}
	cfg.Dedup.GeometryTransform.ZoomKeyframeRatio = config.RangeF{}
	cfg.Dedup.GeometryTransform.MirrorProbability = 0
	cfg.Dedup.GeometryTransform.CropOffsetJitterPX = config.RangeF{}
	cfg.Dedup.GeometryTransform.RotationOverscanRatio = 1
	cfg.Dedup.TemporalProcessing.InterpolationProbability = 0
	cfg.Dedup.TemporalProcessing.BlackFrameRatio = config.RangeF{}
	cfg.Dedup.TemporalProcessing.DropProbability = 0
	cfg.Dedup.ColorAdjustment.EQJitterRatio = 0
	cfg.Dedup.ColorAdjustment.HueProbability = 0
	cfg.Dedup.ColorAdjustment.TemperatureProbability = 0
	cfg.Dedup.ColorAdjustment.ExposureDrift = config.RangeF{}
	cfg.Dedup.ColorAdjustment.HueDriftDegrees = config.RangeF{}
	cfg.Dedup.NoiseDisturbance.Probability = 0
	cfg.Dedup.SoftGlow.Probability = 0
	cfg.Dedup.AudioAdjustment.TempoJitterRatio = 0
	cfg.Dedup.AudioAdjustment.GainDB = config.RangeF{}
	cfg.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{}
	cfg.Dedup.AudioAdjustment.StereoWidth = config.RangeF{Min: 1, Max: 1}
	cfg.Dedup.AudioAdjustment.EqGain = config.RangeF{}
	cfg.Dedup.AudioTimbre.Enabled = false
	cfg.Dedup.AudioTimbre.StemSeparation.Enabled = false
	cfg.Dedup.AudioTimbre.VoiceConversion.Enabled = false
	cfg.Dedup.EncodingVariation.GopJitter = config.RangeF{}
	cfg.Dedup.CurvesAndVibrance = config.CurvesAndVibranceCfg{}
	cfg.Dedup.ColorBalance.Strength = config.RangeF{}
	cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
	cfg.Dedup.ContainerMetadata.MetadataJitter = false
	cfg.Dedup.DisplayMatrix.ZeroKeyValues = false
	cfg.Dedup.BlockGlitch.Probability = 0
	cfg.Dedup.Vignette.Probability = 0
	cfg.Overlay.TemplateFusion.Enabled = false
	cfg.Overlay.TopBand.Enabled = false
	cfg.Overlay.BottomBand.Enabled = false
	cfg.Overlay.Title.TopEnabled = false
	cfg.Overlay.Title.BottomEnabled = false
	cfg.Overlay.ScrollingText.TopEnabled = false
	cfg.Overlay.ScrollingText.BottomEnabled = false
}

func runRealHighlightTask(t *testing.T, ctx context.Context, sim *highlightTaskSimulation, task *store.Task) {
	t.Helper()
	cfg, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan engine.Event, 128)
	var drained sync.WaitGroup
	drained.Add(1)
	go func() {
		defer drained.Done()
		for range events {
		}
	}()
	runErr := sim.server.runHighlightTask(ctx, task, cfg, events)
	close(events)
	drained.Wait()
	if runErr != nil {
		t.Fatal(runErr)
	}
}

func highlightIntegrationTool(environmentName, defaultName string) string {
	if configured := os.Getenv(environmentName); configured != "" {
		if info, err := os.Stat(configured); err == nil && info.Mode().IsRegular() {
			return configured
		}
		return ""
	}
	path, err := exec.LookPath(defaultName)
	if err != nil {
		return ""
	}
	return path
}
