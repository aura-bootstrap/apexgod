package colorstat

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func TestCompensation(t *testing.T) {
	// 偏红源:红色高于均值 → 红色负补偿,其余正补偿
	c := RGB{R: 0.6, G: 0.3, B: 0.3}
	r, g, b := c.Compensation(0.5)
	if math.Abs(r-(-0.1)) > 1e-9 || math.Abs(g-0.05) > 1e-9 || math.Abs(b-0.05) > 1e-9 {
		t.Fatalf("compensation = (%v,%v,%v)", r, g, b)
	}
	// 三通道守恒(补偿总和为 0,不改变整体亮度)
	if math.Abs(r+g+b) > 1e-9 {
		t.Fatalf("sum should be 0, got %v", r+g+b)
	}
	// 中性源(三通道相等) → 零补偿
	r, g, b = RGB{R: 0.5, G: 0.5, B: 0.5}.Compensation(1.0)
	if r != 0 || g != 0 || b != 0 {
		t.Fatalf("neutral source should give zero compensation, got (%v,%v,%v)", r, g, b)
	}
}

func TestFilter(t *testing.T) {
	want := "colorbalance=rs=-0.050:gs=0.020:bs=0.030:rm=-0.050:gm=0.020:bm=0.030:rh=-0.050:gh=0.020:bh=0.030"
	if got := Filter(-0.05, 0.02, 0.03); got != want {
		t.Fatalf("Filter = %q, want %q", got, want)
	}
}

// 同一路径并发 Cached 必须 singleflight:出片开始全部版本 worker 同时取母带色偏,
// 只准首调用真跑全片抽帧,其余等同一份结果。
func TestCachedConcurrentCallsAnalyzeOnce(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	old := analyzeFn
	analyzeFn = func(context.Context, *ffmpeg.Runner, string) (RGB, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return RGB{R: 0.5, G: 0.4, B: 0.3}, nil
	}
	t.Cleanup(func() { analyzeFn = old })

	const workers = 8
	var wg sync.WaitGroup
	results := make(chan RGB, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := Cached(context.Background(), nil, "master.mp4")
			if err != nil {
				t.Error(err)
				return
			}
			results <- v
		}()
	}
	<-started
	// 等所有 worker 都进来后再放行,确保它们确实在等同一份结果
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	close(results)
	for v := range results {
		if v != (RGB{R: 0.5, G: 0.4, B: 0.3}) {
			t.Fatalf("结果不一致: %+v", v)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("analyze 调用 %d 次,应为 1", got)
	}
	// 缓存命中:再次调用不再分析
	if _, err := Cached(context.Background(), nil, "master.mp4"); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("缓存未命中,analyze 调用 %d 次", got)
	}
}
