package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/shared/cpucount"
	"fengshen-slicer/engine/internal/shared/sysinfo"
)

const (
	streamTestIdentity             = "whisper-local:stream-test"
	streamTestTranscriptionWorkers = 2
)

func TestStreamPreparationWorkerAndThreadBudget(t *testing.T) {
	for _, test := range []struct {
		physical int
		workers  int
		threads  int
	}{
		{physical: 0, workers: 1, threads: 1},
		{physical: 1, workers: 1, threads: 1},
		{physical: 2, workers: 2, threads: 1},
		{physical: 3, workers: 3, threads: 1},
		{physical: 4, workers: 4, threads: 1},
		{physical: 8, workers: 4, threads: 2},
		{physical: 16, workers: 4, threads: 4},
	} {
		workers := streamPreparationWorkers(test.physical)
		threads := streamPreparationCPUThreads(test.physical, workers)
		if workers != test.workers || threads != test.threads {
			t.Fatalf("physical=%d workers/threads=%d/%d, want %d/%d", test.physical, workers, threads, test.workers, test.threads)
		}
		if test.physical > 0 && workers*threads > test.physical {
			t.Fatalf("physical=%d exceeds CPU budget: workers=%d threads=%d", test.physical, workers, threads)
		}
	}
}

func TestStreamTranscriptionWorkersVRAMBudget(t *testing.T) {
	for _, test := range []struct {
		name string
		stat sysinfo.GPUStat
		want int
	}{
		{name: "unknown stays serial", want: 1},
		{name: "8 GiB", stat: sysinfo.GPUStat{OK: true, VRAMTotalMB: 8192}, want: 1},
		{name: "10 GiB", stat: sysinfo.GPUStat{OK: true, VRAMTotalMB: 10240}, want: 1},
		{name: "12 GiB", stat: sysinfo.GPUStat{OK: true, VRAMTotalMB: 12288}, want: 2},
		{name: "14 GiB", stat: sysinfo.GPUStat{OK: true, VRAMTotalMB: 14336}, want: 3},
		{name: "16 GiB", stat: sysinfo.GPUStat{OK: true, VRAMTotalMB: 16380}, want: 4},
		{name: "larger GPU keeps hard bound", stat: sysinfo.GPUStat{OK: true, VRAMTotalMB: 24576}, want: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := streamTranscriptionWorkers(test.stat); got != test.want {
				t.Fatalf("workers = %d, want %d", got, test.want)
			}
		})
	}
}

type fakeStreamingTranscriber struct {
	mu              sync.Mutex
	identity        string
	commitsByEp     map[int][]transcript.StreamCommit
	startErrByEp    map[int]error
	startErrorsByEp map[int][]error
	endErrByEp      map[int]error
	onEmit          func(episodeNumber, commitIndex int)
	beforeReturn    func(episodeNumber, call int)
	emitted         int
	calls           []int
	attemptsByEp    map[int]int
	optionsByEp     map[int]transcript.StreamOptions
	active          int
	maxActive       int
}

func (f *fakeStreamingTranscriber) Identity() string { return f.identity }

func (f *fakeStreamingTranscriber) TranscribeStream(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, options transcript.StreamOptions, emit func(transcript.StreamCommit) error) error {
	f.mu.Lock()
	f.calls = append(f.calls, episode.EpisodeNumber)
	if f.attemptsByEp == nil {
		f.attemptsByEp = map[int]int{}
	}
	f.attemptsByEp[episode.EpisodeNumber]++
	call := f.attemptsByEp[episode.EpisodeNumber]
	if f.optionsByEp == nil {
		f.optionsByEp = map[int]transcript.StreamOptions{}
	}
	f.optionsByEp[episode.EpisodeNumber] = options
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	startErr := f.startErrByEp[episode.EpisodeNumber]
	if queue := f.startErrorsByEp[episode.EpisodeNumber]; len(queue) > 0 {
		startErr = queue[0]
		f.startErrorsByEp[episode.EpisodeNumber] = queue[1:]
	}
	endErr := f.endErrByEp[episode.EpisodeNumber]
	commits := f.commitsByEp[episode.EpisodeNumber]
	f.mu.Unlock()
	if f.beforeReturn != nil {
		f.beforeReturn(episode.EpisodeNumber, call)
	}
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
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
			hook(episode.EpisodeNumber, index)
		}
	}
	if endErr != nil {
		return endErr
	}
	return ctx.Err()
}

func (f *fakeStreamingTranscriber) emittedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.emitted
}

func (f *fakeStreamingTranscriber) maxActiveCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxActive
}

func (f *fakeStreamingTranscriber) activeCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

func (f *fakeStreamingTranscriber) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type streamConfigurableAnalyzer struct {
	mu           sync.Mutex
	calls        int
	analysisByEp map[int]audio.AudioAnalysis
	errByEp      map[int]error
	lastOptions  audio.AnalysisOptions
}

func (f *streamConfigurableAnalyzer) Analyze(ctx context.Context, prepared audio.PreparedAudio) (audio.AudioAnalysis, error) {
	return f.AnalyzeWithOptions(ctx, prepared, audio.DefaultAnalysisOptions())
}

func (f *streamConfigurableAnalyzer) AnalyzeWithOptions(_ context.Context, prepared audio.PreparedAudio, options audio.AnalysisOptions) (audio.AudioAnalysis, error) {
	f.mu.Lock()
	f.calls++
	f.lastOptions = options
	err := f.errByEp[prepared.EpisodeNumber]
	f.mu.Unlock()
	if err != nil {
		return audio.AudioAnalysis{}, err
	}
	return f.analysisByEp[prepared.EpisodeNumber], nil
}

func (f *streamConfigurableAnalyzer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type streamHarnessConfig struct {
	episodes int
	target   int
	workers  int
	duration float64
	starts   []float64
	min      int
	max      int
}

type streamHarness struct {
	t               *testing.T
	root            string
	workDir         string
	store           *catalog.StreamStore
	execution       catalog.Execution
	executionSHA    string
	options         Options
	deps            Dependencies
	episodes        []domain.Episode
	scorer          *audioTextScorer
	media           *audioTextMedia
	preparer        *fakePipelineAudioPreparer
	analyzer        *streamConfigurableAnalyzer
	transcriber     *fakeStreamingTranscriber
	taskCtx         context.Context
	taskCancel      context.CancelFunc
	analysisCtx     context.Context
	analysisCancel  context.CancelFunc
	targetFlag      atomic.Bool
	sequencer       *ReviewSequencer
	coordinator     *TargetCoordinator
	selectedCh      chan catalog.Selected
	extraOnSelected func(context.Context, catalog.Selected) error
	mu              sync.Mutex
	selected        []catalog.Selected
	stages          []Stage
	stageMessages   []string
}

func (h *streamHarness) recordStage(stage Stage, message string, _ int) {
	h.mu.Lock()
	h.stages = append(h.stages, stage)
	h.stageMessages = append(h.stageMessages, message)
	h.mu.Unlock()
}

func (h *streamHarness) recordedStageMessages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.stageMessages...)
}

func (h *streamHarness) recordedStages() []Stage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Stage{}, h.stages...)
}

func (h *streamHarness) selectedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.selected)
}

func (h *streamHarness) selectedItems() []catalog.Selected {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]catalog.Selected{}, h.selected...)
}

func (h *streamHarness) run() (StreamOutcome, error) {
	return AnalyzeStreaming(h.taskCtx, h.analysisCtx, h.analysisCancel, &h.targetFlag,
		h.episodes, h.options, h.deps, h.store, h.executionSHA, h.sequencer, h.coordinator)
}

