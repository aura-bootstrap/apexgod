package engine

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func TestSourceVersionOutputOwnership(t *testing.T) {
	bin := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if bin == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR for offline engine ownership contract")
	}
	ctx := ffmpeg.WithThreadConfig(context.Background(), ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
	r := ffmpeg.NewRunner(bin)
	master := filepath.Join(t.TempDir(), "master.mp4")
	if out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=25:duration=1", "-f", "lavfi", "-i", "sine=sample_rate=48000:duration=1", "-c:v", "libx264", "-preset", "ultrafast", "-threads", "1", "-c:a", "aac", master).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	client := media.NewClient(r.FFmpeg, r.FFprobe, media.ExecRunner{})
	for _, mode := range []string{"success", "collision", "probe_failure", "encode_failure", "probe_retry"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			cfg := sourceTestConfig()
			cfg.OutDir, cfg.OutName = dir, "movie-{seq:03d}.mp4"
			cfg.Encoding.Encoder.Preset = "ultrafast"
			cfg.Encoding.GPUColorPipeline.Enabled = false
			cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
			cfg.Dedup, cfg.Overlay = config.DedupCfg{}, config.OverlayCfg{}
			cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
			cfg.Dedup.EncodingVariation.CRFCandidates = []int{23}
			target := filepath.Join(dir, "movie-001.mp4")
			published := target
			if mode == "collision" {
				// 重名避让:target 被占时发布到 -2,仍是成功出片,不是失败模式。
				published = filepath.Join(dir, "movie-001-2.mp4")
				if err := os.WriteFile(target, []byte("sentinel"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			st := newFakeSourceStore(1, nil, nil)
			st.reserveFn = func(int, float64) (*dedup.Params, error) {
				return dedup.GenParams(rand.New(rand.NewSource(7)), cfg, 1, nil, nil, nil), nil
			}
			ops := newFakeSourceOps()
			ops.probeDur[master] = 1
			ops.composeVersion = compose.Version
			probes, outputs := 0, 0
			failedStage := SourceFailureStage("")
			opts := SourceOptions{
				ValidateOutput: func(c context.Context, _ SourceVersion, path string) error {
					probes++
					if path == target {
						t.Fatal("engine validated published target")
					}
					if mode != "collision" {
						if _, err := os.Stat(target); !os.IsNotExist(err) {
							t.Fatal("target visible before validation")
						}
					}
					seconds := 1
					if mode == "probe_failure" || mode == "probe_retry" && probes == 1 {
						seconds = 2
					}
					_, err := client.VerifyExport(c, path, seconds)
					return err
				},
				OnOutput: func(_ context.Context, _ SourceVersion, path string) error {
					outputs++
					if path != published {
						t.Fatalf("OnOutput got private path: %s", path)
					}
					if _, err := os.Stat(path); err != nil {
						t.Fatal(err)
					}
					return nil
				},
				OnFailure: func(_ context.Context, _ SourceVersion, stage SourceFailureStage, _ error) { failedStage = stage },
			}
			input := master
			if mode == "encode_failure" {
				input = filepath.Join(dir, "missing.mp4")
			}
			completed, fatal := executeSourceVersion(ctx, cfg, r, dir, "ownership", nil, make(chan Event, 1024), SourceVersion{Seq: 1, Path: input}, opts, st, ops.sourceVersionOperations)
			if !completed || fatal != nil {
				t.Fatalf("unexpected execution: %v %v", completed, fatal)
			}
			success := mode == "success" || mode == "probe_retry" || mode == "collision"
			if success {
				if outputs != 1 || len(st.doneSeqs) != 1 || len(st.skipSeqs) != 0 {
					t.Fatalf("completion/output state: outputs=%d done=%v skipped=%v", outputs, st.doneSeqs, st.skipSeqs)
				}
				wantProbes := 1
				if mode == "probe_retry" {
					wantProbes = 2
				}
				if probes != wantProbes {
					t.Fatalf("duplicate or missing validation: %d", probes)
				}
			} else {
				if outputs != 0 || len(st.doneSeqs) != 0 {
					t.Fatal("invalid output counted")
				}
				if mode == "probe_failure" && failedStage != SourceStageOutput {
					t.Fatalf("stage=%s", failedStage)
				}
				if _, err := os.Stat(target); !os.IsNotExist(err) {
					t.Fatalf("failed target remains: %v", err)
				}
			}
			if mode == "collision" {
				b, err := os.ReadFile(target)
				if err != nil || string(b) != "sentinel" {
					t.Fatalf("sentinel changed: %q %v", b, err)
				}
			}
			leftovers, _ := filepath.Glob(filepath.Join(dir, ".compose-*"))
			if len(leftovers) != 0 {
				t.Fatalf("retry leaked private outputs: %v", leftovers)
			}
		})
	}
}
