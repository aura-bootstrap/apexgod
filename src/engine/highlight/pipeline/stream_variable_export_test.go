package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/domain"
)

func TestAnalyzeStreamingVariableExportReviewsWithCompleteEpisodePrefix(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1})
	h.options.ExportMinDurationSec, h.options.ExportMaxDurationSec = 3, 60
	h.options.ExportFPS.Num, h.options.ExportFPS.Den = 30, 1

	type observation struct {
		transcriptItems int
		coverageEnd     float64
	}
	var mu sync.Mutex
	var observations []observation
	reviewed := make(chan struct{}, 16)
	baseReview := AudioTextReviewFunc(h.options, h.deps)
	review := func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		mu.Lock()
		observations = append(observations, observation{
			transcriptItems: len(request.Transcript.Items), coverageEnd: request.Audio.Coverage.EndSec,
		})
		mu.Unlock()
		reviewed <- struct{}{}
		return baseReview(ctx, request)
	}
	sequencer, err := NewReviewSequencer(h.analysisCtx, 1, 2, review)
	if err != nil {
		t.Fatal(err)
	}
	h.sequencer = sequencer

	reviewedBeforeEOF := false
	h.transcriber.onEmit = func(_, commitIndex int) {
		if commitIndex != 0 {
			return
		}
		select {
		case <-reviewed:
			reviewedBeforeEOF = true
		case <-time.After(100 * time.Millisecond):
		}
	}
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if reviewedBeforeEOF {
		t.Fatal("variable-duration candidate was reviewed before the episode transcript completed")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(observations) != 2 {
		t.Fatalf("review count=%d, want 2", len(observations))
	}
	for _, got := range observations {
		if got.transcriptItems != 4 || got.coverageEnd != 150 {
			t.Fatalf("review used an incomplete episode prefix: %+v", got)
		}
	}
}
