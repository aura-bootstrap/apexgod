package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
)

const planStreamTestIdentity = "whisper-local:plan-stream-test"

var errFakeQueueClosed = errors.New("output queue is closed")
var errFakeExportFailed = errors.New("export failed for this version")

// ---------------------------------------------------------------------------
// Fakes
// ---------------------------------------------------------------------------

type fakePlanMedia struct {
	duration     float64
	catalogPath  string
	mu           sync.Mutex
	probes       int
	violations   int
	onFirstProbe func()
}

func (f *fakePlanMedia) Duration(context.Context, string) (float64, error) {
	f.mu.Lock()
	f.probes++
	first := f.probes == 1
	hook := f.onFirstProbe
	f.mu.Unlock()
	f.checkCatalog()
	if first && hook != nil {
		hook()
	}
	return f.duration, nil
}

func (f *fakePlanMedia) checkCatalog() {
	if f.catalogPath == "" {
		return
	}
	if _, err := os.Lstat(f.catalogPath); err != nil {
		f.mu.Lock()
		f.violations++
		f.mu.Unlock()
	}
}

func (f *fakePlanMedia) SceneBoundaries(context.Context, string, float64) ([]float64, error) {
	return nil, errors.New("scene detection must not be called in streaming")
}

func (f *fakePlanMedia) ContactSheet(context.Context, media.SheetRequest) error {
	return errors.New("contact sheet must not be called in streaming")
}

func (f *fakePlanMedia) ExportClip(context.Context, media.ExportRequest) error { return nil }

func (f *fakePlanMedia) probeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probes
}

func (f *fakePlanMedia) violationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.violations
}

type fakePlanAudioPreparer struct {
	mu    sync.Mutex
	calls int
}

func (f *fakePlanAudioPreparer) Prepare(_ context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return audio.PreparedAudio{
		SourceVideoPath: request.SourceVideoPath,
		WAVPath:         audio.AnalysisWAVPath(request.TaskTempDir, request.EpisodeNumber),
		EpisodeNumber:   request.EpisodeNumber, DurationSec: request.MediaDurationSec,
		MediaDurationSec: request.MediaDurationSec,
		SampleCount:      int64(request.MediaDurationSec * audio.AnalysisSampleRate),
		Format:           request.Format,
		ContentSHA256:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}, nil
}

func (f *fakePlanAudioPreparer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakePlanAnalyzer struct {
	mu           sync.Mutex
	calls        int
	analysisByEp map[int]audio.AudioAnalysis
	errByEp      map[int]error
}

func (f *fakePlanAnalyzer) Analyze(ctx context.Context, prepared audio.PreparedAudio) (audio.AudioAnalysis, error) {
	return f.AnalyzeWithOptions(ctx, prepared, audio.DefaultAnalysisOptions())
}

func (f *fakePlanAnalyzer) AnalyzeWithOptions(_ context.Context, prepared audio.PreparedAudio, _ audio.AnalysisOptions) (audio.AudioAnalysis, error) {
	f.mu.Lock()
	f.calls++
	err := f.errByEp[prepared.EpisodeNumber]
	f.mu.Unlock()
	if err != nil {
		return audio.AudioAnalysis{}, err
	}
	return f.analysisByEp[prepared.EpisodeNumber], nil
}

func (f *fakePlanAnalyzer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakePlanScorer struct {
	catalogPath string
	mu          sync.Mutex
	requests    []scoring.CandidateInput
	violations  int
	failByID    map[int]error
	firstOnce   sync.Once
}

func (f *fakePlanScorer) ScoreEvents(_ context.Context, request scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	if err := request.ValidateAnalysisInput(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.requests = append(f.requests, request)
	first := len(f.requests) == 1
	f.mu.Unlock()
	if first {
		f.checkCatalog()
	}
	if err := f.failByID[request.CandidateIndex]; err != nil {
		return nil, err
	}
	if len(request.EligibleUnits) == 0 {
		return nil, errors.New("text scorer must not be called for visual-only candidates")
	}
	startID := request.EligibleUnits[0].ID
	endID := request.EligibleUnits[len(request.EligibleUnits)-1].ID
	return []*scoring.RawEvent{{
		HighlightScore: 0.95, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		HookScore: 0.9, CompletenessScore: 0.9, StartUnitID: &startID, EndUnitID: &endID,
		Title: "音频文本高光", Reason: "台词和音频证据完整", Tags: []string{"剧情"}, IncludeInCompilation: true,
	}}, nil
}

func (f *fakePlanScorer) checkCatalog() {
	if f.catalogPath == "" {
		return
	}
	if _, err := os.Lstat(f.catalogPath); err != nil {
		f.mu.Lock()
		f.violations++
		f.mu.Unlock()
	}
}

func (f *fakePlanScorer) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakePlanScorer) orderedRequests() []scoring.CandidateInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	requests := append([]scoring.CandidateInput(nil), f.requests...)
	sort.SliceStable(requests, func(i, j int) bool { return requests[i].CandidateIndex < requests[j].CandidateIndex })
	return requests
}

func (f *fakePlanScorer) violationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.violations
}

type fakePlanStreamingTranscriber struct {
	identity     string
	catalogPath  string
	commitsByEp  map[int][]transcript.StreamCommit
	startErrByEp map[int]error
	onEmit       func(episodeNumber, commitIndex int)
	mu           sync.Mutex
	emitted      int
	calls        []int
	violations   int
	firstOnce    sync.Once
}

func (f *fakePlanStreamingTranscriber) Identity() string { return f.identity }

func (f *fakePlanStreamingTranscriber) TranscribeStream(ctx context.Context, ep domain.Episode, _ audio.PreparedAudio, options transcript.StreamOptions, emit func(transcript.StreamCommit) error) error {
	f.mu.Lock()
	f.calls = append(f.calls, ep.EpisodeNumber)
	startErr := f.startErrByEp[ep.EpisodeNumber]
	commits := f.commitsByEp[ep.EpisodeNumber]
	f.mu.Unlock()
	f.firstOnce.Do(func() { f.checkCatalog() })
	if startErr != nil {
		return startErr
	}
	if err := options.Validate(); err != nil {
		return err
	}
	for index, commit := range commits {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(commit); err != nil {
			return err
		}
		f.mu.Lock()
		f.emitted++
		hook := f.onEmit
		f.mu.Unlock()
		if hook != nil {
			hook(ep.EpisodeNumber, index)
		}
	}
	return ctx.Err()
}

