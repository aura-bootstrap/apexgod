//go:build integration

package transcript_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/transcript"
)

func TestWhisperCPPIntegration(t *testing.T) {
	cli := os.Getenv("MYCLIP_TEST_WHISPER_CLI")
	model := os.Getenv("MYCLIP_TEST_WHISPER_MODEL")
	ffmpeg := os.Getenv("MYCLIP_TEST_FFMPEG")
	if cli == "" || model == "" || ffmpeg == "" {
		t.Skip("显式设置 MYCLIP_TEST_WHISPER_CLI、MYCLIP_TEST_WHISPER_MODEL、MYCLIP_TEST_FFMPEG 后执行")
	}
	directory := t.TempDir()
	source := filepath.Join(directory, "speech.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, ffmpeg,
		"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=black:s=320x240:r=24:d=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:d=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", source,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("生成 Whisper 测试媒体失败: %v: %s", err, output)
	}
	backend := &transcript.WhisperCPP{
		CLIPath: cli, ModelPath: model, FFmpegPath: ffmpeg, WorkDir: filepath.Join(directory, "work"),
		Runner: media.ExecRunner{Timeout: 5 * time.Minute},
	}
	result, err := backend.Transcribe(ctx, domain.Episode{EpisodeNumber: 1, VideoPath: source}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Source, "whisper-cli:") || result.ConfirmedNoSpeech {
		t.Fatalf("Whisper 来源或空语音证据错误")
	}
	for _, item := range result.Items {
		if len(item.Words) == 0 {
			t.Fatal("真实 Whisper JSON 未保留词级证据")
		}
	}
}

func integrationToolExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
