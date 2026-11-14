package analysis

import (
	"math"
	"reflect"
	"testing"

	highlightaudio "fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/transcript"
)

func incrementalTestOptions() AudioCandidateOptions {
	options := audioCandidateTestOptions()
	options.Analysis.CandidateMinSec = 2
	options.Analysis.CandidateTargetSec = 10
	options.Analysis.CandidateMaxSec = 15
	options.Analysis.MaxEventDurationSec = 15
	options.Analysis.LongShotStepSec = 5
	options.Analysis.MaxContextExpansionSec = 2
	options.Analysis.MaxTrailSec = 1
	options.Analysis.MinCandidateStartGapSec = 0
	options.Analysis.DuplicateOverlapRatio = 1
	return options
}

func newIncrementalTestBuilder(t *testing.T, duration float64, options AudioCandidateOptions) *IncrementalAudioCandidates {
	t.Helper()
	builder, err := NewIncrementalAudioCandidates(audioCandidateInput(domain.Transcript{Source: "whisper-cli:stream-v1:test"}, duration), options)
	if err != nil {
		t.Fatal(err)
	}
	return builder
}

func incrementalTestItem(start, end float64, text string) domain.TranscriptItem {
	return domain.TranscriptItem{
		StartSec: start, EndSec: end, Text: text,
		Words: []domain.TranscriptWord{{StartSec: start, EndSec: end, Text: text, Probability: audioProbability(0.9)}},
	}
}

func incrementalTestCommit(revision uint64, through float64, items ...domain.TranscriptItem) transcript.StreamCommit {
	return transcript.StreamCommit{EpisodeNumber: 1, Revision: revision, CommittedThroughSec: through, Items: items}
}

func TestIncrementalAudioCandidatesPendingAndExactSilentReadiness(t *testing.T) {
	builder := newIncrementalTestBuilder(t, 20, incrementalTestOptions())
	item := incrementalTestItem(0, 5, "等待尾部上下文")
	candidates, err := builder.Push(incrementalTestCommit(1, 5, item))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidate escaped pending at statement end: %+v, %v", candidates, err)
	}
	// 尾部窗口达到目标长度后边界才确定；此刻前缀尚未覆盖上下文与尾余量。
	candidates, err = builder.Push(incrementalTestCommit(2, 10, incrementalTestItem(5, 10, "补满目标窗口")))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidate finalized before context+trail readiness: %+v, %v", candidates, err)
	}
	candidates, err = builder.Push(incrementalTestCommit(3, 12.999))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("tail candidate finalized before the exact readiness boundary: %+v, %v", candidates, err)
	}
	candidates, err = builder.Push(incrementalTestCommit(4, 13))
	if err != nil || len(candidates) != 1 || candidates[0].Segment.StartSec != 0 || candidates[0].Segment.EndSec != 10 {
		t.Fatalf("silent commit did not finalize at exact readiness boundary: %+v, %v", candidates, err)
	}

	// Returned candidates and their nested probability pointers are snapshots.
	candidates[0].Segment.SourceSignals[0] = "caller_mutation"
	*candidates[0].EligibleUnits[0].Words[0].Probability = 0.1
	candidates, err = builder.Push(incrementalTestCommit(5, 14))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("caller mutation changed finalized history: %+v, %v", candidates, err)
	}
}

func TestIncrementalAudioCandidatesCombineStatementsAcrossCommits(t *testing.T) {
	builder := newIncrementalTestBuilder(t, 30, incrementalTestOptions())
	first := incrementalTestItem(0, 4, "第一句")
	second := incrementalTestItem(5, 9, "第二句")
	candidates, err := builder.Push(incrementalTestCommit(1, 4, first))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("first statement finalized too early: %+v, %v", candidates, err)
	}
	candidates, err = builder.Push(incrementalTestCommit(2, 9, second))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("cross-commit candidate escaped pending: %+v, %v", candidates, err)
	}
	candidates, err = builder.Push(incrementalTestCommit(3, 12))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("partial tail finalized before reaching target: %+v, %v", candidates, err)
	}
	candidates, err = builder.Flush()
	if err != nil || len(candidates) != 1 {
		t.Fatalf("cross-commit candidate did not finalize at EOF: %+v, %v", candidates, err)
	}
	if candidates[0].Segment.StartSec != 0 || candidates[0].Segment.EndSec != 9 || len(candidates[0].EligibleUnits) != 2 {
		t.Fatalf("statements were not combined deterministically: %+v", candidates[0])
	}
}

