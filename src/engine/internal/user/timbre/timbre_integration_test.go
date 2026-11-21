package timbre

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/master"
)

// AC5.4:音色处理产物必须能被 ValidateMaster 覆盖——时长守恒 + 音/视频流时长差 <0.1s。
// 真跑内置 ffmpeg 全链(合成母带 → Process 直通路径 → ValidateMaster)。
func TestProcessMuxValidateIntegration(t *testing.T) {
	r := ffmpeg.NewRunner(filepath.Join("..", "..", "bin"))
	if _, err := os.Stat(r.FFmpeg); err != nil {
		t.Skip("无内置 ffmpeg")
	}
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "master.mp4")
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg,
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x576:rate=25:duration=6",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=6",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "30", "-preset", "ultrafast",
		"-c:a", "aac", src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("合成母带失败: %v: %s", err, out)
	}
	if err := master.ValidateMaster(ctx, r, src, 1); err != nil {
		t.Fatalf("源母带校验失败: %v", err)
	}

	cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: true, Fallback: "dsp"}}
	out, rep, err := ProcessWithModels(ctx, r, cfg, src, dir, "128k", func(string, ...any) {}, nil)
	if err != nil {
		t.Fatalf("DSP 直通路径失败: %v", err)
	}
	if out == src {
		t.Fatalf("直通路径也应产出新文件: %s", out)
	}
	if rep.Fallback != "" {
		t.Fatalf("不该回落: %+v", rep)
	}
	if err := master.ValidateMaster(ctx, r, out, 1); err != nil {
		t.Fatalf("处理后产物过不了 ValidateMaster: %v", err)
	}
	dur, err := r.ProbeDuration(ctx, out)
	if err != nil || dur < 5.9 || dur > 6.1 {
		t.Fatalf("处理后时长 %v 不守恒(err=%v)", dur, err)
	}
}
