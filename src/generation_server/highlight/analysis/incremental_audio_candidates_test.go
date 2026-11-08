package analysis

import (
	"math"
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/transcript"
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
	candidates, err = builder.Push(incrementalTestCommit(2, 7.999))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidate finalized before context+trail readiness: %+v, %v", candidates, err)
	}
	candidates, err = builder.Push(incrementalTestCommit(3, 8))
	if err != nil || len(candidates) != 1 || candidates[0].Segment.StartSec != 0 || candidates[0].Segment.EndSec != 5 {
		t.Fatalf("silent commit did not finalize at exact readiness boundary: %+v, %v", candidates, err)
	}

	// Returned candidates and their nested probability pointers are snapshots.
	candidates[0].Segment.SourceSignals[0] = "caller_mutation"
	*candidates[0].EligibleUnits[0].Words[0].Probability = 0.1
	candidates, err = builder.Push(incrementalTestCommit(4, 9))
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
	if err != nil || len(candidates) != 1 {
		t.Fatalf("cross-commit candidate did not finalize: %+v, %v", candidates, err)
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
	first := incrementalTestItem(0, 5, "已经固化")
	candidates, err := builder.Push(incrementalTestCommit(1, 8, first))
	if err != nil || len(candidates) != 1 {
		t.Fatalf("initial finalized candidate = %+v, %v", candidates, err)
	}
	second := incrementalTestItem(5.1, 9, "试图合并历史")
	candidates, err = builder.Push(incrementalTestCommit(2, 9, second))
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
