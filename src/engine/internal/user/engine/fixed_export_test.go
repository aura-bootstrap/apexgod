package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func fixedExportTestConfig() *config.Config {
	c := sourceTestConfig()
	c.Dedup.AudioTimbre = config.Default().Dedup.AudioTimbre
	c.Dedup.AudioTimbre.Enabled = false
	c.SrcDir = "."
	c.Concurrency.AutomaticConcurrency.Enabled = false
	c.Encoding.AutomaticEncoding.Enabled = false
	c.Encoding.GPUColorPipeline.Enabled = false
	c.Overlay.TemplateFusion.Enabled = false
	return c
}

func fixedExportConflictConfig() *config.Config {
	c := fixedExportTestConfig()
	c.Clip.Cropping.Mode = "window"
	c.Clip.Cropping.MaxHeadTrimSec = 99
	c.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 3, Max: 4}
	c.Clip.Bookends = config.BookendsCfg{IntroEnabled: true, OutroEnabled: true, IntroPath: "missing-intro.mp4", OutroPath: "missing-outro.mp4"}
	c.Overlay.TemplateFusion.Enabled = true
	c.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 777, Max: 888}
	c.Dedup.AudioAdjustment.TempoJitterRatio = 0.1
	c.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: 0.5, Max: 0.5}
	return c
}

func TestFixedExportPrepareAfterMergeBeforeValidation(t *testing.T) {
	for _, authorized := range []bool{false, true} {
		for _, target := range []int{1, 37, 60, 600} {
			t.Run(fmt.Sprintf("%v/%d", authorized, target), func(t *testing.T) {
				c := fixedExportConflictConfig()
				before := *c
				core := config.DefaultCoreProfile()
				core.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 8, Max: 9}
				core.Dedup.AudioAdjustment.TempoJitterRatio = 0.1
				core.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 777, Max: 888}
				core.Concurrency = c.Concurrency
				core.Encoding = c.Encoding
				var vf Verifier
				if authorized {
					vf = &fakeVerifier{core: core}
				}
				dir := t.TempDir()
				run, err := prepareSourceRun(context.Background(), c, nil, dir, vf, nil, make(chan Event, 128), 1, SourceOptions{FixedExportDurationSec: target})
				if err != nil {
					t.Fatal(err)
				}
				defer run.cleanup()
				if !reflect.DeepEqual(*c, before) {
					t.Fatal("caller config mutated")
				}
				want := before
				if authorized {
					want = *config.MergeCore(&before, config.DefaultCoreProfile())
					want.Concurrency = before.Concurrency
					want.Encoding = before.Encoding
					want.Dedup.AudioAdjustment.TempoJitterRatio = 0.1
					want.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 777, Max: 888}
				}
				want.FixedExportDurationSec = target
				want.Clip.Cropping.Mode = "full"
				want.Clip.Cropping.MaxHeadTrimSec = 0
				want.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
				want.Clip.Bookends.IntroEnabled, want.Clip.Bookends.OutroEnabled = false, false
				want.Overlay.TemplateFusion.Enabled = false
				want.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
				want.Dedup.AudioAdjustment.TempoJitterRatio = 0
				if !reflect.DeepEqual(*run.cfg, want) {
					t.Fatalf("unexpected runtime config\ngot %+v\nwant %+v", *run.cfg, want)
				}
				if authorized && !core.IsZero() {
					t.Fatal("fetched core not zeroized")
				}
			})
		}
	}
}

func TestFixedExportEntryGatesBeforeAuthorizationAndStore(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		for _, target := range []int{-1, 601, 37} {
			t.Run(fmt.Sprintf("%v/%d", dynamic, target), func(t *testing.T) {
				dir := t.TempDir()
				vf := &fakeVerifier{fetchErr: errors.New("denied")}
				prepared := false
				opts := SourceOptions{FixedExportDurationSec: target, PrepareSource: func(_ context.Context, s SourceVersion) (SourceVersion, error) { prepared = true; return s, nil }}
				var err error
				if dynamic {
					_, err = NewDynamicSourceQueue(context.Background(), fixedExportTestConfig(), nil, dir, "b", vf, nil, make(chan Event, 128), opts, 1)
				} else {
					err = runSources(context.Background(), fixedExportTestConfig(), nil, dir, "b", vf, nil, make(chan Event, 128), []SourceVersion{{Seq: 1, Path: "raw.mp4"}}, opts)
				}
				wantFetch := 0
				if target == 37 {
					wantFetch = 1
				}
				if err == nil || vf.fetchCalls != wantFetch || prepared {
					t.Fatalf("gate err=%v fetch=%d prepared=%v", err, vf.fetchCalls, prepared)
				}
				entries, readErr := os.ReadDir(dir)
				if readErr != nil || len(entries) != 0 {
					t.Fatalf("gate touched work directory: %v %v", entries, readErr)
				}
			})
		}
	}
}

