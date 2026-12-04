package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/master"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
)

func sourceTestConfig() *config.Config {
	c := configfixture.FullConfig()
	c.Project = "t"
	c.OutDir = "."
	c.Master.Cropping.Mode = "full"
	c.Master.Cropping.MaxHeadTrimSec = 0
	c.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
	c.Master.Bookends = config.BookendsCfg{}
	c.Master.Transition.Probability = 0
	c.Master.ShotAlignment.ShuffleAlignShot = false
	c.Master.BadFrameAvoidance.AvoidBadFrames = false
	c.Encoding.Encoder.Codec = "libx264"
	c.Dedup.AudioTimbre = config.AudioTimbreCfg{}
	c.Master.Cropping.WindowDurationSec.Min = 300
	c.Master.Cropping.WindowDurationSec.Max = 330
	c.Concurrency.TaskScheduling.VersionsPerTask = 1
	return c
}

// sourceCompletionTestConfig 供完成态用例:恢复合法音色默认(Fallback=dsp)并关闭
// 自动并发/编码/GPU/融合,使 RunSources 配置校验通过且行为确定。双端逐字一致。
func sourceCompletionTestConfig() *config.Config {
	c := sourceTestConfig()
	c.Dedup.AudioTimbre = configfixture.FullConfig().Dedup.AudioTimbre
	c.Dedup.AudioTimbre.Enabled = false
	c.SrcDir = "."
	c.Concurrency.AutomaticConcurrency.Enabled = false
	c.Encoding.AutomaticEncoding.Enabled = false
	c.Encoding.GPUColorPipeline.Enabled = false
	c.Overlay.TemplateFusion.Enabled = false
	return c
}

// fakeSourceStore records every call; Pending filters done/skipped like the real store.
type fakeSourceStore struct {
	mu        sync.Mutex
	total     int
	done      map[int]bool
	skipped   map[int]bool
	pendingN  []int
	reserves  []fakeReserveCall
	reserveFn func(seq int, dur float64) (*dedup.Params, error)
	doneSeqs  []int
	skipSeqs  []int
	doneErr   error
}

type fakeReserveCall struct {
	seq   int
	dur   float64
	cfg   *config.Config
	shots []dedup.ShotBoundary
	bads  []dedup.BadInterval
}

func newFakeSourceStore(total int, done, skipped map[int]bool) *fakeSourceStore {
	return &fakeSourceStore{total: total, done: done, skipped: skipped}
}

func (s *fakeSourceStore) Pending(n int) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingN = append(s.pendingN, n)
	var out []int
	for v := 1; v <= n; v++ {
		if s.done[v] || s.skipped[v] {
			continue
		}
		out = append(out, v)
	}
	return out
}

func (s *fakeSourceStore) ReserveWithScan(seq int, dur float64, cfg *config.Config, shots []dedup.ShotBoundary, bads []dedup.BadInterval, _ func(string, ...any)) (*dedup.Params, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserves = append(s.reserves, fakeReserveCall{seq: seq, dur: dur, cfg: cfg, shots: shots, bads: bads})
	if s.reserveFn != nil {
		return s.reserveFn(seq, dur)
	}
	return &dedup.Params{TargetDuration: int(dur)}, nil
}

func (s *fakeSourceStore) MarkDone(seq int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.doneErr != nil {
		return s.doneErr
	}
	s.doneSeqs = append(s.doneSeqs, seq)
	return nil
}

func (s *fakeSourceStore) MarkSkipped(seq int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skipSeqs = append(s.skipSeqs, seq)
	return nil
}

func (s *fakeSourceStore) reserveBySeq(seq int) (fakeReserveCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.reserves {
		if r.seq == seq {
			return r, true
		}
	}
	return fakeReserveCall{}, false
}

// fakeSourceOps builds spies around default operations.
type fakeSourceOps struct {
	sourceVersionOperations

	mu            sync.Mutex
	validates     []string // master path
	probeCalls    []string
	probeDur      map[string]float64
	analyzes      []string
	analysisByMap map[string]*master.Analysis
	composes      []fakeComposeCall
	subtitleCues  [][]subtitlecue.Cue
	composeFn     func(seq int, masterPath string, cfg *config.Config) (string, error)
	validateErr   error
}

type fakeComposeCall struct {
	seq        int
	masterPath string
	mode       string
	target     float64
	cfg        *config.Config
}

func newFakeSourceOps() *fakeSourceOps {
	f := &fakeSourceOps{probeDur: map[string]float64{}, analysisByMap: map[string]*master.Analysis{}}
	f.validateMaster = func(_ context.Context, _ *ffmpeg.Runner, path string, _ float64) error {
		f.mu.Lock()
		f.validates = append(f.validates, path)
		f.mu.Unlock()
		return f.validateErr
	}
	f.probeDuration = func(_ context.Context, _ *ffmpeg.Runner, path string) (float64, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.probeCalls = append(f.probeCalls, path)
		if d, ok := f.probeDur[path]; ok {
			return d, nil
		}
		return 600, nil
	}
	f.analyze = func(_ context.Context, _ *ffmpeg.Runner, path string, _ float64, _ master.BadDetect) (*master.Analysis, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.analyzes = append(f.analyzes, path)
		if a, ok := f.analysisByMap[path]; ok {
			return a, nil
		}
		return &master.Analysis{}, nil
	}
	f.composeVersion = func(_ context.Context, _ *ffmpeg.Runner, p *dedup.Params, seq int, _, _ string, cfg *config.Config, masterPath, _ string, _, _ func(string), _ func(float64)) (string, error) {
		f.mu.Lock()
		f.composes = append(f.composes, fakeComposeCall{seq: seq, masterPath: masterPath, mode: cfg.Master.Cropping.Mode, target: float64(p.TargetDuration), cfg: cfg})
		f.mu.Unlock()
		if f.composeFn != nil {
			return f.composeFn(seq, masterPath, cfg)
		}
		return fmt.Sprintf("out_%d.mp4", seq), nil
	}
	f.composeSubtitles = func(_ context.Context, _ *ffmpeg.Runner, _ *dedup.Params, seq int, _, _ string, _ *config.Config, _, _ string, _, _ func(string), _ func(float64), _ *subtitleproc.Processor, cues []subtitlecue.Cue) (string, error) {
		f.mu.Lock()
		f.subtitleCues = append(f.subtitleCues, append([]subtitlecue.Cue(nil), cues...))
		f.mu.Unlock()
		return fmt.Sprintf("out_%d.mp4", seq), nil
	}
	return f
}

