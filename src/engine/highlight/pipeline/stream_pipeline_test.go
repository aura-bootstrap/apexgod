package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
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
)

const streamTestIdentity = "whisper-local:stream-test"

type fakeStreamingTranscriber struct {
	mu           sync.Mutex
	identity     string
	commitsByEp  map[int][]transcript.StreamCommit
	startErrByEp map[int]error
	onEmit       func(episodeNumber, commitIndex int)
	emitted      int
	calls        []int
}

func (f *fakeStreamingTranscriber) Identity() string { return f.identity }

func (f *fakeStreamingTranscriber) TranscribeStream(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, options transcript.StreamOptions, emit func(transcript.StreamCommit) error) error {
	f.mu.Lock()
	f.calls = append(f.calls, episode.EpisodeNumber)
	startErr := f.startErrByEp[episode.EpisodeNumber]
	commits := f.commitsByEp[episode.EpisodeNumber]
	f.mu.Unlock()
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
	return ctx.Err()
}

func (f *fakeStreamingTranscriber) emittedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.emitted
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
	h.execution = catalog.Execution{
		DevelopmentConfigVersion: 1,
		AnalysisChain:            domain.AnalysisChainAudioTextStreamV1,
		AudioFeatureSchema:       domain.AudioFeatureSchemaV1,
		PromptVersion:            domain.AudioTextPromptV1,
		ModelExecution:           domain.ModelExecutionLocal,
		ScoreRoute:               domain.ScoreRouteLoopback,
		LocalConfigVersion:       1,
		LocalConfigSHA256:        strings.Repeat("a", 64),
	}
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
		Target:   config.target,
		Analysis: h.options.Analysis,
		Summary:  seed,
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

func TestAnalyzeStreamingFirstHighlightSelectedBeforeTranscriptionCompletes(t *testing.T) {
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
		case <-time.After(5 * time.Second):
		}
	}
	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !selectedDuringTranscription.Load() {
		t.Fatal("first highlight was not selected while transcription was still running")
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
	if summary.CandidateFallbackEvents != 2 || summary.SelectedEvents != 2 || summary.TargetShortfall != 0 {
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
				episodes: 1, workers: workers, duration: 1200, starts: longStreamStarts(30),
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
			if secondEmitted >= 31 {
				t.Fatalf("producer pushed the whole episode through a blocked queue: emitted=%d", secondEmitted)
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
	// 达标取消与假转写器之间没有同步点：假转写器瞬间发完全部提交，而
	// coordinator.Commit 需要真实的目录写入才能触发 OnTargetReached，因此当前
	// 剧集在本次取消生效前发完多少条提交是不确定的。设计只要求取消 analysisCtx
	// 且不再开始后续剧集，不要求当前剧集必须在某一具体提交处被截断。
	if h.transcriber.callCount() > 1 {
		t.Fatalf("transcription continued into a new episode after target: episodes=%d",
			h.transcriber.callCount())
	}
	assertNoStreamGoroutineLeak(t, baseline)
}

func TestAnalyzeStreamingWaitsForEpisodeReviewsBeforeNextEpisode(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 2, target: 1, workers: 1})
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
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("review release did not finish analysis")
	}
	if startedEarly || h.transcriber.callCount() != 1 || !h.targetFlag.Load() {
		t.Fatalf("next episode started before prior reviews settled: early=%v calls=%d target=%v", startedEarly, h.transcriber.callCount(), h.targetFlag.Load())
	}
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
	if len(h.scorer.orderedRequests()) != 0 || h.analyzer.callCount() > 1 {
		t.Fatalf("backend failure scored or continued: scores=%d analyses=%d",
			len(h.scorer.orderedRequests()), h.analyzer.callCount())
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
	stableProgress := false
	for _, message := range h.recordedStageMessages() {
		if strings.Contains(message, "流式转写中（已转写 ") {
			stableProgress = true
			break
		}
	}
	if !stableProgress {
		t.Fatalf("streaming never exposed stable transcript progress: %v", h.recordedStageMessages())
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