func (f *fakePlanStreamingTranscriber) checkCatalog() {
	if f.catalogPath == "" {
		return
	}
	if _, err := os.Lstat(f.catalogPath); err != nil {
		f.mu.Lock()
		f.violations++
		f.mu.Unlock()
	}
}

func (f *fakePlanStreamingTranscriber) emittedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.emitted
}

func (f *fakePlanStreamingTranscriber) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakePlanStreamingTranscriber) violationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.violations
}

// ---------------------------------------------------------------------------
// Output queue fake
// ---------------------------------------------------------------------------

type fakeOutputQueueConfig struct {
	submitErrBySeq map[int]error
	exportErrBySeq map[int]error
	closeGate      chan struct{}
	closeErr       error
	onFirstSubmit  func(catalog.Selected)
}

type fakeOutputQueue struct {
	manifest       *finalize.StreamManifest
	submitErrBySeq map[int]error
	exportErrBySeq map[int]error
	closeGate      chan struct{}
	closeErr       error
	onFirstSubmit  func(catalog.Selected)

	mu              sync.Mutex
	submitted       []catalog.Selected
	plannedAtSubmit []int
	closed          bool
	closeCalls      int
	exportSucceeded []int
}

func (q *fakeOutputQueue) Submit(ctx context.Context, selected catalog.Selected) error {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return errFakeQueueClosed
	}
	planned := q.manifest.PlannedTotal()
	q.submitted = append(q.submitted, selected)
	q.plannedAtSubmit = append(q.plannedAtSubmit, planned)
	hook := q.onFirstSubmit
	err := q.submitErrBySeq[selected.Seq]
	isFirst := len(q.submitted) == 1
	q.mu.Unlock()
	if isFirst && hook != nil {
		hook(selected)
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}

func (q *fakeOutputQueue) CloseAndWait(ctx context.Context) error {
	if q.closeGate != nil {
		<-q.closeGate
	}
	q.mu.Lock()
	q.closeCalls++
	q.closed = true
	pending := append([]catalog.Selected(nil), q.submitted...)
	exportErrBySeq := q.exportErrBySeq
	closeErr := q.closeErr
	q.mu.Unlock()
	var errs []error
	for _, item := range pending {
		if err := exportErrBySeq[item.Seq]; err != nil {
			errs = append(errs, fmt.Errorf("export seq %d: %w", item.Seq, err))
			continue
		}
		q.mu.Lock()
		q.exportSucceeded = append(q.exportSucceeded, item.Seq)
		q.mu.Unlock()
	}
	if closeErr != nil {
		errs = append(errs, closeErr)
	}
	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (q *fakeOutputQueue) submittedItems() []catalog.Selected {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]catalog.Selected{}, q.submitted...)
}

func (q *fakeOutputQueue) plannedTotals() []int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]int{}, q.plannedAtSubmit...)
}

func (q *fakeOutputQueue) closeCallCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.closeCalls
}

func (q *fakeOutputQueue) succeededExports() []int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]int{}, q.exportSucceeded...)
}

// ---------------------------------------------------------------------------
// Fixture helpers
// ---------------------------------------------------------------------------

func planAudioTextProbability(value float64) *float64 { return &value }

func planAudioTextTranscript(starts ...float64) domain.Transcript {
	items := make([]domain.TranscriptItem, len(starts))
	for index, start := range starts {
		text := fmt.Sprintf("第%d句。", index+1)
		items[index] = domain.TranscriptItem{
			StartSec: start, EndSec: start + 10, Text: text,
			Words: []domain.TranscriptWord{{StartSec: start, EndSec: start + 10, Text: text, Probability: planAudioTextProbability(0.99)}},
		}
	}
	return domain.Transcript{Source: "whisper-cli:test", Items: items}
}

func planAudioTextAnalysis(ep int, duration float64, tr domain.Transcript) audio.AudioAnalysis {
	speech := make([]domain.AudioInterval, 0, len(tr.Items))
	silence := make([]domain.AudioInterval, 0, len(tr.Items)+1)
	pauses := make([]domain.AudioInterval, 0, len(tr.Items))
	cursor := 0.0
	for _, item := range tr.Items {
		speech = append(speech, domain.AudioInterval{StartSec: item.StartSec, EndSec: item.EndSec})
		if item.StartSec > cursor {
			interval := domain.AudioInterval{StartSec: cursor, EndSec: item.StartSec}
			silence = append(silence, interval)
			if cursor > 0 {
				pauses = append(pauses, interval)
			}
		}
		cursor = item.EndSec
	}
	if duration > cursor {
		silence = append(silence, domain.AudioInterval{StartSec: cursor, EndSec: duration})
	}
	frames := make([]audio.PCMFrame, 0, int(duration*2))
	for start := 0.0; start < duration; start += 0.5 {
		end := math.Min(duration, start+0.5)
		frames = append(frames, audio.PCMFrame{
			StartSec: start, EndSec: end, RMS: 0.1, DBFS: -20, PeakDBFS: -14,
			ZeroCrossingRate: 0.1, Speech: true, PitchValid: true, PitchHz: 180, PitchConfidence: 0.9,
		})
	}
	return audio.AudioAnalysis{
		EpisodeNumber: ep, DurationSec: duration, VAD: domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Coverage: audio.AnalysisCoverage{StartSec: 0, EndSec: duration, Complete: true},
		Speech:   speech, Silence: silence, Pauses: pauses, Overlaps: []domain.OverlapInterval{},
		SoundEvents: []domain.SoundEvent{}, Frames: frames,
	}
}