func (f *fakeSourceOps) composeCount(seq int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.composes {
		if c.seq == seq {
			n++
		}
	}
	return n
}

func (f *fakeSourceOps) composeCall(seq int) (fakeComposeCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.composes {
		if c.seq == seq {
			return c, true
		}
	}
	return fakeComposeCall{}, false
}

func drainEvents() chan<- Event {
	ch := make(chan Event, 4096)
	go func() {
		for range ch {
		}
	}()
	return ch
}

func runQueueForTest(t *testing.T, cfg *config.Config, sources []SourceVersion, opts SourceOptions, st *fakeSourceStore, ops *fakeSourceOps) error {
	t.Helper()
	return runQueueContextInDirForTest(context.Background(), t.TempDir(), cfg, sources, opts, st, ops)
}

func runQueueContextInDirForTest(ctx context.Context, workDir string, cfg *config.Config, sources []SourceVersion, opts SourceOptions, st *fakeSourceStore, ops *fakeSourceOps) error {
	return runQueueEventsForTest(ctx, workDir, cfg, sources, opts, st, ops, drainEvents())
}

func runQueueEventsForTest(ctx context.Context, workDir string, cfg *config.Config, sources []SourceVersion, opts SourceOptions, st *fakeSourceStore, ops *fakeSourceOps, events chan<- Event) error {
	if opts.PrepareConfig != nil {
		cfg = opts.PrepareConfig(cfg)
	}
	return runFixedSourcesWithCleanup(workDir, opts.BeforeSourceCleanup, events, func() (string, error) {
		return runSourceVersionQueue(ctx, cfg, nil, workDir, "b", nil, events, sources, opts, st, ops.sourceVersionOperations)
	})
}

func takeSourceEvents(events <-chan Event) []Event {
	var out []Event
	for {
		select {
		case event := <-events:
			out = append(out, event)
		default:
			return out
		}
	}
}

