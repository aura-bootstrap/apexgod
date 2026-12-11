package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

type realSubtitleCleaner struct {
	runner *ffmpeg.Runner
	calls  atomic.Int32
}

func (c *realSubtitleCleaner) Remove(ctx context.Context, req subtitleproc.CleanRequest, _ subtitleproc.CleanOptions, progress func(float64)) (subtitleproc.CleanReport, error) {
	c.calls.Add(1)
	if progress != nil {
		progress(0)
	}
	if err := os.MkdirAll(req.WorkDir, 0o700); err != nil {
		return subtitleproc.CleanReport{}, err
	}
	duration := req.SourceEnd - req.SourceStart
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", req.Input,
		"-ss", fmt.Sprintf("%.6f", req.SourceStart), "-t", fmt.Sprintf("%.6f", duration),
		"-map", "0:v:0", "-map", "0:a:0?", "-c:v", "libx264", "-preset", "ultrafast",
		"-crf", "18", "-pix_fmt", "yuv420p", "-c:a", "aac", req.Output}
	cmd := ffmpeg.HiddenCommand(ctx, c.runner.FFmpeg, args...)
	if output, err := cmd.CombinedOutput(); err != nil {
		return subtitleproc.CleanReport{}, fmt.Errorf("real clean trim: %w: %s", err, output)
	}
	if progress != nil {
		progress(1)
	}
	return subtitleproc.CleanReport{Frames: int(duration * 25), RepairedFrames: int(duration * 25), AlgorithmVersion: "real-compose-cleaner", Engine: "ffmpeg", OutputDuration: duration}, nil
}

type cancelingBurnRunner struct {
	*ffmpeg.Runner
	cancel context.CancelFunc
	once   sync.Once
}

func (r *cancelingBurnRunner) Run(ctx context.Context, args []string, logPath string) error {
	r.once.Do(r.cancel)
	return r.Runner.Run(ctx, args, logPath)
}

