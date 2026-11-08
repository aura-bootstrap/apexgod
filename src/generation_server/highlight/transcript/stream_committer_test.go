package transcript

import (
	"errors"
	"math"
	"testing"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
)

func streamTestPrepared(duration float64) audio.PreparedAudio {
	return audio.PreparedAudio{
		SourceVideoPath: "video.mp4", WAVPath: "unused.wav", EpisodeNumber: 1,
		DurationSec: duration, MediaDurationSec: duration, SampleCount: int64(duration * audio.AnalysisSampleRate),
		Format: audio.AnalysisFormat(), ContentSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func streamTestItem(start, end float64, text string) domain.TranscriptItem {
	probability := 0.9
	return domain.TranscriptItem{
		StartSec: start, EndSec: end, Text: text,
		Words: []domain.TranscriptWord{{StartSec: start, EndSec: end, Text: text, Probability: &probability}},
	}
}

func newStreamTestCommitter(t *testing.T, options StreamOptions) *StablePrefixCommitter {
	t.Helper()
	committer, err := NewStablePrefixCommitter(domain.Episode{EpisodeNumber: 1, VideoPath: "video.mp4"}, streamTestPrepared(10), "whisper-cli:stream-v1:test", options, nil)
	if err != nil {
		t.Fatal(err)
	}
	return committer
}

func TestStreamOptionsDefaultsAndValidation(t *testing.T) {
	resolved := (StreamOptions{}).WithDefaults()
	if resolved.WindowSec != DefaultStreamWindowSec || resolved.StepSec != DefaultStreamStepSec || resolved.StableRounds != DefaultStreamStableRounds {
		t.Fatalf("stream structural defaults = %+v", resolved)
	}
	if resolved.TimestampToleranceSec != 0 || resolved.FinalizeDelaySec != 0 {
		t.Fatalf("explicit zero-capable stream options were overwritten: %+v", resolved)
	}
	if err := resolved.Validate(); err != nil {
		t.Fatal(err)
	}
	explicitZero := DefaultStreamOptions()
	explicitZero.TimestampToleranceSec = 0
	explicitZero.FinalizeDelaySec = 0
	if got := explicitZero.WithDefaults(); got.TimestampToleranceSec != 0 || got.FinalizeDelaySec != 0 {
		t.Fatalf("valid explicit zero options were overwritten: %+v", got)
	}
	for _, mutate := range []func(*StreamOptions){
		func(o *StreamOptions) { o.WindowSec = math.NaN() },
		func(o *StreamOptions) { o.StepSec = o.WindowSec + 1 },
		func(o *StreamOptions) { o.StableRounds = 6 },
		func(o *StreamOptions) { o.TimestampToleranceSec = -0.1 },
		func(o *StreamOptions) { o.FinalizeDelaySec = math.Inf(1) },
	} {
		options := DefaultStreamOptions()
		mutate(&options)
		if err := options.Validate(); err == nil {
			t.Fatalf("invalid stream options accepted: %+v", options)
		}
	}
}

func TestStablePrefixCommitterStableRoundsAndFinalizeDelay(t *testing.T) {
	options := DefaultStreamOptions()
	options.StableRounds = 2
	options.FinalizeDelaySec = 2
	committer := newStreamTestCommitter(t, options)
	item := streamTestItem(0, 2, "稳定语句。")

	commit, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 2, Items: []domain.TranscriptItem{item}})
	if err != nil || commit == nil || len(commit.Items) != 0 {
		t.Fatalf("first unstable hypothesis did more than advance media: %+v, %v", commit, err)
	}
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 3.9, Items: []domain.TranscriptItem{item}})
	if err != nil || commit == nil || len(commit.Items) != 0 {
		t.Fatalf("finalize delay was not enforced: %+v, %v", commit, err)
	}
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 3, CommittedThroughSec: 4, Items: []domain.TranscriptItem{item}})
	if err != nil || commit == nil || len(commit.Items) != 1 || commit.Items[0].Text != item.Text || commit.Final {
		t.Fatalf("stable prefix was not committed: %+v, %v", commit, err)
	}
}

