package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"fengshen-slicer/engine/internal/shared/sysinfo"

	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

var (
	ErrSourceQueueClosed  = errors.New("动态出片队列已关闭")
	ErrDuplicateSourceSeq = errors.New("高光版本 seq 重复")
)

// SourceSubmitter accepts selected sources until CloseAndWait. Submit's context
// bounds backpressure only; it does not cancel work after acceptance.
type SourceSubmitter interface {
	Submit(context.Context, SourceVersion) error
	CloseAndWait(context.Context) error
}

// DynamicSourceQueue runs the single-version traditional core without a fixed
// total. The jobs channel and configured worker count bound queued and active
// work, while the underlying store remains the resume authority.
type DynamicSourceQueue struct {
	taskCtx context.Context
	ctx     context.Context
	cancel  context.CancelFunc

	cfg     *config.Config
	runner  *ffmpeg.Runner
	workDir string
	batch   string
	vf      Verifier
	events  chan<- Event
	opts    SourceOptions
	store   sourceVersionStore
	ops     sourceVersionOperations

	jobs       chan SourceVersion
	closed     chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
	submitters sync.WaitGroup
	workers    sync.WaitGroup

	mu        sync.Mutex
	isClosed  bool
	seen      map[int]struct{}
	submitted int
	completed int

	abortMu  sync.Mutex
	abortErr error
	cleanup  func()
	result   error
}

// NewDynamicSourceQueue performs the same configuration, authorization and
// finishing setup as RunSources. capacity must be positive; workers come from
// Concurrency.TaskScheduling.VersionsPerTask.
func NewDynamicSourceQueue(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, opts SourceOptions, capacity int) (*DynamicSourceQueue, error) {
	if capacity < 1 {
		return nil, fmt.Errorf("动态出片队列容量必须大于零")
	}
	run, err := prepareSourceRun(ctx, cfg, r, workDir, vf, taskInfo, events, "动态", opts)
	if err != nil {
		return nil, err
	}
	opts.subtitleProcessor = run.subtitleProcessor
	queue, err := newDynamicSourceQueue(run.ctx, run.cfg, r, workDir, batch, vf, events, opts, run.store, defaultSourceVersionOperations(), capacity)
	if err != nil {
		run.cleanup()
		return nil, err
	}
	queue.taskCtx = ctx
	queue.cleanup = run.cleanup
	return queue, nil
}

func newDynamicSourceQueue(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, events chan<- Event, opts SourceOptions, st sourceVersionStore, ops sourceVersionOperations, capacity int) (*DynamicSourceQueue, error) {
	if capacity < 1 {
		return nil, fmt.Errorf("动态出片队列容量必须大于零")
	}
	workerCount := cfg.Concurrency.TaskScheduling.VersionsPerTask
	if workerCount < 1 {
		return nil, fmt.Errorf("动态出片版本并发必须大于零")
	}
	queueCtx, cancel := context.WithCancel(ctx)
	if opts.GPUContentionAware {
		// 选片与出片并发争用 SM:每次重组编码参数时实时采样,SM 饱和则该版本 OpenCL
		// 色彩退避 CPU 滤镜(NVENC 独立 ASIC 不受影响)。未探测到 GPU 时视为闲置,不退避。
		queueCtx = compose.WithGPUComputeGate(queueCtx, func() bool {
			stat := sysinfo.GPUStatOnce()
			return !stat.OK || stat.SMUsage < smBackoffThreshold
		})
	}
	q := &DynamicSourceQueue{
		taskCtx: ctx, ctx: queueCtx, cancel: cancel,
		cfg: cfg, runner: r, workDir: workDir, batch: batch, vf: vf, events: events,
		opts: opts, store: st, ops: ops,
		jobs: make(chan SourceVersion, capacity), closed: make(chan struct{}), done: make(chan struct{}),
		seen: make(map[int]struct{}), cleanup: func() {},
	}
	configureSourceVersionWorkers(queueCtx, cfg, r, events, workerCount, opts.GPUContentionAware)
	logEv(events, "动态出片队列容量=%d", capacity)
	q.workers.Add(workerCount)
	for index := 0; index < workerCount; index++ {
		go q.runWorker(index)
	}
	return q, nil
}

