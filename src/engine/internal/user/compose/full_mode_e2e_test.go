package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
)

// Opt in with FENGSHEN_TEST_FFMPEG_DIR pointing to a sandbox ffmpeg/ffprobe pair.
// Inputs, outputs and logs stay in t.TempDir, so this test never touches real media.
func TestFullModeEndToEnd(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR to run isolated media regression")
	}
	ffmpegPath := filepath.Join(binDir, "ffmpeg.exe")
	ffprobePath := filepath.Join(binDir, "ffprobe.exe")
	run := func(t *testing.T, executable string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, executable, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s failed: %v\n%s", executable, err, out)
		}
		return out
	}
	for _, duration := range []float64{0.48, 2.48} {
		t.Run(fmt.Sprintf("%.2fs", duration), func(t *testing.T) {
			dir := t.TempDir()
			masterPath, outPath := filepath.Join(dir, "master.mp4"), filepath.Join(dir, "out.mp4")
			run(t, ffmpegPath, "-hide_banner", "-loglevel", "error", "-y",
				"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=160x120:rate=25:duration=%.2f", duration),
				"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:sample_rate=48000:duration=%.2f", duration),
				"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", masterPath)
			cfg := configfixture.FullConfig()
			cfg.Encoding.GPUColorPipeline.Enabled = false
			cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset = "libx264", "ultrafast"
			p := &dedup.Params{
				FullDuration: duration, TargetDuration: int(duration), ScaleFactor: 1, FPS: "25",
				Saturation: 1, Contrast: 1, Gamma: 1, Atempo: 1, CRF: 18,
			}
			run(t, ffmpegPath, BuildArgs(p, cfg, masterPath, outPath, dir, TextLayers{})...)
			for _, path := range []string{masterPath, outPath} {
				out := run(t, ffprobePath, "-v", "error", "-select_streams", "v:0", "-count_frames",
					"-show_entries", "stream=duration,nb_read_frames", "-of", "json", path)
				var info struct {
					Streams []map[string]string
				}
				if err := json.Unmarshal(out, &info); err != nil || len(info.Streams) != 1 {
					t.Fatalf("invalid video probe: %s (%v)", out, err)
				}
				gotDuration, _ := strconv.ParseFloat(info.Streams[0]["duration"], 64)
				gotFrames, _ := strconv.Atoi(info.Streams[0]["nb_read_frames"])
				if math.Abs(gotDuration-duration) > 0.001 || gotFrames != int(math.Round(duration*25)) {
					t.Fatalf("%s trimmed: duration=%v frames=%d; want %v / %d",
						path, gotDuration, gotFrames, duration, int(math.Round(duration*25)))
				}
			}
		})
	}
}
