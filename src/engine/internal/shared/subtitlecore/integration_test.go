package subtitlecore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/shared/subtitlecore/media"
)

func bundledBinaries(t *testing.T) (string, string) {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../../../../.."))
	ffmpeg := filepath.Join(root, "assets", "runtime_bins", "ffmpeg", "ffmpeg.exe")
	ffprobe := filepath.Join(root, "assets", "runtime_bins", "ffmpeg", "ffprobe.exe")
	for _, path := range []string{ffmpeg, ffprobe} {
		if runtime.GOOS != "windows" {
			t.Fatalf("real media test requires the repository Windows binaries; current OS %s", runtime.GOOS)
		}
		if st, err := os.Stat(path); err != nil || st.IsDir() {
			t.Fatalf("required real media dependency %s: %v", path, err)
		}
	}
	t.Setenv("FENGSHEN_FFMPEG", ffmpeg)
	t.Setenv("FENGSHEN_FFPROBE", ffprobe)
	return ffmpeg, ffprobe
}

func runRealFFmpeg(ctx context.Context, ffmpeg string, args ...string) error {
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg %v: %w: %s", args, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func makeRealSubtitleClip(t *testing.T, ctx context.Context, ffmpeg, dir string) string {
	t.Helper()
	base := filepath.Join(dir, "source.mp4")
	filters := []string{"testsrc2=size=160x120:rate=10:duration=2"}
	for i := 0; i < 5; i++ {
		x := 50 + i*13
		filters = append(filters,
			fmt.Sprintf("drawbox=x=%d:y=77:w=12:h=18:color=black:t=fill", x-2),
			fmt.Sprintf("drawbox=x=%d:y=79:w=2:h=14:color=white:t=fill", x),
			fmt.Sprintf("drawbox=x=%d:y=79:w=2:h=14:color=white:t=fill", x+6),
			fmt.Sprintf("drawbox=x=%d:y=85:w=8:h=2:color=white:t=fill", x))
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100:duration=2",
		"-vf", strings.Join(filters[1:], ","), "-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-preset", "ultrafast", "-c:a", "aac", "-shortest", base}
	if err := runRealFFmpeg(ctx, ffmpeg, args...); err != nil {
		t.Fatal(err)
	}
	srt := filepath.Join(dir, "soft.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:01,800\nsoft subtitle stream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "input.mp4")
	if err := runRealFFmpeg(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", base,
		"-i", srt, "-map", "0:v", "-map", "0:a", "-map", "1:0", "-c:v", "copy", "-c:a", "copy",
		"-c:s", "mov_text", input); err != nil {
		t.Fatal(err)
	}
	return input
}

func testRemoveOptions() RemoveOptions {
	return RemoveOptions{BandStart: .58, SceneThreshold: .35, CloseGap: 2, EdgePad: 1,
		Motion: false, Alpha: false, Grain: false, CRF: 23, Verify: true,
		Engine: "temporal", Workers: 2, Neighbors: 2, ContextSeconds: .25,
		Preset: "ultrafast", RiskCoverage: .65}
}

func TestRealFFmpegRemoveVerifyCancelRetry(t *testing.T) {
	if testing.Short() {
		t.Fatal("real FFmpeg integration must not be hidden by -short")
	}
	ffmpeg, _ := bundledBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	input := makeRealSubtitleClip(t, ctx, ffmpeg, dir)
	before, err := media.Probe(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if !before.HasAudio || before.SubtitleStreams != 1 {
		t.Fatalf("fixture streams audio=%v subtitles=%d", before.HasAudio, before.SubtitleStreams)
	}
	output := filepath.Join(dir, "clean.mp4")
	req := RemoveRequest{Input: input, Output: output, SourceStart: .3, SourceEnd: 1.7, WorkDir: dir}
	var mu sync.Mutex
	var updates []Progress
	report, err := Remove(ctx, req, testRemoveOptions(), func(p Progress) {
		mu.Lock()
		updates = append(updates, p)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("real Remove: %v", err)
	}
	mu.Lock()
	observed := append([]Progress(nil), updates...)
	mu.Unlock()
	if len(observed) == 0 {
		t.Fatal("no real progress callbacks")
	}
	if report.Events == 0 || report.RepairedFrames == 0 || report.Detection.TextFrames == 0 {
		t.Fatalf("real fixture did not exercise temporal repair: %+v", report)
	}
	var detectFinal, repairFinal, complete Progress
	var detected, repaired, completed bool
	for _, update := range observed {
		switch update.Stage {
		case "detect":
			detectFinal, detected = update, true
		case "repair":
			repairFinal, repaired = update, true
		case "complete":
			complete, completed = update, true
		}
	}
	if !detected || detectFinal.FramesDone != report.Detection.Frames || detectFinal.FramesTotal != report.Detection.Frames || detectFinal.Percent != 100 {
		t.Fatalf("real detection progress=%+v report=%+v", detectFinal, report.Detection)
	}
	if !repaired || repairFinal.FramesDone != report.Detection.Frames || repairFinal.FramesTotal != report.Detection.Frames ||
		repairFinal.EventsDone != report.Events || repairFinal.EventsTotal != report.Events || repairFinal.Percent != 100 {
		t.Fatalf("real repair progress=%+v events=%d frames=%d", repairFinal, report.Events, report.Detection.Frames)
	}
	if !completed || complete.FramesDone != report.Detection.Frames || complete.EventsDone != report.Events || complete.EventsTotal != report.Events {
		t.Fatalf("real completion progress=%+v events=%d frames=%d", complete, report.Events, report.Detection.Frames)
	}
	if report.InputSHA256 == "" || report.AlgorithmVersion == "" || report.OutputDuration < 1.15 || report.OutputDuration > 1.65 {
		t.Fatalf("report=%+v", report)
	}
	after, err := media.ValidateOutput(ctx, output, 1.4, true)
	if err != nil {
		t.Fatal(err)
	}
	if after.SubtitleStreams != 0 || !after.HasAudio {
		t.Fatalf("output streams=%+v", after)
	}
	if _, err := os.Stat(output + ".subtitle-report.json"); err != nil {
		t.Fatalf("risk report: %v", err)
	}
	if _, err := Verify(ctx, output, testRemoveOptions()); err != nil {
		t.Fatalf("real Verify(output): %v", err)
	}
	if _, err := Verify(ctx, input, testRemoveOptions()); err != nil {
		t.Fatalf("real Verify(input): %v", err)
	}

	canceledOutput := filepath.Join(dir, "canceled.mp4")
	cancelCtx, cancelRemove := context.WithCancel(ctx)
	canceledReq := req
	canceledReq.Output = canceledOutput
	_, err = Remove(cancelCtx, canceledReq, testRemoveOptions(), func(p Progress) {
		if p.Stage == "detect" && p.FramesDone > 0 {
			cancelRemove()
		}
	})
	cancelRemove()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error=%v", err)
	}
	if _, statErr := os.Stat(canceledOutput); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("canceled output published: %v", statErr)
	}
	if _, statErr := os.Stat(canceledOutput + ".subtitle-report.json"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("canceled report published: %v", statErr)
	}
	stages, globErr := filepath.Glob(filepath.Join(dir, ".canceled.mp4.subtitle-*"))
	if globErr != nil || len(stages) != 0 {
		t.Fatalf("canceled staging remains: %v %v", stages, globErr)
	}
	// Retry the exact canceled request with a live context and the same path.
	if _, err = Remove(ctx, canceledReq, testRemoveOptions(), nil); err != nil {
		t.Fatalf("retry after cancellation: %v", err)
	}
	if _, err = media.ValidateOutput(ctx, canceledOutput, 1.4, true); err != nil {
		t.Fatalf("retry output: %v", err)
	}
}