func planFixtureCommits(episodeNumber int, duration float64, fixture domain.Transcript) []transcript.StreamCommit {
	commits := make([]transcript.StreamCommit, 0, len(fixture.Items)+1)
	for index, item := range fixture.Items {
		commits = append(commits, transcript.StreamCommit{
			EpisodeNumber: episodeNumber, Revision: uint64(index + 1),
			CommittedThroughSec: math.Min(duration, item.EndSec+30),
			Items:               []domain.TranscriptItem{item},
		})
	}
	commits = append(commits, transcript.StreamCommit{
		EpisodeNumber: episodeNumber, Revision: uint64(len(fixture.Items) + 1),
		CommittedThroughSec: duration, Final: true,
	})
	return commits
}

func planAudioTextOptions(workers int) pipeline.Options {
	analysisOptions := analysis.DefaultOptions()
	analysisOptions.CandidateMinSec = 10
	analysisOptions.CandidateTargetSec = 10
	analysisOptions.CandidateMaxSec = 10
	analysisOptions.LongShotStepSec = 10
	analysisOptions.MinCandidateStartGapSec = 10
	analysisOptions.MaxContextExpansionSec = 30
	analysisOptions.MaxLeadSec = 0
	analysisOptions.MaxTrailSec = 0
	return pipeline.Options{
		CandidateWorkers:     workers,
		Analysis:             analysisOptions,
		MinHighlightScore:    0.5,
		MinCompletenessScore: 0.5,
	}
}

// ---------------------------------------------------------------------------
// Harness
// ---------------------------------------------------------------------------

type streamPlanHarnessConfig struct {
	episodes int
	target   int
	workers  int
	duration float64
	starts   []float64
	taskID   string
}

type streamPlanHarness struct {
	t                *testing.T
	root             string
	workDir          string
	outputDir        string
	taskID           string
	catalogPath      string
	execution        catalog.Execution
	fingerprint      string
	episodes         []domain.Episode
	target           int
	options          pipeline.Options
	scorer           *fakePlanScorer
	media            *fakePlanMedia
	preparer         *fakePlanAudioPreparer
	analyzer         *fakePlanAnalyzer
	transcriber      *fakePlanStreamingTranscriber
	queueConfig      fakeOutputQueueConfig
	hasOutput        bool
	hasOutputFn      func(context.Context) (bool, error)
	recoverStreaming func(context.Context) error

	mu     sync.Mutex
	queue  *fakeOutputQueue
	stages []pipeline.Stage
}

func newStreamPlanHarness(t *testing.T, config streamPlanHarnessConfig) *streamPlanHarness {
	t.Helper()
	return newStreamPlanHarnessOnDirs(t, config, t.TempDir(), t.TempDir(), t.TempDir())
}

func newStreamPlanHarnessOnDirs(t *testing.T, config streamPlanHarnessConfig, root, workDir, outputDir string) *streamPlanHarness {
	t.Helper()
	if config.episodes < 1 {
		config.episodes = 1
	}
	if config.workers < 1 {
		config.workers = 1
	}
	if config.duration == 0 {
		config.duration = 150
	}
	if config.starts == nil {
		config.starts = []float64{5, 45, 85, 125}
	}
	if config.taskID == "" {
		config.taskID = "plan-stream-task"
	}
	h := &streamPlanHarness{
		t: t, root: root, workDir: workDir, outputDir: outputDir,
		taskID: config.taskID, target: config.target,
	}
	h.catalogPath = filepath.Join(workDir, "highlight_stream_catalog.json")
	transcriptFixture := planAudioTextTranscript(config.starts...)
	h.episodes = make([]domain.Episode, 0, config.episodes)
	analysisByEp := map[int]audio.AudioAnalysis{}
	commitsByEp := map[int][]transcript.StreamCommit{}
	for number := 1; number <= config.episodes; number++ {
		source := filepath.Join(root, fmt.Sprintf("E%03d.mp4", number))
		if _, err := os.Lstat(source); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if writeErr := os.WriteFile(source, []byte("stream-source"), 0o600); writeErr != nil {
				t.Fatal(writeErr)
			}
		}
		h.episodes = append(h.episodes, domain.Episode{EpisodeNumber: number, VideoPath: source})
		analysisByEp[number] = planAudioTextAnalysis(number, config.duration, transcriptFixture)
		commitsByEp[number] = planFixtureCommits(number, config.duration, transcriptFixture)
	}
	fp, err := episode.Fingerprint(h.episodes)
	if err != nil {
		t.Fatal(err)
	}
	h.fingerprint = fp
	h.analyzer = &fakePlanAnalyzer{analysisByEp: analysisByEp}
	h.transcriber = &fakePlanStreamingTranscriber{
		identity: planStreamTestIdentity, commitsByEp: commitsByEp, catalogPath: h.catalogPath,
	}
	h.scorer = &fakePlanScorer{catalogPath: h.catalogPath}
	h.media = &fakePlanMedia{duration: config.duration, catalogPath: h.catalogPath}
	h.preparer = &fakePlanAudioPreparer{}
	h.execution = centerExecutionFixture(domain.AnalysisChainAudioTextStreamV1)
	h.options = planAudioTextOptions(config.workers)
	return h
}

func (h *streamPlanHarness) dependencies() pipeline.Dependencies {
	return pipeline.Dependencies{
		Scorer: h.scorer, Media: h.media, AudioPreparer: h.preparer, AudioAnalyzer: h.analyzer,
		StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber { return h.transcriber },
		RecoverStreaming:            h.recoverStreaming,
		StageProgress:               h.recordStage,
	}
}

func (h *streamPlanHarness) newQueue(manifest *finalize.StreamManifest) StreamOutputQueue {
	q := &fakeOutputQueue{
		manifest:       manifest,
		submitErrBySeq: h.queueConfig.submitErrBySeq,
		exportErrBySeq: h.queueConfig.exportErrBySeq,
		closeGate:      h.queueConfig.closeGate,
		closeErr:       h.queueConfig.closeErr,
		onFirstSubmit:  h.queueConfig.onFirstSubmit,
	}
	h.mu.Lock()
	h.queue = q
	h.mu.Unlock()
	return q
}