func TestRunSourcesCompletionAfterCleanup(t *testing.T) {
	for _, scenario := range []string{"empty", "resume-skipped", "all-skip", "success", "fatal", "canceled", "active-canceled", "cleanup-failure"} {
		for _, mode := range []string{"rejected", "allowed", "nil"} {
			t.Run(scenario+"/"+mode, func(t *testing.T) {
				workDir := t.TempDir()
				sourceDir, err := workspace.CreateSourceDir(workDir, "source_1")
				if err != nil {
					t.Fatal(err)
				}
				cfg := sourceCompletionTestConfig()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				events := make(chan Event, 4096)
				guardErr := errors.New("center_job_outcome_unresolved")
				guardCalls := 0
				var observed []Event
				opts := SourceOptions{}
				if mode != "nil" {
					opts.BeforeSourceCleanup = func() error {
						guardCalls++
						observed = append(observed, takeSourceEvents(events)...)
						for _, event := range observed {
							if event.Type == EvAllDone {
								t.Error("EvAllDone emitted before cleanup guard")
							}
						}
						if _, err := os.Stat(sourceDir); err != nil {
							t.Errorf("source removed before guard: %v", err)
						}
						if mode == "rejected" {
							return guardErr
						}
						return nil
					}
				}
				var sources []SourceVersion
				wantMessage := "无待处理版本"
				switch scenario {
				case "resume-skipped":
					sources = []SourceVersion{{Seq: 1, Path: "unused.mp4"}}
					store, err := dedup.OpenStore(filepath.Join(workDir, "store"))
					if err != nil {
						t.Fatal(err)
					}
					if err := store.MarkSkipped(1); err != nil {
						t.Fatal(err)
					}
				case "all-skip":
					sources = []SourceVersion{{Seq: 1, Path: "unused.mp4"}}
					opts.PrepareSource = func(_ context.Context, source SourceVersion) (SourceVersion, error) {
						return source, errors.New("prepare failed")
					}
					wantMessage = "完成 1/1"
				case "success", "fatal":
					sources = []SourceVersion{{Seq: 1, Path: "raw.mp4"}}
					wantMessage = "完成 1/1"
				case "active-canceled":
					sources = []SourceVersion{{Seq: 1, Path: "unused.mp4"}}
					opts.PrepareSource = func(ctx context.Context, source SourceVersion) (SourceVersion, error) {
						cancel()
						return source, ctx.Err()
					}
					wantMessage = "完成 0/1"
				case "canceled":
					sources = []SourceVersion{{Seq: 1, Path: "unused.mp4"}}
					cancel()
					wantMessage = "完成 0/1" // Fixed queues historically return nil on cancellation.
				case "cleanup-failure":
					if err := os.Mkdir(filepath.Join(workDir, "source_2"), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "success" || scenario == "fatal" {
					st, ops := newFakeSourceStore(1, nil, nil), newFakeSourceOps()
					if scenario == "fatal" {
						st.doneErr = errors.New("done write failed")
					}
					err = runQueueEventsForTest(ctx, workDir, cfg, sources, opts, st, ops, events)
					if st.doneErr != nil && !errors.Is(err, st.doneErr) {
						t.Errorf("run error lost: %v", err)
					}
				} else {
					err = RunSources(ctx, cfg, nil, workDir, "b", nil, nil, events, sources, opts)
				}
				if mode == "rejected" && !errors.Is(err, guardErr) {
					t.Errorf("error=%v want guard rejection", err)
				}
				wantError := mode == "rejected" || scenario == "cleanup-failure" || scenario == "fatal"
				if (err != nil) != wantError {
					t.Errorf("error=%v wantError=%v", err, wantError)
				}
				wantCalls := 1
				if mode == "nil" {
					wantCalls = 0
				}
				if guardCalls != wantCalls {
					t.Errorf("guard calls=%d want=%d", guardCalls, wantCalls)
				}
				observed = append(observed, takeSourceEvents(events)...)
				allDone, errorEvents, taskDone := 0, 0, 0
				for _, event := range observed {
					switch event.Type {
					case EvAllDone:
						allDone++
						if event.Msg != wantMessage {
							t.Errorf("completion message=%q want=%q", event.Msg, wantMessage)
						}
					case EvError:
						errorEvents++
					case EvTaskDone:
						taskDone++
					}
				}
				wantDone := 1
				if wantError {
					wantDone = 0
				}
				if allDone != wantDone {
					t.Errorf("EvAllDone count=%d want=%d", allDone, wantDone)
				}
				if scenario == "fatal" && errorEvents != 1 {
					t.Errorf("initialization error events=%d want=1", errorEvents)
				}
				if scenario == "all-skip" && taskDone != 1 {
					t.Errorf("isolated failure events=%d want=1", taskDone)
				}
				_, statErr := os.Stat(sourceDir)
				if mode == "rejected" {
					if statErr != nil {
						t.Errorf("rejected cleanup removed source: %v", statErr)
					}
				} else if !os.IsNotExist(statErr) {
					t.Errorf("source not cleaned: %v", statErr)
				}
			})
		}
	}
}

// --- tests ---

func TestSourceCompletionWaitsForAllWorkers(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		for _, reject := range []bool{false, true} {
			t.Run(fmt.Sprintf("dynamic=%t/reject=%t", dynamic, reject), func(t *testing.T) {
				cfg := sourceTestConfig()
				cfg.Concurrency.TaskScheduling.VersionsPerTask = 2
				workDir := t.TempDir()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				entered := []chan struct{}{make(chan struct{}), make(chan struct{})}
				release := []chan struct{}{make(chan struct{}), make(chan struct{})}
				exited := []chan struct{}{make(chan struct{}), make(chan struct{})}
				st, ops := newFakeSourceStore(2, nil, nil), newFakeSourceOps()
				events := make(chan Event, 4096)
				guardErr := errors.New("center_job_outcome_unresolved")
				guardCalls := 0
				var observed []Event
				opts := SourceOptions{
					PrepareSource: func(_ context.Context, source SourceVersion) (SourceVersion, error) {
						return source, errors.New("isolated prepare failure")
					},
					OnFailure: func(ctx context.Context, source SourceVersion, _ SourceFailureStage, _ error) {
						index := source.Seq - 1
						close(entered[index])
						select {
						case <-release[index]:
						case <-ctx.Done():
						}
						close(exited[index])
					},
					BeforeSourceCleanup: func() error {
						guardCalls++
						for _, signal := range exited {
							select {
							case <-signal:
							default:
								t.Error("guard ran while a worker was blocked")
							}
						}
						st.mu.Lock()
						if len(st.skipSeqs) != 2 {
							t.Errorf("guard ran before workers saved state: %v", st.skipSeqs)
						}
						st.mu.Unlock()
						observed = takeSourceEvents(events)
						for _, event := range observed {
							if event.Type == EvAllDone {
								t.Error("EvAllDone emitted before all workers and cleanup")
							}
						}
						if reject {
							return guardErr
						}
						return nil
					},
				}
				sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}}
				result := make(chan error, 1)
				if dynamic {
					queue, err := newDynamicSourceQueue(ctx, cfg, nil, workDir, "b", nil, events, opts, st, ops.sourceVersionOperations, 2)
					if err != nil {
						t.Fatal(err)
					}
					for _, source := range sources {
						if err := queue.Submit(ctx, source); err != nil {
							t.Fatal(err)
						}
					}
					go func() {
						err := queue.CloseAndWait(ctx)
						if again := queue.CloseAndWait(ctx); !errors.Is(again, err) {
							t.Errorf("repeat close=%v first=%v", again, err)
						}
						result <- err
					}()
				} else {
					go func() { result <- runQueueEventsForTest(ctx, workDir, cfg, sources, opts, st, ops, events) }()
				}
				for _, signal := range entered {
					waitDynamicSignal(t, signal, "both workers at barrier")
				}
				close(release[0])
				waitDynamicSignal(t, exited[0], "first worker released")
				select {
				case err := <-result:
					t.Fatalf("run returned with second worker blocked: %v", err)
				default:
				}
				close(release[1])
				select {
				case err := <-result:
					if reject && !errors.Is(err, guardErr) || !reject && err != nil {
						t.Errorf("run error=%v reject=%t", err, reject)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("run did not finish after both workers exited")
				}
				observed = append(observed, takeSourceEvents(events)...)
				allDone := 0
				for _, event := range observed {
					if event.Type == EvAllDone {
						allDone++
						if event.Msg != "完成 2/2" {
							t.Errorf("completion message=%q", event.Msg)
						}
					}
				}
				wantDone := 1
				if reject {
					wantDone = 0
				}
				if guardCalls != 1 || allDone != wantDone {
					t.Errorf("guard calls=%d EvAllDone=%d want=1/%d", guardCalls, allDone, wantDone)
				}
			})
		}
	}
}

func TestSourceCleanupGuardJoinsRunError(t *testing.T) {
	runErr, guardErr := errors.New("run failed"), errors.New("center_job_outcome_unresolved")
	err := withTraditionalSourceCleanup(t.TempDir(), func() error { return guardErr }, func() error { return runErr })
	if !errors.Is(err, runErr) || !errors.Is(err, guardErr) {
		t.Fatalf("joined error=%v", err)
	}
}

