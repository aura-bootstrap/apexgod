package compose

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func TestPublishOutputNoReplace(t *testing.T) {
	dir := t.TempDir()
	temporary, target := filepath.Join(dir, "private.mp4"), filepath.Join(dir, "final.mp4")
	if err := os.WriteFile(temporary, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	sentinel := []byte("existing finished movie")
	if err := os.WriteFile(target, sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishOutput(context.Background(), temporary, target); err == nil {
		t.Fatal("replaced existing target")
	}
	b, err := os.ReadFile(target)
	if err != nil || string(b) != string(sentinel) {
		t.Fatalf("sentinel changed: %q %v", b, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	rejected := errors.New("probe rejected")
	ctx := WithOutputValidator(context.Background(), func(context.Context, string) error { return rejected })
	if err := publishOutput(ctx, temporary, target); !errors.Is(err, rejected) || !IsOutputValidationError(err) {
		t.Fatalf("validation error lost: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("invalid output published")
	}
	if err := publishOutput(context.Background(), temporary, target); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(target)
	if err != nil || string(b) != "new" {
		t.Fatalf("publication failed: %q %v", b, err)
	}
}

func TestVersionOutputOwnership(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for offline media contract")
	}
	ctx := ffmpeg.WithThreadConfig(context.Background(), ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
	r := ffmpeg.NewRunner(binDir)
	root := t.TempDir()
	master := filepath.Join(root, "master.mp4")
	if out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=25:duration=1", "-f", "lavfi", "-i", "sine=sample_rate=48000:duration=1", "-c:v", "libx264", "-preset", "ultrafast", "-threads", "1", "-c:a", "aac", master).CombinedOutput(); err != nil {
		t.Fatalf("master encode failed: %v\n%s", err, out)
	}
	client := media.NewClient(r.FFmpeg, r.FFprobe, media.ExecRunner{})
	for _, exists := range []bool{false, true} {
		for _, mode := range []string{"success", "encode_failure", "probe_failure"} {
			label := mode
			if exists {
				label += "_sentinel"
			}
			t.Run(label, func(t *testing.T) {
				dir := t.TempDir()
				cfg := configfixture.FullConfig()
				cfg.OutDir, cfg.OutName = dir, "movie-{seq:03d}.mp4"
				cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset = "libx264", "ultrafast"
				cfg.Encoding.GPUColorPipeline.Enabled = false
				cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
				cfg.Dedup, cfg.Overlay = config.DedupCfg{}, config.OverlayCfg{}
				cfg.Master.Cropping.Mode = "full"
				cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
				cfg.Dedup.EncodingVariation.CRFCandidates = []int{23}
				p := dedup.GenParams(rand.New(rand.NewSource(7)), cfg, 1, nil, nil, nil)
				target := filepath.Join(dir, "movie-001.mp4")
				sentinel := "existing movie bytes"
				if exists {
					if err := os.WriteFile(target, []byte(sentinel), 0600); err != nil {
						t.Fatal(err)
					}
				}
				input := master
				if mode == "encode_failure" {
					input = filepath.Join(dir, "missing.mp4")
				}
				calls := 0
				validationCtx := WithOutputValidator(ctx, func(c context.Context, path string) error {
					calls++
					if path == target || filepath.Ext(path) != ".mp4" {
						t.Fatalf("validation needs private MP4: %s", path)
					}
					if !exists {
						if _, err := os.Stat(target); !os.IsNotExist(err) {
							t.Fatal("partial target visible")
						}
					}
					seconds := 1
					if mode == "probe_failure" {
						seconds = 2
					}
					_, err := client.VerifyExport(c, path, seconds)
					return err
				})
				out, err := Version(validationCtx, r, p, 1, "", "test", cfg, input, dir, nil, nil, nil)
				if mode == "success" {
					want := target
					if exists {
						want = filepath.Join(dir, "movie-001-2.mp4")
					}
					if err != nil || out != want {
						t.Fatalf("published output: %s %v", out, err)
					}
				} else if err == nil || out != "" {
					t.Fatalf("expected failure: %s %v", out, err)
				}
				if mode == "probe_failure" && !IsOutputValidationError(err) {
					t.Fatalf("not final probe failure: %v", err)
				}
				if mode != "encode_failure" && calls != 1 {
					t.Fatalf("validation calls=%d", calls)
				}
				if exists {
					b, err := os.ReadFile(target)
					if err != nil || string(b) != sentinel {
						t.Fatalf("old bytes changed: %q %v", b, err)
					}
				} else if mode != "success" {
					if _, err := os.Stat(target); !os.IsNotExist(err) {
						t.Fatalf("failed target remains: %v", err)
					}
				}
				leftovers, err := filepath.Glob(filepath.Join(dir, ".compose-*"))
				if err != nil || len(leftovers) != 0 {
					t.Fatalf("private output leaked: %v %v", leftovers, err)
				}
			})
		}
	}
}
