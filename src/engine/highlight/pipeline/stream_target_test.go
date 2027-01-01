package pipeline

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
)

// centerExecutionFixture 构造唯一合法的执行身份:中心链 + schema2 冻结导出。
func centerExecutionFixture(chain domain.AnalysisChain) catalog.Execution {
	policy := domain.DraftExportPolicy()
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		panic(err)
	}
	return catalog.Execution{
		AnalysisChain: chain, AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:  domain.AudioTextPromptV1,
		ModelExecution: domain.ModelExecutionCenter, ScoreRoute: domain.ScoreRouteCenter,
		Center: &catalog.CenterExecutionIdentity{
			SnapshotSHA256: strings.Repeat("a", 64),
			Export: domain.FrozenExport{
				DurationSec: 60, Policy: policy,
				PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: 7, SHA256: hash},
			},
		},
	}
}

func newStreamTargetTest(t *testing.T, options TargetCoordinatorOptions) (*TargetCoordinator, *catalog.StreamStore, string) {
	t.Helper()
	root := t.TempDir()
	source := root + "/episode.mp4"
	if err := os.WriteFile(source, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := catalog.NewStreamStore(root)
	execution := centerExecutionFixture(domain.AnalysisChainAudioTextStreamV1)
	if _, err := store.Create("stream-task", strings.Repeat("b", 64), execution); err != nil {
		t.Fatal(err)
	}
	coordinator, err := NewTargetCoordinator(store, options)
	if err != nil {
		t.Fatal(err)
	}
	return coordinator, store, source
}

func resolvedStreamResult(sequence uint64, source string, highlights ...domain.HighlightSegment) ReviewResult {
	decisions := make([]domain.EventDecision, 0, len(highlights))
	for index, highlight := range highlights {
		title := highlight.Title
		score := highlight.FinalScore
		decisions = append(decisions, domain.EventDecision{
			EventIndex: index + 1, Outcome: "accepted", Reason: highlight.Reason,
			Title: &title, HighlightScore: &score,
		})
	}
	return ReviewResult{
		Sequence: sequence, Order: CandidateOrder{EpisodeNumber: 1, CandidateIndex: int(sequence)}, SourcePath: source,
		Candidate:  domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 100},
		Evaluation: domain.CandidateEvaluation{Highlights: highlights, Decisions: decisions},
	}
}

func streamHighlight(start, end, score float64, title string) domain.HighlightSegment {
	return domain.HighlightSegment{EpisodeNumber: 1, StartSec: start, EndSec: end, FinalScore: score, Title: title, Reason: "完整冲突", Tags: []string{"剧情"}}
}

func TestTargetCoordinatorConsumesOutOfOrderResultsInAllocationOrder(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{})
	later := resolvedStreamResult(1, source, streamHighlight(50, 60, 0.99, "后候选"))
	selected, err := coordinator.Commit(context.Background(), later)
	if err != nil || len(selected) != 0 {
		t.Fatalf("out-of-order result committed early: %+v %v", selected, err)
	}
	first := resolvedStreamResult(0, source,
		streamHighlight(30, 40, 0.70, "首候选第二事件时间"),
		streamHighlight(10, 20, 0.80, "首候选第一事件时间"),
	)
	first.Evaluation.Highlights[0], first.Evaluation.Highlights[1] = first.Evaluation.Highlights[1], first.Evaluation.Highlights[0]
	selected, err = coordinator.Commit(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	titles := []string{}
	for _, item := range selected {
		titles = append(titles, item.Title)
	}
	want := []string{"首候选第一事件时间", "首候选第二事件时间", "后候选"}
	if !reflect.DeepEqual(titles, want) {
		t.Fatalf("allocation/event order changed: got %v want %v", titles, want)
	}
	for index, item := range selected {
		if item.Seq != index+1 {
			t.Fatalf("sequence is not contiguous: %+v", selected)
		}
	}
	if summary := coordinator.Summary(true); summary.SelectedEvents != 3 || summary.TargetShortfall != 0 {
		t.Fatalf("target=0 was truncated or short: %+v", summary)
	}
}