func TestSubtitleStageProgressKeepsVersionAndStableStage(t *testing.T) {
	events := make(chan Event, 1)
	emitSubtitleStageProgress(events, 7, subtitleproc.Progress{
		StageID: subtitleproc.StageDetect, Stage: "detect", Pct: .25, StagePct: .5,
		FramesDone: 5, FramesTotal: 10, EventsDone: 2, EventsTotal: 4,
		CuesDone: 1, CuesTotal: 3, SegmentIndex: 1, SegmentCount: 2, CacheHit: true,
	})
	event := <-events
	if event.Type != EvStageProgress || event.TaskID != 7 || event.StageID != subtitleproc.StageDetect || event.Pct != .25 || event.Msg != "detect" ||
		event.StagePct != .5 || event.FramesDone != 5 || event.FramesTotal != 10 || event.EventsDone != 2 || event.EventsTotal != 4 ||
		event.CuesDone != 1 || event.CuesTotal != 3 || event.SegmentIndex != 1 || event.SegmentCount != 2 || !event.CacheHit {
		t.Fatalf("subtitle stage_progress mismatch: %+v", event)
	}
}

func TestTraditionalComposeProgressDoesNotRewriteSubtitleAggregate(t *testing.T) {
	events := make(chan Event, 2)
	emitTraditionalComposeProgress(events, 7, .03, true)
	emitTraditionalComposeProgress(events, 8, .37, false)
	subtitled := <-events
	if subtitled.Type != EvTaskProgress || subtitled.TaskID != 7 || subtitled.Pct != -1 || subtitled.StageID != "traditional_generate" || subtitled.Msg == "" {
		t.Fatalf("subtitle traditional progress=%+v", subtitled)
	}
	legacy := <-events
	if legacy.Type != EvTaskProgress || legacy.TaskID != 8 || legacy.Pct != .37 || legacy.StageID != "" || legacy.Msg != "" {
		t.Fatalf("legacy progress changed: %+v", legacy)
	}
}

func TestOrdinaryCompletionUsesRealOutcomes(t *testing.T) {
	for _, test := range []struct {
		name              string
		succeeded, failed int
		wantType          EventType
		wantError         bool
	}{
		{name: "all success", succeeded: 2, wantType: EvAllDone},
		{name: "partial", succeeded: 1, failed: 1, wantType: EvPartialDone},
		{name: "zero output", failed: 2, wantType: EvError, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			event, err := ordinaryCompletion(nil, test.succeeded, test.failed, test.succeeded+test.failed)
			if event.Type != test.wantType || (err != nil) != test.wantError {
				t.Fatalf("event=%+v err=%v", event, err)
			}
		})
	}
	event, err := ordinaryCompletion(context.Canceled, 1, 0, 2)
	if event.Type != EvError || !errors.Is(err, context.Canceled) {
		t.Fatalf("停止被误报全部成功: event=%+v err=%v", event, err)
	}
}

func TestSourceCleanupGuardAfterWorkers(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		for _, mode := range []string{"unresolved", "allowed", "nil"} {
			t.Run(fmt.Sprintf("dynamic=%t/%s", dynamic, mode), func(t *testing.T) {
				workDir := t.TempDir()
				wav := filepath.Join(workDir, "source_1", "timbre", "retained.wav")
				prepareErr := errors.New("prepare failed")
				unresolved := errors.New("center_job_outcome_unresolved")
				workerFinished := make(chan struct{})
				guardCalls := 0
				opts := SourceOptions{
					PrepareSource: func(_ context.Context, source SourceVersion) (SourceVersion, error) {
						dir, err := workspace.CreateSourceDir(workDir, "source_1")
						if err != nil {
							return source, err
						}
						if err := os.MkdirAll(filepath.Join(dir, "timbre"), 0o700); err != nil {
							return source, err
						}
						if err := os.WriteFile(wav, []byte("unknown ack WAV"), 0o600); err != nil {
							return source, err
						}
						return source, prepareErr
					},
					OnFailure: func(_ context.Context, _ SourceVersion, _ SourceFailureStage, err error) {
						if !errors.Is(err, prepareErr) {
							t.Errorf("prepare error=%v", err)
						}
						close(workerFinished)
					},
				}
				if mode != "nil" {
					opts.BeforeSourceCleanup = func() error {
						guardCalls++
						select {
						case <-workerFinished:
						default:
							t.Error("guard ran before worker finished")
						}
						if _, err := os.Stat(wav); err != nil {
							t.Errorf("WAV missing before guard: %v", err)
						}
						if mode == "unresolved" {
							return unresolved
						}
						return nil
					}
				}
				st, ops := newFakeSourceStore(1, nil, nil), newFakeSourceOps()
				sources := []SourceVersion{{Seq: 1, Path: "raw.mp4"}}
				var err error
				if dynamic {
					queue := newDynamicQueueForTest(t, context.Background(), workDir, sourceTestConfig(), opts, st, ops, 1)
					if err := queue.Submit(context.Background(), sources[0]); err != nil {
						t.Fatal(err)
					}
					err = queue.CloseAndWait(context.Background())
					if again := queue.CloseAndWait(context.Background()); !errors.Is(again, err) {
						t.Errorf("repeat close=%v, first=%v", again, err)
					}
				} else {
					err = runQueueContextInDirForTest(context.Background(), workDir, sourceTestConfig(), sources, opts, st, ops)
				}
				if mode == "unresolved" {
					if !errors.Is(err, unresolved) {
						t.Errorf("error=%v, want unresolved", err)
					}
					if data, readErr := os.ReadFile(wav); readErr != nil || string(data) != "unknown ack WAV" {
						t.Errorf("WAV not retained: %q %v", data, readErr)
					}
				} else {
					if err != nil {
						t.Errorf("error=%v", err)
					}
					if _, statErr := os.Stat(filepath.Join(workDir, "source_1")); !os.IsNotExist(statErr) {
						t.Errorf("source not cleaned: %v", statErr)
					}
				}
				wantCalls := 1
				if mode == "nil" {
					wantCalls = 0
				}
				if guardCalls != wantCalls {
					t.Errorf("guard calls=%d want=%d", guardCalls, wantCalls)
				}
			})
		}
	}
}