func TestStablePrefixCommitterTimestampTolerance(t *testing.T) {
	options := DefaultStreamOptions()
	options.StableRounds = 2
	options.FinalizeDelaySec = 0
	options.TimestampToleranceSec = 0.2

	within := newStreamTestCommitter(t, options)
	if commit, err := within.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 3, Items: []domain.TranscriptItem{streamTestItem(0, 2, "台词。")}}); err != nil || commit == nil || len(commit.Items) != 0 {
		t.Fatalf("first timestamp observation = %+v, %v", commit, err)
	}
	commit, err := within.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 3, Items: []domain.TranscriptItem{streamTestItem(0, 2.15, "台词。")}})
	if err != nil || commit == nil || len(commit.Items) != 1 || commit.Items[0].EndSec != 2.15 {
		t.Fatalf("timestamp tolerance was not applied: %+v, %v", commit, err)
	}

	outside := newStreamTestCommitter(t, options)
	_, _ = outside.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 3, Items: []domain.TranscriptItem{streamTestItem(0, 2, "台词。")}})
	commit, err = outside.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 3, Items: []domain.TranscriptItem{streamTestItem(0, 2.25, "台词。")}})
	if err != nil || commit != nil {
		t.Fatalf("excessive timestamp drift remained stable: %+v, %v", commit, err)
	}
	commit, err = outside.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 3, CommittedThroughSec: 3, Items: []domain.TranscriptItem{streamTestItem(0, 2.25, "台词。")}})
	if err != nil || commit == nil {
		t.Fatalf("revised timestamp did not restart stable rounds: %+v, %v", commit, err)
	}
}

func TestStablePrefixCommitterRevisionAndCommittedPrefixImmutability(t *testing.T) {
	options := DefaultStreamOptions()
	options.StableRounds = 2
	options.FinalizeDelaySec = 0
	committer := newStreamTestCommitter(t, options)

	_, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 2, Items: []domain.TranscriptItem{streamTestItem(0, 2, "旧稿")}})
	if err != nil {
		t.Fatal(err)
	}
	commit, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 2, Items: []domain.TranscriptItem{streamTestItem(0, 2, "新稿")}})
	if err != nil || commit != nil {
		t.Fatalf("text revision did not reset stability: %+v, %v", commit, err)
	}
	stable := streamTestItem(0, 2, "新稿")
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 3, CommittedThroughSec: 2, Items: []domain.TranscriptItem{stable}})
	if err != nil || commit == nil || len(commit.Items) != 1 {
		t.Fatalf("revised text did not stabilize: %+v, %v", commit, err)
	}

	tail := streamTestItem(3, 4, "尾句")
	items := []domain.TranscriptItem{stable, tail}
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 4, CommittedThroughSec: 4, Items: items})
	if err != nil || commit == nil || len(commit.Items) != 0 {
		t.Fatalf("unstable tail was emitted: %+v, %v", commit, err)
	}
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 5, CommittedThroughSec: 4, Items: items})
	if err != nil || commit == nil || len(commit.Items) != 1 || commit.Items[0].Text != "尾句" {
		t.Fatalf("only the stable suffix was not committed: %+v, %v", commit, err)
	}

	changed := streamTestItem(0, 2, "篡改历史")
	_, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 6, CommittedThroughSec: 4, Items: []domain.TranscriptItem{changed, tail}})
	if !errors.Is(err, ErrStreamProtocol) {
		t.Fatalf("committed prefix modification error = %v", err)
	}
	_, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 5, CommittedThroughSec: 4, Items: items})
	if !errors.Is(err, ErrStreamProtocol) {
		t.Fatalf("duplicate/reordered revision error = %v", err)
	}
}

func TestStablePrefixCommitterSilentProgressAndZeroDurationSegment(t *testing.T) {
	options := DefaultStreamOptions()
	options.StableRounds = 1
	options.FinalizeDelaySec = 0
	committer := newStreamTestCommitter(t, options)
	commit, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 2})
	if err != nil || commit == nil || len(commit.Items) != 0 || commit.CommittedThroughSec != 2 {
		t.Fatalf("silent media progress was lost: %+v, %v", commit, err)
	}

	zero := streamTestItem(2, 2, "零时长异常段")
	valid := streamTestItem(2, 3, "有效尾句")
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 3, Items: []domain.TranscriptItem{zero, valid}})
	if err != nil || commit == nil || len(commit.Items) != 1 || commit.Items[0].Text != valid.Text {
		t.Fatalf("zero-duration segment was not skipped: %+v, %v", commit, err)
	}
}

