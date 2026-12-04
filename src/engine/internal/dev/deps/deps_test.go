package deps_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/deps"
)

func drain(t *testing.T, ch <-chan deps.Result, timeout time.Duration) []deps.Result {
	t.Helper()
	var got []deps.Result
	deadline := time.After(timeout)
	for {
		select {
		case res, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, res)
		case <-deadline:
			t.Fatalf("等待探针结果超时,已收 %d 项", len(got))
		}
	}
}

func byID(results []deps.Result) map[string]deps.Result {
	m := make(map[string]deps.Result, len(results))
	for _, r := range results {
		m[r.ID] = r
	}
	return m
}

// TestRegistryRunsProbesConcurrently 用「入闸计数 + 统一放行」证明 N 个探针真的重叠执行:
// 每个探针进入后必须等到全部 N 个都已进入才放行;若 Run 串行调度,首个探针将卡死直到 ctx 超时。
func TestRegistryRunsProbesConcurrently(t *testing.T) {
	const n = 6
	reg := deps.NewRegistry()
	ids := make([]string, 0, n)
	entered := make(chan struct{}, n)
	release := make(chan struct{})
	var maxConcurrent, inFlight atomic.Int32
	for i := 0; i < n; i++ {
		id := string(rune('a' + i))
		ids = append(ids, id)
		reg.Register(id, func(ctx context.Context) deps.Result {
			cur := inFlight.Add(1)
			for {
				old := maxConcurrent.Load()
				if cur <= old || maxConcurrent.CompareAndSwap(old, cur) {
					break
				}
			}
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				t.Errorf("探针在放行前被取消(疑似串行执行): %v", ctx.Err())
			}
			inFlight.Add(-1)
			return deps.Result{Status: deps.StatusPass, Detail: id}
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := reg.Run(ctx, ids)

	// 等全部 N 个探针都进入后统一放行;任何一个没起来都会在这里超时暴露串行调度。
	for i := 0; i < n; i++ {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatalf("只有 %d/%d 个探针并发进入,Run 未并发执行", i, n)
		}
	}
	close(release)

	got := drain(t, results, 5*time.Second)
	if len(got) != n {
		t.Fatalf("应回传 %d 项结果,实得 %d", n, len(got))
	}
	if maxConcurrent.Load() != n {
		t.Fatalf("最大并发数应为 %d,实为 %d", n, maxConcurrent.Load())
	}
	m := byID(got)
	for _, id := range ids {
		if m[id].Status != deps.StatusPass {
			t.Fatalf("探针 %s 应 pass: %+v", id, m[id])
		}
	}
}

// TestRunEmitsOneResultPerProbeAndClosesAfterAll 每项探针恰好一条结果、ID 归一,
// 且结果通道只在全部探针完成后关闭(done 语义)。
func TestRunEmitsOneResultPerProbeAndClosesAfterAll(t *testing.T) {
	reg := deps.NewRegistry()
	var finished sync.WaitGroup
	ids := []string{"ffmpeg", "opencl", "mask"}
	for _, id := range ids {
		id := id
		finished.Add(1)
		reg.Register(id, func(ctx context.Context) deps.Result {
			time.Sleep(20 * time.Millisecond)
			finished.Done()
			// 故意回错 ID/空状态:Run 必须按注册 id 归一并兜底非法状态。
			return deps.Result{ID: "wrong", Status: ""}
		})
	}
	results := reg.Run(context.Background(), ids)
	got := drain(t, results, 5*time.Second)
	if len(got) != len(ids) {
		t.Fatalf("应回传 %d 项,实得 %d", len(ids), len(got))
	}
	// 通道已关闭(drain 返回即 close)⇒ 所有探针必须已跑完。
	done := make(chan struct{})
	go func() { finished.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("通道关闭时仍有探针未完成")
	}
	m := byID(got)
	for _, id := range ids {
		res, ok := m[id]
		if !ok {
			t.Fatalf("缺少 %s 的结果", id)
		}
		if res.Status != deps.StatusFail {
			t.Fatalf("%s 空状态应归一为 fail: %+v", id, res)
		}
	}
}

// TestUnregisteredProbeFails 未注册 id 不阻塞整趟检查,回 fail。
func TestUnregisteredProbeFails(t *testing.T) {
	reg := deps.NewRegistry()
	reg.Register("ffmpeg", func(ctx context.Context) deps.Result {
		return deps.Result{Status: deps.StatusPass}
	})
	got := drain(t, reg.Run(context.Background(), []string{"ffmpeg", "ghost"}), time.Second)
	m := byID(got)
	if m["ffmpeg"].Status != deps.StatusPass {
		t.Fatalf("已注册探针应 pass: %+v", m["ffmpeg"])
	}
	if m["ghost"].Status != deps.StatusFail {
		t.Fatalf("未注册 id 应 fail: %+v", m["ghost"])
	}
}

// TestFailingAndDegradedProbesIsolated 一个探针 fail 不影响其余 pass;degraded 状态原样透传。
func TestFailingAndDegradedProbesIsolated(t *testing.T) {
	reg := deps.NewRegistry()
	reg.Register("pass1", func(ctx context.Context) deps.Result { return deps.Result{Status: deps.StatusPass, Detail: "ok"} })
	reg.Register("pass2", func(ctx context.Context) deps.Result { return deps.Result{Status: deps.StatusPass, Detail: "ok"} })
	reg.Register("broken", func(ctx context.Context) deps.Result { return deps.Result{Status: deps.StatusFail, Detail: "坏了"} })
	reg.Register("opencl", func(ctx context.Context) deps.Result {
		return deps.Result{Status: deps.StatusDegraded, Detail: "回退 CPU"}
	})

	got := drain(t, reg.Run(context.Background(), []string{"pass1", "broken", "pass2", "opencl"}), time.Second)
	if len(got) != 4 {
		t.Fatalf("应回传 4 项,实得 %d", len(got))
	}
	m := byID(got)
	if m["pass1"].Status != deps.StatusPass || m["pass2"].Status != deps.StatusPass {
		t.Fatalf("失败探针不应拖垮其余: %+v", m)
	}
	if m["broken"].Status != deps.StatusFail || m["broken"].Detail != "坏了" {
		t.Fatalf("fail 结果应原样回传: %+v", m["broken"])
	}
	if m["opencl"].Status != deps.StatusDegraded {
		t.Fatalf("degraded 结果应原样回传: %+v", m["opencl"])
	}
}

// TestChecksForModeLists 清单与未知模式拒绝。
func TestChecksForModeLists(t *testing.T) {
	cases := []struct {
		name    string
		mode    string
		edition deps.Edition
		want    []string
	}{
		{"traditional user", deps.ModeTraditional, deps.EditionUser,
			[]string{"assets", "ffmpeg", "libass", "opencl", "mask", "fonts", "subtitlefonts", "modelcenter", "modelcomponents", "modelweights", "cardkey"}},
		{"traditional dev", deps.ModeTraditional, deps.EditionDev,
			[]string{"assets", "ffmpeg", "libass", "opencl", "mask", "fonts", "subtitlefonts", "modelcenter", "modelcomponents", "modelweights", "localauth"}},
		{"ai user", deps.ModeAI, deps.EditionUser,
			[]string{"assets", "ffmpeg", "modelcenter", "modelcomponents", "modelweights", "generation", "facedetect", "cardkey"}},
		{"ai dev", deps.ModeAI, deps.EditionDev,
			[]string{"assets", "ffmpeg", "modelcenter", "modelcomponents", "modelweights", "generation", "modelconfig", "facedetect", "localauth"}},
	}
	for _, tc := range cases {
		got, err := deps.ChecksFor(tc.mode, tc.edition)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("%s: 清单 %v,期望 %v", tc.name, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: 清单 %v,期望 %v", tc.name, got, tc.want)
			}
		}
	}
	if _, err := deps.ChecksFor("bogus", deps.EditionUser); err == nil {
		t.Fatal("未知模式应报错(端点据此 400)")
	}
	if _, err := deps.ChecksFor("", deps.EditionDev); err == nil {
		t.Fatal("空模式应报错")
	}
}