func TestTargetCoordinatorReachedTargetCancelsOnlyAnalysisAndDropsInflight(t *testing.T) {
	var targetCalls atomic.Int32
	var outputCalls atomic.Int32
	var store *catalog.StreamStore
	coordinator, persistedStore, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 2,
		OnTargetReached: func() {
			targetCalls.Add(1)
		},
		OnSelected: func(_ context.Context, item catalog.Selected) error {
			outputCalls.Add(1)
			persisted, err := store.Load()
			if err != nil {
				return err
			}
			if len(persisted.Selected) != item.Seq {
				return errors.New("output started before catalog append")
			}
			return nil
		},
	})
	store = persistedStore
	result := resolvedStreamResult(0, source,
		streamHighlight(1, 10, 0.7, "第一"),
		streamHighlight(20, 30, 0.8, "第二"),
		streamHighlight(40, 50, 0.9, "不应补位"),
	)
	selected, err := coordinator.Commit(context.Background(), result)
	if err != nil || len(selected) != 2 {
		t.Fatalf("target commit = %+v %v", selected, err)
	}
	if !coordinator.TargetReached() || targetCalls.Load() != 1 || outputCalls.Load() != 2 {
		t.Fatalf("target/output callbacks = %v/%d/%d", coordinator.TargetReached(), targetCalls.Load(), outputCalls.Load())
	}
	inflight, err := coordinator.Commit(context.Background(), resolvedStreamResult(1, source, streamHighlight(60, 70, 1, "在途结果")))
	if err != nil || len(inflight) != 0 || outputCalls.Load() != 2 {
		t.Fatalf("inflight result was not discarded: %+v %v", inflight, err)
	}
	if summary := coordinator.Summary(false); summary.SelectedEvents != 2 || summary.TargetShortfall != 0 {
		t.Fatalf("reached target summary = %+v", summary)
	}
}

func TestTargetCoordinatorGlobalTargetStopsWithoutLaterEpisodeMinimum(t *testing.T) {
	var targetCalls atomic.Int32
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 1, EpisodeCount: 2, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 5,
		OnTargetReached: func() { targetCalls.Add(1) },
	})
	selected, err := coordinator.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(1, 10, 0.9, "第一集首条")))
	if err != nil || len(selected) != 1 || !coordinator.TargetReached() || targetCalls.Load() != 1 {
		t.Fatalf("global target did not stop at first selection: %+v %v reached=%v calls=%d", selected, err, coordinator.TargetReached(), targetCalls.Load())
	}
	inflight, err := coordinator.Commit(context.Background(), resolvedStreamResult(1, source, streamHighlight(20, 30, 0.8, "不应补位")))
	if err != nil || len(inflight) != 0 {
		t.Fatalf("inflight selection continued after target: %+v %v", inflight, err)
	}
	if summary := coordinator.Summary(false); summary.Target != 1 || summary.SelectedEvents != 1 || summary.TargetShortfall != 0 {
		t.Fatalf("global target summary = %+v", summary)
	}
}

func TestTargetCoordinatorReservesMinimumForLaterEpisodes(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 2, EpisodeCount: 2, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 5,
	})
	first := resolvedStreamResult(0, source,
		streamHighlight(1, 10, 0.99, "第一集保底"),
		streamHighlight(20, 30, 0.98, "第一集不能占用第二集名额"),
	)
	selected, err := coordinator.Commit(context.Background(), first)
	if err != nil || len(selected) != 1 || coordinator.TargetReached() {
		t.Fatalf("first episode consumed reserved slots: %+v %v", selected, err)
	}
	second := resolvedStreamResult(1, source, domain.HighlightSegment{
		EpisodeNumber: 2, StartSec: 1, EndSec: 10, FinalScore: 0.7, Title: "第二集保底", Reason: "完整冲突",
	})
	second.Order.EpisodeNumber = 2
	second.Candidate.EpisodeNumber = 2
	selected, err = coordinator.Commit(context.Background(), second)
	if err != nil || len(selected) != 1 || !coordinator.TargetReached() {
		t.Fatalf("later episode minimum did not complete target: %+v %v", selected, err)
	}
	summary := coordinator.Summary(true)
	if summary.SelectedEvents != 2 || summary.TargetShortfall != 0 {
		t.Fatalf("reserved target summary = %+v", summary)
	}
}

func TestTargetCoordinatorReportsEpisodeMinimumShortfall(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 2, EpisodeCount: 2, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 5,
	})
	if _, err := coordinator.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(1, 10, 0.9, "唯一片段"))); err != nil {
		t.Fatal(err)
	}
	summary := coordinator.Summary(true)
	if summary.TargetShortfall != 1 || coordinator.TargetReached() {
		t.Fatalf("missing episode claimed target reached: %+v", summary)
	}
	shortfalls := coordinator.EpisodeMinimumShortfalls()
	if len(shortfalls) != 1 || shortfalls[2] != 1 {
		t.Fatalf("episode shortfalls = %v", shortfalls)
	}
}