func (h *streamPlanHarness) request() StreamRequest {
	req := StreamRequest{
		TaskID: h.taskID, WorkDir: h.workDir, SourceFolder: h.root, OutputFolder: h.outputDir,
		Target: h.target, Execution: h.execution, Episodes: h.episodes, Options: h.options,
		Dependencies: h.dependencies(), NewOutputQueue: h.newQueue,
	}
	if h.hasOutputFn != nil {
		req.HasOutputState = h.hasOutputFn
	} else if h.hasOutput {
		req.HasOutputState = func(context.Context) (bool, error) { return true, nil }
	}
	return req
}

func (h *streamPlanHarness) run(ctx context.Context) (StreamResult, error) {
	return RunStreaming(ctx, h.request())
}

func (h *streamPlanHarness) recordStage(stage pipeline.Stage, _ string, _ int) {
	h.mu.Lock()
	h.stages = append(h.stages, stage)
	h.mu.Unlock()
}

func (h *streamPlanHarness) recordedStages() []pipeline.Stage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]pipeline.Stage{}, h.stages...)
}

func (h *streamPlanHarness) currentQueue() *fakeOutputQueue {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.queue
}

func (h *streamPlanHarness) store() *catalog.StreamStore {
	return catalog.NewStreamStore(h.workDir)
}