func newStreamHarness(t *testing.T, config streamHarnessConfig) *streamHarness {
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
		// 语句结束点间隔必须严格大于 MaxContextExpansionSec(30)，否则
		// streamFixtureCommits 无法在提交本条语句的同时把 CommittedThroughSec
		// 推进到候选固化阈值而不违反"已提交前缀不得晚于后续语句到达"的协议不变量。
		config.starts = []float64{5, 45, 85, 125}
	}
	h := &streamHarness{t: t, root: t.TempDir(), workDir: t.TempDir(), selectedCh: make(chan catalog.Selected, 16)}
	transcriptFixture := audioTextTranscript(config.starts...)
	h.episodes = make([]domain.Episode, 0, config.episodes)
	analysisByEp := map[int]audio.AudioAnalysis{}
	commitsByEp := map[int][]transcript.StreamCommit{}
	for number := 1; number <= config.episodes; number++ {
		source := fmt.Sprintf("%s/E%03d.mp4", h.root, number)
		if err := os.WriteFile(source, []byte("stream-source"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.episodes = append(h.episodes, domain.Episode{EpisodeNumber: number, VideoPath: source})
		analysisByEp[number] = audioTextAnalysis(number, config.duration, transcriptFixture)
		commitsByEp[number] = streamFixtureCommits(number, config.duration, transcriptFixture)
	}
	h.analyzer = &streamConfigurableAnalyzer{analysisByEp: analysisByEp}
	h.transcriber = &fakeStreamingTranscriber{identity: streamTestIdentity, commitsByEp: commitsByEp}
	h.scorer = &audioTextScorer{}
	h.media = &audioTextMedia{duration: config.duration}
	h.preparer = &fakePipelineAudioPreparer{}
	h.store = catalog.NewStreamStore(h.workDir)
	h.execution = centerExecutionFixture(domain.AnalysisChainAudioTextStreamV1)
	if _, err := h.store.Create("stream-task", strings.Repeat("b", 64), h.execution); err != nil {
		t.Fatal(err)
	}
	executionSHA, err := h.execution.StreamIdentitySHA256()
	if err != nil {
		t.Fatal(err)
	}
	h.executionSHA = executionSHA

	options := audioTextOptions(t, config.workers)
	options.AnalysisChain = domain.AnalysisChainAudioTextStreamV1
	options.Target = config.target
	options.MinHighlightsPerEpisode = config.min
	options.MaxHighlightsPerEpisode = config.max
	options.SourceFolder = h.root
	options.OutputFolder = h.workDir
	options.MinHighlightScore = 0.5
	options.MinCompletenessScore = 0.5
	h.options, err = NormalizeOptions(options)
	if err != nil {
		t.Fatal(err)
	}
	h.deps = Dependencies{
		Scorer: h.scorer, Media: h.media, AudioPreparer: h.preparer, AudioAnalyzer: h.analyzer,
		StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber { return h.transcriber },
		StreamTranscriptionWorkers:  streamTestTranscriptionWorkers,
		StageProgress:               h.recordStage,
	}
	h.taskCtx, h.taskCancel = context.WithCancel(context.Background())
	h.analysisCtx, h.analysisCancel = context.WithCancel(h.taskCtx)
	h.sequencer, err = NewReviewSequencer(h.analysisCtx, config.workers, config.workers*2, AudioTextReviewFunc(h.options, h.deps))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.sequencer.CloseAndWait)
	seed := domain.NewAnalysisSummary(len(h.episodes), h.options.MinHighlightScore, h.options.MinCompletenessScore)
	seed.Target = config.target
	h.coordinator, err = NewTargetCoordinator(h.store, TargetCoordinatorOptions{
		Target:                  config.target,
		EpisodeCount:            len(h.episodes),
		MinHighlightsPerEpisode: config.min,
		MaxHighlightsPerEpisode: config.max,
		Analysis:                h.options.Analysis,
		Summary:                 seed,
		OnSelected: func(ctx context.Context, item catalog.Selected) error {
			persisted, loadErr := h.store.Load()
			if loadErr != nil {
				return loadErr
			}
			if len(persisted.Selected) < item.Seq {
				return fmt.Errorf("output started before catalog append: seq %d", item.Seq)
			}
			h.mu.Lock()
			h.selected = append(h.selected, item)
			h.mu.Unlock()
			select {
			case h.selectedCh <- item:
			default:
			}
			if h.extraOnSelected != nil {
				return h.extraOnSelected(ctx, item)
			}
			return nil
		},
		OnTargetReached: func() {
			h.targetFlag.Store(true)
			h.analysisCancel()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// streamFixtureCommits publishes one statement per commit; with the fixture
// analysis options (MaxContextExpansionSec=30, MaxTrailSec=0) and statement
// end-to-end spacing strictly greater than 30, each commit advances
// CommittedThroughSec exactly to its own statement's finalization threshold
// without ever claiming media progress past a statement that has not been
// delivered yet.
func streamFixtureCommits(episodeNumber int, duration float64, fixture domain.Transcript) []transcript.StreamCommit {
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

func longStreamStarts(count int) []float64 {
	starts := make([]float64, 0, count)
	for index := 0; index < count; index++ {
		starts = append(starts, 5+40*float64(index))
	}
	return starts
}

func assertNoStreamGoroutineLeak(t *testing.T, baseline int) {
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

type streamTestFailure string

func (e streamTestFailure) Error() string       { return string(e) }
func (e streamTestFailure) FailureCode() string { return string(e) }

func TestAnalyzeStreamingCapacityFailureIsFatalWithoutSessionRecovery(t *testing.T) {
	for _, emitted := range []bool{false, true} {
		t.Run(fmt.Sprintf("emitted=%v", emitted), func(t *testing.T) {
			h := newStreamHarness(t, streamHarnessConfig{episodes: 1, target: 4})
			failure := transcript.NewStreamFailure("center_spool_full", errors.New("private response must not escape"))
			if emitted {
				h.transcriber.endErrByEp = map[int]error{1: failure}
			} else {
				h.transcriber.startErrByEp = map[int]error{1: failure}
			}
			recovered := 0
			h.deps.RecoverStreaming = func(context.Context) error { recovered++; return nil }
			outcome, err := h.run()
			if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) || transcript.StreamFailureCode(err) != "center_spool_full" {
				t.Fatalf("outcome=%+v err=%v", outcome, err)
			}
			if recovered != 0 || outcome.UnprocessedEpisodes != 1 || strings.Contains(fmt.Sprint(err), "private response") {
				t.Fatalf("recovered=%d outcome=%+v err=%v", recovered, outcome, err)
			}
		})
	}
}

func TestAnalyzeStreamingRetriesOnlyZeroProgressResultInvalid(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, target: 4})
	h.transcriber.startErrorsByEp = map[int][]error{1: {streamTestFailure("center_result_invalid"), nil}}
	recovered := 0
	h.deps.RecoverStreaming = func(context.Context) error { recovered++; return nil }
	outcome, err := h.run()
	if err != nil || outcome.ProcessedEpisodes != 1 || h.transcriber.callCount() != 2 || recovered != 1 {
		t.Fatalf("outcome=%+v err=%v calls=%d recovered=%d", outcome, err, h.transcriber.callCount(), recovered)
	}
}

func TestAnalyzeStreamingStopsAfterThreeRetryExhaustedZeroProgressFailures(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 4, target: 12, workers: 1})
	h.deps.StreamTranscriptionWorkers = 1
	h.transcriber.startErrorsByEp = map[int][]error{
		1: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
		2: {streamTestFailure("center_result_invalid/model_load"), streamTestFailure("center_result_invalid/model_load")},
		3: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
		4: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
	}
	recovered := 0
	h.deps.RecoverStreaming = func(context.Context) error { recovered++; return nil }
	outcome, err := h.run()
	if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) || outcome.ProcessedEpisodes != 0 || outcome.EpisodeFailures != 2 || outcome.UnprocessedEpisodes != 2 {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
	calls := h.transcriber.callCount()
	if calls < 6 || calls > 8 || recovered < 3 || recovered > 4 {
		t.Fatalf("calls=%d recovered=%d, want settled episodes plus at most one in-flight episode", calls, recovered)
	}
	if len(outcome.EpisodeErrors) != 2 {
		t.Fatalf("fatal episode must not also be an ordinary failure: %+v", outcome.EpisodeErrors)
	}
}

func TestAnalyzeStreamingLogsRetryExhaustedZeroProgressFailure(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, target: 4})
	h.transcriber.startErrorsByEp = map[int][]error{1: {
		transcript.NewStreamFailure("center_result_invalid", errors.New("private stderr token=secret")),
		transcript.NewStreamFailure("center_result_invalid", errors.New("private stderr token=secret")),
	}}
	h.deps.RecoverStreaming = func(context.Context) error { return nil }
	var mu sync.Mutex
	var logs []string
	h.deps.Log = func(message string) {
		mu.Lock()
		logs = append(logs, message)
		mu.Unlock()
	}
	outcome, err := h.run()
	if err != nil || outcome.EpisodeFailures != 1 {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
	mu.Lock()
	joined := strings.Join(logs, "\n")
	mu.Unlock()
	if !strings.Contains(joined, "第 1 集零进度转写重试后仍失败") || !strings.Contains(joined, "center_result_invalid") {
		t.Fatalf("missing exhausted-retry diagnostic: %s", joined)
	}
	if strings.Contains(joined, "private") || strings.Contains(joined, "secret") {
		t.Fatalf("private error detail leaked: %s", joined)
	}
}

func TestAnalyzeStreamingLogsSafeFallbackCodeAfterRetry(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, target: 4})
	h.transcriber.startErrorsByEp = map[int][]error{1: {
		streamTestFailure("center_result_invalid"), errors.New("private stderr token=secret"),
	}}
	h.deps.RecoverStreaming = func(context.Context) error { return nil }
	var logs []string
	h.deps.Log = func(message string) { logs = append(logs, message) }
	outcome, err := h.run()
	if err != nil || outcome.EpisodeFailures != 1 {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "第 1 集零进度转写重试后仍失败（center_stream_protocol_error）") {
		t.Fatalf("missing sanitized fallback diagnostic: %s", joined)
	}
	if strings.Contains(joined, "private") || strings.Contains(joined, "secret") {
		t.Fatalf("private error detail leaked: %s", joined)
	}
}

func TestAnalyzeStreamingConsecutiveFailureCounterIncludesWhisperFailure(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, target: 9, workers: 1})
	h.deps.StreamTranscriptionWorkers = 1
	h.transcriber.startErrorsByEp = map[int][]error{}
	for episodeNumber := 1; episodeNumber <= 3; episodeNumber++ {
		h.transcriber.startErrorsByEp[episodeNumber] = []error{
			streamTestFailure("center_result_invalid"), streamTestFailure("center_whisper_failed"),
		}
	}
	h.deps.RecoverStreaming = func(context.Context) error { return nil }
	outcome, err := h.run()
	if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) || outcome.EpisodeFailures != 2 || outcome.UnprocessedEpisodes != 1 || h.transcriber.callCount() != 6 {
		t.Fatalf("outcome=%+v err=%v calls=%d", outcome, err, h.transcriber.callCount())
	}
}