func TestTargetCoordinatorDeduplicatesBeforePerEpisodeLimit(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{MaxHighlightsPerEpisode: 1})
	for _, result := range []ReviewResult{
		resolvedStreamResult(0, source, streamHighlight(10, 20, 0.7, "保留")),
		resolvedStreamResult(1, source, streamHighlight(11, 19, 0.99, "重复")),
		resolvedStreamResult(2, source, streamHighlight(30, 40, 0.9, "每集超限")),
	} {
		if _, err := coordinator.Commit(context.Background(), result); err != nil {
			t.Fatal(err)
		}
	}
	summary := coordinator.Summary(true)
	if summary.SelectedEvents != 1 || summary.DuplicateEvents != 1 || summary.LimitedEvents != 1 {
		t.Fatalf("dedup/limit summary = %+v", summary)
	}
}

func TestTargetCoordinatorResolvedFailuresContinueAndReportRealShortfall(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 3})
	failed := resolvedStreamResult(0, source)
	failed.Evaluation.Failure = "ai_error"
	failed.Evaluation.FailureDiagnostic = &domain.CandidateFailureDiagnostic{Stage: "scoring", Code: "center_llama_load_failed", WindowEndSec: 100}
	empty := resolvedStreamResult(1, source)
	lowScore := resolvedStreamResult(2, source)
	lowScore.Evaluation.Decisions = []domain.EventDecision{{EventIndex: 1, Outcome: "low_score", Reason: "低分"}}
	for _, result := range []ReviewResult{failed, empty, lowScore, resolvedStreamResult(3, source, streamHighlight(1, 10, 0.8, "唯一合格"))} {
		if _, err := coordinator.Commit(context.Background(), result); err != nil {
			t.Fatal(err)
		}
	}
	if summary := coordinator.Summary(false); summary.TargetShortfall != 0 {
		t.Fatalf("unfinished input claimed a real shortfall: %+v", summary)
	}
	summary := coordinator.Summary(true)
	if summary.SelectedEvents != 1 || summary.TargetShortfall != 2 || summary.CandidateFailures["ai_error"] != 1 || summary.CandidatesWithoutEvents != 1 {
		t.Fatalf("exhausted summary = %+v", summary)
	}
	failed.Evaluation.FailureDiagnostic.Code = "mutated"
	if diagnostic := summary.CandidateAudits[0].FailureDiagnostic; diagnostic == nil || diagnostic.Stage != "scoring" || diagnostic.Code != "center_llama_load_failed" || diagnostic.WindowEndSec != 100 {
		t.Fatal("stream summary lost or aliased safe failure diagnostic")
	}
}

func TestTargetCoordinatorOutputFailureDoesNotReleaseReservedSlot(t *testing.T) {
	coordinator, store, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 1,
		OnSelected: func(context.Context, catalog.Selected) error {
			return errors.New("output failed")
		},
	})
	selected, err := coordinator.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(1, 10, 0.8, "已预留")))
	if err == nil || len(selected) != 1 || !coordinator.TargetReached() {
		t.Fatalf("output failure released target slot: %+v %v", selected, err)
	}
	persisted, loadErr := store.Load()
	if loadErr != nil || len(persisted.Selected) != 1 {
		t.Fatalf("catalog reservation missing after output failure: %+v %v", persisted, loadErr)
	}
}

func TestTargetCoordinatorResumeCountsPersistedSelectionsAndDuplicates(t *testing.T) {
	coordinator, store, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 2})
	if _, err := coordinator.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(10, 20, 0.8, "已持久化"))); err != nil {
		t.Fatal(err)
	}
	resumed, err := NewTargetCoordinator(store, TargetCoordinatorOptions{Target: 2})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.SelectedCount() != 1 {
		t.Fatalf("persisted target slot missing: %d", resumed.SelectedCount())
	}
	if _, err := resumed.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(11, 19, 0.9, "重复"))); err != nil {
		t.Fatal(err)
	}
	selected, err := resumed.Commit(context.Background(), resolvedStreamResult(1, source, streamHighlight(30, 40, 0.8, "新高光")))
	if err != nil || len(selected) != 1 || !resumed.TargetReached() {
		t.Fatalf("resume did not preserve first-qualified semantics: %+v %v", selected, err)
	}
	if summary := resumed.Summary(true); summary.SelectedEvents != 2 || summary.DuplicateEvents != 1 {
		t.Fatalf("resume summary = %+v", summary)
	}
}

