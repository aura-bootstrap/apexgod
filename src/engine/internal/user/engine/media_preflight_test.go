package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// A broken local bookend must fail before any version can be reserved/skipped.
func TestRunBrokenBookendLeavesVersionsPending(t *testing.T) {
	bin := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if bin == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for isolated media regression")
	}
	dir := t.TempDir()
	cfg := configfixture.FullConfig()
	cfg.MasterFile = filepath.Join(dir, "unused-master.mp4")
	cfg.Master.Bookends.IntroEnabled = true
	cfg.Master.Bookends.IntroPath = filepath.Join(dir, "broken.mp4")
	if err := os.WriteFile(cfg.Master.Bookends.IntroPath, []byte("not a video"), 0600); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), cfg, ffmpeg.NewRunner(bin), dir, "1", nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "片头") {
		t.Fatalf("expected bookend preflight failure, got %v", err)
	}
	st, err := dedup.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Pending(cfg.VersionsPerProcess); len(got) != cfg.VersionsPerProcess {
		t.Fatalf("versions no longer pending: %v", got)
	}
}
