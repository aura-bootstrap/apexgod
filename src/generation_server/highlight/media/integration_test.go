//go:build integration

package media_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/media"
)

func TestFFmpegIntegration(t *testing.T) {
	ffmpeg := integrationTool("MYCLIP_TEST_FFMPEG", "ffmpeg")
	if ffmpeg == "" {
		t.Skip("未配置 FFmpeg；设置 MYCLIP_TEST_FFMPEG 或将 ffmpeg 放入 PATH")
	}
	ffprobe := integrationTool("MYCLIP_TEST_FFPROBE", "ffprobe")
	directory := t.TempDir()
	source := filepath.Join(directory, "source.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, ffmpeg,
		"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=320x240:rate=24:duration=12",
		"-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=16000:duration=12",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", source,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("生成固定测试媒体失败: %v: %s", err, output)
	}
	client := media.NewClient(ffmpeg, ffprobe, media.ExecRunner{Timeout: 30 * time.Second})
	if ffprobe == "" {
		t.Log("未配置 ffprobe；时长与导出后实际时长子测试将跳过")
	}

	t.Run("duration", func(t *testing.T) {
		if ffprobe == "" {
			t.Skip("设置 MYCLIP_TEST_FFPROBE 后执行")
		}
		duration, err := client.Duration(ctx, source)
		if err != nil || duration < 11 || duration > 13 {
			t.Fatalf("ffprobe 时长错误: %f %v", duration, err)
		}
	})
	t.Run("scene and contact sheet", func(t *testing.T) {
		boundaries, err := client.SceneBoundaries(ctx, source, 12)
		if err != nil || len(boundaries) < 2 || boundaries[0] != 0 || boundaries[len(boundaries)-1] != 12 {
			t.Fatalf("镜头边界错误: %v %v", boundaries, err)
		}
		sheet := filepath.Join(directory, "sheet.jpg")
		if err := client.ContactSheet(ctx, media.SheetRequest{SourcePath: source, OutputPath: sheet, StartSec: 0, EndSec: 12}); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(sheet)
		if err != nil || info.Size() == 0 {
			t.Fatalf("Contact Sheet 无效: %v", err)
		}
	})
	t.Run("H264 AAC export and actual duration", func(t *testing.T) {
		if ffprobe == "" {
			t.Skip("设置 MYCLIP_TEST_FFPROBE 后执行")
		}
		output := filepath.Join(directory, "clip.mp4")
		if err := client.ExportClip(ctx, media.ExportRequest{SourcePath: source, OutputPath: output, StartSec: 2, EndSec: 6}); err != nil {
			t.Fatal(err)
		}
		duration, err := client.Duration(ctx, output)
		if err != nil || duration < 3.5 || duration > 4.5 {
			t.Fatalf("导出实际时长错误: %f %v", duration, err)
		}
	})
	t.Run("failed export leaves no fragment", func(t *testing.T) {
		output := filepath.Join(directory, "broken.mp4")
		err := client.ExportClip(ctx, media.ExportRequest{SourcePath: filepath.Join(directory, "missing.mp4"), OutputPath: output, StartSec: 0, EndSec: 2})
		if err == nil {
			t.Fatal("无效输入导出未失败")
		}
		if _, statErr := os.Stat(output); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("失败导出留下残片: %v", statErr)
		}
	})
}

func integrationTool(environmentName, defaultName string) string {
	if configured := os.Getenv(environmentName); configured != "" {
		if info, err := os.Stat(configured); err == nil && !info.IsDir() {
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
