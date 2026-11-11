package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func TestRationalChunkFrameGrid(t *testing.T) {
	p := baseParams()
	p.FPS, p.FullDuration, p.Atempo = "24000/1001", 20, 1
	p.FPSInterp, p.FPSInterpMode, p.BlackRatio, p.BlackSeed = true, "black", 0.2, 1000
	before := *p
	c := config.Default()
	const fps = 24000.0 / 1001
	for i := 0; i < 3; i++ {
		args := buildChunkArgs(p, c, "libx264", "ultrafast", "master.mp4", "chunk.mp4", TextLayers{}, i, 3, 20)
		start, dur := chunkTiling(i, 3, 20, fps)
		if i == 2 {
			dur += 0.5
		}
		joined := strings.Join(args, " ")
		for _, want := range []string{
			"-ss " + trimFloat(start, 3), "-t " + trimFloat(dur, 3),
			"setpts=PTS+" + trimFloat(start, 6) + "/TB,",
			fmt.Sprintf("random(n+%d)", 1000+int64(math.Round(start*fps))),
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("chunk %d missing %s in %s", i, want, joined)
			}
		}
	}
	if !reflect.DeepEqual(*p, before) {
		t.Fatal("chunk builder mutated params")
	}
}

// Explicit opt-in; synthetic media, CPU only, and no model execution.
func TestRationalFPSChunkCPUExport(t *testing.T) {
	bin := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if bin == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for real FFmpeg regression")
	}
	r := ffmpeg.NewRunner(bin)
	for _, path := range []string{r.FFmpeg, r.FFprobe} {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			t.Fatalf("missing executable %s: %v", path, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
	dir := t.TempDir()
	master := filepath.Join(dir, "master.mp4")
	fixedExportCommand(t, ctx, r.FFmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=24000/1001:duration=20",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=20",
		"-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-pix_fmt", "yuv420p", "-c:a", "aac", master)
	c := config.Default()
	c.FixedExportDurationSec = 20
	c.OutDir, c.OutName = dir, "rational-{seq:03d}.mp4"
	c.Encoding.Encoder.Codec, c.Encoding.Encoder.Preset = "libx264", "ultrafast"
	c.Encoding.Encoder.TimeoutSec = 150
	c.Encoding.GPUColorPipeline.Enabled = false
	c.Spec.OutputSpec.MinimumFileSizeMB = 0
	c.Spec.OutputSpec.AudioSampleRateHz = 48000
	c.Dedup, c.Overlay = config.DedupCfg{}, config.OverlayCfg{}
	c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"24000/1001"}
	c.Dedup.EncodingVariation.CRFCandidates = []int{23}
	c.Clip.Cropping.Mode = "full"
	// Probe the real master duration and exercise Reserve before exporting.
	masterDur, err := r.ProbeDuration(ctx, master)
	if err != nil {
		t.Fatal(err)
	}
	st, err := dedup.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Reserve(1, masterDur, c)
	if err != nil {
		t.Fatal(err)
	}
	before := *p
	serial := filepath.Join(dir, "serial.mp4")
	fixedExportCommand(t, ctx, r.FFmpeg, BuildArgs(p, c, master, serial, dir, TextLayers{})...)
	defer ffmpeg.SetChunkThresholdsForTest(5)()
	n := ffmpeg.ChunkCount(p.Duration())
	if n < 2 {
		t.Fatalf("CPU environment cannot exercise chunking: %d", n)
	}
	var logs []string
	out, err := Version(ctx, r, p, 1, "", "fps", c, master, dir, func(s string) { logs = append(logs, s); t.Log(s) }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	logText := strings.Join(logs, "\n")
	if !strings.Contains(logText, "CPU 软编分段并行") || strings.Contains(logText, "退回") || strings.Contains(logText, "回退") {
		t.Fatalf("chunked encode did not succeed without fallback: %s", logText)
	}
	chunkLogs, _ := filepath.Glob(filepath.Join(dir, "ffmpeg_last.log.chunk*"))
	if len(chunkLogs) != n {
		t.Fatalf("want %d chunk logs, got %v", n, chunkLogs)
	}
	if _, err := os.Stat(filepath.Join(dir, "ffmpeg_last.log.merge")); err != nil {
		t.Fatal(err)
	}
	client := media.NewClient(r.FFmpeg, r.FFprobe, media.ExecRunner{Timeout: 30 * time.Second})
	for _, path := range []string{serial, out} {
		info := fixedExportVerify(t, ctx, client, filepath.Base(path), path, 20)
		if math.Abs(info.FPS-24000.0/1001) > 1e-9 || info.SampleRate != 48000 {
			t.Fatalf("wrong stream timing: %+v", info)
		}
	}
	frames := func(path string) int {
		b, err := ffmpeg.HiddenCommand(ctx, r.FFprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=nb_frames", "-of", "json", path).Output()
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Streams []struct {
				Frames string `json:"nb_frames"`
			} `json:"streams"`
		}
		if err := json.Unmarshal(b, &doc); err != nil || len(doc.Streams) != 1 {
			t.Fatalf("invalid frame probe: %s %v", b, err)
		}
		v, err := strconv.Atoi(doc.Streams[0].Frames)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a, b := frames(serial), frames(out)
	t.Logf("CPU chunks=%d serialFrames=%d chunkedFrames=%d masterDuration=%.9f", n, a, b, masterDur)
	// The final EOF rounding may differ by one output frame; seams must not
	// accumulate one rounding error per chunk.
	if diff := a - b; diff < -1 || diff > 1 {
		t.Fatalf("chunk seams accumulated frame errors: serial=%d chunked=%d", a, b)
	}
	if !reflect.DeepEqual(*p, before) {
		t.Fatal("export mutated reserved params")
	}
	for name, want := range map[string]string{"params_db.json": "v12:" + dedup.PHashV12(p), "content_db.json": "v12:" + dedup.CHashV4(p)} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var hashes map[string]string
		if err := json.Unmarshal(data, &hashes); err != nil {
			t.Fatal(err)
		}
		if hashes["1"] != want {
			t.Fatalf("%s no longer matches exported params", name)
		}
	}
}