func TestReviewSequencerAllowsConcurrentCompletionWithStableSequence(t *testing.T) {
	releaseFirst := make(chan struct{})
	review := func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		if request.Order.CandidateIndex == 0 {
			select {
			case <-releaseFirst:
			case <-ctx.Done():
			}
		}
		return domain.CandidateEvaluation{Highlights: []domain.HighlightSegment{}, Decisions: []domain.EventDecision{}}, nil
	}
	sequencer, err := NewReviewSequencer(context.Background(), 2, 2, review)
	if err != nil {
		t.Fatal(err)
	}
	for index := range 2 {
		sequence, err := sequencer.Submit(context.Background(), ReviewRequest{Order: CandidateOrder{EpisodeNumber: 1, CandidateIndex: index}})
		if err != nil || sequence != uint64(index) {
			t.Fatalf("submit %d = %d, %v", index, sequence, err)
		}
	}
	first := <-sequencer.Results()
	if first.Sequence != 1 {
		t.Fatalf("later worker did not finish first: %+v", first)
	}
	close(releaseFirst)
	second := <-sequencer.Results()
	if second.Sequence != 0 {
		t.Fatalf("sequence identity changed: %+v", second)
	}
	sequencer.CloseAndWait()
	sequencer.CloseAndWait()
	if _, open := <-sequencer.Results(); open {
		t.Fatal("results remained open after CloseAndWait")
	}
}

func TestReviewSequencerBackpressureRespondsToCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	review := func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return domain.CandidateEvaluation{}, nil
	}
	sequencer, err := NewReviewSequencer(context.Background(), 1, 1, review)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sequencer.Submit(context.Background(), ReviewRequest{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("review worker did not start")
	}
	if _, err := sequencer.Submit(context.Background(), ReviewRequest{Order: CandidateOrder{CandidateIndex: 1}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := sequencer.Submit(ctx, ReviewRequest{Order: CandidateOrder{CandidateIndex: 2}})
		result <- err
	}()
	select {
	case err := <-result:
		t.Fatalf("bounded submit did not apply backpressure: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked submit did not cancel: %v", err)
	}
	close(release)
	// CloseAndWait requires a live consumer: the first two submitted reviews
	// still complete after release, so drain them before shutting down.
	for range 2 {
		select {
		case <-sequencer.Results():
		case <-time.After(2 * time.Second):
			t.Fatal("completed review result was never delivered")
		}
	}
	sequencer.CloseAndWait()
}

func TestAudioTextReviewFuncUsesStreamSnapshotThresholds(t *testing.T) {
	options := audioTextOptions(t, 1)
	options.AnalysisChain = domain.AnalysisChainAudioTextStreamV1
	options.MinHighlightScore = 0.1
	options.MinCompletenessScore = 0.2
	transcript := audioTextTranscript(5)
	units := analysis.BuildSpeechUnitsWithOptions(transcript, options.Analysis)
	startID, endID := units[0].ID, units[0].ID
	scorer := &audioTextScorer{eventsByID: map[int][]*scoring.RawEvent{0: {{
		HighlightScore: 0.65, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		HookScore: 0.9, CompletenessScore: 0.75, StartUnitID: &startID, EndUnitID: &endID,
		Title: "流式门槛", Reason: "使用快照实际门槛", Tags: []string{"剧情"}, IncludeInCompilation: true,
	}}}}
	review := AudioTextReviewFunc(options, Dependencies{Scorer: scorer})
	evaluation, diagnostics := review(context.Background(), ReviewRequest{
		Order: CandidateOrder{EpisodeNumber: 1}, Episode: domain.Episode{EpisodeNumber: 1, VideoPath: "episode.mp4"},
		Transcript: transcript, Candidate: analysis.AudioCandidate{Segment: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 20}, EligibleUnits: units},
		Audio: audioTextAnalysis(1, 30, transcript), DurationSec: 30,
	})
	if evaluation.Failure != "" || len(evaluation.Highlights) != 1 {
		t.Fatalf("stream snapshot thresholds were clamped: %+v %v", evaluation, diagnostics)
	}
	requests := scorer.orderedRequests()
	if len(requests) != 1 || requests[0].AnalysisChain != domain.AnalysisChainAudioTextStreamV1 || requests[0].MinHighlightScore != 0.1 || requests[0].MinCompletenessScore != 0.2 {
		t.Fatalf("stream scoring request = %+v", requests)
	}
}

func TestTargetCoordinatorTopsUpRejectedEventsToEpisodeMinimum(t *testing.T) {
	coordinator, store, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 5, EpisodeCount: 1, MinHighlightsPerEpisode: 2})
	result := resolvedStreamResult(0, source, streamHighlight(10, 20, 0.9, "合格"))
	result.Evaluation.FallbackHighlights = []domain.HighlightSegment{
		streamHighlight(30, 40, 0.6, "低分A"),
		streamHighlight(50, 60, 0.5, "低分B"),
	}
	selected, err := coordinator.Commit(context.Background(), result)
	if err != nil {
		t.Fatal(err)
	}
	titles := []string{}
	for _, item := range selected {
		titles = append(titles, item.Title)
	}
	if !reflect.DeepEqual(titles, []string{"合格", "低分A"}) {
		t.Fatalf("硬保底未优先合格事件再按分数补足到保底数: %v", titles)
	}
	persisted, err := store.Load()
	if err != nil || len(persisted.Selected) != 2 {
		t.Fatalf("硬保底目录持久化错误: %+v %v", persisted, err)
	}
	if summary := coordinator.Summary(true); summary.SelectedEvents != 2 || summary.TargetShortfall != 3 {
		t.Fatalf("硬保底汇总错误: %+v", summary)
	}
}