func TestFixedExportPublicEntriesSharePreparedConfig(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		t.Run(fmt.Sprint(dynamic), func(t *testing.T) {
			c := fixedExportConflictConfig()
			before := *c
			opts := SourceOptions{FixedExportDurationSec: 37}
			if dynamic {
				q, err := NewDynamicSourceQueue(context.Background(), c, nil, t.TempDir(), "b", nil, nil, make(chan Event, 128), opts, 1)
				if err != nil {
					t.Fatal(err)
				}
				if q.cfg.FixedExportDurationSec != 37 || q.cfg.Clip.Cropping.Mode != "full" {
					t.Fatal("dynamic setup lost fixed option")
				}
				if err := q.CloseAndWait(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else if err := runSources(context.Background(), c, nil, t.TempDir(), "b", nil, nil, make(chan Event, 128), nil, opts); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*c, before) {
				t.Fatal("entry mutated caller config")
			}
		})
	}
}

func TestFixedExportPreparedMasterToleranceAndValidation(t *testing.T) {
	for _, target := range []int{1, 37, 60, 600} {
		for _, delta := range []float64{0, -0.06, 0.06, -0.2, 0.2, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
			t.Run(fmt.Sprintf("%d/%v", target, delta), func(t *testing.T) {
				c := fixedExportTestConfig()
				c.FixedExportDurationSec = target
				// Fixed minimum must not reuse either of these legacy thresholds.
				c.Clip.Cropping.Mode = "window"
				c.Clip.Cropping.MaxHeadTrimSec = 99
				c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"60", "30000/1001"}
				c.Dedup.TemporalProcessing.DropProbability = 1
				c.Dedup.TemporalProcessing.DropCandidatesFPS = []string{"20"}
				c.Spec.OutputSpec.AudioSampleRateHz = 48000
				ops := newFakeSourceOps()
				gotMin := 0.0
				ops.validateMaster = func(_ context.Context, _ *ffmpeg.Runner, _ string, min float64) error { gotMin = min; return nil }
				ops.probeDur["prepared.mp4"] = float64(target) + delta
				validated := false
				opts := SourceOptions{FixedExportDurationSec: target, PrepareSource: func(_ context.Context, s SourceVersion) (SourceVersion, error) {
					s.Path = "prepared.mp4"
					s.Duration = 999
					return s, nil
				}, ValidateSource: func(_ context.Context, s SourceVersion) error {
					validated = true
					if s.Duration != float64(target)+delta {
						t.Fatal("validation did not receive probe duration")
					}
					return nil
				}}
				_, stage, err := prepareSourceVersion(context.Background(), c, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4", Duration: float64(target)}, opts, ops.sourceVersionOperations, make(chan Event, 128))
				valid := !math.IsNaN(delta) && !math.IsInf(delta, 0) && math.Abs(delta) <= 0.06
				if (err == nil) != valid || (!valid && stage != SourceStageValidate) || validated != valid {
					t.Fatalf("duration err=%v stage=%s validated=%v", err, stage, validated)
				}
				wantMin := float64(target) - (1.0/20 + 1024.0/48000)
				if math.Abs(gotMin-wantMin) > 1e-9 {
					t.Fatalf("min=%v want=%v", gotMin, wantMin)
				}
			})
		}
	}
	c := fixedExportTestConfig()
	c.FixedExportDurationSec = 37
	ops := newFakeSourceOps()
	ops.validateErr = errors.New("bad tracks")
	if _, _, err := prepareSourceVersion(context.Background(), c, nil, t.TempDir(), SourceVersion{Seq: 1}, SourceOptions{}, ops.sourceVersionOperations, make(chan Event, 128)); err == nil || len(ops.probeCalls) != 0 {
		t.Fatal("original master validation bypassed")
	}
	ops = newFakeSourceOps()
	ops.probeDur["raw"] = 37
	if _, _, err := prepareSourceVersion(context.Background(), c, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw"}, SourceOptions{ValidateSource: func(context.Context, SourceVersion) error { return errors.New("source rejected") }}, ops.sourceVersionOperations, make(chan Event, 128)); err == nil {
		t.Fatal("source validation bypassed")
	}
}

func TestFixedExportDurationForSourceUsesEachInterval(t *testing.T) {
	for _, target := range []int{3, 37, 60} {
		t.Run(fmt.Sprint(target), func(t *testing.T) {
			cfg := fixedExportConflictConfig()
			ops := newFakeSourceOps()
			ops.probeDur["raw.mp4"] = float64(target)
			prepared, stage, err := prepareSourceVersion(context.Background(), cfg, nil, t.TempDir(), SourceVersion{
				Seq: 1, Path: "raw.mp4", Duration: float64(target),
			}, SourceOptions{FixedExportDurationForSource: func(source SourceVersion) int {
				return int(math.Round(source.Duration))
			}}, ops.sourceVersionOperations, make(chan Event, 128))
			if err != nil || stage != "" {
				t.Fatalf("stage=%s err=%v", stage, err)
			}
			if prepared.cfg.FixedExportDurationSec != target || prepared.cfg.Clip.Cropping.Mode != "full" ||
				prepared.cfg.Clip.Cropping.MicroSegmentCount != (config.RangeF{Min: 1, Max: 1}) ||
				prepared.cfg.Clip.Bookends.IntroEnabled || prepared.cfg.Clip.Bookends.OutroEnabled || prepared.cfg.Overlay.TemplateFusion.Enabled {
				t.Fatalf("per-source config=%+v", prepared.cfg)
			}
		})
	}
}

