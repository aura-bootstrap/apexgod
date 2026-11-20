//go:build integration

package devapp

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
)

// 真实 ffmpeg 全链集成:媒体工具链、音频分析、字幕解析与传统合成全部走生产代码,
// 只有模型中心是 HTTP 假中心。同名字幕命中 sidecar 短路,故转写零中心调用,
// 评分仍逐候选经中心——这正是「所有模型经中心」在真实媒体上的判据。
func TestHighlightTaskRealFFmpegFullWindowShuffleIntegration(t *testing.T) {
	ffmpegPath := highlightIntegrationTool("MYCLIP_TEST_FFMPEG", "ffmpeg")
	ffprobePath := highlightIntegrationTool("MYCLIP_TEST_FFPROBE", "ffprobe")
	if ffmpegPath == "" || ffprobePath == "" {
		t.Skip("显式设置 MYCLIP_TEST_FFMPEG、MYCLIP_TEST_FFPROBE 或将工具放入 PATH 后执行")
	}

	source := filepath.Join(t.TempDir(), "第1集.mp4")
	generateCtx, generateCancel := context.WithTimeout(context.Background(), time.Minute)
	defer generateCancel()
	// 音轨按语句门控:恒定正弦没有停顿,导出规划器拿不到任何安全切点证据。
	command := exec.CommandContext(generateCtx, ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=24:duration=24",
		"-f", "lavfi", "-i", "sine=frequency=220:sample_rate=16000:duration=24",
		"-af", "volume=volume='if(between(t,2,6)+between(t,12,16),1,0)':eval=frame",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", source,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("生成真实高光测试媒体失败: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(source), "第1集.srt"), []byte("1\n00:00:02,000 --> 00:00:06,000\n真实媒体高光。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fixture := newHighlightSimFixture(t, highlightSimOptions{
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle},
		clipMutator:     configureRealHighlightIntegrationConfig,
		modelMutator: func(cfg *localhighlight.Config) {
			cfg.HighlightAnalysisCfg.Window.CandidateMinSec = 2
			cfg.HighlightAnalysisCfg.Window.CandidateTargetSec = 4
			cfg.HighlightAnalysisCfg.Window.CandidateMaxSec = 8
			cfg.HighlightAnalysisCfg.Window.LongShotStepSec = 4
			cfg.HighlightAnalysisCfg.Window.MinCandidateStartGapSec = 2
			cfg.HighlightAnalysisCfg.Window.MaxEventDurationSec = 10
		},
	})
	// 明确使用生产媒体、音频分析、字幕转写与 engine.RunSources,不使用任务级 fake。
	fixture.server.highlightHooks = nil
	fixture.server.runner = ffmpeg.NewRunner(filepath.Dir(ffmpegPath))
	fixture.server.runner.FFmpeg = ffmpegPath
	fixture.server.runner.FFprobe = ffprobePath
	fixture.server.runner.Source = "integration"
	media := highlightmedia.NewClient(ffmpegPath, ffprobePath, highlightmedia.ExecRunner{Timeout: 30 * time.Second})

	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			task := fixture.createTask(t, "real-"+mode, mode, 1, source)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			run := fixture.startTask(task, fixture.configForTask(t, task), ctx)
			if err := run.wait(t); err != nil {
				t.Fatal(err)
			}
			stored := fixture.storedTask(t, task.ID)
			catalogValue, _ := readHighlightSimCatalog(t, stored)
			if len(catalogValue.Selected) != 1 || catalogValue.Selected[0].Seq != 1 {
				t.Fatalf("真实媒体目录选择错误: %+v", catalogValue)
			}
			selected := catalogValue.Selected[0]
			raw := filepath.Join(stored.WorkDir, filepath.FromSlash(selected.RawRelativePath))
			if _, err := os.Stat(raw); !os.IsNotExist(err) {
				t.Fatalf("任务结束后临时高光母版应清理: %v", err)
			}
			manifest := readHighlightSimManifest(t, stored)
			if len(manifest.Highlights) != 1 || manifest.Highlights[0].Seq != 1 {
				t.Fatalf("真实传统媒体清单错误: %+v", manifest)
			}
			output := filepath.Join(stored.OutDir, filepath.FromSlash(manifest.Highlights[0].Path))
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
			assertHighlightSimPlannedTotal(t, fixture, stored, 1, 1)
			assertHighlightSimSourcesRemoved(t, stored)
		})
	}
	if requests := fixture.centerRequests("highlight.transcribe"); len(requests) != 0 {
		t.Fatalf("同名字幕命中仍调用中心转写: %d 次", len(requests))
	}
	if requests := fixture.centerRequests("highlight.score"); len(requests) != 3 {
		t.Fatalf("真实媒体任务中心评分次数错误: %d 次", len(requests))
	}
}

func configureRealHighlightIntegrationConfig(cfg *config.Config) {
	cfg.Master.Assembly.TargetDurationSec = 0
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 2, Max: 3}
	cfg.Master.Cropping.MaxHeadTrimSec = 0
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 1, Max: 1}
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
	cfg.Master.Transition.Probability = 0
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
