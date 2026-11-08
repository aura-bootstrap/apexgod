package audio

import (
	"context"
	"errors"
	"sync"
	"testing"
)

type countingPreparer struct {
	mu            sync.Mutex
	calls         int
	started       chan struct{}
	secondStarted chan struct{}
	release       chan struct{}
	once          sync.Once
	secondOnce    sync.Once
	err           error
}

func (p *countingPreparer) Prepare(ctx context.Context, request AudioPrepareRequest) (PreparedAudio, error) {
	p.mu.Lock()
	p.calls++
	calls := p.calls
	p.mu.Unlock()
	if p.started != nil {
		p.once.Do(func() { close(p.started) })
	}
	if calls == 2 && p.secondStarted != nil {
		p.secondOnce.Do(func() { close(p.secondStarted) })
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return PreparedAudio{}, ctx.Err()
		}
	}
	if p.err != nil {
		return PreparedAudio{}, p.err
	}
	result := validPrepared(AnalysisWAVPath(request.TaskTempDir, request.EpisodeNumber), 1)
	result.EpisodeNumber = request.EpisodeNumber
	result.SourceVideoPath = request.SourceVideoPath
	return result, nil
}

func (p *countingPreparer) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestEpisodeCacheSharesConcurrentPreparation(t *testing.T) {
	backend := &countingPreparer{started: make(chan struct{}), release: make(chan struct{})}
	cache := NewEpisodeCache(backend)
	request := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir(), Format: AnalysisFormat()}
	const consumers = 8
	start := make(chan struct{})
	results := make(chan PreparedAudio, consumers)
	errorsChannel := make(chan error, consumers)
	var wait sync.WaitGroup
	wait.Add(consumers)
	for index := 0; index < consumers; index++ {
		go func() {
			defer wait.Done()
			<-start
			prepared, err := cache.Prepare(context.Background(), request)
			results <- prepared
			errorsChannel <- err
		}()
	}
	close(start)
	<-backend.started
	close(backend.release)
	wait.Wait()
	close(results)
	close(errorsChannel)
	for err := range errorsChannel {
		if err != nil {
			t.Fatal(err)
		}
	}
	for result := range results {
		if result.EpisodeNumber != 1 || result.WAVPath != AnalysisWAVPath(request.TaskTempDir, 1) {
			t.Fatalf("shared result mismatch: %+v", result)
		}
	}
	if backend.callCount() != 1 {
		t.Fatalf("preparer calls = %d, want one per episode", backend.callCount())
	}
}

func TestEpisodeCacheCachesFailureAndSeparatesEpisodes(t *testing.T) {
	failure := &PreparationError{EpisodeNumber: 1, Kind: FailureExtraction, Err: ErrExtraction}
	backend := &countingPreparer{err: failure}
	cache := NewEpisodeCache(backend)
	request := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir()}
	for index := 0; index < 2; index++ {
		if _, err := cache.Prepare(context.Background(), request); !errors.Is(err, ErrExtraction) {
			t.Fatalf("cached failure = %v", err)
		}
	}
	if backend.callCount() != 1 {
		t.Fatalf("failure was retried by another candidate: %d", backend.callCount())
	}

	other := &countingPreparer{}
	cache = NewEpisodeCache(other)
	first := request
	second := request
	second.EpisodeNumber = 2
	second.SourceVideoPath = "E02.mp4"
	_, _ = cache.Prepare(context.Background(), first)
	_, _ = cache.Prepare(context.Background(), second)
	if other.callCount() != 2 {
		t.Fatalf("different episodes shared preparation: %d", other.callCount())
	}
}

func TestEpisodeCacheWaitingConsumerCanCancel(t *testing.T) {
	backend := &countingPreparer{started: make(chan struct{}), release: make(chan struct{})}
	cache := NewEpisodeCache(backend)
	request := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir()}
	firstDone := make(chan error, 1)
	go func() {
		_, err := cache.Prepare(context.Background(), request)
		firstDone <- err
	}()
	<-backend.started
	ctx, cancel := context.WithCancel(context.Background())
	secondDone := make(chan error, 1)
	go func() {
		_, err := cache.Prepare(ctx, request)
		secondDone <- err
	}()
	cancel()
	if err := <-secondDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting consumer error = %v", err)
	}
	close(backend.release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if backend.callCount() != 1 {
		t.Fatalf("preparer calls = %d", backend.callCount())
	}
}

func TestEpisodeCacheOwnerCancellationDoesNotPoisonHealthyWaiter(t *testing.T) {
	backend := &countingPreparer{
		started: make(chan struct{}), secondStarted: make(chan struct{}), release: make(chan struct{}),
	}
	cache := NewEpisodeCache(backend)
	request := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir()}
	ownerContext, cancelOwner := context.WithCancel(context.Background())
	ownerDone := make(chan error, 1)
	go func() {
		_, err := cache.Prepare(ownerContext, request)
		ownerDone <- err
	}()
	<-backend.started
	healthyDone := make(chan error, 1)
	go func() {
		_, err := cache.Prepare(context.Background(), request)
		healthyDone <- err
	}()
	cancelOwner()
	if err := <-ownerDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("owner cancellation = %v", err)
	}
	<-backend.secondStarted
	close(backend.release)
	if err := <-healthyDone; err != nil {
		t.Fatalf("healthy waiter inherited owner cancellation: %v", err)
	}
	if backend.callCount() != 2 {
		t.Fatalf("healthy waiter did not retry exactly once: %d", backend.callCount())
	}
	prepared, err := cache.Prepare(context.Background(), request)
	if err != nil || prepared.EpisodeNumber != 1 || backend.callCount() != 2 {
		t.Fatalf("successful retry was not cached: prepared=%+v err=%v calls=%d", prepared, err, backend.callCount())
	}
}

func TestEpisodeCachePreCanceledCallerDoesNotStartOrCacheWork(t *testing.T) {
	backend := &countingPreparer{}
	cache := NewEpisodeCache(backend)
	request := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.Prepare(ctx, request); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled preparation = %v", err)
	}
	if backend.callCount() != 0 {
		t.Fatalf("pre-canceled caller started preparation: %d", backend.callCount())
	}
	if _, err := cache.Prepare(context.Background(), request); err != nil {
		t.Fatalf("healthy caller could not prepare after cancellation: %v", err)
	}
	if backend.callCount() != 1 {
		t.Fatalf("healthy preparation calls = %d", backend.callCount())
	}
}