func TestTargetCoordinatorFallbackNeverDisplacesAcceptedOrExceedsMinimum(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 5, EpisodeCount: 1, MinHighlightsPerEpisode: 1})
	result := resolvedStreamResult(0, source, streamHighlight(10, 20, 0.9, "合格"))
	result.Evaluation.FallbackHighlights = []domain.HighlightSegment{streamHighlight(30, 40, 0.6, "低分")}
	selected, err := coordinator.Commit(context.Background(), result)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].Title != "合格" {
		t.Fatalf("保底已满足仍消费被拒事件: %+v", selected)
	}
}

func TestTargetCoordinatorFallbackSkipsDuplicates(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 5, EpisodeCount: 1, MinHighlightsPerEpisode: 2})
	result := resolvedStreamResult(0, source, streamHighlight(10, 20, 0.9, "合格"))
	result.Evaluation.FallbackHighlights = []domain.HighlightSegment{
		streamHighlight(12, 22, 0.65, "重复低分"),
		streamHighlight(30, 40, 0.55, "独立低分"),
	}
	selected, err := coordinator.Commit(context.Background(), result)
	if err != nil {
		t.Fatal(err)
	}
	titles := []string{}
	for _, item := range selected {
		titles = append(titles, item.Title)
	}
	if !reflect.DeepEqual(titles, []string{"合格", "独立低分"}) {
		t.Fatalf("硬保底未跳过重复事件: %v", titles)
	}
	if summary := coordinator.Summary(true); summary.DuplicateEvents != 1 {
		t.Fatalf("硬保底重复计数错误: %+v", summary)
	}
}

func TestTargetCoordinatorFallbackStopsAtGlobalTarget(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 2, EpisodeCount: 1, MinHighlightsPerEpisode: 3})
	result := resolvedStreamResult(0, source)
	result.Evaluation.FallbackHighlights = []domain.HighlightSegment{
		streamHighlight(10, 20, 0.6, "低分1"),
		streamHighlight(30, 40, 0.55, "低分2"),
		streamHighlight(50, 60, 0.5, "低分3"),
	}
	selected, err := coordinator.Commit(context.Background(), result)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || !coordinator.TargetReached() {
		t.Fatalf("硬保底越过了全局目标上限: %+v reached=%v", selected, coordinator.TargetReached())
	}
}

func TestAudioTextReviewRoutesRejectedEventsToFallbacks(t *testing.T) {
	options := audioTextOptions(t, 1)
	transcript := audioTextTranscript(5)
	units := analysis.BuildSpeechUnitsWithOptions(transcript, options.Analysis)
	startID, endID := units[0].ID, units[0].ID
	event := func(score, completeness float64, title string) *scoring.RawEvent {
		return &scoring.RawEvent{
			HighlightScore: score, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9, HookScore: 0.9,
			CompletenessScore: completeness, StartUnitID: &startID, EndUnitID: &endID,
			Title: title, Reason: "完整冲突", Tags: []string{"剧情"}, IncludeInCompilation: true,
		}
	}
	scorer := &audioTextScorer{eventsByID: map[int][]*scoring.RawEvent{0: {
		event(0.9, 0.9, "合格"), event(0.65, 0.9, "低分"), event(0.8, 0.75, "不完整"),
	}}}
	review := AudioTextReviewFunc(options, Dependencies{Scorer: scorer})
	evaluation, diagnostics := review(context.Background(), ReviewRequest{
		Order: CandidateOrder{EpisodeNumber: 1}, Episode: domain.Episode{EpisodeNumber: 1, VideoPath: "episode.mp4"},
		Transcript: transcript, Candidate: analysis.AudioCandidate{Segment: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 20}, EligibleUnits: units},
		Audio: audioTextAnalysis(1, 30, transcript), DurationSec: 30,
	})
	if evaluation.Failure != "" {
		t.Fatalf("审核失败: %+v %v", evaluation, diagnostics)
	}
	if len(evaluation.Highlights) != 1 || evaluation.Highlights[0].Title != "合格" {
		t.Fatalf("合格事件未进入主选: %+v", evaluation.Highlights)
	}
	if len(evaluation.FallbackHighlights) != 2 || evaluation.FallbackHighlights[0].Title != "不完整" || evaluation.FallbackHighlights[1].Title != "低分" {
		t.Fatalf("被拒事件未按分数降序进入保底候选: %+v", evaluation.FallbackHighlights)
	}
	outcomes := []string{}
	for _, decision := range evaluation.Decisions {
		outcomes = append(outcomes, decision.Outcome)
	}
	if !reflect.DeepEqual(outcomes, []string{"accepted", "low_score", "incomplete"}) {
		t.Fatalf("事件判定错误: %v", outcomes)
	}
}

