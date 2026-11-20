package media

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var errRunner = errors.New("runner failed")

type fakeRunner struct {
	calls   [][]string
	stdout  string
	stderr  string
	err     error
	runHook func(context.Context, ...string) (string, string, error)
}

func (f *fakeRunner) Run(ctx context.Context, args ...string) (string, string, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	if f.runHook != nil {
		return f.runHook(ctx, args...)
	}
	return f.stdout, f.stderr, f.err
}

func TestDurationCommandAndValue(t *testing.T) {
	runner := &fakeRunner{stdout: " 123.456\n"}
	client := NewClient("ffmpeg tool", "ffprobe tool", runner)

	duration, err := client.Duration(context.Background(), "video file.mp4")
	if err != nil {
		t.Fatalf("Duration() error = %v", err)
	}
	if duration != 123.456 {
		t.Fatalf("Duration() = %v, want 123.456", duration)
	}
	want := []string{
		"ffprobe tool", "-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		"video file.mp4",
	}
	assertSingleCall(t, runner, want)
}

func TestDurationRejectsInvalidOutput(t *testing.T) {
	for _, output := range []string{"", "not-a-number", "0", "-1", "NaN", "+Inf", "-Inf", "1 2"} {
		t.Run(strings.ReplaceAll(output, " ", "_"), func(t *testing.T) {
			runner := &fakeRunner{stdout: output}
			client := NewClient("ffmpeg", "ffprobe", runner)
			duration, err := client.Duration(context.Background(), "video.mp4")
			if !errors.Is(err, ErrInvalidDuration) {
				t.Fatalf("Duration(%q) error = %v, want ErrInvalidDuration", output, err)
			}
			if duration != 0 {
				t.Fatalf("Duration(%q) = %v, want 0 on error", output, duration)
			}
		})
	}
}

func TestDurationPropagatesCommandError(t *testing.T) {
	runner := &fakeRunner{err: errRunner}
	client := NewClient("ffmpeg", "ffprobe", runner)
	if _, err := client.Duration(context.Background(), "video.mp4"); !errors.Is(err, errRunner) {
		t.Fatalf("Duration() error = %v, want runner error", err)
	}
}

func TestDurationRejectsBlankPathWithoutRunning(t *testing.T) {
	runner := &fakeRunner{stdout: "1"}
	client := NewClient("ffmpeg", "ffprobe", runner)
	if _, err := client.Duration(context.Background(), " "); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("Duration() error = %v, want ErrInvalidRequest", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("Runner calls = %d, want 0", len(runner.calls))
	}
}

func TestSceneBoundariesCommandAndParsing(t *testing.T) {
	runner := &fakeRunner{stderr: strings.Join([]string{
		"[showinfo] n:0 pts:100 pts_time:12.500",
		"[showinfo] n:1 pts:101 pts_time:2.5",
		"[showinfo] n:2 pts:102 pts_time:1e1",
		"[showinfo] n:3 pts:103 pts_time:12.500",
		"[showinfo] n:4 pts:104 pts_time:0",
		"[showinfo] n:5 pts:105 pts_time:60",
		"[showinfo] n:6 pts:106 pts_time:-1",
		"[showinfo] n:7 pts:107 pts_time:60.001",
		"[showinfo] n:8 pts:108 pts_time:NaN",
		"[showinfo] n:9 pts:109 pts_time:+Inf",
		"[showinfo] n:10 pts:110 pts_time:not-a-number",
	}, "\n")}
	client := NewClient("ffmpeg", "ffprobe", runner)

	boundaries, err := client.SceneBoundaries(context.Background(), "video.mp4", 60)
	if err != nil {
		t.Fatalf("SceneBoundaries() error = %v", err)
	}
	wantBoundaries := []float64{0, 2.5, 10, 12.5, 60}
	if !reflect.DeepEqual(boundaries, wantBoundaries) {
		t.Fatalf("SceneBoundaries() = %v, want %v", boundaries, wantBoundaries)
	}
	threads := physicalCPUThreads()
	wantCall := []string{
		"ffmpeg", "-hide_banner", "-threads", threads, "-i", "video.mp4",
		"-vf", "select='gt(scene,0.3)',showinfo", "-filter_threads", threads,
		"-an", "-f", "null", "-",
	}
	assertSingleCall(t, runner, wantCall)
}

