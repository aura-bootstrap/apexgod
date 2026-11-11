package userapp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func TestLocalVideoConverterRealFFmpegLandscapeAndPortrait(t *testing.T) {
	binDir := filepath.Join("..", "..", "bin")
	if _, err := os.Stat(filepath.Join(binDir, "ffmpeg.exe")); err != nil {
		t.Skipf("built-in ffmpeg is unavailable: %v", err)
	}
	runner := ffmpeg.NewRunner(binDir)
	if err := runner.Exist(); err != nil {
		t.Skipf("built-in ffmpeg self-check failed: %v", err)
	}
	converter := &localVideoConverter{runner: runner}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	for _, tc := range []struct {
		name       string
		sourceSize string
		wantWidth  int
		wantHeight int
	}{
		{name: "landscape", sourceSize: "160x90", wantWidth: 1280, wantHeight: 720},
		{name: "portrait", sourceSize: "90x160", wantWidth: 720, wantHeight: 1280},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "source.mp4")
			output := filepath.Join(dir, "output.mp4")
			if err := runner.Run(ctx, []string{
				"-y",
				"-f", "lavfi", "-i", "testsrc2=size=" + tc.sourceSize + ":rate=10:duration=0.3",
				"-f", "lavfi", "-i", "sine=frequency=1000:duration=0.3",
				"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", source,
			}, filepath.Join(dir, "source.log")); err != nil {
				t.Fatalf("create source: %v", err)
			}
			if err := converter.Convert(ctx, source, output, "720P"); err != nil {
				t.Fatalf("convert: %v", err)
			}
			streams := probeStreams(t, ctx, runner.FFprobe, output)
			if len(streams) != 2 {
				t.Fatalf("expected video and audio streams, got %+v", streams)
			}
			video, audio := streams[0], streams[1]
			if video.CodecType != "video" || video.CodecName != "h264" || video.Width != tc.wantWidth || video.Height != tc.wantHeight {
				t.Fatalf("unexpected video stream: %+v", video)
			}
			if audio.CodecType != "audio" || audio.CodecName != "aac" {
				t.Fatalf("audio was not copied: %+v", audio)
			}
			if err := runner.Run(ctx, []string{"-v", "error", "-i", output, "-f", "null", "-"}, filepath.Join(dir, "decode.log")); err != nil {
				t.Fatalf("converted video is not readable: %v", err)
			}
		})
	}
}

type converterProbeStream struct {
	CodecType string `json:"codec_type"`
	CodecName string `json:"codec_name"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

func probeStreams(t *testing.T, ctx context.Context, ffprobe, path string) []converterProbeStream {
	t.Helper()
	out, err := ffmpeg.HiddenCommand(ctx, ffprobe,
		"-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height", "-of", "json", path,
	).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", path, err)
	}
	var payload struct {
		Streams []converterProbeStream `json:"streams"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("decode ffprobe output: %v", err)
	}
	return payload.Streams
}