func assertNoPlanStreamGoroutineLeak(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseline {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: baseline=%d current=%d", baseline, runtime.NumGoroutine())
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestRunStreamingRegisterStrictlyPrecedesSubmitPerSeq(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 2})
	result, err := h.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	q := h.currentQueue()
	if q == nil {
		t.Fatal("queue was never created")
	}
	submitted := q.submittedItems()
	planned := q.plannedTotals()
	if len(submitted) != 4 {
		t.Fatalf("submitted count = %d, want 4", len(submitted))
	}
	for i, item := range submitted {
		if planned[i] < item.Seq {
			t.Fatalf("Submit(seq=%d) called when PlannedTotal=%d — Register did not precede Submit", item.Seq, planned[i])
		}
	}
	if result.SelectedCount != 4 || result.PlannedTotal != 4 {
		t.Fatalf("result mismatch: selected=%d planned=%d", result.SelectedCount, result.PlannedTotal)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingCatalogAppendFailureProducesNoOutput(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	h.media.onFirstProbe = func() {
		if writeErr := os.WriteFile(h.catalogPath, []byte("{corrupt"), 0o600); writeErr != nil {
			h.t.Fatal(writeErr)
		}
	}
	_, err := h.run(context.Background())
	if err == nil {
		t.Fatal("expected error from corrupted catalog")
	}
	q := h.currentQueue()
	if q != nil && len(q.submittedItems()) != 0 {
		t.Fatalf("output was produced despite catalog append failure: %d submissions", len(q.submittedItems()))
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingCompletesOnlyAfterCloseAndWait(t *testing.T) {
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	gate := make(chan struct{})
	h.queueConfig.closeGate = gate
	done := make(chan error, 1)
	go func() {
		_, err := h.run(context.Background())
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("RunStreaming returned before CloseAndWait gate was released: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	q := h.currentQueue()
	if q == nil {
		t.Fatal("queue was never created")
	}
	if q.closeCallCount() != 0 {
		t.Fatalf("CloseAndWait already completed while gate is blocked: calls=%d", q.closeCallCount())
	}
	close(gate)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunStreaming never returned after CloseAndWait gate was released")
	}
	if q.closeCallCount() != 1 {
		t.Fatalf("CloseAndWait call count = %d, want 1", q.closeCallCount())
	}
}

func TestRunStreamingCreatesCatalogBeforeMediaOrModel(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 2})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := h.media.violationCount(); v != 0 {
		t.Fatalf("Media.Duration called before catalog existed: %d violations", v)
	}
	if v := h.scorer.violationCount(); v != 0 {
		t.Fatalf("Scorer called before catalog existed: %d violations", v)
	}
	if v := h.transcriber.violationCount(); v != 0 {
		t.Fatalf("Transcriber called before catalog existed: %d violations", v)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingChecksOutputBeforeQueueSideEffects(t *testing.T) {
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, target: 1, workers: 1})
	request := h.request()
	marker := filepath.Join(h.workDir, "store")
	request.HasOutputState = func(context.Context) (bool, error) {
		_, err := os.Lstat(marker)
		return err == nil, nil
	}
	request.NewOutputQueue = func(manifest *finalize.StreamManifest) StreamOutputQueue {
		if err := os.Mkdir(marker, 0700); err != nil {
			t.Fatal(err)
		}
		return h.newQueue(manifest)
	}
	result, err := RunStreaming(context.Background(), request)
	if err != nil || result.SelectedCount != 1 {
		t.Fatalf("fresh task rejected queue-owned state: selected=%d err=%v", result.SelectedCount, err)
	}
}

func TestRunStreamingRejectsOrphanBeforeQueueCreation(t *testing.T) {
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	h.hasOutput = true
	if _, err := h.run(context.Background()); err == nil {
		t.Fatal("orphan output accepted")
	}
	if h.currentQueue() != nil {
		t.Fatal("queue created before orphan output rejection")
	}
}

func TestRunStreamingRejectsOrphanedOutput(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	h.hasOutput = true
	_, err := h.run(context.Background())
	if err == nil {
		t.Fatal("expected error for orphaned output state")
	}
	if !strings.Contains(err.Error(), "output state exists without a selection catalog") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Lstat(h.catalogPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("catalog was created despite orphaned output rejection")
	}
	if h.media.probeCount() != 0 || h.transcriber.callCount() != 0 {
		t.Fatal("analysis started despite orphaned output rejection")
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingResumeTargetReachedRestoresOnlyOutputs(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h1 := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 2, target: 1, workers: 1})
	result1, err := h1.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result1.AnalysisState.State != catalog.StreamStateTargetReached {
		t.Fatalf("first run state = %s, want target_reached", result1.AnalysisState.State)
	}
	if !result1.Resumed {
		// first run is not a resume
	} else {
		t.Fatal("first run should not be a resume")
	}
	firstSelected := result1.Catalog.Selected

	h2 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 2, target: 1, workers: 1}, h1.root, h1.workDir, h1.outputDir)
	result2, err := h2.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result2.Resumed {
		t.Fatal("second run should be a resume")
	}
	if h2.media.probeCount() != 0 || h2.transcriber.callCount() != 0 || h2.scorer.requestCount() != 0 {
		t.Fatalf("resume ran analysis: media=%d transcriber=%d scorer=%d",
			h2.media.probeCount(), h2.transcriber.callCount(), h2.scorer.requestCount())
	}
	q2 := h2.currentQueue()
	if q2 == nil {
		t.Fatal("resume queue was never created")
	}
	restored := q2.submittedItems()
	if len(restored) != len(firstSelected) {
		t.Fatalf("restored %d items, catalog has %d", len(restored), len(firstSelected))
	}
	for i, item := range restored {
		if item.Seq != firstSelected[i].Seq || item.HighlightID != firstSelected[i].HighlightID {
			t.Fatalf("restored item %d mismatch: got seq=%d id=%s, want seq=%d id=%s",
				i, item.Seq, item.HighlightID, firstSelected[i].Seq, firstSelected[i].HighlightID)
		}
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingResumeExhaustedKeepsRealShortfall(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h1 := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, target: 6, workers: 1})
	result1, err := h1.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result1.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("first run state = %s, want exhausted", result1.AnalysisState.State)
	}
	if result1.Summary.TargetShortfall != 2 {
		t.Fatalf("first run shortfall = %d, want 2", result1.Summary.TargetShortfall)
	}

	h2 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 1, target: 6, workers: 1}, h1.root, h1.workDir, h1.outputDir)
	result2, err := h2.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result2.Resumed {
		t.Fatal("second run should be a resume")
	}
	if result2.Summary.TargetShortfall != 2 {
		t.Fatalf("resumed shortfall = %d, want 2 (real shortfall must be preserved)", result2.Summary.TargetShortfall)
	}
	if h2.media.probeCount() != 0 {
		t.Fatal("resume ran analysis")
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingResumeRunningCountsExistingSelections(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, target: 2, workers: 1})
	store := h.store()
	if _, err := store.Create(h.taskID, h.fingerprint, h.execution); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendSelected(catalog.Selected{
		EpisodeNumber: 1, SourcePath: h.episodes[0].VideoPath,
		StartSec: 200, EndSec: 210, Title: "预置高光", Score: 0.9,
		Reason: "手动预置", Tags: []string{"测试"},
	}); err != nil {
		t.Fatal(err)
	}
	result, err := h.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.AnalysisState.State != catalog.StreamStateTargetReached {
		t.Fatalf("state = %s, want target_reached", result.AnalysisState.State)
	}
	if result.SelectedCount != 2 {
		t.Fatalf("SelectedCount = %d, want 2 (1 existing + 1 new)", result.SelectedCount)
	}
	q := h.currentQueue()
	if q == nil {
		t.Fatal("queue was never created")
	}
	submitted := q.submittedItems()
	if len(submitted) != 2 {
		t.Fatalf("queue received %d submissions, want 2 (replayed existing + new selection)", len(submitted))
	}
	if submitted[0].Seq != 1 || submitted[1].Seq != 2 {
		t.Fatalf("submission seqs = %d, %d, want 1, 2", submitted[0].Seq, submitted[1].Seq)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingCapacityFailurePersistsCodeAndResumesSelections(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h1 := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, target: 2, workers: 1})
	store := h1.store()
	if _, err := store.Create(h1.taskID, h1.fingerprint, h1.execution); err != nil {
		t.Fatal(err)
	}
	first, err := store.AppendSelected(catalog.Selected{
		EpisodeNumber: 1, SourcePath: h1.episodes[0].VideoPath,
		StartSec: 200, EndSec: 210, Title: "既有高光", Score: 0.9,
		Reason: "续跑前已持久化", Tags: []string{"测试"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h1.transcriber.startErrByEp = map[int]error{
		1: transcript.NewStreamFailure("center_spool_full", errors.New("private response")),
	}
	failed, err := h1.run(context.Background())
	if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) || failed.AnalysisState.State != catalog.StreamStateFailed || failed.AnalysisState.StopReason != "center_spool_full" {
		t.Fatalf("failed result=%+v err=%v", failed.AnalysisState, err)
	}
	if failed.Summary.AnalysisStopReason != "center_spool_full" {
		t.Fatalf("summary stop reason = %q", failed.Summary.AnalysisStopReason)
	}

	h2 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 1, target: 2, workers: 1}, h1.root, h1.workDir, h1.outputDir)
	resumed, err := h2.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resumed.AnalysisState.State != catalog.StreamStateTargetReached || resumed.SelectedCount != 2 || len(resumed.Catalog.Selected) != 2 {
		t.Fatalf("resume result=%+v selected=%d", resumed.AnalysisState, resumed.SelectedCount)
	}
	if !reflect.DeepEqual(resumed.Catalog.Selected[0], first) {
		t.Fatalf("existing selection changed: before=%+v after=%+v", first, resumed.Catalog.Selected[0])
	}
	submitted := h2.currentQueue().submittedItems()
	if len(submitted) != 2 || submitted[0].Seq != 1 || submitted[1].Seq != 2 {
		t.Fatalf("submissions = %+v, want surviving seq 1 replayed then new seq 2", submitted)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingPermanentFailuresStillFailClosed(t *testing.T) {
	for _, reason := range []string{"streaming_backend_unavailable", "center_model_incompatible", "analysis_error"} {
		t.Run(reason, func(t *testing.T) {
			baseline := runtime.NumGoroutine()
			h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
			store := h.store()
			if _, err := store.Create(h.taskID, h.fingerprint, h.execution); err != nil {
				t.Fatal(err)
			}
			state := catalog.StreamAnalysisState{State: catalog.StreamStateFailed, StopReason: reason}
			if err := store.UpdateAnalysis(state, domain.AnalysisSummary{}); err != nil {
				t.Fatal(err)
			}
			before, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.run(context.Background())
			if !errors.Is(err, catalog.ErrInvalid) {
				t.Fatalf("permanent failure resumed: %v", err)
			}
			after, loadErr := store.Load()
			if loadErr != nil || !reflect.DeepEqual(after, before) {
				t.Fatalf("rejected catalog changed: before=%+v after=%+v err=%v", before, after, loadErr)
			}
			if h.media.probeCount() != 0 || h.transcriber.callCount() != 0 || h.scorer.requestCount() != 0 {
				t.Fatalf("permanent failure ran analysis: media=%d transcriber=%d scorer=%d", h.media.probeCount(), h.transcriber.callCount(), h.scorer.requestCount())
			}
			assertNoPlanStreamGoroutineLeak(t, baseline)
		})
	}
}

func TestRunStreamingResumeIdentityMismatchFailsClosed(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h1 := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	if _, err := h1.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	h2 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 1, workers: 1, taskID: "different-task"}, h1.root, h1.workDir, h1.outputDir)
	_, err := h2.run(context.Background())
	if err == nil {
		t.Fatal("expected error for identity mismatch")
	}
	if !errors.Is(err, catalog.ErrInvalid) {
		t.Fatalf("error should wrap catalog.ErrInvalid: %v", err)
	}
	if h2.media.probeCount() != 0 || h2.transcriber.callCount() != 0 {
		t.Fatal("analysis started despite identity mismatch")
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingSubmitAfterQueueClosedSurfacesQueueErrorNotCancel(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.queueConfig.submitErrBySeq = map[int]error{1: errFakeQueueClosed}
	h.queueConfig.onFirstSubmit = func(catalog.Selected) { cancel() }
	_, err := h.run(ctx)
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, errFakeQueueClosed) {
		t.Fatalf("queue closed error was masked: %v", err)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingSingleCandidateFailureContinuesSearch(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 2})
	h.scorer.failByID = map[int]error{1: scoring.NewStableError(scoring.ErrorKindUnauthorized, "sensitive provider detail")}
	result, err := h.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("state = %s, want exhausted", result.AnalysisState.State)
	}
	if result.SelectedCount != 3 {
		t.Fatalf("SelectedCount = %d, want 3 (4 candidates minus 1 failure)", result.SelectedCount)
	}
	if result.Summary.CandidateFailures["ai_error"] != 1 {
		t.Fatalf("CandidateFailures[ai_error] = %d, want 1", result.Summary.CandidateFailures["ai_error"])
	}
	for _, w := range result.Warnings {
		if strings.Contains(w, "sensitive") {
			t.Fatalf("provider detail leaked into warnings: %v", result.Warnings)
		}
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingSingleEpisodeASRFailureIsolates(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 2, workers: 1})
	h.transcriber.startErrByEp = map[int]error{
		1: errors.New("whisper stderr sk-test-secret 台词正文 C:\\private\\episode.wav"),
	}
	result, err := h.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("state = %s, want exhausted", result.AnalysisState.State)
	}
	if len(result.EpisodeErrors) != 1 {
		t.Fatalf("EpisodeErrors count = %d, want 1", len(result.EpisodeErrors))
	}
	if !strings.Contains(result.EpisodeErrors[0], scoring.CodeTranscriptFailed) {
		t.Fatalf("episode error lost stable classification: %v", result.EpisodeErrors)
	}
	for _, forbidden := range []string{"sk-test-secret", "台词正文", "private", "whisper stderr"} {
		if strings.Contains(result.EpisodeErrors[0], forbidden) {
			t.Fatalf("episode error leaked %q: %v", forbidden, result.EpisodeErrors)
		}
	}
	for _, item := range result.Catalog.Selected {
		if item.EpisodeNumber != 2 {
			t.Fatalf("failed episode produced output: %+v", item)
		}
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingSingleOutputFailureKeepsOtherVersions(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 1})
	h.queueConfig.exportErrBySeq = map[int]error{2: errFakeExportFailed}
	result, err := h.run(context.Background())
	if err == nil {
		t.Fatal("expected error from single export failure")
	}
	if !errors.Is(err, errFakeExportFailed) {
		t.Fatalf("export error not surfaced: %v", err)
	}
	if result.SelectedCount != 4 {
		t.Fatalf("SelectedCount = %d, want 4 (analysis completed despite export failure)", result.SelectedCount)
	}
	if result.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("state = %s, want exhausted", result.AnalysisState.State)
	}
	q := h.currentQueue()
	if q == nil {
		t.Fatal("queue was never created")
	}
	succeeded := q.succeededExports()
	if len(succeeded) != 3 {
		t.Fatalf("succeeded exports = %v, want 3 items (seqs 1,3,4)", succeeded)
	}
	for _, seq := range succeeded {
		if seq == 2 {
			t.Fatal("seq 2 should have failed export")
		}
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingAllEpisodesFailedSetsPreparationFailure(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 2, workers: 1})
	h.transcriber.startErrByEp = map[int]error{
		1: errors.New("transcription failed ep1"),
		2: errors.New("transcription failed ep2"),
	}
	result, err := h.run(context.Background())
	if !errors.Is(err, ErrPreparationFailed) {
		t.Fatalf("expected ErrPreparationFailed, got: %v", err)
	}
	if result.Summary.PreparationFailure != "all_episodes_failed" {
		t.Fatalf("PreparationFailure = %q, want all_episodes_failed", result.Summary.PreparationFailure)
	}
	if result.Summary.ZeroOutput {
		t.Fatal("ZeroOutput should be false when PreparationFailure is all_episodes_failed")
	}
	if result.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("state = %s, want exhausted", result.AnalysisState.State)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingExhaustedRecordsRealTargetShortfall(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, target: 6, workers: 1})
	result, err := h.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("state = %s, want exhausted", result.AnalysisState.State)
	}
	if result.Summary.TargetShortfall != 2 {
		t.Fatalf("TargetShortfall = %d, want 2", result.Summary.TargetShortfall)
	}
	if result.SelectedCount != 4 {
		t.Fatalf("SelectedCount = %d, want 4", result.SelectedCount)
	}
	found := false
	for _, w := range result.Warnings {
		if strings.Contains(w, "缺少 2 个") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("shortfall warning not found in: %v", result.Warnings)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingUnprocessedEpisodesNotFakedAsSuccess(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 3, workers: 1})
	h.transcriber.startErrByEp = map[int]error{
		1: fmt.Errorf("%w: sidecar 未命中", transcript.ErrStreamingBackendUnavailable),
	}
	result, err := h.run(context.Background())
	if err == nil {
		t.Fatal("expected error for backend unavailable")
	}
	if !errors.Is(err, ErrPreparationFailed) && result.AnalysisState.State != catalog.StreamStateFailed {
		t.Fatalf("expected Failed state or ErrPreparationFailed: state=%s err=%v", result.AnalysisState.State, err)
	}
	if result.Summary.UnprocessedEpisodes != 3 {
		t.Fatalf("UnprocessedEpisodes = %d, want 3", result.Summary.UnprocessedEpisodes)
	}
	if result.Summary.ProcessedEpisodes != 0 {
		t.Fatalf("ProcessedEpisodes = %d, want 0", result.Summary.ProcessedEpisodes)
	}
	if result.AnalysisState.State == catalog.StreamStateExhausted || result.AnalysisState.State == catalog.StreamStateTargetReached {
		t.Fatalf("unprocessed episodes were faked as success: state=%s", result.AnalysisState.State)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingConsecutiveNativeFailuresUseExistingFatalProtocol(t *testing.T) {
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 4, workers: 1})
	h.recoverStreaming = func(context.Context) error { return nil }
	h.transcriber.startErrByEp = map[int]error{}
	for _, episodeNumber := range []int{2, 3, 4} {
		h.transcriber.startErrByEp[episodeNumber] = transcript.NewStreamFailure("center_result_invalid/model_load", errors.New("private native detail"))
	}
	result, err := h.run(context.Background())
	if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
		t.Fatalf("fatal backend error missing: %v", err)
	}
	if result.AnalysisState.State != catalog.StreamStateFailed || result.AnalysisState.StopReason != "streaming_backend_unavailable" || result.Summary.AnalysisStopReason != "streaming_backend_unavailable" {
		t.Fatalf("fatal protocol changed: state=%+v summary=%+v", result.AnalysisState, result.Summary)
	}
	if result.Summary.ProcessedEpisodes != 1 || result.Summary.EpisodeFailures != 2 || result.Summary.UnprocessedEpisodes != 1 || result.SelectedCount == 0 {
		t.Fatalf("prior output or episode accounting lost: %+v selected=%d", result.Summary, result.SelectedCount)
	}
	data, readErr := os.ReadFile(filepath.Join(h.workDir, "highlight_stream_diagnostics.json"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	var diagnostics struct {
		StopReason string `json:"stop_reason"`
	}
	if json.Unmarshal(data, &diagnostics) != nil || diagnostics.StopReason != "streaming_backend_unavailable" {
		t.Fatalf("diagnostics stop reason missing: %s", data)
	}
}

func TestRunStreamingSummaryStopReasonAndWhitelistAudit(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 2})
	result, err := h.run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.AnalysisState.StopReason != "exhausted" {
		t.Fatalf("StopReason = %q, want exhausted", result.AnalysisState.StopReason)
	}
	if result.Summary.AnalysisStopReason != "exhausted" {
		t.Fatalf("Summary.AnalysisStopReason = %q, want exhausted", result.Summary.AnalysisStopReason)
	}
	diagPath := filepath.Join(h.workDir, "highlight_stream_diagnostics.json")
	data, readErr := os.ReadFile(diagPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	var raw map[string]json.RawMessage
	if jsonErr := json.Unmarshal(data, &raw); jsonErr != nil {
		t.Fatal(jsonErr)
	}
	whitelist := map[string]bool{
		"analysis_chain": true, "stop_reason": true,
		"finalized_candidates_per_episode": true, "warnings": true,
		"episode_errors": true, "analysis_summary": true,
	}
	for key := range raw {
		if !whitelist[key] {
			t.Fatalf("diagnostics contains non-whitelisted key %q", key)
		}
	}
	for key := range whitelist {
		if _, exists := raw[key]; !exists {
			t.Fatalf("diagnostics missing required key %q", key)
		}
	}
	var stopReason string
	if jsonErr := json.Unmarshal(raw["stop_reason"], &stopReason); jsonErr != nil {
		t.Fatal(jsonErr)
	}
	if stopReason != "exhausted" {
		t.Fatalf("diagnostics stop_reason = %q, want exhausted", stopReason)
	}
	var perEpisode map[string]int
	if jsonErr := json.Unmarshal(raw["finalized_candidates_per_episode"], &perEpisode); jsonErr != nil {
		t.Fatal(jsonErr)
	}
	expectedPerEp := map[string]int{}
	for _, audit := range result.Summary.CandidateAudits {
		key := fmt.Sprintf("E%03d", audit.EpisodeNumber)
		expectedPerEp[key]++
	}
	if len(perEpisode) != len(expectedPerEp) {
		t.Fatalf("per-episode audit count mismatch: got %v, want %v", perEpisode, expectedPerEp)
	}
	for key, want := range expectedPerEp {
		if perEpisode[key] != want {
			t.Fatalf("per-episode audit %s = %d, want %d", key, perEpisode[key], want)
		}
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingOldStageStringsUnchanged(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 1, workers: 2})
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	allowed := map[pipeline.Stage]bool{
		pipeline.StagePrepare: true, pipeline.StageTranscribe: true, pipeline.StageRecall: true,
		pipeline.StageScore: true, pipeline.StageSelect: true, pipeline.StageSourceExport: true,
	}
	seen := map[pipeline.Stage]bool{}
	for _, stage := range h.recordedStages() {
		if !allowed[stage] {
			t.Fatalf("streaming reported an unknown stage %q", stage)
		}
		seen[stage] = true
	}
	for _, required := range []pipeline.Stage{
		pipeline.StagePrepare, pipeline.StageTranscribe, pipeline.StageScore, pipeline.StageSelect,
	} {
		if !seen[required] {
			t.Fatalf("streaming never reported stage %q", required)
		}
	}
	if pipeline.StagePrepare != "highlight_prepare" || pipeline.StageTranscribe != "highlight_transcribe" ||
		pipeline.StageRecall != "highlight_recall" || pipeline.StageScore != "highlight_score" ||
		pipeline.StageSelect != "highlight_select" || pipeline.StageSourceExport != "highlight_source_export" {
		t.Fatal("stage constant values changed")
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingResumeDeletedPrefixSkipsProcessedAndReplaysSurviving(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h1 := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 4, target: 0, workers: 1})
	store := h1.store()
	inputs, err := catalog.StreamEpisodeInputsFromEpisodes(h1.episodes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWithInputs(h1.taskID, strings.Repeat("e", 64), h1.execution, inputs); err != nil {
		t.Fatal(err)
	}
	dead, err := store.AppendSelected(catalog.Selected{
		EpisodeNumber: 1, SourcePath: h1.episodes[0].VideoPath,
		StartSec: 5, EndSec: 15, Title: "已删源待出片", Score: 0.9, Reason: "待出片", Tags: []string{"t"},
	})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := store.AppendSelected(catalog.Selected{
		EpisodeNumber: 2, SourcePath: h1.episodes[1].VideoPath,
		StartSec: 45, EndSec: 55, Title: "存活源待出片", Score: 0.9, Reason: "待出片", Tags: []string{"t"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkEpisodeProcessed(inputs[1]); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h1.episodes[0].VideoPath); err != nil {
		t.Fatal(err)
	}

	h2 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 4, target: 0, workers: 1}, h1.root, h1.workDir, h1.outputDir)
	os.Remove(h1.episodes[0].VideoPath)
	req := h2.request()
	req.Episodes = h2.episodes[1:]
	req.PendingSelectionSeqs = func(maxSeq int) (map[int]bool, error) {
		return map[int]bool{dead.Seq: true, replay.Seq: true}, nil
	}
	result, err := RunStreaming(context.Background(), req)
	if err != nil {
		t.Fatalf("resume with deleted prefix failed: %v", err)
	}
	h2.transcriber.mu.Lock()
	calls := append([]int(nil), h2.transcriber.calls...)
	h2.transcriber.mu.Unlock()
	sort.Ints(calls)
	if !reflect.DeepEqual(calls, []int{3, 4}) {
		t.Fatalf("transcribed episodes = %v, want only unprocessed survivors [3 4]", calls)
	}
	submitted := h2.currentQueue().submittedItems()
	seenSeqs := map[int]bool{}
	for _, item := range submitted {
		seenSeqs[item.Seq] = true
	}
	if !seenSeqs[replay.Seq] || seenSeqs[dead.Seq] {
		t.Fatalf("submitted seqs = %v, want seq %d replayed and dead seq %d skipped", submitted, replay.Seq, dead.Seq)
	}
	if result.Summary.ProcessedEpisodes != 3 {
		t.Fatalf("ProcessedEpisodes = %d, want 3 (prior ep2 + current ep3,ep4)", result.Summary.ProcessedEpisodes)
	}
	loaded := h2.store()
	finalCat, loadErr := loaded.Load()
	if loadErr != nil || !reflect.DeepEqual(finalCat.ProcessedEpisodeNumbers, []int{2, 3, 4}) {
		t.Fatalf("final processed ledger = %+v, err=%v", finalCat.ProcessedEpisodeNumbers, loadErr)
	}

	h3 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 4, target: 0, workers: 1, taskID: h1.taskID}, h1.root, h1.workDir, h1.outputDir)
	os.Remove(h1.episodes[0].VideoPath)
	badReq := h3.request()
	badReq.Episodes = h3.episodes[1:]
	badExec := h3.execution
	badCenter := *badExec.Center
	badCenter.SnapshotSHA256 = strings.Repeat("f", 64)
	badExec.Center = &badCenter
	badReq.Execution = badExec
	badRes, err := RunStreaming(context.Background(), badReq)
	if !errors.Is(err, catalog.ErrInvalid) || badRes.Catalog.TaskID != "" {
		t.Fatalf("execution mismatch must fail closed before catalog acceptance: res=%+v err=%v", badRes.Catalog, err)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}

