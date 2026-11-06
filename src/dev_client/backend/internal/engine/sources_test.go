package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/finalize"
	"fengshen-slicer/generation_server/highlight/workspace"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/master"
)

func sourceTestConfig() *config.Config {
	c := config.Default()
	c.Project = "t"
	c.OutDir = "."
	c.Clip.Cropping.Mode = "full"
	c.Encoding.Encoder.Codec = "libx264"
	c.Dedup.AudioTimbre = config.AudioTimbreCfg{}
	c.Clip.Cropping.WindowDurationSec.Min = 300
	c.Clip.Cropping.WindowDurationSec.Max = 330
	c.Concurrency.TaskScheduling.VersionsPerTask = 1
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

func (s *fakeSourceStore) ReserveWithScan(seq int, dur float64, _ *config.Config, shots []dedup.ShotBoundary, bads []dedup.BadInterval, _ func(string, ...any)) (*dedup.Params, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserves = append(s.reserves, fakeReserveCall{seq: seq, dur: dur, shots: shots, bads: bads})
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
		f.composes = append(f.composes, fakeComposeCall{seq: seq, masterPath: masterPath, mode: cfg.Clip.Cropping.Mode, target: float64(p.TargetDuration), cfg: cfg})
		f.mu.Unlock()
		if f.composeFn != nil {
			return f.composeFn(seq, masterPath, cfg)
		}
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
	return withTraditionalSourceCleanup(workDir, func() error {
		return runSourceVersionQueue(ctx, cfg, nil, workDir, "b", nil, drainEvents(), sources, opts, st, ops.sourceVersionOperations)
	})
}

// --- tests ---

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

func TestRunSourcesModesPreserved(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			cfg := sourceTestConfig()
			cfg.Clip.Cropping.Mode = mode
			cfg.Clip.ShuffleAlignShot = false
			cfg.Clip.AvoidBadFrames = false
			orig := *cfg
			st := newFakeSourceStore(2, nil, nil)
			ops := newFakeSourceOps()
			sources := []SourceVersion{
				{Seq: 1, HighlightID: "h1", Path: "a.mp4"},
				{Seq: 2, HighlightID: "h2", Path: "b.mp4"},
			}
			if err := runQueueForTest(t, cfg, sources, SourceOptions{}, st, ops); err != nil {
				t.Fatal(err)
			}
			if cfg.Clip.Cropping.Mode != orig.Clip.Cropping.Mode {
				t.Fatalf("cfg mode mutated: %s -> %s", orig.Clip.Cropping.Mode, cfg.Clip.Cropping.Mode)
			}
			for seq := 1; seq <= 2; seq++ {
				call, ok := ops.composeCall(seq)
				if !ok {
					t.Fatalf("seq %d not composed", seq)
				}
				if call.mode != mode {
					t.Fatalf("seq %d mode=%q want %q", seq, call.mode, mode)
				}
			}
			// non-shuffle: no analyze
			if mode != "shuffle" && len(ops.analyzes) != 0 {
				t.Fatalf("mode %s triggered analyze", mode)
			}
		})
	}
}

func TestRunSourcesPerSourceDurationAndScan(t *testing.T) {
	cfg := sourceTestConfig()
	cfg.Clip.Cropping.Mode = "shuffle"
	cfg.Clip.ShuffleAlignShot = true
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 2
	st := newFakeSourceStore(2, nil, nil)
	ops := newFakeSourceOps()
	ops.probeDur["a.mp4"] = 400
	ops.probeDur["b.mp4"] = 800
	ops.analysisByMap["a.mp4"] = &master.Analysis{
		Shots: []dedup.ShotBoundary{{T: 11}},
		Bads:  []dedup.BadInterval{{Start: 1, End: 2, Dur: 1, Kind: "freeze"}},
	}
	ops.analysisByMap["b.mp4"] = &master.Analysis{
		Shots: []dedup.ShotBoundary{{T: 22}},
		Bads:  []dedup.BadInterval{{Start: 3, End: 4, Dur: 1, Kind: "freeze"}},
	}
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
	if len(r1.shots) != 1 || r1.shots[0].T != 11 {
		t.Fatalf("seq1 shots=%v", r1.shots)
	}
	if len(r2.shots) != 1 || r2.shots[0].T != 22 {
		t.Fatalf("seq2 shots=%v", r2.shots)
	}
	if len(r1.bads) != 1 || r1.bads[0].Start != 1 {
		t.Fatalf("seq1 bads=%v", r1.bads)
	}
	if len(r2.bads) != 1 || r2.bads[0].Start != 3 {
		t.Fatalf("seq2 bads=%v", r2.bads)
	}
	c1, _ := ops.composeCall(1)
	c2, _ := ops.composeCall(2)
	if c1.masterPath != "a.mp4" || c2.masterPath != "b.mp4" {
		t.Fatalf("compose paths: %q %q", c1.masterPath, c2.masterPath)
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

func TestRunSourcesValidateOutputFailureRemovesFile(t *testing.T) {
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
	if _, err := os.Stat(outFile); !os.IsNotExist(err) {
		t.Fatalf("invalid output not removed: %v", err)
	}
	if len(st.doneSeqs) != 0 {
		t.Fatalf("marked done despite invalid output: %v", st.doneSeqs)
	}
}
