package v3

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func controlledIntegrationTools(t *testing.T) Toolchain {
	t.Helper()
	ffmpeg, ffprobe := os.Getenv("FENGSHEN_V3_FFMPEG"), os.Getenv("FENGSHEN_V3_FFPROBE")
	if (ffmpeg == "") != (ffprobe == "") {
		t.Fatal("both FENGSHEN_V3_FFMPEG and FENGSHEN_V3_FFPROBE must be explicitly injected together")
	}
	tools, err := ResolveToolchain("", Toolchain{FFmpegPath: ffmpeg, FFprobePath: ffprobe})
	if err != nil {
		if ffmpeg != "" || ffprobe != "" {
			t.Fatalf("explicitly injected integration tools are invalid: %v", err)
		}
		t.Skipf("real ffmpeg integration skipped only because controlled ffmpeg/ffprobe do not exist: %v", err)
	}
	return tools
}

func TestExplicitToolResolutionHasNoFallbackWork(t *testing.T) {
	root := t.TempDir()
	ffmpeg := filepath.Join(root, executableName("ffmpeg"))
	ffprobe := filepath.Join(root, executableName("ffprobe"))
	for _, path := range []string{ffmpeg, ffprobe} {
		if err := os.WriteFile(path, []byte("test-double"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", "")
	tools, err := ResolveToolchain(filepath.Join(root, "no-bundled-tools"), Toolchain{FFmpegPath: ffmpeg, FFprobePath: ffprobe})
	if err != nil {
		t.Fatal(err)
	}
	if tools.FFmpegPath != ffmpeg || tools.FFprobePath != ffprobe {
		t.Fatalf("explicit tools were not preserved: %+v", tools)
	}
}

func TestRealFFprobeRejectsNetworkReferences(t *testing.T) {
	tools := controlledIntegrationTools(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root := t.TempDir()
	segment := filepath.Join(root, "segment.ts")
	generate := exec.CommandContext(ctx, tools.FFmpegPath,
		"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=10",
		"-t", "1", "-an", "-c:v", "libx264", "-f", "mpegts", segment,
	)
	if output, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generate local HLS segment: %v\n%s", err, output)
	}
	segmentBytes, err := os.ReadFile(segment)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write(segmentBytes)
	}))
	defer server.Close()
	playlist := filepath.Join(root, "network.m3u8")
	content := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-VERSION:3\n#EXTINF:1.0,\n" + server.URL + "/segment.ts\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(playlist, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.ProbeDuration(ctx, playlist); err == nil {
		t.Fatal("network-referencing playlist unexpectedly probed successfully")
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("ffprobe made %d network requests for a local material", got)
	}
}
