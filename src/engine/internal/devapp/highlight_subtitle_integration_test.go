//go:build integration

package devapp

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/highlight/domain"
	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/shared/dataroot"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

func installHighlightSubtitleRealAssets(t *testing.T) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位真实字幕测试资源")
	}
	fontName := "SourceHanSansCN-Regular.otf"
	fontData, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "assets", "fonts", fontName))
	if err != nil {
		t.Fatalf("读取仓库字体失败: %v", err)
	}
	dataRoot := t.TempDir()
	t.Setenv(dataroot.DataDirEnv, dataRoot)
	root := filepath.Join(dataRoot, "assets")
	paths := map[string]string{
		"voices": filepath.Join(root, "voices"), "fonts": filepath.Join(root, "fonts"),
		"template_fusion_metadata": filepath.Join(root, "templates", "template_fusion_metadata"),
		"template_fusion_assets":   filepath.Join(root, "templates", "template_fusion_assets"),
		"runtime_bins":             filepath.Join(root, "runtime_bins"),
	}
	manifest := assetclient.Manifest{Schema: 1, Root: root}
	for _, id := range []string{"voices", "fonts", "template_fusion_metadata", "template_fusion_assets", "runtime_bins"} {
		if err := os.MkdirAll(paths[id], 0o700); err != nil {
			t.Fatal(err)
		}
		manifest.Entries = append(manifest.Entries, assetclient.Entry{AssetID: id, Role: "asset", Path: paths[id]})
	}
	if err := os.WriteFile(filepath.Join(paths["fonts"], fontName), fontData, 0o600); err != nil {
		t.Fatal(err)
	}
	fontManifest := []byte(`{"fonts":[{"id":"SourceHanSansCN-Regular.otf","file":"SourceHanSansCN-Regular.otf","family":"Source Han Sans CN"}]}`)
	if err := os.WriteFile(filepath.Join(paths["fonts"], "manifest.json"), fontManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dataRoot, "assets_manifest.json")
	if err := os.WriteFile(manifestPath, manifestData, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(assetclient.ManifestEnv, manifestPath)
}

func newHighlightSubtitleRealFixture(t *testing.T, stream bool, ffmpegPath, ffprobePath string) (*highlightSimFixture, *highlightmedia.FFmpegClient, string) {
	t.Helper()
	source := filepath.Join(t.TempDir(), "第1集.mp4")
	generateCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(generateCtx, ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:size=320x240:rate=24:duration=24",
		"-f", "lavfi", "-i", "sine=frequency=220:sample_rate=16000:duration=24",
		"-af", "volume=volume='if(between(t,2,6)+between(t,12,16),1,0)':eval=frame",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", source,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("生成真实 remaster 媒体失败: %v: %s", err, output)
	}
	if err := os.WriteFile(strings.TrimSuffix(source, ".mp4")+".srt", []byte("1\n00:00:02,000 --> 00:00:06,000\n真实媒体高光。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}, stream: stream,
		clipMutator: func(cfg *config.Config) {
			configureRealHighlightIntegrationConfig(cfg)
			cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemaster)
			cfg.Subtitle.Text.Rewrite = true
			cfg.Subtitle.Detection.Motion = false
			cfg.Subtitle.Detection.Alpha = false
			cfg.Subtitle.Detection.Grain = false
			cfg.Subtitle.Style.OverrideFont = true
			cfg.Subtitle.Style.FontFile = "SourceHanSansCN-Regular.otf"
			cfg.Subtitle.Style.FontSize = 28
			cfg.Subtitle.Style.BottomMargin = 20
			cfg.Subtitle.Output.WriteSRT = true
			cfg.Subtitle.Output.WriteASS = true
			cfg.Subtitle.Output.BurnIn = true
			cfg.Subtitle.Output.Verify = true
			cfg.Subtitle.Output.CRF = 28
		},
		modelMutator: func(cfg *localhighlight.Config) {
			if stream {
				cfg.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
				cfg.HighlightAnalysisCfg = localhighlight.StreamAnalysisDefaults()
				cfg.ModelExecution = string(domain.ModelExecutionCenter)
				cfg.ScoreRoute = string(domain.ScoreRouteCenter)
			}
			cfg.HighlightAnalysisCfg.Window.CandidateMinSec = 2
			cfg.HighlightAnalysisCfg.Window.CandidateTargetSec = 4
			cfg.HighlightAnalysisCfg.Window.CandidateMaxSec = 8
			cfg.HighlightAnalysisCfg.Window.LongShotStepSec = 4
			cfg.HighlightAnalysisCfg.Window.MinCandidateStartGapSec = 2
			cfg.HighlightAnalysisCfg.Window.MaxEventDurationSec = 10
		},
	})

	// Keep the established fake submit/SSE/result/receipt/ack transport. Only the
	// rewrite inference response is added; all other scenes use the fixture handler.
	center := modelcentertest.New(modelcentertest.Options{Handler: func(request modelcentertest.Request) modelcentertest.Response {
		if request.Scene != integration.SceneSubtitleRewrite {
			return fixture.handle(request)
		}
		if request.Body.Rewrite == nil || len(request.Body.Rewrite.Cues) == 0 {
			return modelcentertest.Response{Code: "center_request_invalid"}
		}
		items := make([]integration.RuntimeRewriteItem, len(request.Body.Rewrite.Cues))
		for i, cue := range request.Body.Rewrite.Cues {
			items[i] = integration.RuntimeRewriteItem{ID: cue.ID, Text: cue.Text + "！"}
		}
		return modelcentertest.Response{Rewrite: &integration.RuntimeRewriteResult{Items: items}}
	}})
	t.Cleanup(center.Close)
	fixture.center = center
	shared, err := integration.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	fixture.server.modelCenterClient = shared
	readCapabilities := fixture.server.centerCapabilitiesReader
	fixture.server.centerCapabilitiesReader = func(ctx context.Context) (integration.RuntimeCapabilities, error) {
		capabilities, err := readCapabilities(ctx)
		if err != nil {
			return capabilities, err
		}
		capabilities.Capabilities = append(capabilities.Capabilities, subtitleCenterTestCapability(integration.SceneSubtitleRewrite, "llama-runtime", integration.SubtitleRewriteProtocol, 2))
		return capabilities, nil
	}
	// Nil hooks select production media/audio and both production source queues.
	fixture.server.highlightHooks = nil
	fixture.server.runner = ffmpeg.NewRunner(filepath.Dir(ffmpegPath))
	fixture.server.runner.FFmpeg = ffmpegPath
	fixture.server.runner.FFprobe = ffprobePath
	fixture.server.runner.Source = "subtitle-integration"
	fixture.media.duration = 24
	return fixture, highlightmedia.NewClient(ffmpegPath, ffprobePath, highlightmedia.ExecRunner{Timeout: 30 * time.Second}), source
}