func (q *DynamicSourceQueue) runWorker(index int) {
	defer q.workers.Done()
	if index > 0 {
		select {
		case <-time.After(time.Duration(index) * versionStartStagger):
		case <-q.ctx.Done():
			return
		}
	}
	for source := range q.jobs {
		if q.ctx.Err() != nil {
			return
		}
		completed, fatal := executeSourceVersion(q.ctx, q.cfg, q.runner, q.workDir, q.batch, q.vf, q.events, source, q.opts, q.store, q.ops)
		if completed {
			q.mu.Lock()
			q.completed++
			q.mu.Unlock()
		}
		if fatal != nil {
			q.abortMu.Lock()
			first := q.abortErr == nil
			if first {
				q.abortErr = fatal.err
			}
			q.abortMu.Unlock()
			if first {
				emit(q.events, Event{Type: EvError, Msg: fatal.message})
				q.cancel()
			}
			return
		}
	}
}

// Submit reserves a seq before waiting for capacity, rejects concurrent or
// later duplicates, and removes the reservation if the wait is canceled.
// A closed queue is reported as ErrSourceQueueClosed even after shutdown has
// already canceled the internal queue context, since that cancellation is an
// implementation detail of CloseAndWait rather than the caller's own context.
func (q *DynamicSourceQueue) Submit(ctx context.Context, source SourceVersion) error {
	if source.Seq < 1 {
		return fmt.Errorf("高光版本 seq 必须是正整数: %d", source.Seq)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	closed := q.isClosed
	q.mu.Unlock()
	if closed {
		return ErrSourceQueueClosed
	}
	if err := q.ctx.Err(); err != nil {
		return err
	}
	pending := false
	for _, seq := range q.store.Pending(source.Seq) {
		if seq == source.Seq {
			pending = true
			break
		}
	}

	q.mu.Lock()
	if q.isClosed {
		q.mu.Unlock()
		return ErrSourceQueueClosed
	}
	if _, exists := q.seen[source.Seq]; exists {
		q.mu.Unlock()
		return fmt.Errorf("%w: %d", ErrDuplicateSourceSeq, source.Seq)
	}
	q.seen[source.Seq] = struct{}{}
	if !pending {
		q.mu.Unlock()
		return nil
	}
	q.submitters.Add(1)
	q.mu.Unlock()

	accepted := false
	defer func() {
		q.submitters.Done()
		if !accepted {
			q.mu.Lock()
			delete(q.seen, source.Seq)
			q.mu.Unlock()
		}
	}()
	select {
	case q.jobs <- source:
		q.mu.Lock()
		q.submitted++
		q.mu.Unlock()
		accepted = true
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-q.ctx.Done():
		return q.ctx.Err()
	case <-q.closed:
		return ErrSourceQueueClosed
	}
}

// CloseAndWait stops new submissions, drains accepted work and cleans temporary
// source directories. Canceling waitCtx also cancels active traditional work;
// reaching an analysis target should instead close with a live task context.
func (q *DynamicSourceQueue) CloseAndWait(ctx context.Context) error {
	q.closeOnce.Do(func() {
		q.mu.Lock()
		q.isClosed = true
		close(q.closed)
		q.mu.Unlock()
		go func() {
			q.submitters.Wait()
			close(q.jobs)
			q.workers.Wait()
			q.cancel()
			q.abortMu.Lock()
			q.result = q.abortErr
			q.abortMu.Unlock()
			q.result = withTraditionalSourceCleanup(q.workDir, q.opts.BeforeSourceCleanup, func() error { return q.result })
			q.cleanup()
			if err := q.taskCtx.Err(); err != nil {
				q.result = errors.Join(q.result, err)
			}
			q.mu.Lock()
			completed, submitted := q.completed, q.submitted
			q.mu.Unlock()
			if q.result == nil {
				if submitted == 0 {
					emit(q.events, Event{Type: EvAllDone, Msg: "无待处理版本"})
				} else {
					emit(q.events, Event{Type: EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", completed, submitted)})
				}
			}
			close(q.done)
		}()
	})
	select {
	case <-q.done:
		return q.result
	case <-ctx.Done():
		q.cancel()
		<-q.done
		if errors.Is(q.result, ctx.Err()) {
			return q.result
		}
		return errors.Join(ctx.Err(), q.result)
	}
}