func TestTopUpEpisodeMinimumRanksDedupsAndStopsAtFloor(t *testing.T) {
	options := Options{MinHighlightsPerEpisode: 2, Analysis: analysis.DefaultOptions()}
	accepted := []domain.HighlightSegment{streamHighlight(10, 20, 0.9, "合格")}
	evaluations := []candidateResult{{evaluation: domain.CandidateEvaluation{FallbackHighlights: []domain.HighlightSegment{
		streamHighlight(30, 40, 0.55, "低分B"),
		streamHighlight(12, 22, 0.8, "重复低分"),
		streamHighlight(50, 60, 0.7, "低分A"),
	}}}}
	got, _ := topUpEpisodeMinimum(accepted, evaluations, nil, options)
	titles := []string{}
	for _, highlight := range got {
		titles = append(titles, highlight.Title)
	}
	if !reflect.DeepEqual(titles, []string{"合格", "低分A"}) {
		t.Fatalf("批量硬保底排序/去重/保底数错误: %v", titles)
	}
}

func TestTopUpEpisodeMinimumNoopWhenFloorMet(t *testing.T) {
	options := Options{MinHighlightsPerEpisode: 1, Analysis: analysis.DefaultOptions()}
	accepted := []domain.HighlightSegment{streamHighlight(10, 20, 0.9, "合格")}
	evaluations := []candidateResult{{evaluation: domain.CandidateEvaluation{FallbackHighlights: []domain.HighlightSegment{streamHighlight(30, 40, 0.6, "低分")}}}}
	got, _ := topUpEpisodeMinimum(accepted, evaluations, nil, options)
	if len(got) != 1 || got[0].Title != "合格" {
		t.Fatalf("保底已满足仍补足: %+v", got)
	}
}

func TestTopUpEpisodeFromCandidatesFillsFloorWithoutScoring(t *testing.T) {
	coordinator, store, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 5, EpisodeCount: 1, MinHighlightsPerEpisode: 2})
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	selected, err := coordinator.TopUpEpisodeFromCandidates(context.Background(), 1, source, candidates)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 {
		t.Fatalf("候选保底未停在每集保底数: %+v", selected)
	}
	for _, item := range selected {
		if item.SourceCut != nil {
			t.Fatalf("候选保底不应携带安全切点证据: %+v", item)
		}
		if !item.CandidateFallback {
			t.Fatalf("候选保底必须带 CandidateFallback 标记以豁免中心证据: %+v", item)
		}
		if item.Title != "保底候选" {
			t.Fatalf("候选保底标题错误: %+v", item)
		}
	}
	if selected[0].StartSec != 10 || selected[0].EndSec != 20 || selected[1].StartSec != 30 || selected[1].EndSec != 40 {
		t.Fatalf("候选保底未直接截取候选窗口: %+v", selected)
	}
	persisted, err := store.Load()
	if err != nil || len(persisted.Selected) != 2 {
		t.Fatalf("候选保底目录持久化错误: %+v %v", persisted, err)
	}
	for _, item := range persisted.Selected {
		if !item.CandidateFallback || item.SourceCut != nil {
			t.Fatalf("候选保底标记未持久化: %+v", item)
		}
	}
	if summary := coordinator.Summary(true); summary.CandidateFallbackEvents != 2 || summary.SelectedEvents != 2 {
		t.Fatalf("候选保底汇总错误: %+v", summary)
	}
}

func TestTopUpEpisodeFromCandidatesNoopWhenFloorMet(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 5, EpisodeCount: 1, MinHighlightsPerEpisode: 1})
	if _, err := coordinator.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(10, 20, 0.9, "合格"))); err != nil {
		t.Fatal(err)
	}
	selected, err := coordinator.TopUpEpisodeFromCandidates(context.Background(), 1, source, []domain.CandidateSegment{{EpisodeNumber: 1, StartSec: 30, EndSec: 40}})
	if err != nil || len(selected) != 0 {
		t.Fatalf("保底已满足仍截取候选: %+v %v", selected, err)
	}
	if summary := coordinator.Summary(true); summary.CandidateFallbackEvents != 0 {
		t.Fatalf("候选保底计数错误: %+v", summary)
	}
}

