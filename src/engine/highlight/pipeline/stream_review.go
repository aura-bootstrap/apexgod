package pipeline

import (
	"context"
	"fmt"
	"sync"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
)

type CandidateOrder struct {
	EpisodeNumber  int
	CandidateIndex int
}

type ReviewRequest struct {
	Order       CandidateOrder
	Episode     domain.Episode
	EpisodeDir  string
	Transcript  domain.Transcript
	Candidate   analysis.AudioCandidate
	Audio       audio.AudioAnalysis
	DurationSec float64
	sequence    uint64
	state       *streamEpisodeState
}

type ReviewResult struct {
	Sequence    uint64
	Order       CandidateOrder
	SourcePath  string
	Candidate   domain.CandidateSegment
	Evaluation  domain.CandidateEvaluation
	Diagnostics []string
	state       *streamEpisodeState
}

type ReviewFunc func(context.Context, ReviewRequest) (domain.CandidateEvaluation, []string)

type ReviewSequencer struct {
	ctx       context.Context
	review    ReviewFunc
	jobs      chan ReviewRequest
	results   chan ReviewResult
	workers   sync.WaitGroup
	submitMu  sync.Mutex
	closeOnce sync.Once
	next      uint64
	closed    bool
}

func NewReviewSequencer(ctx context.Context, workers, capacity int, review ReviewFunc) (*ReviewSequencer, error) {
	if ctx == nil || review == nil || workers < 1 || workers > 4 || capacity < 1 {
		return nil, fmt.Errorf("invalid streaming review sequencer")
	}
	sequencer := &ReviewSequencer{
		ctx: ctx, review: review, jobs: make(chan ReviewRequest, capacity), results: make(chan ReviewResult, capacity),
	}
	sequencer.workers.Add(workers)
	for range workers {
		go sequencer.runWorker()
	}
	return sequencer, nil
}

func (s *ReviewSequencer) runWorker() {
	defer s.workers.Done()
	for request := range s.jobs {
		if s.ctx.Err() != nil {
			return
		}
		evaluation, diagnostics := s.review(s.ctx, request)
		result := ReviewResult{
			Sequence: request.sequence, Order: request.Order, SourcePath: request.Episode.VideoPath,
			Candidate: request.Candidate.Segment, Evaluation: evaluation, Diagnostics: diagnostics, state: request.state,
		}
		select {
		case s.results <- result:
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *ReviewSequencer) Submit(ctx context.Context, request ReviewRequest) (uint64, error) {
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	if s.closed {
		return 0, fmt.Errorf("streaming review sequencer is closed")
	}
	request.sequence = s.next
	sequence := s.next
	s.next++
	select {
	case s.jobs <- request:
		return sequence, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-s.ctx.Done():
		return 0, s.ctx.Err()
	}
}

func (s *ReviewSequencer) Results() <-chan ReviewResult {
	return s.results
}

// CloseAndWait stops accepting new submissions and waits for in-flight reviews.
// The caller must keep draining Results() until the channel closes; a worker
// blocked on a full results buffer cannot exit otherwise, since the sequencer
// context is expected to outlive normal shutdown (only analysisCtx cancellation
// unblocks workers early).
func (s *ReviewSequencer) CloseAndWait() {
	s.closeOnce.Do(func() {
		s.submitMu.Lock()
		s.closed = true
		close(s.jobs)
		s.submitMu.Unlock()
		s.workers.Wait()
		close(s.results)
	})
}

func AudioTextReviewFunc(options Options, dependencies Dependencies) ReviewFunc {
	return func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		result := evaluateAudioTextCandidate(
			ctx, request.Episode, request.EpisodeDir, request.Transcript, request.Candidate,
			request.Audio, request.DurationSec, request.Order.CandidateIndex, options, dependencies,
		)
		return result.evaluation, result.diagnostics
	}
}