func TestSceneBoundariesCustomThreshold(t *testing.T) {
	runner := &fakeRunner{}
	client := NewClient("ffmpeg", "ffprobe", runner)
	client.SceneThreshold = 0.45
	if _, err := client.SceneBoundaries(context.Background(), "video.mp4", 10); err != nil {
		t.Fatalf("SceneBoundaries() error = %v", err)
	}
	if got := runner.calls[0][7]; got != "select='gt(scene,0.45)',showinfo" {
		t.Fatalf("filter = %q, want custom threshold", got)
	}
}

func TestSceneBoundariesWithoutDetectedSceneReturnsEndpoints(t *testing.T) {
	runner := &fakeRunner{stderr: "no showinfo timestamps"}
	client := NewClient("ffmpeg", "ffprobe", runner)
	boundaries, err := client.SceneBoundaries(context.Background(), "video.mp4", 30)
	if err != nil {
		t.Fatalf("SceneBoundaries() error = %v", err)
	}
	if !reflect.DeepEqual(boundaries, []float64{0, 30}) {
		t.Fatalf("SceneBoundaries() = %v, want [0 30]", boundaries)
	}
}

func TestSceneBoundariesRejectsInvalidInputWithoutRunning(t *testing.T) {
	for _, duration := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		runner := &fakeRunner{}
		client := NewClient("ffmpeg", "ffprobe", runner)
		if _, err := client.SceneBoundaries(context.Background(), "video.mp4", duration); !errors.Is(err, ErrInvalidDuration) {
			t.Fatalf("SceneBoundaries(duration=%v) error = %v, want ErrInvalidDuration", duration, err)
		}
		if len(runner.calls) != 0 {
			t.Fatalf("Runner calls = %d, want 0", len(runner.calls))
		}
	}
}

func TestSceneBoundariesPropagatesCommandError(t *testing.T) {
	runner := &fakeRunner{err: errRunner}
	client := NewClient("ffmpeg", "ffprobe", runner)
	if _, err := client.SceneBoundaries(context.Background(), "video.mp4", 30); !errors.Is(err, errRunner) {
		t.Fatalf("SceneBoundaries() error = %v, want runner error", err)
	}
}

func TestContactSheetCommand(t *testing.T) {
	runner := &fakeRunner{}
	client := NewClient("ffmpeg", "ffprobe", runner)
	request := SheetRequest{SourcePath: "source video.mp4", OutputPath: "candidate-7.jpg", StartSec: 5, EndSec: 65}
	if err := client.ContactSheet(context.Background(), request); err != nil {
		t.Fatalf("ContactSheet() error = %v", err)
	}
	threads := physicalCPUThreads()
	want := []string{
		"ffmpeg", "-hide_banner", "-threads", threads, "-ss", "5.000", "-i", "source video.mp4",
		"-t", "60.000", "-vf", "fps=1/10.000,scale=320:-1,tile=3x2", "-filter_threads", threads,
		"-frames:v", "1", "-q:v", "3", "-y", "candidate-7.jpg",
	}
	assertSingleCall(t, runner, want)
}

func TestContactSheetClampsShortIntervals(t *testing.T) {
	for _, test := range []struct {
		name         string
		end          float64
		wantDuration string
	}{
		{name: "one second sampling", end: 3, wantDuration: "3.000"},
		{name: "minimum duration", end: 0.005, wantDuration: "0.010"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &fakeRunner{}
			client := NewClient("ffmpeg", "ffprobe", runner)
			request := SheetRequest{SourcePath: "source.mp4", OutputPath: "sheet.jpg", EndSec: test.end}
			if err := client.ContactSheet(context.Background(), request); err != nil {
				t.Fatalf("ContactSheet() error = %v", err)
			}
			call := runner.calls[0]
			if got := call[9]; got != test.wantDuration {
				t.Fatalf("duration argument = %q, want %q", got, test.wantDuration)
			}
			if got := call[11]; got != "fps=1/1.000,scale=320:-1,tile=3x2" {
				t.Fatalf("filter = %q, want one-second sampling", got)
			}
		})
	}
}