func TestRunStreamingResumeLegacyCatalogBackfillsAndDeduplicates(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h1 := newStreamPlanHarness(t, streamPlanHarnessConfig{episodes: 2, target: 50, workers: 1})
	first, err := h1.run(context.Background())
	if err != nil || first.AnalysisState.State != catalog.StreamStateExhausted {
		t.Fatalf("initial run failed: state=%s err=%v", first.AnalysisState.State, err)
	}
	originalCount := len(first.Catalog.Selected)
	store := h1.store()
	if err := store.UpdateAnalysis(catalog.StreamAnalysisState{State: catalog.StreamStateRunning}, first.Summary); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	var legacyCat catalog.StreamCatalog
	if err := json.Unmarshal(raw, &legacyCat); err != nil {
		t.Fatal(err)
	}
	legacyCat.EpisodeInputs = nil
	legacyCat.ProcessedEpisodeNumbers = nil
	legacyRaw, _ := json.Marshal(legacyCat)
	if err := os.WriteFile(store.Path, legacyRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h1.episodes[0].VideoPath); err != nil {
		t.Fatal(err)
	}

	h2 := newStreamPlanHarnessOnDirs(t, streamPlanHarnessConfig{episodes: 2, target: 50, workers: 1}, h1.root, h1.workDir, h1.outputDir)
	os.Remove(h1.episodes[0].VideoPath)
	req := h2.request()
	req.Episodes = h2.episodes[1:]
	resumed, err := RunStreaming(context.Background(), req)
	if err != nil {
		t.Fatalf("legacy resume failed: %v", err)
	}
	if len(resumed.Catalog.Selected) != originalCount {
		t.Fatalf("legacy resume selected %d items, want %d (overlap dedup must prevent duplicates)", len(resumed.Catalog.Selected), originalCount)
	}
	if resumed.Catalog.EpisodeInputs == nil || !reflect.DeepEqual(resumed.Catalog.ProcessedEpisodeNumbers, []int{2}) {
		t.Fatalf("legacy ledger not backfilled: inputs=%v processed=%v", resumed.Catalog.EpisodeInputs, resumed.Catalog.ProcessedEpisodeNumbers)
	}
	assertNoPlanStreamGoroutineLeak(t, baseline)
}