func TestTopUpEpisodeFromCandidatesSkipsDuplicatesAndStopsAtFloor(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 5, EpisodeCount: 1, MinHighlightsPerEpisode: 2})
	if _, err := coordinator.Commit(context.Background(), resolvedStreamResult(0, source, streamHighlight(10, 20, 0.9, "合格"))); err != nil {
		t.Fatal(err)
	}
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 12, EndSec: 22},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	selected, err := coordinator.TopUpEpisodeFromCandidates(context.Background(), 1, source, candidates)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].StartSec != 30 {
		t.Fatalf("候选保底未跳过重复并停在保底数: %+v", selected)
	}
	if summary := coordinator.Summary(true); summary.DuplicateEvents != 1 || summary.CandidateFallbackEvents != 1 || summary.SelectedEvents != 2 {
		t.Fatalf("候选保底去重/汇总错误: %+v", summary)
	}
}

func TestTopUpEpisodeFromCandidatesStopsAtGlobalTarget(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 2, EpisodeCount: 1, MinHighlightsPerEpisode: 3})
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	selected, err := coordinator.TopUpEpisodeFromCandidates(context.Background(), 1, source, candidates)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || !coordinator.TargetReached() {
		t.Fatalf("候选保底越过全局目标上限: %+v reached=%v", selected, coordinator.TargetReached())
	}
}

func TestAdmitAllCandidatesAppliesTargetCapAndDedup(t *testing.T) {
	var outputCalls atomic.Int32
	var store *catalog.StreamStore
	coordinator, persistedStore, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 2, EpisodeCount: 1, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 1,
		OnSelected: func(_ context.Context, item catalog.Selected) error {
			outputCalls.Add(1)
			persisted, err := store.Load()
			if err != nil {
				return err
			}
			if len(persisted.Selected) != item.Seq {
				return errors.New("output started before catalog append")
			}
			return nil
		},
	})
	store = persistedStore
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		{EpisodeNumber: 1, StartSec: 12, EndSec: 22},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	selected, err := coordinator.AdmitAllCandidates(context.Background(), 1, source, candidates)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || outputCalls.Load() != 1 {
		t.Fatalf("直裁未受每集上限/去重约束: %+v calls=%d", selected, outputCalls.Load())
	}
	for index, item := range selected {
		if !item.CandidateFallback || item.SourceCut != nil || item.Title != "保底候选" {
			t.Fatalf("直裁候选标记/证据错误: %+v", item)
		}
		if item.Seq != index+1 {
			t.Fatalf("直裁候选序号不连续: %+v", selected)
		}
	}
	if coordinator.TargetReached() {
		t.Fatal("直裁未达目标却触发了目标达成停止")
	}
	persisted, err := store.Load()
	if err != nil || len(persisted.Selected) != 1 {
		t.Fatalf("直裁候选目录持久化错误: %+v %v", persisted, err)
	}
	summary := coordinator.Summary(true)
	if summary.CandidateFallbackEvents != 1 || summary.SelectedEvents != 1 || summary.DuplicateEvents != 1 || summary.LimitedEvents != 2 || summary.TargetShortfall != 1 {
		t.Fatalf("直裁候选汇总错误(去重/上限/缺口应生效): %+v", summary)
	}
}

func TestAdmitAllCandidatesStopsAtGlobalTarget(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{Target: 1, EpisodeCount: 1, MaxHighlightsPerEpisode: 1})
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	selected, err := coordinator.AdmitAllCandidates(context.Background(), 1, source, candidates)
	if err != nil || len(selected) != 1 {
		t.Fatalf("直裁未在全局目标处停止: %+v %v", selected, err)
	}
	if !coordinator.TargetReached() {
		t.Fatal("直裁达标未触发目标达成停止")
	}
	if summary := coordinator.Summary(false); summary.SelectedEvents != 1 || summary.TargetShortfall != 0 || summary.LimitedEvents != 0 {
		t.Fatalf("直裁候选汇总错误: %+v", summary)
	}
}

func TestAdmitAllCandidatesFiltersOtherEpisodes(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{EpisodeCount: 2})
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		{EpisodeNumber: 2, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	selected, err := coordinator.AdmitAllCandidates(context.Background(), 1, source, candidates)
	if err != nil || len(selected) != 2 {
		t.Fatalf("直裁候选未按集过滤: %+v %v", selected, err)
	}
	for _, item := range selected {
		if item.EpisodeNumber != 1 {
			t.Fatalf("直裁候选混入其他集: %+v", item)
		}
	}
}