func TestSubtitleComposeRealFFmpegModes(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR to run real subtitle compose")
	}
	r := ffmpeg.NewRunner(binDir)
	for _, path := range []string{r.FFmpeg, r.FFprobe} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("required real media binary %s: %v", path, err)
		}
	}
	root := t.TempDir()
	master := filepath.Join(root, "master.mp4")
	makeFinishVideo(t, r, master, "black", "320x180", 16, 440)
	fontData, err := os.ReadFile(`C:\Windows\Fonts\msyh.ttc`)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "font.ttc"), fontData, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "fonts.json")
	if err := os.WriteFile(manifest, []byte(`{"fonts":[{"id":"font.ttc","file":"font.ttc"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cues := []subtitlecue.Cue{
		{ID: "a", SourceStart: .2, SourceEnd: 1, Start: .2, End: 1, SourceText: "第一條字幕", FinalText: "第一條字幕", Origin: subtitlecue.OriginSidecar},
		{ID: "b", SourceStart: 2.2, SourceEnd: 3, Start: 2.2, End: 3, SourceText: "第二條：測試", FinalText: "第二條：測試", Origin: subtitlecue.OriginSidecar},
		{ID: "c", SourceStart: 3.2, SourceEnd: 3.9, Start: 3.2, End: 3.9, SourceText: "第三條", FinalText: "第三條", Origin: subtitlecue.OriginSidecar},
	}
	tests := []struct {
		name          string
		configure     func(*dedup.Params)
		wantCleanCall int32
		visibleAt     float64
	}{
		{name: "full", configure: func(p *dedup.Params) { p.FullDuration = 4 }, wantCleanCall: 1, visibleAt: .5},
		{name: "window", configure: func(p *dedup.Params) {
			p.FullDuration, p.HeadCut, p.TargetDuration = 0, 1, 3
		}, wantCleanCall: 1, visibleAt: 1.5},
		{name: "shuffle", configure: func(p *dedup.Params) {
			p.FullDuration, p.TargetDuration = 0, 4
			p.Segments = []dedup.Segment{{Start: 2, Dur: 2}, {Start: 0, Dur: 2}}
		}, wantCleanCall: 2, visibleAt: .5},
		{name: "chunked", configure: func(p *dedup.Params) { p.FullDuration = 14 }, wantCleanCall: 1, visibleAt: .5},
		{name: "xfade", configure: func(p *dedup.Params) {
			p.FullDuration, p.TargetDuration = 0, 4
			p.Segments = []dedup.Segment{{Start: 0, Dur: 2.4}, {Start: 2, Dur: 2.4}}
			p.Transitions = []dedup.Transition{{AfterSeg: 0, Kind: "fade", Frames: 10}}
		}, wantCleanCall: 2, visibleAt: .5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(root, tc.name)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfg, p := finishTestConfig(dir)
			cfg.OutName = tc.name + ".mp4"
			cfg.Subtitle.Processing.Mode = "remaster"
			cfg.Subtitle.Text.Conversion = "none"
			cfg.Subtitle.Style.OverrideFont = true
			cfg.Subtitle.Style.FontFile = "font.ttc"
			cfg.Subtitle.Style.FontSize = 20
			cfg.Subtitle.Style.MaxLines = 2
			cfg.Subtitle.Style.BottomMargin = 12
			cfg.Subtitle.Style.Outline = 1
			cfg.Subtitle.Style.Shadow = 0
			cfg.Subtitle.Output.WriteSRT = true
			cfg.Subtitle.Output.WriteASS = true
			cfg.Subtitle.Output.BurnIn = true
			cfg.Subtitle.Output.Verify = true
			cfg.Subtitle.Output.CRF = 18
			tc.configure(p)
			if tc.name == "chunked" {
				defer ffmpeg.SetChunkThresholdsForTest(1)()
			}
			cache, err := subtitleproc.NewCache(filepath.Join(dir, "cache"))
			if err != nil {
				t.Fatal(err)
			}
			cleaner := &realSubtitleCleaner{runner: r}
			processor := &subtitleproc.Processor{
				Cache: cache, Cleaner: cleaner, FontSourceManifest: manifest, FontsDir: root,
				ResourceRevision: "real-compose-test", BurnRunner: r,
			}
			ctx := ffmpeg.WithThreadConfig(context.Background(), ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
			var logLines []string
			out, err := VersionWithSubtitles(ctx, r, p, 1, "", "real", cfg, master, dir, func(msg string) {
				logLines = append(logLines, msg)
				t.Log(msg)
			}, nil, nil, processor, cues)
			if err != nil {
				logs, _ := filepath.Glob(filepath.Join(dir, "*.log*"))
				for _, path := range logs {
					data, _ := os.ReadFile(path)
					t.Logf("%s\n%s", path, data)
				}
				t.Fatal(err)
			}
			if tc.name == "chunked" && !strings.Contains(strings.Join(logLines, "\n"), "分段并行2路") {
				t.Fatalf("chunked case did not execute two real chunks: %v", logLines)
			}
			if cleaner.calls.Load() != tc.wantCleanCall {
				t.Fatalf("clean calls=%d want=%d", cleaner.calls.Load(), tc.wantCleanCall)
			}
			base := strings.TrimSuffix(out, filepath.Ext(out))
			for _, path := range []string{out, base + ".srt", base + ".ass", base + ".subtitle-report.json"} {
				if info, err := os.Stat(path); err != nil || info.Size() == 0 {
					t.Fatalf("missing artifact %s: %v", path, err)
				}
			}
			var report subtitleproc.Report
			data, err := os.ReadFile(base + ".subtitle-report.json")
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			parsed, err := subtitlecue.ParseSRT(base + ".srt")
			if err != nil {
				t.Fatal(err)
			}
			if report.CueCount == 0 || report.CueCount != len(parsed) || !report.Output.DurationVerified || report.Output.SHA256 == "" {
				t.Fatalf("invalid output/cue evidence: report=%+v parsed=%d", report, len(parsed))
			}
			ass, err := os.ReadFile(base + ".ass")
			if err != nil {
				t.Fatal(err)
			}
			for _, cue := range parsed {
				if !strings.Contains(string(ass), strings.ReplaceAll(cue.FinalText, "\n", `\N`)) {
					t.Fatalf("ASS/SRT final text mismatch: %q\n%s", cue.FinalText, ass)
				}
			}
			visible := subtitleBrightPixels(t, r, out, tc.visibleAt)
			invisible := subtitleBrightPixels(t, r, out, 0)
			if visible < 20 || invisible > 5 {
				t.Fatalf("libass pixels visible=%d invisible=%d at %.2f", visible, invisible, tc.visibleAt)
			}
		})
	}
	t.Run("multi_version_cache_and_independent_sidecars", func(t *testing.T) {
		dir := filepath.Join(root, "versions")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg, p := finishTestConfig(dir)
		cfg.OutName = "shared-{seq}.mp4"
		cfg.Subtitle.Processing.Mode = "remaster"
		cfg.Subtitle.Text.Conversion = "none"
		cfg.Subtitle.Style.OverrideFont = true
		cfg.Subtitle.Style.FontFile = "font.ttc"
		cfg.Subtitle.Style.FontSize = 20
		cfg.Subtitle.Style.MaxLines = 2
		cfg.Subtitle.Style.BottomMargin = 12
		cfg.Subtitle.Output.WriteSRT = true
		cfg.Subtitle.Output.WriteASS = true
		cfg.Subtitle.Output.BurnIn = true
		cfg.Subtitle.Output.Verify = true
		cfg.Subtitle.Output.CRF = 18
		p.FullDuration = 4
		cache, err := subtitleproc.NewCache(filepath.Join(dir, "cache"))
		if err != nil {
			t.Fatal(err)
		}
		cleaner := &realSubtitleCleaner{runner: r}
		processor := &subtitleproc.Processor{Cache: cache, Cleaner: cleaner, FontSourceManifest: manifest, FontsDir: root, ResourceRevision: "real-versions", BurnRunner: r}
		first, err := VersionWithSubtitles(context.Background(), r, p, 1, "", "real", cfg, master, dir, nil, nil, nil, processor, cues)
		if err != nil {
			t.Fatal(err)
		}
		second, err := VersionWithSubtitles(context.Background(), r, p, 2, "", "real", cfg, master, dir, nil, nil, nil, processor, cues)
		if err != nil {
			t.Fatal(err)
		}
		if first == second || cleaner.calls.Load() != 1 {
			t.Fatalf("versions did not share exactly one cleaning: first=%q second=%q calls=%d", first, second, cleaner.calls.Load())
		}
		data, err := os.ReadFile(strings.TrimSuffix(second, ".mp4") + ".subtitle-report.json")
		if err != nil {
			t.Fatal(err)
		}
		var report subtitleproc.Report
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Sources) != 1 || !report.Sources[0].CacheHit {
			t.Fatalf("second version did not record cache hit: %+v", report.Sources)
		}
		firstSRT, err := os.Stat(strings.TrimSuffix(first, ".mp4") + ".srt")
		if err != nil {
			t.Fatal(err)
		}
		secondSRT, err := os.Stat(strings.TrimSuffix(second, ".mp4") + ".srt")
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(firstSRT, secondSRT) {
			t.Fatal("version sidecars unexpectedly alias the same file")
		}
	})
	t.Run("cancel_burn_keeps_committed_cache", func(t *testing.T) {
		dir := filepath.Join(root, "cancel")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg, p := finishTestConfig(dir)
		cfg.OutName = "cancel.mp4"
		cfg.Subtitle.Processing.Mode = "remaster"
		cfg.Subtitle.Text.Conversion = "none"
		cfg.Subtitle.Style.OverrideFont = true
		cfg.Subtitle.Style.FontFile = "font.ttc"
		cfg.Subtitle.Style.FontSize = 20
		cfg.Subtitle.Style.MaxLines = 2
		cfg.Subtitle.Style.BottomMargin = 12
		cfg.Subtitle.Output.WriteSRT = true
		cfg.Subtitle.Output.WriteASS = true
		cfg.Subtitle.Output.BurnIn = true
		cfg.Subtitle.Output.Verify = true
		cfg.Subtitle.Output.CRF = 18
		p.FullDuration = 4
		cache, err := subtitleproc.NewCache(filepath.Join(dir, "cache"))
		if err != nil {
			t.Fatal(err)
		}
		cleaner := &realSubtitleCleaner{runner: r}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		burn := &cancelingBurnRunner{Runner: r, cancel: cancel}
		processor := &subtitleproc.Processor{Cache: cache, Cleaner: cleaner, FontSourceManifest: manifest, FontsDir: root, ResourceRevision: "real-cancel", BurnRunner: burn}
		out, err := VersionWithSubtitles(ctx, r, p, 1, "", "real", cfg, master, dir, nil, nil, nil, processor, cues)
		if err == nil || out != "" || ctx.Err() != context.Canceled {
			t.Fatalf("burn cancellation did not propagate: out=%q err=%v ctx=%v", out, err, ctx.Err())
		}
		for _, path := range []string{"cancel.mp4", "cancel.srt", "cancel.ass", "cancel.subtitle-report.json"} {
			if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
				t.Fatalf("canceled group published %s", path)
			}
		}
		videos, _ := filepath.Glob(filepath.Join(dir, "cache", "*.mp4"))
		manifests, _ := filepath.Glob(filepath.Join(dir, "cache", "*.json"))
		if cleaner.calls.Load() != 1 || len(videos) != 1 || len(manifests) != 1 {
			t.Fatalf("committed clean cache not retained: clean=%d videos=%v manifests=%v", cleaner.calls.Load(), videos, manifests)
		}
	})
}

func subtitleBrightPixels(t *testing.T, r *ffmpeg.Runner, path string, at float64) int {
	t.Helper()
	cmd := ffmpeg.HiddenCommand(context.Background(), r.FFmpeg, "-v", "error", "-ss", fmt.Sprintf("%.3f", at), "-i", path,
		"-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "gray", "pipe:1")
	output, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("decode subtitle pixels: %v: %s", err, ee.Stderr)
		}
		t.Fatal(err)
	}
	if len(output) != 320*180 {
		t.Fatalf("decoded %d bytes, want %d", len(output), 320*180)
	}
	count := 0
	for _, value := range output[320*100:] {
		if value > 100 {
			count++
		}
	}
	return count
}