func TestStablePrefixCommitterRejectsInvalidTimelineAndWords(t *testing.T) {
	valid := streamTestItem(0, 2, "有效")
	lowProbability := math.NaN()
	tests := []struct {
		name  string
		items []domain.TranscriptItem
	}{
		{name: "beyond committed media", items: []domain.TranscriptItem{streamTestItem(0, 3, "越界")}},
		{name: "missing words", items: []domain.TranscriptItem{{StartSec: 0, EndSec: 2, Text: "无词"}}},
		{name: "word outside statement", items: []domain.TranscriptItem{{StartSec: 0, EndSec: 2, Text: "有效", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 3, Text: "有效"}}}}},
		{name: "zero duration word", items: []domain.TranscriptItem{{StartSec: 0, EndSec: 2, Text: "有效", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 0, Text: "有效"}}}}},
		{name: "word text mismatch", items: []domain.TranscriptItem{{StartSec: 0, EndSec: 2, Text: "有效", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 2, Text: "不同"}}}}},
		{name: "non finite probability", items: []domain.TranscriptItem{{StartSec: 0, EndSec: 2, Text: "有效", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 2, Text: "有效", Probability: &lowProbability}}}}},
		{name: "unsorted statements", items: []domain.TranscriptItem{streamTestItem(1, 2, "后"), valid}},
		{name: "non finite statement", items: []domain.TranscriptItem{{StartSec: math.NaN(), EndSec: 2, Text: "无效"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			diagnostics := []domain.Diagnostic{}
			committer, err := NewStablePrefixCommitter(domain.Episode{EpisodeNumber: 1}, streamTestPrepared(10), "whisper-cli:stream-v1:test", DefaultStreamOptions(), func(diagnostic domain.Diagnostic) {
				diagnostics = append(diagnostics, diagnostic)
			})
			if err != nil {
				t.Fatal(err)
			}
			commit, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 2, Items: test.items})
			if commit != nil || !errors.Is(err, ErrStreamProtocol) || len(diagnostics) == 0 {
				t.Fatalf("invalid stable input = commit %+v, err %v, diagnostics %+v", commit, err, diagnostics)
			}
		})
	}
}

func TestStablePrefixCommitterNaturalEOFValidatesCompleteTimeline(t *testing.T) {
	options := DefaultStreamOptions()
	options.StableRounds = 5
	options.FinalizeDelaySec = 10
	committer := newStreamTestCommitter(t, options)
	item := streamTestItem(0, 4, "尾部 flush")
	commit, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 4, Items: []domain.TranscriptItem{item}})
	if err != nil || commit == nil || len(commit.Items) != 0 {
		t.Fatalf("tail committed items before stability/delay: %+v, %v", commit, err)
	}
	commit, err = committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 10, Items: []domain.TranscriptItem{item}, Final: true})
	if err != nil || commit == nil || !commit.Final || len(commit.Items) != 1 || commit.Items[0].Text != item.Text {
		t.Fatalf("natural EOF did not flush and validate tail: %+v, %v", commit, err)
	}
	if _, err := committer.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 3, CommittedThroughSec: 10, Final: true}); !errors.Is(err, ErrStreamProtocol) {
		t.Fatalf("message after final error = %v", err)
	}

	prepared := streamTestPrepared(10)
	prepared.MediaDurationSec = 10.3
	mismatch, err := NewStablePrefixCommitter(domain.Episode{EpisodeNumber: 1}, prepared, "whisper-cli:stream-v1:test", options, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = mismatch.Push(StreamHypothesis{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 10, Items: []domain.TranscriptItem{item}, Final: true})
	if err == nil || !errors.Is(err, audio.ErrTimeline) {
		t.Fatalf("complete ValidateTimeline was bypassed: %v", err)
	}
}