func TestFixedExportZeroPreservesLegacyPreparation(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			c := fixedExportTestConfig()
			c.Clip.Cropping.Mode = mode
			c.Clip.Cropping.MaxHeadTrimSec = 9
			before := *c
			run, err := prepareSourceRun(context.Background(), c, nil, t.TempDir(), nil, nil, make(chan Event, 128), 1, SourceOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer run.cleanup()
			if !reflect.DeepEqual(*run.cfg, before) || !reflect.DeepEqual(*c, before) {
				t.Fatal("zero option changed legacy configuration")
			}
			ops := newFakeSourceOps()
			gotMin := 0.0
			ops.validateMaster = func(_ context.Context, _ *ffmpeg.Runner, _ string, min float64) error { gotMin = min; return nil }
			if _, _, err := prepareSourceVersion(context.Background(), run.cfg, nil, t.TempDir(), SourceVersion{Seq: 1}, SourceOptions{}, ops.sourceVersionOperations, make(chan Event, 128)); err != nil {
				t.Fatal(err)
			}
			wantMin := 10.0
			if mode == "window" {
				wantMin = c.Clip.Cropping.WindowDurationSec.Max
			}
			if gotMin != wantMin {
				t.Fatalf("legacy minimum relaxed: got %v want %v", gotMin, wantMin)
			}
		})
	}
}

func TestFixedExportToleranceUsesSlowestPossibleOutput(t *testing.T) {
	c := fixedExportTestConfig()
	c.Spec.OutputSpec.AudioSampleRateHz = 44100
	c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"60", "24000/1001"}
	c.Dedup.TemporalProcessing.DropCandidatesFPS = []string{"12"}
	c.Dedup.TemporalProcessing.DropProbability = 0
	want := 1001.0/24000 + 1024.0/44100
	if got := fixedExportTolerance(c); math.Abs(got-want) > 1e-12 {
		t.Fatalf("inactive drop candidate or rational FPS mishandled: got %v want %v", got, want)
	}
	c.Dedup.TemporalProcessing.DropProbability = 0.1
	want = 1.0/12 + 1024.0/44100
	if got := fixedExportTolerance(c); math.Abs(got-want) > 1e-12 {
		t.Fatalf("possible slow drop candidate ignored: got %v want %v", got, want)
	}
}

func TestFixedExportQueuesRejectBeforeReserveAndOutputCommit(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		for _, sourceOK := range []bool{false, true} {
			t.Run(fmt.Sprintf("%v/%v", dynamic, sourceOK), func(t *testing.T) {
				c := fixedExportTestConfig()
				c.FixedExportDurationSec = 37
				ops := newFakeSourceOps()
				ops.probeDur["raw"] = 36
				if sourceOK {
					ops.probeDur["raw"] = 37.025
				}
				st := newFakeSourceStore(1, nil, nil)
				st.reserveFn = func(_ int, dur float64) (*dedup.Params, error) {
					return dedup.GenParams(rand.New(rand.NewSource(7)), c, dur, nil, nil, nil), nil
				}
				outputs, verifies := 0, 0
				out := filepath.Join(t.TempDir(), "invalid.mp4")
				ops.composeFn = func(_ int, _ string, _ *config.Config) (string, error) { return out, nil }
				stage := SourceFailureStage("")
				opts := SourceOptions{FixedExportDurationSec: 37, ValidateOutput: func(context.Context, SourceVersion, string) error {
					verifies++
					return errors.New("final duration mismatch")
				}, OnOutput: func(context.Context, SourceVersion, string) error { outputs++; return nil }, OnFailure: func(_ context.Context, _ SourceVersion, s SourceFailureStage, _ error) { stage = s }}
				sources := []SourceVersion{{Seq: 1, Path: "raw"}}
				if dynamic {
					q := newDynamicQueueForTest(t, context.Background(), t.TempDir(), c, opts, st, ops, 1)
					if err := q.Submit(context.Background(), sources[0]); err != nil {
						t.Fatal(err)
					}
					if err := q.CloseAndWait(context.Background()); err != nil {
						t.Fatal(err)
					}
				} else if err := runQueueForTest(t, c, sources, opts, st, ops); err != nil {
					t.Fatal(err)
				}
				if outputs != 0 || len(st.doneSeqs) != 0 || len(st.skipSeqs) != 1 {
					t.Fatal("failed output/source committed")
				}
				if sourceOK {
					if verifies != 1 || stage != SourceStageOutput || len(st.reserves) != 1 {
						t.Fatalf("output validation not reached: stage=%s", stage)
					}
					call, _ := ops.composeCall(1)
					if call.target != 37 {
						t.Fatalf("compose target=%v", call.target)
					}
				} else if verifies != 0 || stage != SourceStageValidate || len(st.reserves) != 0 || ops.composeCount(1) != 0 {
					t.Fatal("short source reached reserve/compose")
				}
			})
		}
	}
}