func TestAdmitAllCandidatesOutputFailureKeepsPersisted(t *testing.T) {
	coordinator, store, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		EpisodeCount: 1,
		OnSelected: func(context.Context, catalog.Selected) error {
			return errors.New("output failed")
		},
	})
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
	}
	selected, err := coordinator.AdmitAllCandidates(context.Background(), 1, source, candidates)
	if err == nil || len(selected) != 1 {
		t.Fatalf("直裁候选出片失败未停止并保留已持久化项: %+v %v", selected, err)
	}
	persisted, loadErr := store.Load()
	if loadErr != nil || len(persisted.Selected) != 1 {
		t.Fatalf("直裁候选出片失败后目录预留丢失: %+v %v", persisted, loadErr)
	}
}

func TestTopUpEpisodeMinimumFallsBackToCandidateWindows(t *testing.T) {
	options := Options{MinHighlightsPerEpisode: 2, Analysis: analysis.DefaultOptions()}
	accepted := []domain.HighlightSegment{streamHighlight(10, 20, 0.9, "合格")}
	candidates := []domain.CandidateSegment{
		{EpisodeNumber: 1, StartSec: 12, EndSec: 22},
		{EpisodeNumber: 1, StartSec: 30, EndSec: 40},
		{EpisodeNumber: 1, StartSec: 50, EndSec: 60},
	}
	got, count := topUpEpisodeMinimum(accepted, nil, candidates, options)
	if count != 1 || len(got) != 2 {
		t.Fatalf("批量候选保底计数/保底数错误: count=%d %+v", count, got)
	}
	if got[1].Title != "保底候选" || got[1].SourceCut != nil || got[1].StartSec != 30 {
		t.Fatalf("批量候选保底未直接截取独立候选窗口: %+v", got[1])
	}
	if !got[1].CandidateFallback || got[0].CandidateFallback {
		t.Fatalf("批量候选保底标记错误: fallback=%+v accepted=%+v", got[1], got[0])
	}
}

func TestTargetCoordinatorNonContiguousEpisodeNumbers(t *testing.T) {
	coordinator, _, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 4, EpisodeNumbers: []int{45, 41, 42}, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 5,
	})
	for i, ep := range []int{41, 42} {
		r := resolvedStreamResult(uint64(i), source, domain.HighlightSegment{
			EpisodeNumber: ep, StartSec: float64(ep * 10), EndSec: float64(ep*10 + 5), FinalScore: 0.8,
			Title: "非连续保底", Reason: "完整",
		})
		r.Order.EpisodeNumber = ep
		r.Candidate.EpisodeNumber = ep
		if _, err := coordinator.Commit(context.Background(), r); err != nil {
			t.Fatalf("commit ep %d: %v", ep, err)
		}
	}
	// Episode 41 already met its floor; 42 met its floor; 45 still owes its floor.
	// Phantom 43/44 and 1..40 must NOT be reserved, so 41 may still take extra slots
	// only after reserving exactly one slot for 45.
	shortfalls := coordinator.EpisodeMinimumShortfalls()
	if len(shortfalls) != 1 || shortfalls[45] != 1 {
		t.Fatalf("unexpected non-contiguous shortfalls: %+v", shortfalls)
	}
	reservedProbe := resolvedStreamResult(2, source, domain.HighlightSegment{
		EpisodeNumber: 41, StartSec: 300, EndSec: 305, FinalScore: 0.8, Title: "第41集额外", Reason: "完整",
	})
	reservedProbe.Order.EpisodeNumber = 41
	reservedProbe.Candidate.EpisodeNumber = 41
	// selected=2, target=4, floor of 45 reserves 1 -> 2+1=3 < 4 allowed.
	if selected, err := coordinator.Commit(context.Background(), reservedProbe); err != nil || len(selected) != 1 {
		t.Fatalf("phantom floor reservations blocked slot: %+v %v", selected, err)
	}
}

func TestTargetCoordinatorTargetProgressOffset(t *testing.T) {
	base, store, source := newStreamTargetTest(t, TargetCoordinatorOptions{
		Target: 10, EpisodeNumbers: []int{1}, MinHighlightsPerEpisode: 1,
	})
	_ = base
	for i := 0; i < 3; i++ {
		item := catalog.Selected{
			EpisodeNumber: 1, SourcePath: source,
			StartSec: float64(i * 10), EndSec: float64(i*10 + 5),
			Title: "历史", Score: 0.8, Reason: "完整", Tags: []string{"t"},
		}
		if _, err := store.AppendSelected(item); err != nil {
			t.Fatal(err)
		}
	}
	opts := TargetCoordinatorOptions{
		Target: 2, EpisodeNumbers: []int{1}, MinHighlightsPerEpisode: 0, TargetProgressOffset: 2,
	}
	coord, err := NewTargetCoordinator(store, opts)
	if err != nil {
		t.Fatal(err)
	}
	if coord.TargetReached() {
		t.Fatal("target progress offset 2 should discount 2 of 3 persisted selections (progress=1 < 2)")
	}
}