func TestTraditionalSourceCleanupOnSuccessFailureAndCancellation(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		cancel    bool
		sources   []SourceVersion
		wantError bool
	}{
		{name: "success", sources: []SourceVersion{{Seq: 1, Path: "a.mp4"}}},
		{name: "failure", sources: []SourceVersion{{Seq: 1, Path: "a.mp4"}, {Seq: 1, Path: "b.mp4"}}, wantError: true},
		{name: "cancellation", cancel: true, sources: []SourceVersion{{Seq: 1, Path: "a.mp4"}}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			workDir := t.TempDir()
			sourceDir, err := workspace.CreateSourceDir(workDir, "source_1")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(sourceDir, "timbre"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sourceDir, "timbre", "master_audio.wav"), []byte("temporary"), 0o600); err != nil {
				t.Fatal(err)
			}
			catalogPath := filepath.Join(workDir, "highlight_catalog.json")
			storeDir := filepath.Join(workDir, "store")
			finalPath := filepath.Join(workDir, "final.mp4")
			if err := os.WriteFile(catalogPath, []byte("fixed"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(storeDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(finalPath, []byte("final"), 0o600); err != nil {
				t.Fatal(err)
			}

			ctx := context.Background()
			if testCase.cancel {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			st := newFakeSourceStore(len(testCase.sources), nil, nil)
			err = runQueueContextInDirForTest(ctx, workDir, sourceTestConfig(), testCase.sources, SourceOptions{}, st, newFakeSourceOps())
			if (err != nil) != testCase.wantError {
				t.Fatalf("queue error=%v wantError=%v", err, testCase.wantError)
			}
			if _, err := os.Stat(sourceDir); !os.IsNotExist(err) {
				t.Fatalf("owned traditional source remains: %v", err)
			}
			for _, path := range []string{catalogPath, storeDir, finalPath} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("permanent task artifact was removed %q: %v", path, err)
				}
			}
		})
	}
}

func TestPrepareSourceRunAppliesPrepareConfigToIsolatedCopy(t *testing.T) {
	cfg := sourceCompletionTestConfig()
	cfg.Master.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: filepath.Join(t.TempDir(), "missing.mp4")}
	var hookInput *config.Config
	opts := SourceOptions{PrepareConfig: func(in *config.Config) *config.Config {
		hookInput = in
		out := *in
		out.Master = in.Master
		out.Master.Bookends = config.BookendsCfg{}
		return &out
	}}
	run, err := prepareSourceRun(context.Background(), cfg, nil, t.TempDir(), nil, nil, make(chan Event, 32), 1, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer run.cleanup()
	if hookInput != cfg || run.cfg == cfg {
		t.Fatal("配置钩子须接收原配置并返回独立运行副本")
	}
	if run.cfg.Master.Bookends != (config.BookendsCfg{}) {
		t.Fatalf("运行副本未应用配置钩子: %+v", run.cfg.Master.Bookends)
	}
	if !cfg.Master.Bookends.IntroEnabled {
		t.Fatal("配置钩子修改了调用方配置")
	}
}

func TestPrepareSourceRunZeroizesRunningCoreCopy(t *testing.T) {
	core := configfixture.FullCoreProfile()
	core.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"30", "60"}
	verifier := &fakeVerifier{core: core}
	runner := ffmpeg.NewRunner(filepath.Join(t.TempDir(), "bin"))
	var merged *config.Config
	opts := SourceOptions{PrepareConfig: func(in *config.Config) *config.Config {
		merged = in
		out := *in
		out.Master = in.Master
		return &out
	}}
	run, err := prepareSourceRun(context.Background(), sourceCompletionTestConfig(), runner, t.TempDir(), verifier, nil, make(chan Event, 32), 1, opts)
	if err != nil {
		t.Fatal(err)
	}
	if merged == nil || merged == run.cfg || run.cfg.CoreEmpty() {
		t.Fatal("测试需要 Core 合并副本与独立运行副本先持有完整秘方")
	}
	run.cleanup()
	if !merged.CoreEmpty() || !run.cfg.CoreEmpty() {
		t.Fatal("清理必须同时清零 Core 合并副本与实际运行副本")
	}
	if !core.IsZero() {
		t.Fatal("下发参数包原始对象必须清零")
	}
}

func TestRunSourcesPerSourceDurationWithoutScan(t *testing.T) {
	cfg := sourceTestConfig()
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 2
	st := newFakeSourceStore(2, nil, nil)
	ops := newFakeSourceOps()
	ops.probeDur["a.mp4"] = 400
	ops.probeDur["b.mp4"] = 800
	sources := []SourceVersion{{Seq: 1, Path: "a.mp4"}, {Seq: 2, Path: "b.mp4"}}
	if err := runQueueForTest(t, cfg, sources, SourceOptions{}, st, ops); err != nil {
		t.Fatal(err)
	}
	r1, ok := st.reserveBySeq(1)
	if !ok || r1.dur != 400 {
		t.Fatalf("seq1 reserve dur=%v ok=%v", r1.dur, ok)
	}
	r2, ok := st.reserveBySeq(2)
	if !ok || r2.dur != 800 {
		t.Fatalf("seq2 reserve dur=%v ok=%v", r2.dur, ok)
	}
	if r1.shots != nil || r1.bads != nil || r2.shots != nil || r2.bads != nil {
		t.Fatalf("highlight Reserve must receive nil scan inputs: %+v %+v", r1, r2)
	}
	if len(ops.analyzes) != 0 {
		t.Fatalf("highlight sources triggered traditional scan: %v", ops.analyzes)
	}
	c1, _ := ops.composeCall(1)
	c2, _ := ops.composeCall(2)
	if c1.masterPath != "a.mp4" || c2.masterPath != "b.mp4" {
		t.Fatalf("compose paths: %q %q", c1.masterPath, c2.masterPath)
	}
}