func TestZeroProgressBackendFailureCode(t *testing.T) {
	for _, code := range []string{
		"center_result_invalid", "center_result_invalid/model_load", "center_result_invalid/decode_failed",
		"center_whisper_failed", "center_executor_failed", "center_executor_failed/exit_3221225477",
	} {
		if !isZeroProgressBackendFailureCode(code) {
			t.Fatalf("backend code excluded: %s", code)
		}
	}
	for _, code := range []string{
		"center_result_invalid/window_unstable", "center_result_invalid/window_limit", "center_result_invalid/cancelled",
		"center_request_invalid", "center_stream_transport_failed", "center_job_timeout", "center_stream_protocol_error",
	} {
		if isZeroProgressBackendFailureCode(code) {
			t.Fatalf("non-backend code included: %s", code)
		}
	}
}

func TestAnalyzeStreamingConsecutiveFailuresUseEpisodeOrderUnderConcurrency(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 4, target: 12, workers: 1})
	h.deps.StreamTranscriptionWorkers = 2
	h.transcriber.startErrorsByEp = map[int][]error{
		1: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
		2: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
		3: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
		4: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
	}
	var firstCalls sync.WaitGroup
	firstCalls.Add(2)
	bothStarted := make(chan struct{})
	go func() {
		firstCalls.Wait()
		close(bothStarted)
	}()
	h.transcriber.beforeReturn = func(episodeNumber, call int) {
		if (episodeNumber != 1 && episodeNumber != 2) || call != 1 {
			return
		}
		firstCalls.Done()
		select {
		case <-bothStarted:
		case <-time.After(5 * time.Second):
		}
	}
	h.deps.RecoverStreaming = func(context.Context) error { return nil }
	outcome, err := h.run()
	if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) || outcome.EpisodeFailures != 2 || outcome.UnprocessedEpisodes != 2 {
		t.Fatalf("outcome=%+v err=%v calls=%d", outcome, err, h.transcriber.callCount())
	}
	if h.transcriber.maxActiveCalls() < 2 {
		t.Fatal("test did not exercise concurrent transcription")
	}
}

func TestAnalyzeStreamingConsecutiveFailureCounterResets(t *testing.T) {
	for _, test := range []struct {
		name      string
		reset     string
		processed int
		failures  int
	}{{"RRSRR", "success", 1, 4}, {"RRNRR", "no_speech", 1, 4}, {"RRPRR", "preparation", 0, 5}, {"RRERR", "progress", 0, 5}, {"RRXRR", "other", 0, 5}, {"RRWRR", "window_limit", 0, 5}, {"RRCRR", "cancelled", 0, 5}} {
		t.Run(test.name, func(t *testing.T) {
			h := newStreamHarness(t, streamHarnessConfig{episodes: 5, target: 15, workers: 1})
			h.deps.StreamTranscriptionWorkers = 1
			h.transcriber.startErrorsByEp = map[int][]error{
				1: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
				2: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
				4: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
				5: {streamTestFailure("center_result_invalid"), streamTestFailure("center_result_invalid")},
			}
			switch test.reset {
			case "no_speech":
				h.transcriber.startErrorsByEp[3] = []error{transcript.ErrNoSpeech}
			case "preparation":
				if err := os.Remove(h.episodes[2].VideoPath); err != nil {
					t.Fatal(err)
				}
			case "progress":
				h.transcriber.endErrByEp = map[int]error{3: streamTestFailure("center_request_invalid")}
			case "other":
				h.transcriber.startErrorsByEp[3] = []error{streamTestFailure("center_request_invalid")}
			case "window_limit", "cancelled":
				code := "center_result_invalid/" + test.reset
				h.transcriber.startErrorsByEp[3] = []error{streamTestFailure(code), streamTestFailure(code)}
			}
			h.deps.RecoverStreaming = func(context.Context) error { return nil }
			outcome, err := h.run()
			if err != nil || !outcome.Exhausted || outcome.ProcessedEpisodes != test.processed || outcome.EpisodeFailures != test.failures || outcome.UnprocessedEpisodes != 0 {
				t.Fatalf("outcome=%+v err=%v", outcome, err)
			}
		})
	}
}

func TestStreamEpisodeDiagnosticPreservesAllowlistedCenterCode(t *testing.T) {
	for _, code := range []string{"center_result_invalid/model_load", "center_result_invalid/decode_failed", "center_result_invalid/message_decode"} {
		err := transcript.NewStreamFailure(code, errors.New("private stderr token=secret"))
		got := sanitizeStreamEpisodeError(err)
		if got == nil || !strings.Contains(got.Error(), code) || strings.Contains(got.Error(), "private") || strings.Contains(got.Error(), "secret") {
			t.Fatalf("diagnostic=%v", got)
		}
	}
	for _, code := range []string{
		"center_result_invalid/private_secret", "center_result_invalid/model_load/extra", "center_result_invalid/模型损坏",
		"center_executor_failed/exit_-1", "center_executor_failed/exit_abc", "center_executor_failed/exit_+1",
		"center_executor_failed/exit_01", "center_executor_failed/exit_4294967296",
	} {
		forged := sanitizeStreamEpisodeError(transcript.NewStreamFailure(code, errors.New("secret")))
		if forged == nil || strings.Contains(forged.Error(), code) {
			t.Fatalf("forged code leaked: %v", forged)
		}
	}
}

func TestAnalyzeStreamingNoSpeechIsProcessedWithoutCandidates(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, target: 2})
	h.transcriber.startErrByEp = map[int]error{1: transcript.ErrNoSpeech}
	outcome, err := h.run()
	if err != nil || outcome.ProcessedEpisodes != 1 || outcome.EpisodeFailures != 0 || h.selectedCount() != 0 {
		t.Fatalf("outcome=%+v err=%v selected=%d", outcome, err, h.selectedCount())
	}
	checkpoint, loadErr := h.store.LoadCheckpoint(streamIdentitySHA256(streamTestIdentity), h.executionSHA)
	if loadErr != nil || !checkpoint.Complete || checkpoint.TerminalReason != "no_speech" {
		t.Fatalf("checkpoint=%+v err=%v", checkpoint, loadErr)
	}
}

func TestAnalyzeStreamingCenterRecoveryFailureStopsDispatch(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, target: 8})
	h.transcriber.startErrorsByEp = map[int][]error{1: {streamTestFailure("center_executor_failed")}}
	h.deps.RecoverStreaming = func(context.Context) error { return errors.New("recovery failed") }
	outcome, err := h.run()
	calls := h.transcriber.callCount()
	if err == nil || calls < 1 || calls > 2 || outcome.UnprocessedEpisodes == 0 {
		t.Fatalf("outcome=%+v err=%v calls=%d", outcome, err, calls)
	}
}

func TestAnalyzeStreamingConsecutiveSubmitFailureRecoversOnce(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, target: 8})
	h.deps.StreamTranscriptionWorkers = 1
	h.transcriber.startErrorsByEp = map[int][]error{
		1: {streamTestFailure("center_stream_submit_failed")},
		2: {streamTestFailure("center_stream_submit_failed")},
	}
	h.deps.RecoverStreaming = func(context.Context) error { return errors.New("recovery failed") }
	outcome, err := h.run()
	if err == nil || h.transcriber.callCount() != 2 || outcome.UnprocessedEpisodes == 0 {
		t.Fatalf("outcome=%+v err=%v calls=%d", outcome, err, h.transcriber.callCount())
	}
}

func TestAnalyzeStreamingProgressFailureNeverRetriesFromStart(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, target: 4})
	h.transcriber.endErrByEp = map[int]error{1: streamTestFailure("center_executor_failed")}
	recovered := 0
	h.deps.RecoverStreaming = func(context.Context) error { recovered++; return nil }
	outcome, err := h.run()
	if err == nil || h.transcriber.callCount() != 1 || recovered != 1 {
		t.Fatalf("outcome=%+v err=%v calls=%d recovered=%d", outcome, err, h.transcriber.callCount(), recovered)
	}
}

func TestStreamEpisodeDirectoryFailureStaysPerEpisode(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "E002")
	if err := os.WriteFile(blocked, []byte("blocks episode directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := streamEpisodeRunner{}
	prepared := runner.prepareEpisode(context.Background(), domain.Episode{EpisodeNumber: 2}, blocked, 0)
	if prepared.result == nil || prepared.result.status != streamEpisodeFailed {
		t.Fatalf("directory creation failure must stay per-episode: %+v", prepared.result)
	}
	if strings.Contains(prepared.result.err.Error(), blocked) {
		t.Fatalf("directory failure leaked a local path: %v", prepared.result.err)
	}
}

func TestAnalyzeStreamingSourceFailureContinuesWithLaterEpisodes(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, workers: 1})
	if err := os.Remove(h.episodes[1].VideoPath); err != nil {
		t.Fatal(err)
	}
	outcome, err := h.run()
	if err != nil {
		t.Fatalf("one episode failure stopped streaming analysis: %v", err)
	}
	if !outcome.Exhausted || outcome.TargetReached || outcome.ProcessedEpisodes != 2 ||
		outcome.EpisodeFailures != 1 || outcome.UnprocessedEpisodes != 0 || outcome.PreparationFailure != "" {
		t.Fatalf("unexpected partial-failure outcome: %+v", outcome)
	}
	if len(outcome.EpisodeErrors) != 1 || !strings.Contains(outcome.EpisodeErrors[0], "第 2 集") {
		t.Fatalf("episode diagnostic missing or duplicated: %v", outcome.EpisodeErrors)
	}
	selected := h.selectedItems()
	if len(selected) == 0 {
		t.Fatal("later episodes produced no selections")
	}
	episodes := map[int]bool{}
	for _, item := range selected {
		episodes[item.EpisodeNumber] = true
		if item.EpisodeNumber == 2 {
			t.Fatalf("failed episode was persisted: %+v", item)
		}
	}
	if !episodes[1] || !episodes[3] {
		t.Fatalf("analysis did not continue through later episodes: episodes=%v selected=%+v", episodes, selected)
	}
}

