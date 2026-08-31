package engine

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// ---- 协程池语义（与 engine 同构的调度原语） ----

func drainJobs(ctx context.Context, jobs chan int, workers int, fn func(v int) error) {
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for v := range jobs {
				if ctx.Err() != nil {
					return
				}
				fn(v)
			}
		}()
	}
	wg.Wait()
}

func TestPoolNoDupNoLoss(t *testing.T) {
	const total = 200
	jobs := make(chan int, total)
	for i := 1; i <= total; i++ {
		jobs <- i
	}
	close(jobs)
	var mu sync.Mutex
	seen := map[int]int{}
	drainJobs(context.Background(), jobs, 4, func(v int) error {
		mu.Lock()
		seen[v]++
		mu.Unlock()
		return nil
	})
	for i := 1; i <= total; i++ {
		if seen[i] != 1 {
			t.Fatalf("job %d ran %d times", i, seen[i])
		}
	}
}

func TestPoolStopNoNewJobs(t *testing.T) {
	const total = 100
	jobs := make(chan int, total)
	for i := 1; i <= total; i++ {
		jobs <- i
	}
	close(jobs)
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	ran := 0
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for v := range jobs {
			if ctx.Err() != nil {
				return
			}
			mu.Lock()
			ran++
			mu.Unlock()
			if v == 3 {
				cancel()
			}
		}
	}()
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if ran > 5 {
		t.Fatalf("ran %d jobs after cancel at 3", ran)
	}
}

// ---- 事件与 ring buffer ----

type ring struct {
	buf  []Event
	head int
	n    int
}

func newRing(cap int) *ring { return &ring{buf: make([]Event, cap)} }

func (r *ring) add(e Event) {
	r.buf[r.head%len(r.buf)] = e
	r.head++
	if r.n < len(r.buf) {
		r.n++
	}
}

func (r *ring) all() []Event {
	out := make([]Event, 0, r.n)
	start := r.head - r.n
	for i := start; i < r.head; i++ {
		out = append(out, r.buf[i%len(r.buf)])
	}
	return out
}

func TestRingBuffer(t *testing.T) {
	r := newRing(3)
	for i := 1; i <= 5; i++ {
		r.add(Event{Type: EvLog, Msg: fmt.Sprintf("m%d", i)})
	}
	all := r.all()
	if len(all) != 3 || all[0].Msg != "m3" || all[2].Msg != "m5" {
		t.Fatalf("ring content = %+v", all)
	}
}

func TestEmitNonBlocking(t *testing.T) {
	ch := make(chan Event, 2)
	for i := 0; i < 10; i++ {
		emit(ch, Event{Type: EvLog, Msg: "x"})
	}
	if len(ch) != 2 {
		t.Fatalf("channel should hold 2, got %d", len(ch))
	}
	// 时间戳已填
	if ch != nil {
		e := <-ch
		if e.Ts.IsZero() || time.Since(e.Ts) > time.Minute {
			t.Fatal("timestamp not set")
		}
	}
}
