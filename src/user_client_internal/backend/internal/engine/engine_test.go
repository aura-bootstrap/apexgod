package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/ffmpeg"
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

// ---- 任务 9.6:假 Verifier 三态驱动 Run(挂钩调用次数/失败中止/Zeroize)----

type fakeVerifier struct {
	core         *config.CoreProfile
	fetchErr     error
	checkErr     error
	fetchCalls   int
	checkCalls   int
	lastTaskInfo json.RawMessage
}

func (f *fakeVerifier) Fetch(_ context.Context, ti json.RawMessage) (*config.CoreProfile, int64, error) {
	f.fetchCalls++
	f.lastTaskInfo = ti
	if f.fetchErr != nil {
		return nil, 0, f.fetchErr
	}
	return f.core, 7, nil
}

func (f *fakeVerifier) Check(_ context.Context) error {
	f.checkCalls++
	return f.checkErr
}

// 三态:Fetch 失败 → 开头即中止(EvError,无产出,Check 0 次);
// Fetch 成功 → MergeCore 生效(扫描用 core 的 TargetLength),Run 返回后秘方被清零
func TestRunVerifierGate(t *testing.T) {
	dir := t.TempDir()
	r := ffmpeg.NewRunner(filepath.Join(dir, "bin"))

	// 态① Fetch 失败
	fv := &fakeVerifier{fetchErr: errors.New("CARD_BANNED")}
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.SrcDir = filepath.Join(dir, "无素材")
	events := make(chan Event, 64)
	err := Run(context.Background(), cfg, r, filepath.Join(dir, "w1"), "9", fv, nil, events)
	if err == nil || fv.fetchCalls != 1 || fv.checkCalls != 0 {
		t.Fatalf("Fetch 失败态: err=%v fetch=%d check=%d", err, fv.fetchCalls, fv.checkCalls)
	}
	var sawErr bool
	for _, ev := range drain(events) {
		if ev.Type == EvError {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("Fetch 失败应发 EvError")
	}
	if _, serr := os.Stat(filepath.Join(dir, "w1", "durations.json")); !os.IsNotExist(serr) {
		t.Fatal("Fetch 失败不应有任何产出")
	}

	// 态② Fetch 成功(扫描阶段因无素材失败,但 MergeCore+Zeroize 可断言)
	core := config.DefaultCoreProfile()
	core.Params.FPSChoices = []string{"a", "b", "c"}
	fv2 := &fakeVerifier{core: core}
	cfg2 := config.Default() // 空核
	cfg2.SrcDir = filepath.Join(dir, "无素材")
	cfg2.EpisodeRegex = `^x(\d+)\.mp4$`
	events2 := make(chan Event, 64)
	ti := json.RawMessage(`{"band":true,"target":30}`)
	Run(context.Background(), cfg2, r, filepath.Join(dir, "w2"), "9", fv2, ti, events2)
	if fv2.fetchCalls != 1 {
		t.Fatalf("Fetch 应被调 1 次: %d", fv2.fetchCalls)
	}
	if string(fv2.lastTaskInfo) != string(ti) {
		t.Fatalf("taskInfo 应透传: %s", fv2.lastTaskInfo)
	}
	// 调用方 cfg2 应保持原值(MergeCore 产新对象,不污染入参)
	if cfg2.Params.FPSChoices[0] == "a" {
		t.Fatal("MergeCore 不应改动调用方 cfg")
	}
	// Run 返回后秘方清零(切片共享底层数组,元素被置零)
	for _, s := range core.Params.FPSChoices {
		if s != "" {
			t.Fatalf("Zeroize 后 FPSChoices 应清零: %v", core.Params.FPSChoices)
		}
	}
}

func drain(ch chan Event) []Event {
	close(ch)
	var out []Event
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}
