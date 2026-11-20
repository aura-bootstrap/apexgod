package engine

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/shared/build"
)

// 高光出片队列与普通链共用 executeSourceVersion/Version,本测试锁住"每条成片都
// 产出逐域流程核对"这一契约:摘要必须进事件流(info),明细必须经 debug 通道送达。
// 队列换成简化出片实现或摘掉 WithStageDebug 接线都会在此失败。
func TestSourceVersionEmitsStageTrace(t *testing.T) {
	bin := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if bin == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for offline stage trace contract")
	}
	oldFlavor := build.Flavor
	build.Flavor = "internal"
	defer func() { build.Flavor = oldFlavor }()

	ctx := ffmpeg.WithThreadConfig(context.Background(), ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
	r := ffmpeg.NewRunner(bin)
	master := filepath.Join(t.TempDir(), "master.mp4")
	if out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=25:duration=1",
		"-f", "lavfi", "-i", "sine=sample_rate=48000:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-threads", "1", "-c:a", "aac", master).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	dir := t.TempDir()
	cfg := sourceTestConfig()
	cfg.OutDir, cfg.OutName = dir, "movie-{seq:03d}.mp4"
	cfg.Encoding.Encoder.Preset = "ultrafast"
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	cfg.Dedup, cfg.Overlay = config.DedupCfg{}, config.OverlayCfg{}
	cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
	cfg.Dedup.EncodingVariation.CRFCandidates = []int{23}
	st := newFakeSourceStore(1, nil, nil)
	st.reserveFn = func(int, float64) (*dedup.Params, error) {
		return dedup.GenParams(rand.New(rand.NewSource(7)), cfg, 1, nil, nil, nil), nil
	}
	ops := newFakeSourceOps()
	ops.probeDur[master] = 1
	ops.composeVersion = compose.Version

	events := make(chan Event, 1024)
	completed, fatal := executeSourceVersion(ctx, cfg, r, dir, "trace", nil, events,
		SourceVersion{Seq: 1, Path: master}, SourceOptions{}, st, ops.sourceVersionOperations)
	if !completed || fatal != nil {
		t.Fatalf("unexpected execution: %v %v", completed, fatal)
	}
	close(events)
	var summary string
	var debugLines []string
	for ev := range events {
		if ev.Type != EvLog {
			continue
		}
		if strings.Contains(ev.Msg, "流程核对: ") {
			summary = ev.Msg
		}
		if ev.Level == LevelDebug {
			debugLines = append(debugLines, ev.Msg)
		}
	}
	if summary == "" {
		t.Fatal("高光队列未产出流程核对摘要")
	}
	if !strings.Contains(summary, "剪辑=跳过(高光)") {
		t.Fatalf("高光摘要未明确跳过剪辑: %s", summary)
	}
	for _, domain := range []string{"剪辑=", "去重=", "蒙版=", "编码=", "规格=", "并发="} {
		if !strings.Contains(summary, domain) {
			t.Fatalf("摘要缺域 %s: %s", domain, summary)
		}
	}
	if !strings.HasPrefix(summary, "[1] ") {
		t.Fatalf("摘要缺版本号前缀: %s", summary)
	}
	joined := strings.Join(debugLines, "\n")
	for _, want := range []string{"剪辑=跳过(高光)", "去重: 视频滤镜", "蒙版: 模板融合=", "编码: ", "规格: 产物", "并发: 分段并行="} {
		if !strings.Contains(joined, want) {
			t.Fatalf("debug 明细缺 %q: %s", want, joined)
		}
	}
}