// 高光来源的时长下限不得再由任何裁剪参数派生。双端逐字一致。
func TestRunSourcesDurationGateIgnoresCropWindow(t *testing.T) {
	cfg := sourceTestConfig()
	cfg.Master.Cropping.Mode = "window"
	cfg.Master.Cropping.WindowDurationSec.Min = 300
	cfg.Master.Cropping.WindowDurationSec.Max = 330
	st := newFakeSourceStore(1, nil, nil)
	ops := newFakeSourceOps()
	ops.probeDur["hl.mp4"] = 12
	var gotMinDur float64
	ops.validateMaster = func(_ context.Context, _ *ffmpeg.Runner, _ string, minDur float64) error {
		gotMinDur = minDur
		if 12 < minDur {
			return fmt.Errorf("母带时长 12s 小于裁剪下限 %.0fs", minDur)
		}
		return nil
	}
	sources := []SourceVersion{{Seq: 1, Path: "hl.mp4"}}
	if err := runQueueForTest(t, cfg, sources, SourceOptions{}, st, ops); err != nil {
		t.Fatal(err)
	}
	if gotMinDur != 0 {
		t.Fatalf("高光校验下限=%v, 期望不从裁剪派生", gotMinDur)
	}
}

func TestRunSourcesSingleVersionPerSeqAndPendingUsesSourceCount(t *testing.T) {
	cfg := sourceTestConfig()
	// only len(sources) drives Pending; there is no per-config version count here
	st := newFakeSourceStore(3, nil, nil)
	ops := newFakeSourceOps()
	sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}, {Seq: 3, Path: "c"}}
	if err := runQueueForTest(t, cfg, sources, SourceOptions{}, st, ops); err != nil {
		t.Fatal(err)
	}
	if len(st.pendingN) != 1 || st.pendingN[0] != 3 {
		t.Fatalf("Pending calls=%v", st.pendingN)
	}
	for seq := 1; seq <= 3; seq++ {
		if n := ops.composeCount(seq); n != 1 {
			t.Fatalf("seq %d composed %d times", seq, n)
		}
	}
}

func TestRunSourcesFailureIsolation(t *testing.T) {
	cases := []struct {
		name  string
		stage SourceFailureStage
		setup func(st *fakeSourceStore, ops *fakeSourceOps, opts *SourceOptions)
	}{
		{"prepare", SourceStagePrepare, func(_ *fakeSourceStore, _ *fakeSourceOps, opts *SourceOptions) {
			opts.PrepareSource = func(_ context.Context, s SourceVersion) (SourceVersion, error) {
				if s.Seq == 2 {
					return s, fmt.Errorf("prepare boom")
				}
				return s, nil
			}
		}},
		{"validate", SourceStageValidate, func(_ *fakeSourceStore, _ *fakeSourceOps, opts *SourceOptions) {
			opts.ValidateSource = func(_ context.Context, s SourceVersion) error {
				if s.Seq == 2 {
					return fmt.Errorf("validate boom")
				}
				return nil
			}
		}},
		{"reserve", SourceStageReserve, func(st *fakeSourceStore, _ *fakeSourceOps, _ *SourceOptions) {
			st.reserveFn = func(seq int, dur float64) (*dedup.Params, error) {
				if seq == 2 {
					return nil, fmt.Errorf("reserve boom")
				}
				return &dedup.Params{TargetDuration: int(dur)}, nil
			}
		}},
		{"compose", SourceStageCompose, func(_ *fakeSourceStore, ops *fakeSourceOps, _ *SourceOptions) {
			ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
				if seq == 2 {
					return "", fmt.Errorf("compose boom")
				}
				return fmt.Sprintf("out_%d.mp4", seq), nil
			}
		}},
		{"output", SourceStageOutput, func(_ *fakeSourceStore, _ *fakeSourceOps, opts *SourceOptions) {
			opts.ValidateOutput = func(_ context.Context, s SourceVersion, _ string) error {
				if s.Seq == 2 {
					return fmt.Errorf("output boom")
				}
				return nil
			}
		}},
		{"save", SourceStageSave, func(_ *fakeSourceStore, _ *fakeSourceOps, opts *SourceOptions) {
			opts.OnOutput = func(_ context.Context, s SourceVersion, _ string) error {
				if s.Seq == 2 {
					return fmt.Errorf("save boom")
				}
				return nil
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := sourceTestConfig()
			st := newFakeSourceStore(3, nil, nil)
			ops := newFakeSourceOps()
			var mu sync.Mutex
			failures := map[int]SourceFailureStage{}
			outputs := map[int]string{}
			opts := SourceOptions{
				OnFailure: func(_ context.Context, s SourceVersion, stage SourceFailureStage, _ error) {
					mu.Lock()
					failures[s.Seq] = stage
					mu.Unlock()
				},
			}
			// capture successful outputs without failing seq2 in save case
			baseOnOutput := func(_ context.Context, s SourceVersion, path string) error {
				mu.Lock()
				outputs[s.Seq] = path
				mu.Unlock()
				return nil
			}
			tc.setup(st, ops, &opts)
			if opts.OnOutput == nil {
				opts.OnOutput = baseOnOutput
			} else {
				inner := opts.OnOutput
				opts.OnOutput = func(ctx context.Context, s SourceVersion, path string) error {
					if err := inner(ctx, s, path); err != nil {
						return err
					}
					return baseOnOutput(ctx, s, path)
				}
			}
			sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}, {Seq: 3, Path: "c"}}
			if err := runQueueForTest(t, cfg, sources, opts, st, ops); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if failures[2] != tc.stage {
				t.Fatalf("seq2 failure stage=%q want %q (all=%v)", failures[2], tc.stage, failures)
			}
			if _, ok := failures[1]; ok {
				t.Fatalf("seq1 unexpectedly failed: %v", failures)
			}
			if _, ok := failures[3]; ok {
				t.Fatalf("seq3 unexpectedly failed: %v", failures)
			}
			if _, ok := outputs[2]; ok {
				t.Fatalf("seq2 leaked into outputs: %v", outputs)
			}
			if outputs[1] == "" || outputs[3] == "" {
				t.Fatalf("seq1/seq3 missing outputs: %v", outputs)
			}
			// seq2 marked skipped, others done
			if len(st.skipSeqs) != 1 || st.skipSeqs[0] != 2 {
				t.Fatalf("skipped=%v", st.skipSeqs)
			}
			doneSet := map[int]bool{}
			for _, d := range st.doneSeqs {
				doneSet[d] = true
			}
			if !doneSet[1] || !doneSet[3] || doneSet[2] {
				t.Fatalf("done=%v", st.doneSeqs)
			}
		})
	}
}