func TestIncrementalAudioCandidatesNaturalEOFAndFlushAreIdempotent(t *testing.T) {
	t.Run("explicit flush", func(t *testing.T) {
		builder := newIncrementalTestBuilder(t, 30, incrementalTestOptions())
		item := incrementalTestItem(20, 25, "媒体尾部语句")
		candidates, err := builder.Push(incrementalTestCommit(1, 25, item))
		if err != nil || len(candidates) != 0 {
			t.Fatalf("tail candidate finalized without trailing media: %+v, %v", candidates, err)
		}
		candidates, err = builder.Flush()
		if err != nil || len(candidates) != 1 || candidates[0].Segment.EndSec != 25 {
			t.Fatalf("explicit natural EOF did not flush pending tail: %+v, %v", candidates, err)
		}
		candidates, err = builder.Flush()
		if err != nil || len(candidates) != 0 {
			t.Fatalf("repeated flush duplicated candidates: %+v, %v", candidates, err)
		}
		if _, err := builder.Push(incrementalTestCommit(2, 30)); err == nil {
			t.Fatal("push after natural EOF succeeded")
		}
	})

	t.Run("final commit", func(t *testing.T) {
		builder := newIncrementalTestBuilder(t, 30, incrementalTestOptions())
		commit := incrementalTestCommit(1, 30, incrementalTestItem(20, 25, "最终提交尾部"))
		commit.Final = true
		candidates, err := builder.Push(commit)
		if err != nil || len(candidates) != 1 {
			t.Fatalf("final commit did not flush pending candidate: %+v, %v", candidates, err)
		}
		candidates, err = builder.Flush()
		if err != nil || len(candidates) != 0 {
			t.Fatalf("flush after final duplicated candidates: %+v, %v", candidates, err)
		}
	})
}

func TestIncrementalAudioCandidatesEnforcesPerEpisodeLimit(t *testing.T) {
	options := incrementalTestOptions()
	options.Analysis.CandidateTargetSec = 5
	options.Analysis.CandidateMaxSec = 10
	options.Analysis.MaxEventDurationSec = 10
	options.Analysis.MaxContextExpansionSec = 0
	options.Analysis.MaxTrailSec = 0
	options.MaxCandidatesPerEpisode = 2
	builder := newIncrementalTestBuilder(t, 40, options)
	items := []domain.TranscriptItem{
		incrementalTestItem(0, 5, "候选一"),
		incrementalTestItem(10, 15, "候选二"),
		incrementalTestItem(20, 25, "候选三"),
	}
	candidates, err := builder.Push(incrementalTestCommit(1, 25, items...))
	if err != nil || len(candidates) != 2 {
		t.Fatalf("max_candidates_per_episode was not enforced: %+v, %v", candidates, err)
	}
	final := incrementalTestCommit(2, 40)
	final.Final = true
	candidates, err = builder.Push(final)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("EOF exceeded or duplicated the candidate limit: %+v, %v", candidates, err)
	}
}

func TestIncrementalAudioCandidatesMatchesBatchWindowsDedupAndStartGap(t *testing.T) {
	options := incrementalTestOptions()
	options.Analysis = audioCandidateTestOptions().Analysis
	options.Analysis.MaxContextExpansionSec = 0
	options.Analysis.MaxTrailSec = 0
	options.Analysis.MinCandidateStartGapSec = 2
	input := audioCandidateInput(continuousSubtitle(11), 55)
	want, err := BuildAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	input.Transcript.Items = nil
	builder, err := NewIncrementalAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	commit := incrementalTestCommit(1, 55, continuousSubtitle(11).Items...)
	commit.Final = true
	got, err := builder.Push(commit)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental fixed windows/dedup/start gap differ from batch:\ngot=%v\nwant=%v", candidateRanges(got), candidateRanges(want))
	}
}

