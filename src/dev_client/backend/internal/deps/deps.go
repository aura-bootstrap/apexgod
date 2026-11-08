// Package deps Phase 3 依赖检查:探针注册表 + 模式清单 + 单趟并发执行。
//
// 判据 = 功能打通真跑探针(spec 需求 3),不以文件存在为准。每个探针都是既有
// 子系统的薄包装(见 probes.go),保持廉价、可测;单元测试直接向 Registry 注入
// 假探针,不经生产接线(NewProductionRegistry)。
//
// 共享探针规则:ffmpeg 与 cardkey 只实现/注册一次,两模式清单引用同一 id,
// 不做按模式的第二套路径。
package deps

import (
	"context"
	"sync"
)

// Result.Status 取值。模型中心/交付组件/权重证据未知也按可选项 degraded。
const (
	StatusPass     = "pass"
	StatusFail     = "fail"
	StatusDegraded = "degraded"
)

// Result 单项依赖探针结果(SSE dep-result 载荷)。
type Result struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// Probe 依赖探针:真跑一次子系统功能并给出判定。ctx 承载请求取消。
type Probe func(ctx context.Context) Result

// Registry 依赖 id -> Probe 的注册表。并发安全;Run 单趟并发执行、逐项回传。
type Registry struct {
	mu      sync.RWMutex
	probes  map[string]Probe
	prepare func(context.Context) context.Context
}

// NewRegistry 返回空注册表(测试注入假探针 / 生产由 NewProductionRegistry 接线)。
func NewRegistry() *Registry { return &Registry{probes: make(map[string]Probe)} }

// Register 注册(或覆盖)一个探针。
func (r *Registry) Register(id string, p Probe) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probes[id] = p
}

// Lookup 按 id 取探针。
func (r *Registry) Lookup(id string) (Probe, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.probes[id]
	return p, ok
}

// Run 单趟并发:每个 id 一个 goroutine 同时起跑,结果随完成逐项送入返回通道;
// 全部完成后通道关闭(done 只在所有探针结束后到达)。通道带 len(ids) 缓冲,
// 读方提前离场(请求 ctx 取消)也不会阻塞探针 goroutine 泄漏。
// 未注册 id 回 fail 结果;探针 panic 归一为 fail,不拖垮整趟检查。
func (r *Registry) Run(ctx context.Context, ids []string) <-chan Result {
	out := make(chan Result, len(ids))
	if r.prepare != nil {
		ctx = r.prepare(ctx)
	}
	var wg sync.WaitGroup
	seen := make(map[string]bool)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		probe, ok := r.Lookup(id)
		wg.Add(1)
		go func(id string, probe Probe, ok bool) {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			res := runOne(ctx, id, probe, ok)
			if ctx.Err() != nil {
				return
			}
			select {
			case out <- res:
			case <-ctx.Done():
			}
		}(id, probe, ok)
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out
}

func runOne(ctx context.Context, id string, probe Probe, registered bool) (res Result) {
	defer func() {
		if recovered := recover(); recovered != nil {
			res = Result{ID: id, Status: StatusFail, Detail: "探针异常终止"}
		}
		res.ID = id
		if res.Status != StatusPass && res.Status != StatusFail && res.Status != StatusDegraded {
			res.Status = StatusFail
		}
	}()
	if !registered || probe == nil {
		return Result{ID: id, Status: StatusFail, Detail: "探针未注册"}
	}
	return probe(ctx)
}