func TestAnalyzeStreamingFirstHighlightSelectedAfterBatchTranscription(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 2})
	var selectedDuringTranscription atomic.Bool
	h.transcriber.onEmit = func(_ int, commitIndex int) {
		if commitIndex != 0 {
			return
		}
		select {
		case <-h.selectedCh:
			selectedDuringTranscription.Store(true)
		default:
		}
	}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if selectedDuringTranscription.Load() {
		t.Fatal("highlight was selected before the batch finished transcription")
	}
	if !outcome.Exhausted || outcome.TargetReached || outcome.ProcessedEpisodes != 1 ||
		outcome.EpisodeFailures != 0 || outcome.UnprocessedEpisodes != 0 || outcome.PreparationFailure != "" {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	selected := h.selectedItems()
	if len(selected) != 4 {
		t.Fatalf("selected count = %d, want 4", len(selected))
	}
	for index, item := range selected {
		if item.Seq != index+1 || item.EpisodeNumber != 1 {
			t.Fatalf("selection order changed: %+v", selected)
		}
		wantStart := float64(index*40 + 5)
		if item.StartSec != wantStart || item.EndSec != wantStart+10 {
			t.Fatalf("selected range changed: %+v", item)
		}
	}
	if h.transcriber.emittedCount() != 5 {
		t.Fatalf("transcription did not complete: emitted=%d", h.transcriber.emittedCount())
	}
	summary := h.coordinator.Summary(true)
	if summary.Candidates != 4 || summary.AcceptedEvents != 4 || summary.SelectedEvents != 4 || len(summary.CandidateAudits) != 4 {
		t.Fatalf("stream summary mismatch: %+v", summary)
	}
	checkpoint, err := h.store.LoadCheckpoint(streamIdentitySHA256(streamTestIdentity), h.executionSHA)
	if err != nil {
		t.Fatal(err)
	}
	if !checkpoint.Complete || checkpoint.TerminalReason != "eof" || checkpoint.CommittedThroughSec != 150 || len(checkpoint.StableItems) != 4 {
		t.Fatalf("eof checkpoint mismatch: %+v", checkpoint)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingScoringSelectionDisabledStopsAtTarget(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1, target: 2})
	h.options.ScoringSelectionDisabled = true
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Exhausted || !outcome.TargetReached || outcome.ProcessedEpisodes != 1 ||
		outcome.EpisodeFailures != 0 || outcome.UnprocessedEpisodes != 0 || outcome.PreparationFailure != "" {
		t.Fatalf("unexpected disabled outcome: %+v", outcome)
	}
	selected := h.selectedItems()
	if len(selected) != 2 {
		t.Fatalf("直裁未在全局目标处停止: %+v", selected)
	}
	for index, item := range selected {
		if item.Seq != index+1 || item.EpisodeNumber != 1 || !item.CandidateFallback || item.SourceCut != nil || item.Title != "保底候选" {
			t.Fatalf("直裁候选标记/序号错误: %+v", item)
		}
	}
	if requests := len(h.scorer.orderedRequests()); requests != 0 {
		t.Fatalf("关闭评分选择仍提交了评分: %d", requests)
	}
	if !h.targetFlag.Load() || !h.coordinator.TargetReached() {
		t.Fatal("直裁达标未触发目标达成停止")
	}
	summary := h.coordinator.Summary(true)
	if summary.Candidates != 2 || summary.CandidateFallbackEvents != 2 || summary.SelectedEvents != 2 || summary.TargetShortfall != 0 {
		t.Fatalf("直裁候选汇总错误: %+v", summary)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingScoringSelectionDisabledExportBoundsConstrainDirectCuts(t *testing.T) {
	// 夹具语句各 10 秒、彼此隔离：宽区间直裁到目标即停，下限高于语句长或
	// 上限低于语句长时召回归零（直裁成片即候选窗口，不得超出导出上下限）。
	cases := []struct {
		name         string
		min, max     int
		wantSelected int
		wantReached  bool
	}{
		{name: "宽区间达标即停", min: 3, max: 15, wantSelected: 2, wantReached: true},
		{name: "下限拒绝短语句", min: 12, max: 20, wantSelected: 0, wantReached: false},
		{name: "上限拒绝长语句", min: 3, max: 8, wantSelected: 0, wantReached: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			baseline := runtime.NumGoroutine()
			h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1, target: 2})
			h.options.ScoringSelectionDisabled = true
			h.options.ExportMinDurationSec, h.options.ExportMaxDurationSec = tc.min, tc.max
			h.options.ExportFPS.Num, h.options.ExportFPS.Den = 30, 1
			outcome, err := h.run()
			if err != nil {
				t.Fatal(err)
			}
			if outcome.TargetReached != tc.wantReached || outcome.Exhausted != !tc.wantReached || outcome.ProcessedEpisodes != 1 ||
				outcome.EpisodeFailures != 0 || outcome.UnprocessedEpisodes != 0 || outcome.PreparationFailure != "" {
				t.Fatalf("unexpected outcome: %+v", outcome)
			}
			selected := h.selectedItems()
			if len(selected) != tc.wantSelected {
				t.Fatalf("直裁候选数=%d, want %d: %+v", len(selected), tc.wantSelected, selected)
			}
			for _, item := range selected {
				duration := item.EndSec - item.StartSec
				if duration < float64(tc.min) || duration > float64(tc.max) || !item.CandidateFallback {
					t.Fatalf("直裁成片超出导出上下限 [%d,%d]: %+v", tc.min, tc.max, item)
				}
			}
			if requests := len(h.scorer.orderedRequests()); requests != 0 {
				t.Fatalf("关闭评分选择仍提交了评分: %d", requests)
			}
			assertNoStreamGoroutineLeak(t, baseline)
		})
	}
}

func TestAnalyzeStreamingBackpressureIsBoundedAndCancellable(t *testing.T) {
	for _, workers := range []int{1, 2, 4} {
		t.Run(fmt.Sprintf("workers_%d", workers), func(t *testing.T) {
			baseline := runtime.NumGoroutine()
			h := newStreamHarness(t, streamHarnessConfig{
				episodes: 5, workers: workers, duration: 1200, starts: longStreamStarts(30),
			})
			entered := make(chan struct{})
			var once sync.Once
			h.extraOnSelected = func(_ context.Context, _ catalog.Selected) error {
				once.Do(func() { close(entered) })
				<-h.taskCtx.Done()
				return h.taskCtx.Err()
			}
			done := make(chan error, 1)
			go func() {
				_, err := h.run()
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("streaming finished before backpressure engaged: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("first output submission never reached the queue")
			}
			time.Sleep(200 * time.Millisecond)
			firstEmitted := h.transcriber.emittedCount()
			firstScores := len(h.scorer.orderedRequests())
			time.Sleep(200 * time.Millisecond)
			secondEmitted := h.transcriber.emittedCount()
			secondScores := len(h.scorer.orderedRequests())
			if firstEmitted != secondEmitted || firstScores != secondScores {
				t.Fatalf("blocked pipeline was not stable: emitted %d->%d scores %d->%d", firstEmitted, secondEmitted, firstScores, secondScores)
			}
			if secondEmitted != 4*31 || h.transcriber.callCount() != 4 {
				t.Fatalf("blocked pipeline did not stop at the batch boundary: emitted=%d calls=%d", secondEmitted, h.transcriber.callCount())
			}
			// 审核扇出的绝对上界不能只用 workers/capacity 推导：drain goroutine 在
			// 阻塞于首个真正入选结果之前，可以先消费任意多个"未入选"（重复、非法或
			// 低于门槛）的结果并快速返回，这部分不受 jobs/results 通道容量约束。
			// 真正需要验证的背压不变量是：系统到达稳定点（上面的 firstScores==secondScores
			// 已经证明）且没有在阻塞生效前把整集候选全部审完。本夹具（longStreamStarts(30)）
			// 每集最多产生约 30 个候选，因此用 30 作为"未被耗尽"的上界。
			if secondScores >= 30 {
				t.Fatalf("review fan-out exhausted the episode before backpressure engaged: scores=%d workers=%d jobs=%d results=%d selected=%d",
					secondScores, workers, len(h.sequencer.jobs), len(h.sequencer.results), h.selectedCount())
			}
			h.taskCancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled streaming error = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("canceled streaming did not unwind")
			}
			assertNoStreamGoroutineLeak(t, baseline)
		})
	}
}