func TestIncrementalAudioCandidatesReusesOverlapGuardAndSafeUnits(t *testing.T) {
	t.Run("overlap protected cut", func(t *testing.T) {
		options := incrementalTestOptions()
		options.Analysis.CandidateTargetSec = 10
		options.Analysis.CandidateMaxSec = 20
		options.Analysis.MaxEventDurationSec = 20
		options.Analysis.MaxContextExpansionSec = 0
		options.Analysis.MaxTrailSec = 0
		input := audioCandidateInput(domain.Transcript{Source: "whisper-cli:stream-v1:test"}, 20)
		input.Overlaps = []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 8, EndSec: 12}, Confidence: 0.9}}
		builder, err := NewIncrementalAudioCandidates(input, options)
		if err != nil {
			t.Fatal(err)
		}
		commit := incrementalTestCommit(1, 20, incrementalTestItem(0, 10, "重叠边界保护"))
		commit.Final = true
		candidates, err := builder.Push(commit)
		if err != nil || len(candidates) != 1 {
			t.Fatalf("overlap-guarded candidate = %+v, %v", candidates, err)
		}
		if candidates[0].Segment.StartSec != 0 || candidates[0].Segment.EndSec != 12 || !hasCandidateSignal(candidates[0], "overlap_guard") {
			t.Fatalf("unsafe overlap cut was not expanded: %+v", candidates[0])
		}
	})

	t.Run("unsafe ASR unit remains pending and ineligible", func(t *testing.T) {
		options := incrementalTestOptions()
		item := incrementalTestItem(0, 5, "低置信度语句")
		item.Words[0].Probability = audioProbability(0.1)
		diagnostics := make([]domain.Diagnostic, 0)
		input := audioCandidateInput(domain.Transcript{Source: "whisper-cli:stream-v1:test"}, 10)
		input.Diagnostics = func(diagnostic domain.Diagnostic) { diagnostics = append(diagnostics, diagnostic) }
		builder, err := NewIncrementalAudioCandidates(input, options)
		if err != nil {
			t.Fatal(err)
		}
		commit := incrementalTestCommit(1, 10, item)
		commit.Final = true
		candidates, err := builder.Push(commit)
		if err != nil || len(candidates) != 0 || len(diagnostics) == 0 {
			t.Fatalf("unsafe ASR unit became selectable: candidates=%+v diagnostics=%+v err=%v", candidates, diagnostics, err)
		}
	})
}

func TestIncrementalAudioCandidatesRejectsFinalizedHistoryRewrite(t *testing.T) {
	builder := newIncrementalTestBuilder(t, 30, incrementalTestOptions())
	first := incrementalTestItem(0, 10, "已经固化")
	candidates, err := builder.Push(incrementalTestCommit(1, 13, first))
	if err != nil || len(candidates) != 1 {
		t.Fatalf("initial finalized candidate = %+v, %v", candidates, err)
	}
	second := incrementalTestItem(10.1, 12, "试图合并历史")
	candidates, err = builder.Push(incrementalTestCommit(2, 14, second))
	if err == nil || len(candidates) != 0 {
		t.Fatalf("later statement rewrote finalized candidate: %+v, %v", candidates, err)
	}
}

func TestIncrementalAudioCandidatesValidatesCommitOrderAndBoundaries(t *testing.T) {
	valid := incrementalTestItem(0, 5, "有效语句")
	tests := []struct {
		name    string
		commits []transcript.StreamCommit
	}{
		{name: "episode mismatch", commits: []transcript.StreamCommit{{EpisodeNumber: 2, Revision: 1, CommittedThroughSec: 5}}},
		{name: "zero revision", commits: []transcript.StreamCommit{incrementalTestCommit(0, 5)}},
		{name: "duplicate revision", commits: []transcript.StreamCommit{incrementalTestCommit(1, 5), incrementalTestCommit(1, 6)}},
		{name: "media regression", commits: []transcript.StreamCommit{incrementalTestCommit(1, 6), incrementalTestCommit(2, 5)}},
		{name: "non finite media", commits: []transcript.StreamCommit{incrementalTestCommit(1, math.NaN())}},
		{name: "beyond episode media", commits: []transcript.StreamCommit{incrementalTestCommit(1, 31)}},
		{name: "item beyond committed media", commits: []transcript.StreamCommit{incrementalTestCommit(1, 4, valid)}},
		{name: "statement ordering across commits", commits: []transcript.StreamCommit{
			incrementalTestCommit(1, 10, incrementalTestItem(5, 10, "后句")),
			incrementalTestCommit(2, 15, incrementalTestItem(0, 4, "前句")),
		}},
		{name: "incomplete final media", commits: []transcript.StreamCommit{func() transcript.StreamCommit {
			commit := incrementalTestCommit(1, 5, valid)
			commit.Final = true
			return commit
		}()}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			builder := newIncrementalTestBuilder(t, 30, incrementalTestOptions())
			var err error
			for _, commit := range test.commits {
				_, err = builder.Push(commit)
			}
			if err == nil {
				t.Fatal("invalid stable commit was accepted")
			}
		})
	}
}

