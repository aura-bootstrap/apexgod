package runtimeadapter

import (
	"context"
	"errors"
	"sync"
)

const maxWhisperStreamWorkers = 4

// whisperWorker owns one shim and its persistent native model contexts. The
// current resolution is pinned until the worker is closed; duplicate resolutions
// acquired by later episodes retain their ordinary episode-scoped release.
type whisperWorker struct {
	key        string
	generation uint64
	session    *shimSession
	release    func()
}

func (w *whisperWorker) Close() error {
	var err error
	if w.session != nil {
		err = w.session.Close()
	}
	if w.release != nil {
		w.release()
		w.release = nil
	}
	return err
}

type whisperWorkerPool struct {
	mu         sync.Mutex
	idle       []*whisperWorker
	total      int
	generation uint64
	closed     bool
	changed    chan struct{}
}

func newWhisperWorkerPool() *whisperWorkerPool {
	return &whisperWorkerPool{changed: make(chan struct{})}
}

func (p *whisperWorkerPool) lock()   { p.mu.Lock() }
func (p *whisperWorkerPool) unlock() { p.mu.Unlock() }

func (p *whisperWorkerPool) signalLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *whisperWorkerPool) acquire(ctx context.Context, key string, create func() (*whisperWorker, error)) (*whisperWorker, error) {
	for {
		p.lock()
		if p.closed {
			p.unlock()
			return nil, errors.New("center_closed")
		}
		for i, worker := range p.idle {
			if worker.key != key {
				continue
			}
			p.idle = append(p.idle[:i], p.idle[i+1:]...)
			p.signalLocked()
			p.unlock()
			return worker, nil
		}
		// An idle worker for another model must not permanently occupy all four
		// slots. Evict the oldest one and replace it outside the lock.
		if p.total >= maxWhisperStreamWorkers && len(p.idle) > 0 {
			worker := p.idle[0]
			p.idle = p.idle[1:]
			p.total--
			p.generation++
			p.signalLocked()
			p.unlock()
			_ = worker.Close()
			continue
		}
		if p.total < maxWhisperStreamWorkers {
			p.total++
			generation := p.generation
			p.unlock()
			worker, err := create()
			if err == nil {
				worker.generation = generation
			}
			p.lock()
			p.total--
			if err == nil && !p.closed && p.generation == generation {
				p.total++
				p.signalLocked()
				p.unlock()
				return worker, nil
			}
			p.signalLocked()
			p.unlock()
			if err != nil {
				return nil, err
			}
			_ = worker.Close()
			return nil, errors.New("center_closed")
		}
		changed := p.changed
		p.unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

func (p *whisperWorkerPool) release(worker *whisperWorker, reusable bool) {
	if worker == nil {
		return
	}
	p.lock()
	if reusable && !p.closed && worker.generation == p.generation {
		p.idle = append(p.idle, worker)
		p.signalLocked()
		p.unlock()
		return
	}
	p.total--
	p.signalLocked()
	p.unlock()
	_ = worker.Close()
}

// evict closes only idle workers. Active workers carry the old generation and
// are closed when their current episode returns them.
func (p *whisperWorkerPool) evict() error {
	p.lock()
	workers := p.idle
	p.idle = nil
	p.total -= len(workers)
	p.generation++
	p.signalLocked()
	p.unlock()
	return closeWhisperWorkers(workers)
}

func (p *whisperWorkerPool) close() error {
	p.lock()
	p.closed = true
	workers := p.idle
	p.idle = nil
	p.total -= len(workers)
	p.generation++
	p.signalLocked()
	p.unlock()
	return closeWhisperWorkers(workers)
}

func closeWhisperWorkers(workers []*whisperWorker) error {
	var err error
	for _, worker := range workers {
		if closeErr := worker.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}
	return err
}