func TestAnalyzeStreamingMicroBatchScoresFourEpisodesWithoutTranscriptionOverlap(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 5, target: 20, workers: 4, duration: 60, starts: []float64{5}})
	h.deps.StreamTranscriptionWorkers = 1
	h.sequencer.CloseAndWait()
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		unblock()
		h.taskCancel()
	})
	allStarted := make(chan struct{})
	fifthStarted := make(chan struct{})
	var allOnce, fifthOnce sync.Once
	var active, maximum, overlapped atomic.Int32
	review := AudioTextReviewFunc(h.options, h.deps)
	var err error
	h.sequencer, err = NewReviewSequencer(h.analysisCtx, 4, 8, func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		if h.transcriber.activeCalls() != 0 {
			overlapped.Store(1)
		}
		current := active.Add(1)
		for observed := maximum.Load(); current > observed && !maximum.CompareAndSwap(observed, current); observed = maximum.Load() {
		}
		if current == 4 {
			allOnce.Do(func() { close(allStarted) })
		}
		select {
		case <-release:
		case <-ctx.Done():
			active.Add(-1)
			return domain.CandidateEvaluation{}, nil
		}
		active.Add(-1)
		return review(ctx, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.sequencer.CloseAndWait)
	h.transcriber.onEmit = func(episode, index int) {
		if episode == 5 && index == 0 {
			fifthOnce.Do(func() { close(fifthStarted) })
		}
	}
	done := make(chan error, 1)
	go func() {
		_, runErr := h.run()
		done <- runErr
	}()
	select {
	case <-allStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("four episodes did not score concurrently")
	}
	select {
	case <-fifthStarted:
		t.Fatal("next batch transcription started during reviews")
	case <-time.After(150 * time.Millisecond):
	}
	if calls := h.transcriber.callCount(); calls != 4 {
		t.Fatalf("transcription calls during first review batch = %d, want 4", calls)
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("micro-batch pipeline did not finish")
	}
	if maximum.Load() != 4 || overlapped.Load() != 0 {
		t.Fatalf("review maximum=%d transcription overlap=%d", maximum.Load(), overlapped.Load())
	}
	if h.transcriber.callCount() != 5 || h.selectedCount() != 5 {
		t.Fatalf("tail batch did not finish: calls=%d selected=%d", h.transcriber.callCount(), h.selectedCount())
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingTargetReachedStopsOnlyAnalysis(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 1, workers: 1})
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.TargetReached || outcome.Exhausted {
		t.Fatalf("target outcome mismatch: %+v", outcome)
	}
	if h.taskCtx.Err() != nil {
		t.Fatal("target stop canceled the task context")
	}
	if h.analysisCtx.Err() == nil {
		t.Fatal("target stop did not cancel the analysis context")
	}
	if h.selectedCount() != 1 {
		t.Fatalf("target stop selected %d highlights", h.selectedCount())
	}
	persisted, err := h.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Analysis.State != catalog.StreamStateRunning || len(persisted.Selected) != 1 {
		t.Fatalf("target stop corrupted the catalog: %+v", persisted.Analysis)
	}
	// 达标前允许后集已完成预取或转写；取消后不得公开后集评分、选片或出片。
	for _, item := range h.selectedItems() {
		if item.EpisodeNumber != 1 {
			t.Fatalf("target stop selected a later episode: %+v", item)
		}
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestStreamPreparationPoolReordersCompletionWithoutReorderingPublish(t *testing.T) {
	baseline := runtime.NumGoroutine()
	analysisCtx, analysisCancel := context.WithCancel(context.Background())
	defer analysisCancel()
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer unblock()
	completed := make(chan int, 3)
	published := make(chan int, 3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runStreamPreparationPool(analysisCtx, context.Background(), 3, 3,
			func(ctx context.Context, index int) streamPreparedEpisode {
				if index == 0 {
					close(firstStarted)
					select {
					case <-releaseFirst:
					case <-ctx.Done():
					}
				}
				completed <- index
				return streamPreparedEpisode{episode: domain.Episode{EpisodeNumber: index + 1}}
			},
			func(prepared streamPreparedEpisode) bool {
				published <- prepared.episode.EpisodeNumber - 1
				return true
			})
	}()
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first preparation did not start")
	}
	seenLater := map[int]bool{}
	for len(seenLater) < 2 {
		select {
		case index := <-completed:
			if index == 0 {
				t.Fatal("first preparation completed while blocked")
			}
			seenLater[index] = true
		case <-time.After(5 * time.Second):
			t.Fatal("later preparations did not complete before the first")
		}
	}
	select {
	case index := <-published:
		t.Fatalf("episode %d bypassed the slow first episode", index+1)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	for want := 0; want < 3; want++ {
		select {
		case got := <-published:
			if got != want {
				t.Fatalf("published index = %d, want %d", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("published index %d was not released", want)
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("preparation pool did not join its workers")
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestStreamPreparationPoolBoundsInflightAndJoinsOnCancel(t *testing.T) {
	baseline := runtime.NumGoroutine()
	analysisCtx, analysisCancel := context.WithCancel(context.Background())
	started := make(chan int, 8)
	var active, maxActive, publishCalls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runStreamPreparationPool(analysisCtx, context.Background(), 8, 3,
			func(ctx context.Context, index int) streamPreparedEpisode {
				current := active.Add(1)
				for maximum := maxActive.Load(); current > maximum && !maxActive.CompareAndSwap(maximum, current); maximum = maxActive.Load() {
				}
				started <- index
				<-ctx.Done()
				active.Add(-1)
				return streamPreparedEpisode{episode: domain.Episode{EpisodeNumber: index + 1}}
			},
			func(streamPreparedEpisode) bool {
				publishCalls.Add(1)
				return true
			})
	}()
	for range 3 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("preparation workers did not fill the bounded window")
		}
	}
	select {
	case index := <-started:
		t.Fatalf("episode %d exceeded the three-worker preparation bound", index+1)
	case <-time.After(100 * time.Millisecond):
	}
	analysisCancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not join blocked preparation workers")
	}
	if got := maxActive.Load(); got != 3 {
		t.Fatalf("maximum active preparations = %d, want 3", got)
	}
	if got := publishCalls.Load(); got != 0 {
		t.Fatalf("canceled preparations were published %d times", got)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingPrefetchesNextPreparationAndTranscription(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, workers: 1})
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondPrepared := make(chan struct{})
	secondStarted := make(chan struct{})
	var firstOnce, releaseOnce, preparedOnce, secondOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	t.Cleanup(unblock)
	h.transcriber.onEmit = func(episode, index int) {
		if episode == 1 && index == 0 {
			firstOnce.Do(func() { close(firstStarted) })
			select {
			case <-releaseFirst:
			case <-h.analysisCtx.Done():
			}
		}
		if episode == 2 && index == 0 {
			secondOnce.Do(func() { close(secondStarted) })
		}
	}
	h.preparer.onPrepare = func(_ context.Context, request audio.AudioPrepareRequest) error {
		if request.EpisodeNumber == 2 {
			preparedOnce.Do(func() { close(secondPrepared) })
		}
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, runErr := h.run()
		done <- runErr
	}()
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first transcription did not start")
	}
	select {
	case <-secondPrepared:
	case <-time.After(5 * time.Second):
		t.Fatal("next preparation did not overlap first transcription")
	}
	select {
	case <-secondStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("next transcription did not overlap first transcription")
	}
	if calls := h.transcriber.callCount(); calls != 2 {
		t.Fatalf("transcription calls while first was blocked = %d, want 2", calls)
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pipeline did not finish after releasing transcription")
	}
	if maxActive := h.transcriber.maxActiveCalls(); maxActive != streamTestTranscriptionWorkers {
		t.Fatalf("concurrent streaming transcribers = %d, want %d", maxActive, streamTestTranscriptionWorkers)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingSplitsPhysicalCPUsAcrossPreparationWorkers(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, workers: 1})
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Exhausted || outcome.ProcessedEpisodes != 3 {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	physicalCPUs := cpucount.Physical()
	workers := streamPreparationWorkers(physicalCPUs)
	wantThreads := max(1, physicalCPUs/workers)
	h.preparer.mu.Lock()
	requests := append([]audio.AudioPrepareRequest(nil), h.preparer.calls...)
	h.preparer.mu.Unlock()
	if len(requests) != len(h.episodes) {
		t.Fatalf("preparation requests = %d, want %d", len(requests), len(h.episodes))
	}
	for _, request := range requests {
		if request.CPUThreads != wantThreads {
			t.Fatalf("episode %d CPU threads = %d, want %d", request.EpisodeNumber, request.CPUThreads, wantThreads)
		}
	}
	if workers*wantThreads > physicalCPUs {
		t.Fatalf("preparation CPU budget exceeded: workers=%d threads=%d physical=%d", workers, wantThreads, physicalCPUs)
	}
}

func TestAnalyzeStreamingRunsTwoTranscriptionsConcurrentlyWithBound(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, workers: 1})
	firstStarted, secondStarted, thirdStarted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseFirst, releaseSecond := make(chan struct{}), make(chan struct{})
	var firstOnce, secondOnce, thirdOnce, releaseFirstOnce, releaseSecondOnce sync.Once
	unblock := func() {
		releaseFirstOnce.Do(func() { close(releaseFirst) })
		releaseSecondOnce.Do(func() { close(releaseSecond) })
	}
	t.Cleanup(func() {
		unblock()
		h.taskCancel()
	})
	h.transcriber.onEmit = func(episode, index int) {
		if index != 0 {
			return
		}
		switch episode {
		case 1:
			firstOnce.Do(func() { close(firstStarted) })
			select {
			case <-releaseFirst:
			case <-h.analysisCtx.Done():
			}
		case 2:
			secondOnce.Do(func() { close(secondStarted) })
			select {
			case <-releaseSecond:
			case <-h.analysisCtx.Done():
			}
		case 3:
			thirdOnce.Do(func() { close(thirdStarted) })
		}
	}
	done := make(chan error, 1)
	go func() {
		_, runErr := h.run()
		done <- runErr
	}()
	for _, started := range []<-chan struct{}{firstStarted, secondStarted} {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("two episodes did not transcribe concurrently")
		}
	}
	if calls := h.transcriber.callCount(); calls != 2 {
		t.Fatalf("transcription calls before releasing a slot = %d, want 2", calls)
	}
	select {
	case <-thirdStarted:
		t.Fatal("third transcription exceeded the two-worker bound")
	case <-time.After(100 * time.Millisecond):
	}
	releaseFirstOnce.Do(func() { close(releaseFirst) })
	select {
	case <-thirdStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("third transcription did not start after a slot was released")
	}
	releaseSecondOnce.Do(func() { close(releaseSecond) })
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent transcription pipeline did not finish")
	}
	if maxActive := h.transcriber.maxActiveCalls(); maxActive != 2 {
		t.Fatalf("maximum concurrent streaming transcribers = %d, want 2", maxActive)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingTranscribesBatchBeforePriorReviewDrain(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 1, workers: 1})
	h.sequencer.CloseAndWait()
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	review := AudioTextReviewFunc(h.options, h.deps)
	var secondReviewCalls atomic.Int32
	var err error
	h.sequencer, err = NewReviewSequencer(h.analysisCtx, 1, 8, func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		if request.Order.EpisodeNumber == 2 {
			secondReviewCalls.Add(1)
		}
		select {
		case <-release:
		case <-ctx.Done():
			return domain.CandidateEvaluation{}, nil
		}
		return review(ctx, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.sequencer.CloseAndWait)
	firstComplete, secondStarted := make(chan struct{}), make(chan struct{})
	var firstOnce, secondOnce sync.Once
	h.transcriber.onEmit = func(episode, index int) {
		if episode == 1 && index == len(h.transcriber.commitsByEp[1])-1 {
			firstOnce.Do(func() { close(firstComplete) })
		}
		if episode == 2 {
			secondOnce.Do(func() { close(secondStarted) })
		}
	}
	done := make(chan error, 1)
	go func() {
		_, runErr := h.run()
		done <- runErr
	}()
	t.Cleanup(func() {
		unblock()
		h.taskCancel()
	})
	select {
	case <-firstComplete:
	case <-time.After(5 * time.Second):
		t.Fatal("first episode did not finish transcription")
	}
	startedEarly := false
	select {
	case <-secondStarted:
		startedEarly = true
	case <-time.After(150 * time.Millisecond):
	}
	earlyReviews := secondReviewCalls.Load()
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("review release did not finish analysis")
	}
	if !startedEarly {
		t.Fatal("next episode did not start before prior reviews settled")
	}
	if earlyReviews != 0 || secondReviewCalls.Load() != 4 {
		t.Fatalf("batch review timing changed: early=%d total=%d", earlyReviews, secondReviewCalls.Load())
	}
	if !h.targetFlag.Load() {
		t.Fatal("first episode target was not reached")
	}
	for _, item := range h.selectedItems() {
		if item.EpisodeNumber != 1 {
			t.Fatalf("next episode selected after prior target: %+v", item)
		}
	}
}

