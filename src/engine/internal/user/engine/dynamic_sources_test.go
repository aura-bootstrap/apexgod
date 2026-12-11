package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
)

func newDynamicQueueForTest(t *testing.T, ctx context.Context, workDir string, cfg *config.Config, opts SourceOptions, st *fakeSourceStore, ops *fakeSourceOps, capacity int) *DynamicSourceQueue {
	t.Helper()
	if opts.PrepareConfig != nil {
		cfg = opts.PrepareConfig(cfg)
	}
	queue, err := newDynamicSourceQueue(ctx, cfg, nil, workDir, "dynamic-test", nil, drainEvents(), opts, st, ops.sourceVersionOperations, capacity)
	if err != nil {
		t.Fatal(err)
	}
	return queue
}

func waitDynamicSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func TestDynamicSourceQueueStartsBeforeClose(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	ops := newFakeSourceOps()
	ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
		once.Do(func() { close(started) })
		<-release
		return fmt.Sprintf("out_%d.mp4", seq), nil
	}
	queue := newDynamicQueueForTest(t, context.Background(), t.TempDir(), sourceTestConfig(), SourceOptions{}, newFakeSourceStore(1, nil, nil), ops, 1)
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 1, Path: "a.mp4"}); err != nil {
		t.Fatal(err)
	}
	waitDynamicSignal(t, started, "first traditional version before queue close")
	close(release)
	if err := queue.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := ops.composeCount(1); got != 1 {
		t.Fatalf("compose count=%d want 1", got)
	}
}

func TestDynamicSourceQueueBackpressureCancellationDoesNotCancelAcceptedWork(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	ops := newFakeSourceOps()
	ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
		if seq == 1 {
			once.Do(func() { close(started) })
			<-release
		}
		return fmt.Sprintf("out_%d.mp4", seq), nil
	}
	queue := newDynamicQueueForTest(t, context.Background(), t.TempDir(), sourceTestConfig(), SourceOptions{}, newFakeSourceStore(3, nil, nil), ops, 1)
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 1, Path: "a"}); err != nil {
		t.Fatal(err)
	}
	waitDynamicSignal(t, started, "blocking compose")
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 2, Path: "b"}); err != nil {
		t.Fatal(err)
	}

	submitCtx, cancelSubmit := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- queue.Submit(submitCtx, SourceVersion{Seq: 3, Path: "c"}) }()
	select {
	case err := <-result:
		t.Fatalf("third submit did not experience backpressure: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancelSubmit()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("backpressure cancellation error=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled submit remained blocked")
	}
	close(release)
	if err := queue.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ops.composeCount(1) != 1 || ops.composeCount(2) != 1 || ops.composeCount(3) != 0 {
		t.Fatalf("accepted work changed after submit cancellation: %+v", ops.composes)
	}
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 3, Path: "c"}); !errors.Is(err, ErrSourceQueueClosed) {
		t.Fatalf("submit after close error=%v", err)
	}
}

func TestDynamicSourceQueueTaskCancellationPreservesPendingState(t *testing.T) {
	taskCtx, cancelTask := context.WithCancel(context.Background())
	started := make(chan struct{})
	ops := newFakeSourceOps()
	ops.composeVersion = func(ctx context.Context, _ *ffmpeg.Runner, _ *dedup.Params, _ int, _, _ string, _ *config.Config, _, _ string, _, _ func(string), _ func(float64)) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	store := newFakeSourceStore(1, nil, nil)
	queue := newDynamicQueueForTest(t, taskCtx, t.TempDir(), sourceTestConfig(), SourceOptions{}, store, ops, 1)
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 1, Path: "a"}); err != nil {
		t.Fatal(err)
	}
	waitDynamicSignal(t, started, "cancelable compose")
	cancelTask()
	if err := queue.CloseAndWait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("close error=%v want context cancellation", err)
	}
	if len(store.doneSeqs) != 0 || len(store.skipSeqs) != 0 {
		t.Fatalf("canceled version changed resume state: done=%v skipped=%v", store.doneSeqs, store.skipSeqs)
	}
}