func TestContactSheetFailureIsReturned(t *testing.T) {
	runner := &fakeRunner{err: errRunner}
	client := NewClient("ffmpeg", "ffprobe", runner)
	request := SheetRequest{SourcePath: "source.mp4", OutputPath: "sheet.jpg", EndSec: 60}
	if err := client.ContactSheet(context.Background(), request); !errors.Is(err, errRunner) {
		t.Fatalf("ContactSheet() error = %v, want runner error", err)
	}
}

func TestExportClipCommand(t *testing.T) {
	runner := &fakeRunner{}
	client := NewClient("ffmpeg", "ffprobe", runner)
	request := ExportRequest{
		SourcePath: "source video.mp4", OutputPath: "temporary clip.mp4",
		StartSec: 10.125, EndSec: 20.5,
	}
	if err := client.ExportClip(context.Background(), request); err != nil {
		t.Fatalf("ExportClip() error = %v", err)
	}
	threads := physicalCPUThreads()
	want := []string{
		"ffmpeg", "-threads", threads, "-ss", "10.125", "-i", "source video.mp4", "-t", "10.375",
		"-map", "0:v:0", "-map", "0:a:0?",
		"-vf", "setpts=PTS-STARTPTS", "-filter_threads", threads, "-af", "asetpts=PTS-STARTPTS",
		"-c:v", "h264_nvenc", "-preset", "p6", "-rc", "vbr", "-cq", "20", "-b:v", "0", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "160k", "-y", "temporary clip.mp4",
	}
	assertSingleCall(t, runner, want)
}

func TestExportClipFallsBackThroughHardwareEncoders(t *testing.T) {
	runner := &fakeRunner{}
	codecs := []string{}
	runner.runHook = func(_ context.Context, args ...string) (string, string, error) {
		codec := ""
		for i, arg := range args {
			if arg == "-c:v" && i+1 < len(args) {
				codec = args[i+1]
			}
		}
		codecs = append(codecs, codec)
		if codec != "libx264" {
			return "", "", errRunner
		}
		return "", "", nil
	}
	client := NewClient("ffmpeg", "ffprobe", runner)
	request := ExportRequest{SourcePath: "source.mp4", OutputPath: "clip.mp4", EndSec: 10}
	if err := client.ExportClip(context.Background(), request); err != nil {
		t.Fatalf("ExportClip() error = %v", err)
	}
	if !reflect.DeepEqual(codecs, []string{"h264_nvenc", "h264_mf", "libx264"}) {
		t.Fatalf("encoder attempts = %v", codecs)
	}
	mf := strings.Join(runner.calls[1], " ")
	if !strings.Contains(mf, "-c:v h264_mf -hw_encoding 1 -rate_control quality -quality 80 -pix_fmt nv12") {
		t.Fatalf("Media Foundation arguments = %s", mf)
	}
	for i, call := range runner.calls {
		joined := strings.Join(call, " ")
		if !strings.Contains(joined, "setpts=PTS-STARTPTS") || !strings.Contains(joined, "asetpts=PTS-STARTPTS") {
			t.Fatalf("attempt %d lost timestamp reset: %s", i, joined)
		}
	}
}

func TestExportClipFailureRemovesPartialOutput(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "partial.mp4")
	runner := &fakeRunner{}
	runner.runHook = func(context.Context, ...string) (string, string, error) {
		if err := os.WriteFile(outputPath, []byte("partial"), 0o600); err != nil {
			t.Fatalf("write partial file: %v", err)
		}
		return "", "", errRunner
	}
	client := NewClient("ffmpeg", "ffprobe", runner)
	request := ExportRequest{SourcePath: "source.mp4", OutputPath: outputPath, EndSec: 10}
	err := client.ExportClip(context.Background(), request)
	if !errors.Is(err, errRunner) {
		t.Fatalf("ExportClip() error = %v, want runner error", err)
	}
	assertFileRemoved(t, outputPath)
}