func TestAnalyzeStreamingTargetSuppressesUnpublishedLaterFailure(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 1, workers: 1})
	h.transcriber.startErrByEp = map[int]error{2: errors.New("later episode failed before frontier")}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.TargetReached || outcome.EpisodeFailures != 0 || len(outcome.EpisodeErrors) != 0 {
		t.Fatalf("later unpublished failure changed target outcome: %+v", outcome)
	}
	if h.transcriber.callCount() != 2 {
		t.Fatalf("later transcription was not prefetched: calls=%d", h.transcriber.callCount())
	}
	checkpoint, err := h.store.LoadCheckpoint(streamIdentitySHA256(streamTestIdentity), h.executionSHA)
	if err != nil {
		t.Fatal(err)
	}
	if !checkpoint.Complete || checkpoint.TerminalReason != "eof" || checkpoint.CommittedThroughSec != 150 {
		t.Fatalf("later checkpoint overrode frontier EOF: %+v", checkpoint)
	}
	for _, item := range h.selectedItems() {
		if item.EpisodeNumber != 1 {
			t.Fatalf("later failed episode produced output: %+v", item)
		}
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingTargetSuppressesUnpublishedLaterPreparationFailure(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 1, workers: 1})
	h.preparer.errByEp = map[int]error{2: errors.New("later preparation failed before frontier")}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.TargetReached || outcome.EpisodeFailures != 0 || len(outcome.EpisodeErrors) != 0 {
		t.Fatalf("later unpublished preparation failure changed target outcome: %+v", outcome)
	}
	for _, item := range h.selectedItems() {
		if item.EpisodeNumber != 1 {
			t.Fatalf("later failed preparation produced output: %+v", item)
		}
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingLaterFatalWaitsForPriorFrontier(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, workers: 1})
	h.sequencer.CloseAndWait()
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	review := AudioTextReviewFunc(h.options, h.deps)
	var err error
	h.sequencer, err = NewReviewSequencer(h.analysisCtx, 1, 8, func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		select {
		case <-release:
		case <-ctx.Done():
			return domain.CandidateEvaluation{}, nil
		}
		return review(ctx, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.sequencer.CloseAndWait)
	h.transcriber.startErrByEp = map[int]error{2: transcript.ErrStreamingBackendUnavailable}
	done := make(chan error, 1)
	go func() {
		_, runErr := h.run()
		done <- runErr
	}()
	deadline := time.After(5 * time.Second)
	for h.transcriber.callCount() < 2 {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatal("later fatal was not computed while prior review was blocked")
		}
	}
	select {
	case err := <-done:
		t.Fatalf("later fatal bypassed prior frontier: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-done:
		if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
			t.Fatalf("later fatal error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("later fatal did not return after prior frontier settled")
	}
	selected := h.selectedItems()
	if len(selected) != 4 {
		t.Fatalf("prior frontier results were lost: %+v", selected)
	}
	for _, item := range selected {
		if item.EpisodeNumber != 1 {
			t.Fatalf("fatal later episode produced output: %+v", item)
		}
	}
	if maxActive := h.transcriber.maxActiveCalls(); maxActive > streamTestTranscriptionWorkers {
		t.Fatalf("concurrent streaming transcribers = %d, exceeds %d", maxActive, streamTestTranscriptionWorkers)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingRawTopUpStopsBeforeLaterCommit(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 1, min: 1, workers: 2})
	h.sequencer.CloseAndWait()
	review := AudioTextReviewFunc(h.options, h.deps)
	var laterReviews atomic.Int32
	var err error
	h.sequencer, err = NewReviewSequencer(h.analysisCtx, 2, 8, func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		if request.Order.EpisodeNumber == 2 {
			laterReviews.Add(1)
		}
		if request.Order.EpisodeNumber == 1 {
			return domain.CandidateEvaluation{}, nil
		}
		return review(ctx, request)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.sequencer.CloseAndWait)
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.TargetReached {
		t.Fatalf("raw TopUp did not reach target before later commit: %+v reviews=%d", outcome, laterReviews.Load())
	}
	selected := h.selectedItems()
	if len(selected) != 1 || selected[0].EpisodeNumber != 1 || !selected[0].CandidateFallback {
		t.Fatalf("raw TopUp selection mismatch: %+v", selected)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingUserCancelUnwindsCleanly(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, workers: 2, duration: 600, starts: longStreamStarts(15)})
	h.transcriber.onEmit = func(_ int, commitIndex int) {
		if commitIndex == 2 {
			h.taskCancel()
		}
	}
	outcome, err := h.run()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("user cancel error = %v", err)
	}
	if outcome.TargetReached || outcome.Exhausted || outcome.ProcessedEpisodes != 0 || outcome.UnprocessedEpisodes != 2 {
		t.Fatalf("canceled outcome mismatch: %+v", outcome)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingSilenceCommitFinalizesPendingCandidate(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1, duration: 150, starts: []float64{5}})
	item := audioTextTranscript(5).Items[0]
	h.transcriber.commitsByEp = map[int][]transcript.StreamCommit{1: {
		{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 15, Items: []domain.TranscriptItem{item}},
		{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 60},
		{EpisodeNumber: 1, Revision: 3, CommittedThroughSec: 150, Final: true},
	}}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Exhausted || outcome.ProcessedEpisodes != 1 {
		t.Fatalf("silence commit outcome mismatch: %+v", outcome)
	}
	if requests := len(h.scorer.orderedRequests()); requests != 1 {
		t.Fatalf("silence commit reviewed %d candidates, want 1", requests)
	}
	if h.selectedCount() != 1 {
		t.Fatalf("silence commit selected %d highlights, want 1", h.selectedCount())
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingBackendUnavailableFailsBeforeScoring(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, workers: 1})
	h.transcriber.startErrByEp = map[int]error{
		1: fmt.Errorf("%w: sidecar 与完整成功缓存均未命中", transcript.ErrStreamingBackendUnavailable),
	}
	outcome, err := h.run()
	if !errors.Is(err, transcript.ErrStreamingBackendUnavailable) {
		t.Fatalf("backend unavailable error = %v", err)
	}
	if len(h.scorer.orderedRequests()) != 0 {
		t.Fatalf("backend failure entered scoring: scores=%d", len(h.scorer.orderedRequests()))
	}
	if analyses := h.analyzer.callCount(); analyses > streamPreparationWorkers(cpucount.Physical()) {
		t.Fatalf("backend failure exceeded the bounded preparation window: analyses=%d", analyses)
	}
	if h.selectedCount() != 0 || outcome.ProcessedEpisodes != 0 || outcome.UnprocessedEpisodes != 2 {
		t.Fatalf("backend failure outcome mismatch: %+v selected=%d", outcome, h.selectedCount())
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingWindowUnstableFallsBackAndContinues(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2})
	h.transcriber.startErrByEp = map[int]error{
		1: fmt.Errorf("%w: native detail", transcript.ErrStreamWindowUnstable),
	}
	batchTranscript := audioTextTranscript(5, 45, 85, 125)
	batchTranscript.Source = "model-center:whisper-batch:test"
	batch := &fakePreparedTranscriber{transcript: batchTranscript}
	h.deps.TranscriberFactory = func(string) transcript.Transcriber { return batch }

	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Exhausted || outcome.TargetReached || outcome.ProcessedEpisodes != 2 ||
		outcome.EpisodeFailures != 0 || outcome.UnprocessedEpisodes != 0 || outcome.PreparationFailure != "" {
		t.Fatalf("window-unstable fallback outcome mismatch: %+v", outcome)
	}
	if h.transcriber.callCount() != 2 || len(batch.preparedCalls) != 1 || batch.preparedCalls[0].EpisodeNumber != 1 {
		t.Fatalf("fallback calls mismatch: stream=%d batch=%+v", h.transcriber.callCount(), batch.preparedCalls)
	}
	if len(h.selectedItems()) != 8 {
		t.Fatalf("fallback did not continue selection: %+v", h.selectedItems())
	}
}