// Exercise the production final-commit path, including grouping, recall and metrics.
func TestIncrementalAudioCandidatesWholeStatementProjection(t *testing.T) {
	for _, test := range []struct {
		name     string
		overlaps [][2]float64
		want     [][2]float64
	}{
		{name: "both fixed window boundaries", want: [][2]float64{{0, 63}, {28, 91}, {56, 126}, {84, 140}}},
		{name: "alternating overlap and adjacent statements", overlaps: [][2]float64{{19, 22}, {27, 31}, {59, 65}, {69, 73}},
			want: [][2]float64{{0, 77}, {14, 91}, {56, 126}, {84, 140}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := DefaultAudioCandidateOptions()
			options.Analysis.DuplicateOverlapRatio = 1
			options.Analysis.MinCandidateStartGapSec = 0
			input, items := wholeStatementProjectionInput()
			for _, interval := range test.overlaps {
				input.Audio.Overlaps = append(input.Audio.Overlaps, domain.OverlapInterval{
					AudioInterval: domain.AudioInterval{StartSec: interval[0], EndSec: interval[1]}, Confidence: 0.9,
				})
			}
			candidates := finalStatementCandidates(t, input, items, options)
			// Project before checking ranges so the pre-fix failure shows the real
			// downstream rejection, not just an expected-boundary mismatch.
			assertWholeStatementProjection(t, input, items, candidates, options)
			if got := candidateRanges(candidates); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("whole statement ranges = %v, want %v", got, test.want)
			}
		})
	}
}

func wholeStatementProjectionInput() (AudioCandidateInput, []domain.TranscriptItem) {
	input := audioCandidateInput(domain.Transcript{Source: "whisper-cli:stream-v1:test"}, 140)
	input.Audio.VAD = domain.VADStatus{Backend: "energy_v1", Reliable: true}
	input.Audio.Speech = []domain.AudioInterval{{StartSec: 0, EndSec: 140}}
	for index := 0; index < 280; index++ {
		start := float64(index) * 0.5
		input.Audio.Frames = append(input.Audio.Frames, highlightaudio.PCMFrame{
			StartSec: start, EndSec: start + 0.5, RMS: 0.1, DBFS: -20, PeakDBFS: -14,
			ZeroCrossingRate: 0.1, Speech: true, PitchValid: true, PitchHz: 100, PitchConfidence: 0.9,
		})
	}
	items := make([]domain.TranscriptItem, 20)
	for index := range items {
		start := float64(index * 7)
		items[index] = incrementalTestItem(start, start+7, "完整语句。")
	}
	return input, items
}

func finalStatementCandidates(t *testing.T, input AudioCandidateInput, items []domain.TranscriptItem, options AudioCandidateOptions) []AudioCandidate {
	t.Helper()
	builder, err := NewIncrementalAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	commit := incrementalTestCommit(1, input.Audio.DurationSec, items...)
	commit.Final = true
	candidates, err := builder.Push(commit)
	if err != nil {
		t.Fatal(err)
	}
	return candidates
}