func TestDynamicSourceQueueRejectsDuplicateSeqAndSkipsCompletedResume(t *testing.T) {
	ops := newFakeSourceOps()
	store := newFakeSourceStore(2, map[int]bool{2: true}, nil)
	queue := newDynamicQueueForTest(t, context.Background(), t.TempDir(), sourceTestConfig(), SourceOptions{}, store, ops, 2)
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 2, Path: "done"}); err != nil {
		t.Fatal(err)
	}
	if err := queue.Submit(context.Background(), SourceVersion{Seq: 1, Path: "pending"}); err != nil {
		t.Fatal(err)
	}
	for _, seq := range []int{1, 2} {
		if err := queue.Submit(context.Background(), SourceVersion{Seq: seq, Path: "duplicate"}); !errors.Is(err, ErrDuplicateSourceSeq) {
			t.Fatalf("duplicate seq %d error=%v", seq, err)
		}
	}
	if err := queue.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ops.composeCount(1) != 1 || ops.composeCount(2) != 0 {
		t.Fatalf("duplicate or completed version composed: %+v", ops.composes)
	}
}

func TestDynamicSourceQueueIsolatesFailureAndUsesExistingRetry(t *testing.T) {
	ops := newFakeSourceOps()
	var mu sync.Mutex
	attempts := make(map[int]int)
	outputs := make(map[int]string)
	failures := make(map[int]SourceFailureStage)
	ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
		mu.Lock()
		attempts[seq]++
		mu.Unlock()
		if seq == 2 {
			return "", fmt.Errorf("permanent failure")
		}
		return fmt.Sprintf("out_%d.mp4", seq), nil
	}
	opts := SourceOptions{
		OnOutput: func(_ context.Context, source SourceVersion, path string) error {
			mu.Lock()
			outputs[source.Seq] = path
			mu.Unlock()
			return nil
		},
		OnFailure: func(_ context.Context, source SourceVersion, stage SourceFailureStage, _ error) {
			mu.Lock()
			failures[source.Seq] = stage
			mu.Unlock()
		},
	}
	store := newFakeSourceStore(3, nil, nil)
	queue := newDynamicQueueForTest(t, context.Background(), t.TempDir(), sourceTestConfig(), opts, store, ops, 3)
	for seq := 1; seq <= 3; seq++ {
		if err := queue.Submit(context.Background(), SourceVersion{Seq: seq, Path: fmt.Sprintf("source-%d", seq)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := queue.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts[1] != 1 || attempts[2] != 3 || attempts[3] != 1 {
		t.Fatalf("retry ladder changed: %v", attempts)
	}
	if failures[2] != SourceStageCompose || outputs[2] != "" || outputs[1] == "" || outputs[3] == "" {
		t.Fatalf("single failure was not isolated: failures=%v outputs=%v", failures, outputs)
	}
	if len(store.skipSeqs) != 1 || store.skipSeqs[0] != 2 || len(store.doneSeqs) != 2 {
		t.Fatalf("unexpected final states: done=%v skipped=%v", store.doneSeqs, store.skipSeqs)
	}
}

func TestDynamicSourceQueueRecordsManifestOnlyAfterMediaValidation(t *testing.T) {
	workDir := t.TempDir()
	outDir := filepath.Join(workDir, "out")
	manifest, err := finalize.NewStreamManifest("dynamic-media", workDir, outDir)
	if err != nil {
		t.Fatal(err)
	}
	for seq := 1; seq <= 2; seq++ {
		if err := manifest.Register(catalog.Selected{Seq: seq, HighlightID: fmt.Sprintf("h-%d", seq), RawRelativePath: fmt.Sprintf("highlight_sources/h-%d.mp4", seq)}); err != nil {
			t.Fatal(err)
		}
	}
	ops := newFakeSourceOps()
	ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return "", err
		}
		output := filepath.Join(outDir, fmt.Sprintf("final-%d.mp4", seq))
		return output, os.WriteFile(output, []byte("media"), 0o600)
	}
	opts := SourceOptions{
		ValidateOutput: func(_ context.Context, source SourceVersion, _ string) error {
			if source.Seq == 2 {
				return fmt.Errorf("media review failed")
			}
			return nil
		},
		OnOutput: func(ctx context.Context, source SourceVersion, output string) error {
			return manifest.Record(ctx, source.Seq, output)
		},
	}
	store := newFakeSourceStore(2, nil, nil)
	queue := newDynamicQueueForTest(t, context.Background(), workDir, sourceTestConfig(), opts, store, ops, 2)
	for seq := 1; seq <= 2; seq++ {
		if err := queue.Submit(context.Background(), SourceVersion{Seq: seq, Path: "raw"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := queue.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded finalize.Manifest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Highlights) != 1 || decoded.Highlights[0].Seq != 1 || manifest.PlannedTotal() != 2 {
		t.Fatalf("manifest contains unverified output or wrong plan: %+v planned=%d", decoded, manifest.PlannedTotal())
	}
	if len(store.doneSeqs) != 1 || store.doneSeqs[0] != 1 || len(store.skipSeqs) != 1 || store.skipSeqs[0] != 2 {
		t.Fatalf("media failure state mismatch: done=%v skipped=%v", store.doneSeqs, store.skipSeqs)
	}
}

func TestSourceQueuesApplyPrepareConfigAndPreserveSource(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		t.Run(fmt.Sprintf("dynamic=%t", dynamic), func(t *testing.T) {
			cfg := sourceTestConfig()
			cfg.Master.Cropping.Mode = "shuffle"

			cut := &domain.SourceCutEvidence{Schema: 1, SourceVersion: "123:456"}
			source := SourceVersion{Seq: 1, HighlightID: "h1", Path: "a.mp4", SourcePath: "raw.mp4", SourceStart: 4.5, SourceEnd: 16.75, SourceCut: cut}
			st := newFakeSourceStore(1, nil, nil)
			ops := newFakeSourceOps()
			ops.probeDur[source.Path] = 12.25
			var completedSource SourceVersion
			sourceValidations, outputValidations := 0, 0
			opts := SourceOptions{
				PrepareConfig: func(in *config.Config) *config.Config {
					out := *in
					out.Master = in.Master
					out.Master.Cropping.Mode = "full"
					return &out
				},
				ValidateSource: func(_ context.Context, got SourceVersion) error {
					sourceValidations++
					if got.SourceStart != source.SourceStart || got.SourceEnd != source.SourceEnd || got.SourceCut != cut {
						t.Fatalf("来源区间在校验前改变: %+v", got)
					}
					return nil
				},
				ValidateOutput: func(_ context.Context, _ SourceVersion, _ string) error {
					outputValidations++
					return nil
				},
				OnOutput: func(_ context.Context, got SourceVersion, _ string) error {
					completedSource = got
					return nil
				},
			}
			if dynamic {
				queue := newDynamicQueueForTest(t, context.Background(), t.TempDir(), cfg, opts, st, ops, 1)
				if err := queue.Submit(context.Background(), source); err != nil {
					t.Fatal(err)
				}
				if err := queue.CloseAndWait(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else if err := runQueueForTest(t, cfg, []SourceVersion{source}, opts, st, ops); err != nil {
				t.Fatal(err)
			}

			reserve, ok := st.reserveBySeq(1)
			if !ok || reserve.dur != 12.25 || reserve.shots != nil || reserve.bads != nil {
				t.Fatalf("高光预约改变了时长或带入扫描: %+v ok=%t", reserve, ok)
			}
			if reserve.cfg == nil || reserve.cfg.Master.Cropping.Mode != "full" || reserve.cfg.Master.Cropping.MaxHeadTrimSec != 0 ||
				reserve.cfg.Master.Cropping.MicroSegmentCount != (config.RangeF{Min: 1, Max: 1}) || reserve.cfg.Master.Transition.Probability != 0 ||
				reserve.cfg.Master.ShotAlignment.ShuffleAlignShot || reserve.cfg.Master.BadFrameAvoidance.AvoidBadFrames || reserve.cfg.Master.Bookends != (config.BookendsCfg{}) {
				t.Fatalf("预约未收到配置钩子的运行副本: %+v", reserve.cfg)
			}
			params := dedup.GenParams(rand.New(rand.NewSource(7)), reserve.cfg, reserve.dur, reserve.shots, reserve.bads, nil)
			if params.Duration() != reserve.dur || params.HeadCut != 0 || len(params.Segments) != 0 || len(params.Transitions) != 0 {
				t.Fatalf("高光来源被二次取段/微分段/转场: %+v", params)
			}
			if len(ops.analyzes) != 0 || ops.composeCount(1) != 1 || sourceValidations != 1 || outputValidations != 1 {
				t.Fatalf("扫描或其他执行阶段不符合高光契约: analyzes=%v compose=%d sourceValidate=%d outputValidate=%d",
					ops.analyzes, ops.composeCount(1), sourceValidations, outputValidations)
			}
			if completedSource.SourceStart != source.SourceStart || completedSource.SourceEnd != source.SourceEnd ||
				completedSource.SourceCut != cut || completedSource.Duration != reserve.dur {
				t.Fatalf("完成回调中的来源区间或时长改变: %+v", completedSource)
			}
			if cfg.Master.Cropping.Mode != "shuffle" || cfg.Master.Cropping.MaxHeadTrimSec != 0 || cfg.Master.Bookends.IntroEnabled {
				t.Fatalf("调用方 Master 被配置钩子修改: %+v", cfg.Master)
			}
		})
	}
}

func TestFixedAndDynamicQueuesShareSingleVersionCore(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		t.Run(fmt.Sprintf("dynamic=%v", dynamic), func(t *testing.T) {
			ops := newFakeSourceOps()
			var mu sync.Mutex
			attempts := make(map[int]int)
			ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
				mu.Lock()
				attempts[seq]++
				mu.Unlock()
				if seq == 1 && attempts[1] == 1 {
					return "", fmt.Errorf("retry once")
				}
				return fmt.Sprintf("out_%d.mp4", seq), nil
			}
			store := newFakeSourceStore(2, nil, nil)
			sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}}
			if dynamic {
				queue := newDynamicQueueForTest(t, context.Background(), t.TempDir(), sourceTestConfig(), SourceOptions{}, store, ops, 2)
				for _, source := range sources {
					if err := queue.Submit(context.Background(), source); err != nil {
						t.Fatal(err)
					}
				}
				if err := queue.CloseAndWait(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else if err := runQueueForTest(t, sourceTestConfig(), sources, SourceOptions{}, store, ops); err != nil {
				t.Fatal(err)
			}
			if attempts[1] != 2 || attempts[2] != 1 || len(store.doneSeqs) != 2 || len(store.skipSeqs) != 0 {
				t.Fatalf("traditional core differs: attempts=%v done=%v skipped=%v", attempts, store.doneSeqs, store.skipSeqs)
			}
		})
	}
}

type subtitleTranscriptResolverFunc func(string) (domain.Transcript, bool)

func (f subtitleTranscriptResolverFunc) SubtitleTranscript(path string) (domain.Transcript, bool) {
	return f(path)
}

func TestFixedAndDynamicQueuesForwardHighlightSourceCues(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		t.Run(fmt.Sprintf("dynamic=%t", dynamic), func(t *testing.T) {
			cfg := sourceTestConfig()
			cfg.Subtitle.Processing.Mode = "remaster"
			transcript := domain.Transcript{Source: "analysis", Items: []domain.TranscriptItem{{StartSec: 10, EndSec: 11, Text: "已有转写"}}}
			opts := SourceOptions{Subtitles: SubtitleOptions{
				Transcripts: subtitleTranscriptResolverFunc(func(path string) (domain.Transcript, bool) {
					if path != "episode.mp4" {
						t.Fatalf("wrong transcript path: %q", path)
					}
					return transcript, true
				}),
			}}
			opts.subtitleProcessor = &subtitleproc.Processor{}
			opts.Subtitles.PrepareSubtitleSource = func(_ context.Context, source SourceVersion) (SourceVersion, error) {
				if source.SubtitleTranscript == nil || len(source.SubtitleTranscript.Items) != 1 {
					return source, errors.New("transcript reference was not attached")
				}
				source.SourceCues = []subtitlecue.Cue{{
					ID: "highlight-1", SourcePath: source.Path, SourceStart: 0, SourceEnd: 1, Start: 0, End: 1,
					SourceText: "已有转写", FinalText: "已有转写", Origin: subtitlecue.Origin("highlight_transcript"),
				}}
				return source, nil
			}
			ops := newFakeSourceOps()
			store := newFakeSourceStore(1, nil, nil)
			workDir := t.TempDir()
			if dynamic {
				queue := newDynamicQueueForTest(t, context.Background(), workDir, cfg, opts, store, ops, 1)
				adapter := NewStreamOutputAdapterWithSubtitles(queue, workDir, opts.Subtitles)
				if err := adapter.Submit(context.Background(), catalog.Selected{
					Seq: 1, HighlightID: "h1", SourcePath: "episode.mp4", StartSec: 10, EndSec: 11, RawRelativePath: "raw.mp4",
				}); err != nil {
					t.Fatal(err)
				}
				if err := queue.CloseAndWait(context.Background()); err != nil {
					t.Fatal(err)
				}
			} else {
				source := opts.Subtitles.AttachSource(SourceVersion{Seq: 1, Path: "raw.mp4", SourcePath: "episode.mp4", SourceStart: 10, SourceEnd: 11})
				if err := runQueueForTest(t, cfg, []SourceVersion{source}, opts, store, ops); err != nil {
					t.Fatal(err)
				}
			}
			if len(ops.subtitleCues) != 1 || len(ops.subtitleCues[0]) != 1 || ops.subtitleCues[0][0].ID != "highlight-1" {
				t.Fatalf("compose did not receive attached source cues: %+v", ops.subtitleCues)
			}
		})
	}
}