func TestAnalyzeStreamingWindowUnstableFallbackCheckpoint(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1})
	h.transcriber.startErrByEp = map[int]error{
		1: fmt.Errorf("%w: native detail", transcript.ErrStreamWindowUnstable),
	}
	batchTranscript := audioTextTranscript(5, 45, 85, 125)
	batchTranscript.Source = "model-center:whisper-batch:test"
	h.deps.TranscriberFactory = func(string) transcript.Transcriber {
		return &fakePreparedTranscriber{transcript: batchTranscript}
	}

	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := h.store.LoadCheckpoint(streamIdentitySHA256(batchTranscript.Source), h.executionSHA)
	if err != nil {
		t.Fatal(err)
	}
	if !checkpoint.Complete || checkpoint.TerminalReason != "eof" || checkpoint.CommittedThroughSec != 150 || len(checkpoint.StableItems) != 4 {
		t.Fatalf("fallback checkpoint mismatch: %+v", checkpoint)
	}
}

func TestAnalyzeStreamingEpisodeFailureIsIsolatedAndSanitized(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, workers: 1})
	h.transcriber.startErrByEp = map[int]error{
		1: errors.New("whisper stderr sk-test-secret 台词正文 C:\\private\\episode.wav"),
	}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Exhausted || outcome.ProcessedEpisodes != 1 || outcome.EpisodeFailures != 1 || len(outcome.EpisodeErrors) != 1 {
		t.Fatalf("episode isolation mismatch: %+v", outcome)
	}
	if !strings.Contains(outcome.EpisodeErrors[0], scoring.CodeTranscriptFailed) {
		t.Fatalf("episode error lost the stable classification: %v", outcome.EpisodeErrors)
	}
	for _, forbidden := range []string{"sk-test-secret", "台词正文", "private", "whisper stderr"} {
		if strings.Contains(outcome.EpisodeErrors[0], forbidden) {
			t.Fatalf("episode error leaked %q: %v", forbidden, outcome.EpisodeErrors)
		}
	}
	selected := h.selectedItems()
	if len(selected) != 4 {
		t.Fatalf("surviving episode selected %d highlights", len(selected))
	}
	for _, item := range selected {
		if item.EpisodeNumber != 2 {
			t.Fatalf("failed episode produced output: %+v", item)
		}
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingCandidateFailureContinuesSearch(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 2})
	h.scorer.failByID = map[int]error{1: scoring.NewStableError(scoring.ErrorKindUnauthorized, "sensitive provider detail")}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Exhausted || outcome.ProcessedEpisodes != 1 || h.selectedCount() != 3 {
		t.Fatalf("candidate failure was not isolated: %+v selected=%d", outcome, h.selectedCount())
	}
	summary := h.coordinator.Summary(true)
	if summary.CandidateFailures["ai_error"] != 1 || summary.Candidates != 4 {
		t.Fatalf("candidate failure summary mismatch: %+v", summary)
	}
	for _, warning := range outcome.Warnings {
		if strings.Contains(warning, "sensitive") {
			t.Fatalf("provider detail leaked into warnings: %v", outcome.Warnings)
		}
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingOutputFailureAbortsAnalysis(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1, duration: 600, starts: longStreamStarts(15)})
	outputFailure := errors.New("output queue rejected the version")
	h.extraOnSelected = func(context.Context, catalog.Selected) error { return outputFailure }
	outcome, err := h.run()
	if !errors.Is(err, outputFailure) {
		t.Fatalf("output failure error = %v", err)
	}
	if outcome.TargetReached || outcome.Exhausted {
		t.Fatalf("output failure claimed a terminal success: %+v", outcome)
	}
	if h.taskCtx.Err() != nil {
		t.Fatal("output failure canceled the task context")
	}
	if h.analysisCtx.Err() == nil {
		t.Fatal("output failure did not stop the analysis")
	}
	if h.selectedCount() != 1 {
		t.Fatalf("output failure selection count = %d", h.selectedCount())
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingScorerUnavailableReportsPreparationFailure(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, workers: 1})
	h.deps.Scorer = nil
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if outcome.PreparationFailure != "ai_unavailable" || outcome.UnprocessedEpisodes != 2 ||
		outcome.ProcessedEpisodes != 0 || outcome.Exhausted || outcome.TargetReached {
		t.Fatalf("ai_unavailable outcome mismatch: %+v", outcome)
	}
	if len(outcome.Warnings) != 1 || outcome.Warnings[0] != "AI 未配置：未启动转写，也未导出未经审核的候选" {
		t.Fatalf("ai_unavailable warning mismatch: %v", outcome.Warnings)
	}
	if h.media.probes != 0 || h.preparer.callCount() != 0 || h.analyzer.callCount() != 0 || h.transcriber.callCount() != 0 {
		t.Fatal("ai_unavailable started media or transcription work")
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingConcurrentScheduleMatchesSerialOracle(t *testing.T) {
	for episodeCount := 1; episodeCount <= 5; episodeCount++ {
		for candidateCount := 0; candidateCount <= 5; candidateCount++ {
			t.Run(fmt.Sprintf("episodes_%d_candidates_%d", episodeCount, candidateCount), func(t *testing.T) {
				baseline := runtime.NumGoroutine()
				starts := []float64{}
				if candidateCount > 0 {
					starts = longStreamStarts(candidateCount)
				}
				duration := math.Max(150, float64(candidateCount)*40+30)
				workers := 1 + (episodeCount+candidateCount)%4
				h := newStreamHarness(t, streamHarnessConfig{
					episodes: episodeCount, workers: workers, duration: duration, starts: starts,
				})
				random := rand.New(rand.NewSource(int64(episodeCount*100 + candidateCount)))
				prepareDelays := map[int]time.Duration{}
				reviewDelays := map[CandidateOrder]time.Duration{}
				for episode := 1; episode <= episodeCount; episode++ {
					prepareDelays[episode] = time.Duration(random.Intn(800)) * time.Microsecond
					for candidate := 0; candidate < candidateCount; candidate++ {
						reviewDelays[CandidateOrder{EpisodeNumber: episode, CandidateIndex: candidate}] = time.Duration(random.Intn(1200)) * time.Microsecond
					}
				}
				h.preparer.onPrepare = func(ctx context.Context, request audio.AudioPrepareRequest) error {
					select {
					case <-time.After(prepareDelays[request.EpisodeNumber]):
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				h.transcriber.onEmit = func(episode, index int) {
					delay := time.Duration((episode*13+index*7+candidateCount)%5) * 150 * time.Microsecond
					select {
					case <-time.After(delay):
					case <-h.analysisCtx.Done():
					}
				}
				h.sequencer.CloseAndWait()
				review := AudioTextReviewFunc(h.options, h.deps)
				var requestMu sync.Mutex
				requests := []ReviewRequest{}
				var err error
				h.sequencer, err = NewReviewSequencer(h.analysisCtx, workers, workers*2, func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
					requestMu.Lock()
					requests = append(requests, request)
					requestMu.Unlock()
					select {
					case <-time.After(reviewDelays[request.Order]):
					case <-ctx.Done():
						return domain.CandidateEvaluation{}, nil
					}
					return review(ctx, request)
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(h.sequencer.CloseAndWait)

				outcome, err := h.run()
				if err != nil {
					t.Fatal(err)
				}
				expectedOrders := []CandidateOrder{}
				for episode := 1; episode <= episodeCount; episode++ {
					for candidate := 0; candidate < candidateCount; candidate++ {
						expectedOrders = append(expectedOrders, CandidateOrder{EpisodeNumber: episode, CandidateIndex: candidate})
					}
				}
				requestMu.Lock()
				captured := append([]ReviewRequest{}, requests...)
				requestMu.Unlock()
				sort.Slice(captured, func(i, j int) bool { return captured[i].sequence < captured[j].sequence })
				if len(captured) != len(expectedOrders) {
					t.Fatalf("review count=%d, serial oracle=%d", len(captured), len(expectedOrders))
				}
				for index, expected := range expectedOrders {
					request := captured[index]
					if request.sequence != uint64(index) || request.Order != expected {
						t.Fatalf("review order changed at %d: sequence=%d order=%+v want=%+v", index, request.sequence, request.Order, expected)
					}
					if request.Episode.EpisodeNumber != expected.EpisodeNumber || request.Candidate.Segment.EpisodeNumber != expected.EpisodeNumber ||
						request.Transcript.Source != streamTestIdentity || request.DurationSec != duration || request.Audio.DurationSec != duration {
						t.Fatalf("review input changed at %d: %+v", index, request)
					}
				}
				selected := h.selectedItems()
				if len(selected) != len(expectedOrders) {
					t.Fatalf("selected count=%d, serial oracle=%d", len(selected), len(expectedOrders))
				}
				for index, expected := range expectedOrders {
					item := selected[index]
					wantStart := float64(expected.CandidateIndex*40 + 5)
					if item.Seq != index+1 || item.EpisodeNumber != expected.EpisodeNumber || item.StartSec != wantStart || item.EndSec != wantStart+10 {
						t.Fatalf("selection differs from serial oracle at %d: %+v", index, item)
					}
				}
				if !outcome.Exhausted || outcome.TargetReached || outcome.ProcessedEpisodes != episodeCount ||
					outcome.EpisodeFailures != 0 || outcome.UnprocessedEpisodes != 0 {
					t.Fatalf("outcome differs from serial oracle: %+v", outcome)
				}
				summary := h.coordinator.Summary(true)
				if summary.Candidates != len(expectedOrders) || summary.AcceptedEvents != len(expectedOrders) ||
					summary.SelectedEvents != len(expectedOrders) || len(summary.CandidateAudits) != len(expectedOrders) {
					t.Fatalf("summary differs from serial oracle: %+v", summary)
				}
				for episode := 1; episode <= episodeCount; episode++ {
					if got := h.transcriber.optionsByEp[episode]; got != h.options.Stream {
						t.Fatalf("episode %d stream options changed: %+v want %+v", episode, got, h.options.Stream)
					}
				}
				if maxActive := h.transcriber.maxActiveCalls(); maxActive > streamTestTranscriptionWorkers {
					t.Fatalf("concurrent streaming transcribers=%d, exceeds %d", maxActive, streamTestTranscriptionWorkers)
				}
				assertNoStreamGoroutineLeak(t, baseline)
			})
		}
	}
}

func TestAnalyzeStreamingEpisodeLimitsKeepSerialOrder(t *testing.T) {
	t.Run("每集上限", func(t *testing.T) {
		h := newStreamHarness(t, streamHarnessConfig{episodes: 3, max: 1, workers: 4})
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		selected := h.selectedItems()
		if len(selected) != 3 {
			t.Fatalf("max per episode selected=%d, want 3", len(selected))
		}
		for index, item := range selected {
			if item.EpisodeNumber != index+1 || item.StartSec != 5 {
				t.Fatalf("max per episode order changed: %+v", selected)
			}
		}
	})
	t.Run("全局目标为后集保留保底", func(t *testing.T) {
		h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 2, min: 1, workers: 4})
		outcome, err := h.run()
		if err != nil {
			t.Fatal(err)
		}
		selected := h.selectedItems()
		if !outcome.TargetReached || len(selected) != 2 || selected[0].EpisodeNumber != 1 || selected[1].EpisodeNumber != 2 {
			t.Fatalf("target reservation changed: outcome=%+v selected=%+v", outcome, selected)
		}
	})
	t.Run("关闭评分选择仍按集直裁", func(t *testing.T) {
		h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 3, workers: 4})
		h.options.ScoringSelectionDisabled = true
		outcome, err := h.run()
		if err != nil {
			t.Fatal(err)
		}
		selected := h.selectedItems()
		if !outcome.TargetReached || len(selected) != 3 || len(h.scorer.orderedRequests()) != 0 {
			t.Fatalf("disabled selection changed: outcome=%+v selected=%+v", outcome, selected)
		}
		for _, item := range selected {
			if item.EpisodeNumber != 1 || !item.CandidateFallback {
				t.Fatalf("later direct cut bypassed target: %+v", selected)
			}
		}
	})
}