func TestRunSourcesMarkDoneFailureLeavesManifestRecoverable(t *testing.T) {
	workDir := t.TempDir()
	outDir := filepath.Join(workDir, "out")
	cfg := sourceTestConfig()
	cfg.OutDir = outDir
	st := newFakeSourceStore(1, nil, nil)
	st.doneErr = fmt.Errorf("done write failed")
	ops := newFakeSourceOps()
	output := filepath.Join(outDir, "final.mp4")
	ops.composeFn = func(_ int, _ string, _ *config.Config) (string, error) {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return "", err
		}
		return output, os.WriteFile(output, []byte("final"), 0o600)
	}
	manifest, err := finalize.NewStore("task-1", workDir, outDir, []catalog.Selected{{Seq: 1, HighlightID: "h-1"}})
	if err != nil {
		t.Fatal(err)
	}
	opts := SourceOptions{OnOutput: func(ctx context.Context, source SourceVersion, path string) error {
		return manifest.Record(ctx, source.Seq, path)
	}}
	sources := []SourceVersion{{Seq: 1, HighlightID: "h-1", Path: "raw.mp4"}}
	if err := runQueueContextInDirForTest(context.Background(), workDir, cfg, sources, opts, st, ops); err == nil {
		t.Fatal("MarkDone failure must fail the run")
	}
	if len(st.skipSeqs) != 0 || len(st.Pending(1)) != 1 {
		t.Fatalf("MarkDone failure must remain pending without Skipped: skipped=%v pending=%v", st.skipSeqs, st.Pending(1))
	}
	readManifest := func() finalize.Manifest {
		data, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
		if err != nil {
			t.Fatal(err)
		}
		var decoded finalize.Manifest
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	if got := readManifest(); len(got.Highlights) != 1 {
		t.Fatalf("atomic manifest missing after MarkDone failure: %+v", got)
	}
	st.doneErr = nil
	if err := runQueueContextInDirForTest(context.Background(), workDir, cfg, sources, opts, st, ops); err != nil {
		t.Fatal(err)
	}
	if len(st.doneSeqs) != 1 || st.doneSeqs[0] != 1 || len(st.skipSeqs) != 0 {
		t.Fatalf("resume did not commit Done exactly once: done=%v skipped=%v", st.doneSeqs, st.skipSeqs)
	}
	if got := readManifest(); len(got.Highlights) != 1 || got.Highlights[0].Path != "final.mp4" {
		t.Fatalf("resume duplicated or changed manifest: %+v", got)
	}
}

func TestRunSourcesComposeRetryKeepsOthersAlive(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(2, nil, nil)
	ops := newFakeSourceOps()
	var mu sync.Mutex
	attempts := map[int]int{}
	ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
		mu.Lock()
		attempts[seq]++
		mu.Unlock()
		if seq == 2 {
			return "", fmt.Errorf("permanent failure")
		}
		return fmt.Sprintf("out_%d.mp4", seq), nil
	}
	sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}}
	start := time.Now()
	if err := runQueueForTest(t, cfg, sources, SourceOptions{}, st, ops); err != nil {
		t.Fatal(err)
	}
	_ = start
	mu.Lock()
	defer mu.Unlock()
	if attempts[1] != 1 {
		t.Fatalf("seq1 attempts=%d", attempts[1])
	}
	if attempts[2] < 2 {
		t.Fatalf("seq2 attempts=%d, want retry (>=2)", attempts[2])
	}
	if len(st.doneSeqs) != 1 || st.doneSeqs[0] != 1 {
		t.Fatalf("done=%v", st.doneSeqs)
	}
	if len(st.skipSeqs) != 1 || st.skipSeqs[0] != 2 {
		t.Fatalf("skipped=%v", st.skipSeqs)
	}
}

func TestRunSourcesResumeSkipsDoneAndSkipped(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(3, map[int]bool{1: true}, map[int]bool{2: true})
	ops := newFakeSourceOps()
	sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}, {Seq: 3, Path: "c"}}
	if err := runQueueForTest(t, cfg, sources, SourceOptions{}, st, ops); err != nil {
		t.Fatal(err)
	}
	if len(ops.composes) != 1 || ops.composes[0].seq != 3 {
		t.Fatalf("composes=%+v", ops.composes)
	}
	if len(st.reserves) != 1 || st.reserves[0].seq != 3 {
		t.Fatalf("reserves=%+v", st.reserves)
	}
	if len(ops.validates) != 1 || ops.validates[0] != "c" {
		t.Fatalf("validates=%v", ops.validates)
	}
}

func TestRunSourcesEmptySources(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(0, nil, nil)
	ops := newFakeSourceOps()
	if err := runQueueForTest(t, cfg, nil, SourceOptions{}, st, ops); err != nil {
		t.Fatal(err)
	}
	if len(ops.composes) != 0 {
		t.Fatalf("composed %d", len(ops.composes))
	}
	if len(st.pendingN) != 1 || st.pendingN[0] != 0 {
		t.Fatalf("pending=%v", st.pendingN)
	}
}

func TestRunSourcesRejectsBadSeq(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(2, nil, nil)
	ops := newFakeSourceOps()
	// duplicate seq
	if err := runQueueForTest(t, cfg, []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 1, Path: "b"}}, SourceOptions{}, st, ops); err == nil {
		t.Fatal("duplicate seq accepted")
	}
	// out of range
	if err := runQueueForTest(t, cfg, []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 3, Path: "b"}}, SourceOptions{}, st, ops); err == nil {
		t.Fatal("out-of-range seq accepted")
	}
	if len(ops.composes) != 0 {
		t.Fatal("composed despite invalid seq")
	}
}