func assertWholeStatementProjection(t *testing.T, input AudioCandidateInput, items []domain.TranscriptItem, candidates []AudioCandidate, options AudioCandidateOptions) {
	t.Helper()
	fullTranscript := input.Transcript
	fullTranscript.Items = items
	units := BuildSpeechUnitsWithOptions(fullTranscript, options.Analysis)
	if len(units) != 20 {
		t.Fatalf("punctuated statements did not group independently: %d", len(units))
	}
	if len(candidates) == 0 {
		t.Fatal("recall returned no usable candidates")
	}
	contextCount := 0
	for _, candidate := range candidates {
		result, err := ProjectCandidateAudioFeaturesWithRequest(AudioProjectionRequest{
			Episode: input.Audio, Candidate: candidate.Segment,
			Window: domain.AudioInterval{StartSec: math.Max(0, candidate.Segment.StartSec-options.Analysis.MaxContextExpansionSec),
				EndSec: math.Min(input.Audio.DurationSec, candidate.Segment.EndSec+options.Analysis.MaxContextExpansionSec)},
			EligibleUnits: candidate.EligibleUnits, ContextUnits: candidate.ContextUnits, TextSource: input.Transcript.Source,
		})
		if err != nil {
			t.Fatalf("recalled candidate [%g,%g] failed actual feature projection: %v", candidate.Segment.StartSec, candidate.Segment.EndSec, err)
		}
		if len(result.Features.UnitMetrics) != len(candidate.EligibleUnits) {
			t.Fatal("eligible statement metrics were dropped")
		}
		for index, unit := range candidate.EligibleUnits {
			if !reflect.DeepEqual(unit, units[int(unit.StartSec)/7]) {
				t.Fatalf("statement words, timing or ID changed: %+v", unit)
			}
			metric := result.Features.UnitMetrics[index]
			if metric.UnitID != unit.ID || metric.StartSec != unit.StartSec || metric.EndSec != unit.EndSec {
				t.Fatalf("metric lost whole statement identity: %+v", metric)
			}
		}
		for _, unit := range candidate.ContextUnits {
			contextCount++
			if unit.EndSec > candidate.Segment.StartSec && unit.StartSec < candidate.Segment.EndSec {
				t.Fatalf("context intersects candidate: %+v", unit)
			}
			for _, metric := range result.Features.UnitMetrics {
				if metric.UnitID == unit.ID {
					t.Fatalf("external context became selectable: %s", unit.ID)
				}
			}
		}
	}
	if contextCount == 0 {
		t.Fatal("external context was dropped")
	}
}

func TestIncrementalAudioCandidatesWholeStatementRejection(t *testing.T) {
	for _, name := range []string{"unsafe crossing", "candidate too long"} {
		t.Run(name, func(t *testing.T) {
			input, items := wholeStatementProjectionInput()
			options := DefaultAudioCandidateOptions()
			if name == "unsafe crossing" {
				items[8].Words[0].Probability = audioProbability(0.1)
				input.Audio.Overlaps = []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 55, EndSec: 58}, Confidence: 0.9}}
			} else {
				options.Analysis.CandidateMaxSec = 60
				options.Analysis.MaxEventDurationSec = 60
			}
			candidates := finalStatementCandidates(t, input, items, options)
			assertWholeStatementProjection(t, input, items, candidates, options)
			for _, candidate := range candidates {
				if candidate.Segment.StartSec == 0 {
					t.Fatalf("invalid expansion was accepted: %+v", candidate.Segment)
				}
				if candidate.Segment.EndSec-candidate.Segment.StartSec > options.Analysis.CandidateMaxSec {
					t.Fatal("expanded candidate exceeded duration limit")
				}
				if name == "unsafe crossing" && candidate.Segment.StartSec < 63 && candidate.Segment.EndSec > 56 {
					t.Fatal("expanded candidate included unsafe statement")
				}
			}
		})
	}
}

func TestIncrementalAudioCandidatesRequiresEmptyStablePrefix(t *testing.T) {
	input := audioCandidateInput(domain.Transcript{Source: "whisper-cli:stream-v1:test", Items: []domain.TranscriptItem{incrementalTestItem(0, 5, "已有历史")}}, 10)
	if _, err := NewIncrementalAudioCandidates(input, incrementalTestOptions()); err == nil {
		t.Fatal("builder accepted a non-empty initial transcript prefix")
	}
	input.Transcript.Items = nil
	input.Transcript.Source = ""
	if _, err := NewIncrementalAudioCandidates(input, incrementalTestOptions()); err == nil {
		t.Fatal("builder accepted an unknown transcript source")
	}
}