func TestAnalyzeStreamingRejectsInvalidRoutes(t *testing.T) {
	for _, test := range []struct {
		name    string
		mutate  func(h *streamHarness)
		want    func(error) bool
		wantMsg string
	}{
		{name: "wrong chain", mutate: func(h *streamHarness) { h.options.AnalysisChain = domain.AnalysisChainAudioTextV1 },
			want: func(err error) bool {
				var scoringError *scoring.Error
				return errors.As(err, &scoringError) && scoringError.Code == scoring.CodeAnalysisChainInvalid
			}},
		{name: "legacy vision", mutate: func(h *streamHarness) { h.deps.VisionEnabled = true },
			want: func(err error) bool {
				var scoringError *scoring.Error
				return errors.As(err, &scoringError) && scoringError.Code == scoring.CodeAmbiguousExecution
			}},
		{name: "missing audio route", mutate: func(h *streamHarness) { h.deps.AudioPreparer = nil },
			want: func(err error) bool {
				var scoringError *scoring.Error
				return errors.As(err, &scoringError) && scoringError.Code == scoring.CodeAudioAnalysisFailed
			}},
		{name: "missing streaming factory", mutate: func(h *streamHarness) { h.deps.StreamingTranscriberFactory = nil },
			want: func(err error) bool { return errors.Is(err, ErrStreamingRouteInvalid) }},
		{name: "non configurable analyzer", mutate: func(h *streamHarness) { h.deps.AudioAnalyzer = &fakePipelineAnalyzer{} },
			want: func(err error) bool { return errors.Is(err, ErrStreamingRouteInvalid) }},
		{name: "invalid execution identity", mutate: func(h *streamHarness) { h.executionSHA = "not-a-digest" },
			want: func(err error) bool { return errors.Is(err, ErrStreamingRouteInvalid) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			baseline := runtime.NumGoroutine()
			h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1})
			test.mutate(h)
			_, err := h.run()
			if err == nil || !test.want(err) {
				t.Fatalf("route error = %v", err)
			}
			if h.media.probes != 0 || h.transcriber.callCount() != 0 {
				t.Fatal("invalid route started analysis work")
			}
			assertNoStreamGoroutineLeak(t, baseline)
		})
	}
}

func TestAnalyzeStreamingReportsOnlyExistingStageStrings(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 2})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	allowed := map[Stage]bool{
		StagePrepare: true, StageTranscribe: true, StageRecall: true,
		StageScore: true, StageSelect: true, StageSourceExport: true,
	}
	seen := map[Stage]bool{}
	for _, stage := range h.recordedStages() {
		if !allowed[stage] {
			t.Fatalf("streaming reported an unknown stage %q", stage)
		}
		seen[stage] = true
	}
	for _, required := range []Stage{StagePrepare, StageTranscribe, StageScore, StageSelect} {
		if !seen[required] {
			t.Fatalf("streaming never reported stage %q", required)
		}
	}
	if seen[StageRecall] {
		t.Fatal("streaming transcription must not keep reporting recall while decoding")
	}
	for _, message := range h.recordedStageMessages() {
		if strings.Contains(message, "已转写 ") {
			t.Fatalf("streaming exposed a stable commit point as transcription progress: %q", message)
		}
	}
	if StagePrepare != "highlight_prepare" || StageTranscribe != "highlight_transcribe" ||
		StageRecall != "highlight_recall" || StageScore != "highlight_score" ||
		StageSelect != "highlight_select" || StageSourceExport != "highlight_source_export" {
		t.Fatal("stage constant values changed")
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingDrainErrorNotMaskedByConcurrentCancel(t *testing.T) {
	baseline := runtime.NumGoroutine()
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1, duration: 600, starts: longStreamStarts(15)})
	outputFailure := errors.New("output queue rejected the version")
	h.extraOnSelected = func(context.Context, catalog.Selected) error {
		h.taskCancel()
		return outputFailure
	}
	outcome, err := h.run()
	if !errors.Is(err, outputFailure) {
		t.Fatalf("drain error was masked by cancellation: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("concurrent cancellation was not surfaced: %v", err)
	}
	if outcome.TargetReached || outcome.Exhausted {
		t.Fatalf("drain error claimed a terminal success: %+v", outcome)
	}
	assertNoStreamGoroutineLeak(t, baseline)
}