func TestRunSourcesHookOrderingAndOutputValidation(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(1, nil, nil)
	ops := newFakeSourceOps()
	outFile := filepath.Join(t.TempDir(), "out_1.mp4")
	if err := os.WriteFile(outFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ops.composeFn = func(_ int, _ string, _ *config.Config) (string, error) {
		return outFile, nil
	}
	var order []string
	opts := SourceOptions{
		PrepareSource: func(_ context.Context, s SourceVersion) (SourceVersion, error) {
			order = append(order, "prepare")
			s.Path = "prepared.mp4"
			return s, nil
		},
		ValidateSource: func(_ context.Context, s SourceVersion) error {
			order = append(order, "validate_source:"+s.Path)
			return nil
		},
		ValidateOutput: func(_ context.Context, _ SourceVersion, path string) error {
			order = append(order, "validate_output:"+path)
			return nil
		},
		OnOutput: func(_ context.Context, s SourceVersion, path string) error {
			order = append(order, fmt.Sprintf("on_output:%d:%s", s.Seq, path))
			return nil
		},
	}
	if err := runQueueForTest(t, cfg, []SourceVersion{{Seq: 1, Path: "orig.mp4"}}, opts, st, ops); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(order, "|")
	want := "prepare|validate_source:prepared.mp4|validate_output:" + outFile + "|on_output:1:" + outFile
	if joined != want {
		t.Fatalf("order=%q want %q", joined, want)
	}
	// compose must have used prepared path
	if ops.composes[0].masterPath != "prepared.mp4" {
		t.Fatalf("compose path=%q", ops.composes[0].masterPath)
	}
}

func TestRunSourcesValidateOutputFailurePreservesUnownedFile(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(1, nil, nil)
	ops := newFakeSourceOps()
	outFile := filepath.Join(t.TempDir(), "bad.mp4")
	if err := os.WriteFile(outFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ops.composeFn = func(_ int, _ string, _ *config.Config) (string, error) { return outFile, nil }
	opts := SourceOptions{
		ValidateOutput: func(_ context.Context, _ SourceVersion, _ string) error {
			return fmt.Errorf("media invalid")
		},
	}
	if err := runQueueForTest(t, cfg, []SourceVersion{{Seq: 1, Path: "a"}}, opts, st, ops); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(outFile); err != nil || string(b) != "x" {
		t.Fatalf("unowned output changed: %q %v", b, err)
	}
	if len(st.doneSeqs) != 0 {
		t.Fatalf("marked done despite invalid output: %v", st.doneSeqs)
	}
}

func TestRunSourcesSubtitleElapsedIncludesProcessing(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(1, nil, nil)
	ops := newFakeSourceOps()
	const subtitleDelay = 60 * time.Millisecond
	ops.composeSubtitles = func(ctx context.Context, _ *ffmpeg.Runner, _ *dedup.Params, seq int, _, _ string, _ *config.Config, _, _ string, _, _ func(string), _ func(float64), _ *subtitleproc.Processor, _ []subtitlecue.Cue) (string, error) {
		select {
		case <-time.After(subtitleDelay):
			return fmt.Sprintf("out_%d.mp4", seq), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	events := make(chan Event, 256)
	opts := SourceOptions{subtitleProcessor: &subtitleproc.Processor{}}
	if err := runQueueEventsForTest(context.Background(), t.TempDir(), cfg, []SourceVersion{{Seq: 1, Path: "a"}}, opts, st, ops, events); err != nil {
		t.Fatal(err)
	}
	for _, event := range takeSourceEvents(events) {
		if event.Type == EvTaskDone && event.Msg == "成功" {
			if event.Stat == nil || !event.Stat.OK || event.Stat.ElapsedMS < subtitleDelay.Milliseconds() {
				t.Fatalf("subtitle work missing from version elapsed/ETA sample: %+v", event.Stat)
			}
			return
		}
	}
	t.Fatal("subtitle version success stat not emitted")
}

func TestRunSourcesVersionStatOnDoneEvents(t *testing.T) {
	cfg := sourceTestConfig()
	st := newFakeSourceStore(2, nil, nil)
	ops := newFakeSourceOps()
	ops.composeFn = func(seq int, _ string, _ *config.Config) (string, error) {
		if seq == 2 {
			return "", errors.New("encode boom")
		}
		return "out_1.mp4", nil
	}
	events := make(chan Event, 4096)
	sources := []SourceVersion{{Seq: 1, Path: "a"}, {Seq: 2, Path: "b"}}
	if err := runQueueEventsForTest(context.Background(), t.TempDir(), cfg, sources, SourceOptions{}, st, ops, events); err != nil {
		t.Fatal(err)
	}
	stats := map[int]*VersionStat{}
	for _, ev := range takeSourceEvents(events) {
		if ev.Type == EvTaskDone && ev.Stat != nil {
			stats[ev.Stat.Seq] = ev.Stat
		}
	}
	ok := stats[1]
	if ok == nil || !ok.OK || ok.Codec != cfg.Encoding.Encoder.Codec || ok.TargetSec <= 0 || ok.ElapsedMS < 0 {
		t.Fatalf("success stat=%+v", ok)
	}
	if ok.VersionWorkers != cfg.Concurrency.TaskScheduling.VersionsPerTask ||
		ok.DecoderThreads != cfg.Concurrency.FFmpegThreads.DecoderThreads ||
		ok.FilterThreads != cfg.Concurrency.FFmpegThreads.FilterThreads ||
		ok.FilterComplexThreads != cfg.Concurrency.FFmpegThreads.ComplexFilterThreads ||
		ok.EncoderThreads != cfg.Concurrency.FFmpegThreads.EncoderThreads {
		t.Fatalf("stat shape mismatch: %+v", ok)
	}
	bad := stats[2]
	if bad == nil || bad.OK || bad.Seq != 2 {
		t.Fatalf("failure stat=%+v", bad)
	}
}