func decodeHighlightSubtitleGrayFrame(t *testing.T, ctx context.Context, ffmpegPath, video string, at float64) {
	t.Helper()
	command := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-loglevel", "error", "-ss", strconv.FormatFloat(at, 'f', 3, 64), "-i", video, "-map", "0:v:0", "-frames:v", "1", "-vf", "scale=320:240", "-f", "rawvideo", "-pix_fmt", "gray", "-")
	output, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("真实成片解码失败: %v: %s", err, exit.Stderr)
		}
		t.Fatalf("真实成片解码失败: %v", err)
	}
	if len(output) != 320*240 {
		t.Fatalf("gray 解码字节数=%d, want=%d", len(output), 320*240)
	}
	// The generated episode is black and the fixture disables other overlays.
	// Restrict the assertion to the lower subtitle band so bright pixels here are
	// evidence of libass output, not incidental test-pattern content.
	bright := 0
	for _, value := range output[320*160:] {
		if value > 100 {
			bright++
		}
	}
	if bright < 64 {
		t.Fatalf("cue 激活帧底部字幕区亮像素=%d, want >= 64", bright)
	}
}

func assertHighlightSubtitleRealArtifacts(t *testing.T, ctx context.Context, ffmpegPath string, media *highlightmedia.FFmpegClient, output string, seq int) subtitleproc.Report {
	t.Helper()
	info, err := media.Probe(ctx, output)
	if err != nil || !info.HasVideo || !info.HasAudio || math.Abs(info.StartSec) > .25 {
		t.Fatalf("最终成片探测失败: info=%+v err=%v", info, err)
	}
	if info.VideoDurationSec > 0 && info.AudioDurationSec > 0 && math.Abs(info.VideoDurationSec-info.AudioDurationSec) > .35 {
		t.Fatalf("最终成片音画漂移: %+v", info)
	}
	base := strings.TrimSuffix(output, filepath.Ext(output))
	srtPath, assPath, reportPath := base+".srt", base+".ass", base+".subtitle-report.json"
	parsed, err := subtitlecue.ParseSRT(srtPath)
	if err != nil || len(parsed) == 0 {
		t.Fatalf("SRT 回读失败: cues=%+v err=%v", parsed, err)
	}
	ass, err := os.ReadFile(assPath)
	if err != nil || !strings.Contains(string(ass), "Dialogue:") {
		t.Fatalf("ASS 回读失败: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var report subtitleproc.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.VersionID != strconv.Itoa(seq) || report.Mode != subtitleproc.ModeRemaster || !report.Rewrite || report.CueCount != len(parsed) || len(report.Cues) != len(parsed) ||
		!report.Output.BurnIn || !report.Output.DurationVerified || report.Output.SHA256 == "" || report.Output.Bytes == 0 || len(report.Sources) == 0 || report.Sources[0].CacheKey == "" {
		t.Fatalf("真实 remaster 报告证据不完整: %+v", report)
	}
	for i, cue := range parsed {
		expected := report.Cues[i]
		if cue.FinalText != expected.FinalText || math.Abs(cue.Start-expected.Start) > .002 || math.Abs(cue.End-expected.End) > .002 || !strings.Contains(string(ass), expected.FinalText) {
			t.Fatalf("SRT/ASS/报告 cue %d 不一致: srt=%+v report=%+v", i, cue, expected)
		}
	}
	rewriteEvidence := false
	for _, evidence := range report.Models {
		if evidence.Operation == "rewrite" && evidence.SessionID != "" && evidence.JobID != "" && evidence.Receipt != "" {
			rewriteEvidence = true
		}
	}
	if !rewriteEvidence {
		t.Fatalf("报告缺少 rewrite receipt: %+v", report.Models)
	}
	at := parsed[0].Start + math.Min(.25, (parsed[0].End-parsed[0].Start)/2)
	decodeHighlightSubtitleGrayFrame(t, ctx, ffmpegPath, output, at)
	return report
}

func TestHighlightTaskRealFFmpegRemasterFixedAndStreamIntegration(t *testing.T) {
	binDir := strings.TrimSpace(os.Getenv("FENGSHEN_TEST_FFMPEG_DIR"))
	if binDir == "" {
		t.Skip("设置 FENGSHEN_TEST_FFMPEG_DIR 后运行真实 FFmpeg 集成测试")
	}
	runner := ffmpeg.NewRunner(binDir)
	ffmpegPath := runner.FFmpeg
	ffprobePath := runner.FFprobe
	if info, err := os.Stat(ffmpegPath); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("真实 FFmpeg 不可用: path=%q err=%v", ffmpegPath, err)
	}
	if info, err := os.Stat(ffprobePath); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("真实 FFprobe 不可用: path=%q err=%v", ffprobePath, err)
	}
	installHighlightSubtitleRealAssets(t)
	for _, stream := range []bool{false, true} {
		name := "fixed"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			fixture, media, episode := newHighlightSubtitleRealFixture(t, stream, ffmpegPath, ffprobePath)
			task := fixture.createTask(t, "real-remaster-"+name, "full", 1, episode)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			run := fixture.startTask(task, fixture.configForTask(t, task), ctx)
			if err := run.wait(t); err != nil {
				t.Fatalf("%v; transcribe=%d score=%d rewrite=%d", err, len(fixture.centerRequests("highlight.transcribe")), len(fixture.centerRequests("highlight.score")), len(fixture.centerRequests(integration.SceneSubtitleRewrite)))
			}
			stored := fixture.storedTask(t, task.ID)
			manifest := readHighlightSimManifest(t, stored)
			if len(manifest.Highlights) != 1 || manifest.Highlights[0].Seq != 1 {
				t.Fatalf("真实 remaster 清单错误: %+v", manifest)
			}
			output := filepath.Join(stored.OutDir, filepath.FromSlash(manifest.Highlights[0].Path))
			assertHighlightSubtitleRealArtifacts(t, ctx, ffmpegPath, media, output, 1)
			if requests := fixture.centerRequests("highlight.transcribe"); len(requests) != 0 {
				t.Fatalf("sidecar 命中仍发生重复 ASR: %d", len(requests))
			}
			rewrites := fixture.centerRequests(integration.SceneSubtitleRewrite)
			if len(rewrites) != 1 || rewrites[0].Body.Rewrite == nil {
				t.Fatalf("rewrite submit 次数错误: %+v", rewrites)
			}
			snapshot, _, found := fixture.center.Snapshot(rewrites[0].RequestID)
			if !found || snapshot.State != "succeeded" || !snapshot.Acknowledged {
				t.Fatalf("rewrite receipt/ack 未完成: %+v", snapshot)
			}
			assertHighlightSimPlannedTotal(t, fixture, stored, 1, 1)
			assertHighlightSimSourcesRemoved(t, stored)
		})
	}
}