func TestExportClipCancellationRemovesPartialOutput(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "canceled.mp4")
	runner := &fakeRunner{}
	runner.runHook = func(ctx context.Context, _ ...string) (string, string, error) {
		if err := os.WriteFile(outputPath, []byte("partial"), 0o600); err != nil {
			t.Fatalf("write partial file: %v", err)
		}
		return "", "", ctx.Err()
	}
	client := NewClient("ffmpeg", "ffprobe", runner)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := ExportRequest{SourcePath: "source.mp4", OutputPath: outputPath, EndSec: 10}
	err := client.ExportClip(ctx, request)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ExportClip() error = %v, want context.Canceled", err)
	}
	assertFileRemoved(t, outputPath)
}

func TestExportClipTimeoutRemovesPartialOutput(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "timed-out.mp4")
	runner := &fakeRunner{}
	runner.runHook = func(ctx context.Context, _ ...string) (string, string, error) {
		if err := os.WriteFile(outputPath, []byte("partial"), 0o600); err != nil {
			t.Fatalf("write partial file: %v", err)
		}
		<-ctx.Done()
		return "", "", ctx.Err()
	}
	client := NewClient("ffmpeg", "ffprobe", runner)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	request := ExportRequest{SourcePath: "source.mp4", OutputPath: outputPath, EndSec: 10}
	err := client.ExportClip(ctx, request)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ExportClip() error = %v, want context.DeadlineExceeded", err)
	}
	assertFileRemoved(t, outputPath)
}

func TestExportClipCanceledContextAfterRunnerRemovesOutput(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "canceled-after-run.mp4")
	if err := os.WriteFile(outputPath, []byte("partial"), 0o600); err != nil {
		t.Fatalf("write partial file: %v", err)
	}
	runner := &fakeRunner{}
	client := NewClient("ffmpeg", "ffprobe", runner)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := ExportRequest{SourcePath: "source.mp4", OutputPath: outputPath, EndSec: 10}
	if err := client.ExportClip(ctx, request); !errors.Is(err, context.Canceled) {
		t.Fatalf("ExportClip() error = %v, want context.Canceled", err)
	}
	assertFileRemoved(t, outputPath)
}

func TestRequestValidationDoesNotRunOrDeleteOutput(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "existing.mp4")
	if err := os.WriteFile(outputPath, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}
	for _, test := range []struct {
		name  string
		start float64
		end   float64
	}{
		{name: "negative start", start: -1, end: 1},
		{name: "equal range", start: 1, end: 1},
		{name: "reverse range", start: 2, end: 1},
		{name: "NaN", start: math.NaN(), end: 1},
		{name: "infinite end", start: 0, end: math.Inf(1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := &fakeRunner{}
			client := NewClient("ffmpeg", "ffprobe", runner)
			request := ExportRequest{SourcePath: "source.mp4", OutputPath: outputPath, StartSec: test.start, EndSec: test.end}
			if err := client.ExportClip(context.Background(), request); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("ExportClip() error = %v, want ErrInvalidRequest", err)
			}
			if len(runner.calls) != 0 {
				t.Fatalf("Runner calls = %d, want 0", len(runner.calls))
			}
			if _, err := os.Stat(outputPath); err != nil {
				t.Fatalf("existing output was changed: %v", err)
			}
		})
	}
}

func assertSingleCall(t *testing.T, runner *fakeRunner, want []string) {
	t.Helper()
	if len(runner.calls) != 1 {
		t.Fatalf("Runner calls = %d, want 1", len(runner.calls))
	}
	if !reflect.DeepEqual(runner.calls[0], want) {
		t.Fatalf("Runner arguments:\n got: %#v\nwant: %#v", runner.calls[0], want)
	}
}

func assertFileRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial output still exists or stat failed unexpectedly: %v", err)
	}
}
