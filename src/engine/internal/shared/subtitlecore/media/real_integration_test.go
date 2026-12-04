package media

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func requireBundledMedia(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Fatalf("bundled real media test requires Windows, got %s", runtime.GOOS)
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../../../../../.."))
	ffmpeg := filepath.Join(root, "assets", "runtime_bins", "ffmpeg", "ffmpeg.exe")
	probe := filepath.Join(root, "assets", "runtime_bins", "ffmpeg", "ffprobe.exe")
	for _, p := range []string{ffmpeg, probe} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("required binary %s: %v", p, err)
		}
	}
	t.Setenv("FENGSHEN_FFMPEG", ffmpeg)
	t.Setenv("FENGSHEN_FFPROBE", probe)
}

func TestRealProbeSceneDecodeAndCancellation(t *testing.T) {
	requireBundledMedia(t)
	ctx, stop := context.WithTimeout(context.Background(), 45*time.Second)
	defer stop()
	path := filepath.Join(t.TempDir(), "cuts.mp4")
	if err := Run(ctx, "-y", "-f", "lavfi", "-i", "color=red:size=96x64:rate=10:duration=1",
		"-f", "lavfi", "-i", "color=blue:size=96x64:rate=10:duration=1",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0,format=yuv420p[v]",
		"-map", "[v]", "-c:v", "libx264", "-preset", "ultrafast", path); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if info.W != 96 || info.H != 64 || math.Abs(info.FPS-10) > .01 || math.Abs(info.Duration-2) > .1 {
		t.Fatalf("probe=%+v", info)
	}
	cuts, err := SceneCuts(ctx, path, Range{Start: 0, End: 2}, .05)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cut := range cuts {
		if math.Abs(cut-1) < .15 {
			found = true
		}
	}
	if !found {
		t.Fatalf("scene cuts=%v, want approximately 1s", cuts)
	}
	fr, err := NewFrameReader(ctx, path, Range{Start: 0, End: 2}, "format=gray", 96, 64, "gray")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 96*64)
	frames := 0
	for {
		ok, nextErr := fr.Next(buf)
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		if !ok {
			break
		}
		frames++
	}
	if err := fr.Close(); err != nil {
		t.Fatal(err)
	}
	if frames != 20 {
		t.Fatalf("decoded %d frames, want 20", frames)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	fr, err = NewFrameReader(cancelCtx, path, Range{Start: 0, End: 2}, "format=gray", 96, 64, "gray")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := fr.Next(buf); err != nil || !ok {
		t.Fatalf("first frame ok=%v err=%v", ok, err)
	}
	cancel()
	_, nextErr := fr.Next(buf)
	closeErr := fr.Close()
	if !errors.Is(nextErr, context.Canceled) && !errors.Is(closeErr, context.Canceled) {
		t.Fatalf("decode cancellation next=%v close=%v", nextErr, closeErr)
	}
}
