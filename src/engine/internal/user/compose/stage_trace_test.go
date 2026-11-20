package compose

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// 摘要进运行日志(三端可见),必须只报状态与计数:裁剪区间/fps/crf/文案/颜色等
// 参数值一律只允许出现在诊断级明细里。
func TestStageTraceSummaryCarriesNoParamValues(t *testing.T) {
	tr := &stageTrace{
		clipMode:      "window",
		bookendIntro:  true,
		videoParts:    12,
		audioParts:    5,
		videoChain:    "crop=iw-6:ih-6:6:6,fps=30000/1001,noise=alls=7,hue=h=2.4",
		audioChain:    "atempo=1.0007,bass=g=0.8:f=110",
		gpuColor:      true,
		codec:         "h264_nvenc",
		template:      true,
		textRequested: 4,
		textRendered:  4,
		chunked:       true,
		chunks:        4,
		sizeMB:        24.8,
	}
	summary := tr.Summary()
	for _, domain := range []string{"剪辑=", "去重=", "蒙版=", "编码=", "规格=", "并发="} {
		if !strings.Contains(summary, domain) {
			t.Fatalf("摘要缺域 %s: %s", domain, summary)
		}
	}
	for _, secret := range []string{
		"crop=", "iw-6", "fps=", "30000/1001", "noise=", "alls=7", "hue=", "h=2.4",
		"atempo=", "1.0007", "bass=", "h264_nvenc", "window", "24.8",
	} {
		if strings.Contains(summary, secret) {
			t.Fatalf("摘要泄漏参数值 %q: %s", secret, summary)
		}
	}
}

func TestStageTraceSummaryStates(t *testing.T) {
	for _, tc := range []struct {
		name  string
		trace stageTrace
		want  []string
	}{
		{
			name:  "去重无变换",
			trace: stageTrace{codec: "libx264"},
			want:  []string{"去重=未生效(本版无变换)", "蒙版=未启用", "编码=已执行(软编,色彩=CPU)", "并发=已执行(整段编码)"},
		},
		{
			name:  "文字层降级",
			trace: stageTrace{codec: "libx264", videoParts: 3, textRequested: 4, textRendered: 3},
			want:  []string{"蒙版=降级(文字3/4)"},
		},
		{
			name:  "仅模板融合",
			trace: stageTrace{codec: "libx264", videoParts: 3, template: true},
			want:  []string{"蒙版=已执行"},
		},
		{
			name:  "硬编GPU色彩分段",
			trace: stageTrace{codec: "h264_nvenc", videoParts: 12, audioParts: 5, gpuColor: true, chunked: true, chunks: 4, bookendOutro: true},
			want:  []string{"剪辑=已执行(含片头片尾)", "去重=已执行(视频12项/音频5项)", "编码=已执行(硬编,色彩=GPU)", "并发=已执行(分段并行4路)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.trace.Summary()
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("摘要缺 %q: %s", want, got)
				}
			}
		})
	}
}

func TestStageTraceTraditionalEditingSkipped(t *testing.T) {
	ctx := WithTraditionalEditingSkipped(context.Background())
	if !traditionalEditingSkipped(ctx) || traditionalEditingSkipped(context.Background()) {
		t.Fatal("高光跳过标记必须按 context 隔离")
	}
	tr := &stageTrace{clipMode: "full", traditionalEditingSkipped: traditionalEditingSkipped(ctx), bookendIntro: true}
	if got := tr.Summary(); !strings.Contains(got, "剪辑=跳过(高光)") || strings.Contains(got, "剪辑=已执行") {
		t.Fatalf("高光摘要误报剪辑状态: %s", got)
	}
	joined := strings.Join(tr.Details(), "\n")
	if !strings.Contains(joined, "剪辑=跳过(高光)") || strings.Contains(joined, "剪辑: 模式=") {
		t.Fatalf("高光明细误报剪辑状态: %s", joined)
	}
}

func TestStageTraceDetailsCarryParams(t *testing.T) {
	tr := &stageTrace{
		clipMode: "window", videoParts: 2, audioParts: 1,
		videoChain: "crop=iw-6:ih-6:6:6,fps=30000/1001", audioChain: "atempo=1.0007",
		codec: "h264_nvenc", gpuColor: true, sizeMB: 24.8,
	}
	joined := strings.Join(tr.Details(), "\n")
	for _, want := range []string{"window", "crop=iw-6:ih-6:6:6", "fps=30000/1001", "atempo=1.0007", "h264_nvenc", "24.8MB", "OpenCL"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("明细缺 %q: %s", want, joined)
		}
	}
}

func TestStageDebugUnwiredIsSilent(t *testing.T) {
	stageDebug(context.Background(), "不应 panic")
	var got []string
	ctx := WithStageDebug(context.Background(), func(msg string) { got = append(got, msg) })
	stageDebug(ctx, "明细")
	if len(got) != 1 || got[0] != "明细" {
		t.Fatalf("接线后明细未送达: %v", got)
	}
}

// 真实出片路径必须同时产出摘要(info)与明细(debug),否则"每条高光都经过这些流程"
// 无从在日志里核对。
func TestVersionEmitsStageTrace(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for offline media contract")
	}
	ctx := ffmpeg.WithThreadConfig(context.Background(), ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
	r := ffmpeg.NewRunner(binDir)
	root := t.TempDir()
	master := filepath.Join(root, "master.mp4")
	if out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=25:duration=1",
		"-f", "lavfi", "-i", "sine=sample_rate=48000:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-threads", "1", "-c:a", "aac", master).CombinedOutput(); err != nil {
		t.Fatalf("master encode failed: %v\n%s", err, out)
	}
	dir := t.TempDir()
	cfg := configfixture.FullConfig()
	cfg.OutDir, cfg.OutName = dir, "movie-{seq:03d}.mp4"
	cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset = "libx264", "ultrafast"
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	cfg.Dedup, cfg.Overlay = config.DedupCfg{}, config.OverlayCfg{}
	cfg.Master.Cropping.Mode = "full"
	cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
	cfg.Dedup.EncodingVariation.CRFCandidates = []int{23}
	p := dedup.GenParams(rand.New(rand.NewSource(7)), cfg, 1, nil, nil, nil)

	var logs, details []string
	ctx = WithStageDebug(ctx, func(msg string) { details = append(details, msg) })
	if _, err := Version(ctx, r, p, 1, "", "test", cfg, master, dir,
		func(msg string) { logs = append(logs, msg) }, nil, nil); err != nil {
		t.Fatalf("Version: %v", err)
	}
	var summary string
	for _, line := range logs {
		if strings.HasPrefix(line, "流程核对: ") {
			summary = line
		}
	}
	if summary == "" {
		t.Fatalf("运行日志缺流程核对摘要: %v", logs)
	}
	for _, domain := range []string{"剪辑=", "去重=", "蒙版=", "编码=", "规格=", "并发="} {
		if !strings.Contains(summary, domain) {
			t.Fatalf("摘要缺域 %s: %s", domain, summary)
		}
	}
	if len(details) == 0 {
		t.Fatal("诊断级明细为空")
	}
	t.Logf("运行日志: %s", summary)
	for _, line := range details {
		t.Logf("诊断级: %s", line)
	}
	joined := strings.Join(details, "\n")
	for _, want := range []string{"剪辑: 模式=full", "去重: 视频滤镜", "蒙版: 模板融合=", "编码: libx264", "规格: 产物", "并发: 分段并行="} {
		if !strings.Contains(joined, want) {
			t.Fatalf("明细缺 %q: %s", want, joined)
		}
	}
}
