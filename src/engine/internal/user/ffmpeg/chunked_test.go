package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type chunkFake struct {
	r        *Runner
	out      string
	mu       sync.Mutex
	ranArgs  [][]string
	threads  []ThreadConfig
	limited  []bool
	failAt   int // 该段索引返回错误;-1 全成功
	mergeArg []string
	merged   bool
	validOk  bool
	canceled bool
}

func newChunkFake(t *testing.T) *chunkFake {
	t.Helper()
	f := &chunkFake{r: NewRunner(t.TempDir()), out: filepath.Join(t.TempDir(), "out.mp4"), failAt: -1, validOk: true}
	f.r.runFn = func(ctx context.Context, args []string, _ float64, _ int64, cb func(float64), _ string, cpuLimited bool) error {
		cfg, _ := ctx.Value(threadConfigKey{}).(ThreadConfig)
		f.mu.Lock()
		f.threads = append(f.threads, cfg)
		f.limited = append(f.limited, cpuLimited)
		f.ranArgs = append(f.ranArgs, append([]string{}, args...))
		f.mu.Unlock()
		if f.canceled {
			return ctx.Err()
		}
		i := chunkIndexFromPath(args[len(args)-1])
		if cb != nil {
			cb(0.5)
			cb(1)
		}
		if f.failAt >= 0 && i == f.failAt {
			_ = os.WriteFile(args[len(args)-1], []byte("partial"), 0o644)
			return errors.New("encode failed")
		}
		return os.WriteFile(args[len(args)-1], []byte("chunk"), 0o644)
	}
	f.r.mergeFn = func(_ context.Context, args []string, _ string) error {
		f.mu.Lock()
		f.mergeArg = append([]string{}, args...)
		f.mu.Unlock()
		if !f.validOk {
			return nil
		}
		f.merged = true
		return os.WriteFile(f.out, []byte("merged"), 0o644)
	}
	f.r.validateFn = func(_ context.Context, _ string, _ float64) error {
		if !f.validOk {
			return errors.New("validate failed")
		}
		return nil
	}
	return f
}

func chunkIndexFromPath(p string) int {
	base := filepath.Base(p)
	if !strings.Contains(base, ".chunk") {
		return -1
	}
	tail := strings.TrimSuffix(base[strings.LastIndex(base, ".chunk")+6:], ".mp4")
	i, _ := strconv.Atoi(tail)
	return i
}

func (f *chunkFake) build(out string) ChunkBuild {
	return func(_, _ string, i, _ int, _ float64, chunkOut string) []string {
		if chunkOut != chunkPath(out, i) {
			panic(fmt.Sprintf("chunkOut %q ≠ 约定 %q", chunkOut, chunkPath(out, i)))
		}
		return []string{"-y", "-ss", fmt.Sprintf("%d", i*10), "-c:v", CPUCodec, "-b:a", "128k", chunkOut}
	}
}

func (f *chunkFake) run(t *testing.T, totalSec float64) error {
	t.Helper()
	return f.r.runChunkedCPU(context.Background(), f.build(f.out), CPUCodec, CPUPreset,
		totalSec, nil, filepath.Join(t.TempDir(), "encode.log"), f.out, nil)
}

func (f *chunkFake) ranCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.ranArgs)
}

func TestChunkCount(t *testing.T) {
	for _, tc := range []struct {
		totalSec float64
		cores    int
		want     int
	}{
		{89.9, 16, 0}, // 短于门槛不分段
		{200, 2, 0},   // 核数不足不分段
		{200, 16, 12}, // 16×0.8=12.8→12
		{200, 64, 16}, // 段数上限 16
		{100, 16, 12}, // 时长上限 100/6=16 不收紧
		{95, 16, 12},  // 95/6=15 仍 12
		{90, 4, 3},    // 4 核×0.8=3.2→3
		{12, 4, 0},    // 时长门槛优先于核数
	} {
		if got := chunkCount(tc.totalSec, tc.cores); got != tc.want {
			t.Errorf("chunkCount(%v,%d)=%d want %d", tc.totalSec, tc.cores, got, tc.want)
		}
	}
}

func TestRunChunkedCPURunsAllChunks(t *testing.T) {
	f := newChunkFake(t)
	if err := f.run(t, 200); err != nil {
		t.Fatal(err)
	}
	if got := f.ranCount(); got < 2 {
		t.Fatalf("分段数 %d <2", got)
	}
	f.mu.Lock()
	threads := append([]ThreadConfig{}, f.threads...)
	limited := append([]bool{}, f.limited...)
	mergeArg := append([]string{}, f.mergeArg...)
	f.mu.Unlock()
	for i, cfg := range threads {
		if cfg != (ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1}) {
			t.Errorf("段 %d 线程配置 %+v,应全 1", i, cfg)
		}
		if !limited[i] {
			t.Errorf("段 %d 未走 CPU 限额 Job", i)
		}
	}
	if !f.merged {
		t.Fatal("未调用合并")
	}
	joined := strings.Join(mergeArg, " ")
	if !strings.Contains(joined, "-f concat") || !strings.Contains(joined, "-c:v copy") ||
		!strings.Contains(joined, "-c:a aac") || !strings.Contains(joined, "-b:a 128k") ||
		!strings.Contains(joined, "+faststart") {
		t.Errorf("合并参数异常: %s", joined)
	}
	if got, _ := os.ReadFile(f.out); string(got) != "merged" {
		t.Fatalf("产物内容 %q", got)
	}
	// 成功后分段残骸已清
	if _, err := os.Stat(chunkPath(f.out, 0)); !os.IsNotExist(err) {
		t.Error("分段残骸未清理")
	}
	if _, err := os.Stat(chunkListPath(f.out)); !os.IsNotExist(err) {
		t.Error("清单文件未清理")
	}
}

func TestRunChunkedCPUProgressMonotonic(t *testing.T) {
	f := newChunkFake(t)
	var pmu sync.Mutex
	var pcts []float64
	err := f.r.runChunkedCPU(context.Background(), f.build(f.out), CPUCodec, CPUPreset,
		200, func(pct float64) { pmu.Lock(); pcts = append(pcts, pct); pmu.Unlock() },
		filepath.Join(t.TempDir(), "encode.log"), f.out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pcts) == 0 {
		t.Fatal("无进度回调")
	}
	for i := 1; i < len(pcts); i++ {
		if pcts[i] < pcts[i-1] {
			t.Fatalf("进度回退: %v", pcts)
		}
	}
	if pcts[len(pcts)-1] != 1 {
		t.Fatalf("末进度 %v ≠ 1", pcts[len(pcts)-1])
	}
}

func TestRunChunkedCPUChunkFailureCleansUp(t *testing.T) {
	f := newChunkFake(t)
	f.failAt = 1
	err := f.run(t, 200)
	if err == nil || !strings.Contains(err.Error(), "分段 2/") {
		t.Fatalf("err=%v", err)
	}
	if f.merged {
		t.Fatal("段失败不应合并")
	}
	if _, serr := os.Stat(chunkPath(f.out, 1)); !os.IsNotExist(serr) {
		t.Error("失败段残骸未清理")
	}
}

func TestRunChunkedCPUValidateFailureRemovesOutput(t *testing.T) {
	f := newChunkFake(t)
	f.validOk = false
	err := f.run(t, 200)
	if err == nil || !strings.Contains(err.Error(), "validate failed") {
		t.Fatalf("err=%v", err)
	}
	if _, serr := os.Stat(f.out); !os.IsNotExist(serr) {
		t.Error("校验失败产物未删除")
	}
}

func TestRunChunkedCPUCancelCleansUp(t *testing.T) {
	f := newChunkFake(t)
	f.canceled = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := f.r.runChunkedCPU(ctx, f.build(f.out), CPUCodec, CPUPreset,
		200, nil, filepath.Join(t.TempDir(), "encode.log"), f.out, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if _, serr := os.Stat(chunkPath(f.out, 0)); !os.IsNotExist(serr) {
		t.Error("取消后分段残骸未清理")
	}
}

func TestRunChunkedCPUUnsupported(t *testing.T) {
	f := newChunkFake(t)
	nilBuild := func(_, _ string, _, _ int, _ float64, _ string) []string { return nil }
	err := f.r.runChunkedCPU(context.Background(), nilBuild, CPUCodec, CPUPreset,
		200, nil, "", f.out, nil)
	if !errors.Is(err, errChunkUnsupported) {
		t.Fatalf("err=%v", err)
	}
	if f.ranCount() != 0 {
		t.Fatal("不支持分段时不应执行任何段")
	}
}

func TestRunChunkedCPUBelowThreshold(t *testing.T) {
	f := newChunkFake(t)
	called := false
	build := func(_, _ string, _, _ int, _ float64, _ string) []string { called = true; return nil }
	err := f.r.runChunkedCPU(context.Background(), build, CPUCodec, CPUPreset,
		10, nil, "", f.out, nil)
	if !errors.Is(err, errChunkUnsupported) {
		t.Fatalf("err=%v", err)
	}
	if called {
		t.Fatal("低于门槛不应调用 chunkBuild")
	}
}

func TestRunEncodeCPUUsesChunked(t *testing.T) {
	f := newChunkFake(t)
	serialBuild := func(codec, preset string, _ bool) []string {
		return []string{"-y", "-c:v", codec, f.out}
	}
	err := f.r.RunEncode(context.Background(), CPUCodec, CPUPreset, serialBuild, f.build(f.out),
		200, 0, nil, filepath.Join(t.TempDir(), "encode.log"), f.out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !f.merged {
		t.Fatal("CPU 档未走分段合并")
	}
	f.mu.Lock()
	args := append([][]string{}, f.ranArgs...)
	f.mu.Unlock()
	for i, a := range args {
		if !strings.Contains(a[len(a)-1], ".chunk") {
			t.Errorf("第 %d 次运行为整段参数: %v", i, a)
		}
	}
}

func TestRunEncodeGPUCodecIgnoresChunkBuild(t *testing.T) {
	f := newChunkFake(t)
	f.r.probeFn = func(context.Context, string) bool { return true }
	serialBuild := func(codec, preset string, _ bool) []string {
		return []string{"-y", "-c:v", codec, f.out}
	}
	err := f.r.RunEncode(context.Background(), GPUCodec, GPUPreset, serialBuild, f.build(f.out),
		200, 0, nil, filepath.Join(t.TempDir(), "encode.log"), f.out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.merged {
		t.Fatal("GPU 档不应分段合并")
	}
	if f.ranCount() != 1 {
		t.Fatalf("GPU 档运行次数 %d ≠ 1", f.ranCount())
	}
}

func TestRunEncodeChunkedFailureFallsBackSerial(t *testing.T) {
	f := newChunkFake(t)
	f.failAt = 0
	var logs []string
	serialBuild := func(codec, preset string, _ bool) []string {
		return []string{"-y", "-c:v", codec, f.out}
	}
	err := f.r.RunEncode(context.Background(), CPUCodec, CPUPreset, serialBuild, f.build(f.out),
		200, 0, nil, filepath.Join(t.TempDir(), "encode.log"), f.out,
		func(m string) { logs = append(logs, m) })
	if err != nil {
		t.Fatal(err)
	}
	// 分段失败后整段兜底成功:末次运行写的就是 out 本体
	if got, _ := os.ReadFile(f.out); string(got) != "chunk" && string(got) != "merged" {
		t.Fatalf("兜底产物内容 %q", got)
	}
	var found bool
	for _, m := range logs {
		if strings.Contains(m, "退回整段软编兜底") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少兜底日志: %v", logs)
	}
}

func TestRunEncodeChunkedBelowThresholdSilent(t *testing.T) {
	f := newChunkFake(t)
	serialBuild := func(codec, preset string, _ bool) []string {
		return []string{"-y", "-c:v", codec, f.out}
	}
	var logs []string
	err := f.r.RunEncode(context.Background(), CPUCodec, CPUPreset, serialBuild, f.build(f.out),
		10, 0, nil, filepath.Join(t.TempDir(), "encode.log"), f.out,
		func(m string) { logs = append(logs, m) })
	if err != nil {
		t.Fatal(err)
	}
	if f.merged {
		t.Fatal("低于门槛不应合并")
	}
	if f.ranCount() != 1 {
		t.Fatalf("低于门槛应整段一次,实际 %d 次", f.ranCount())
	}
	for _, m := range logs {
		if strings.Contains(m, "分段并行") || strings.Contains(m, "兜底") {
			t.Fatalf("低于门槛应静默整段: %v", logs)
		}
	}
}

func TestMergeChunksListWritten(t *testing.T) {
	f := newChunkFake(t)
	var listContent string
	f.r.mergeFn = func(_ context.Context, args []string, _ string) error {
		b, err := os.ReadFile(argAfter(args, "-i"))
		if err != nil {
			return err
		}
		listContent = string(b)
		f.merged = true
		return os.WriteFile(f.out, []byte("merged"), 0o644)
	}
	if err := f.run(t, 200); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(listContent, "ffconcat version 1.0\n") {
		t.Fatalf("清单头缺失: %q", listContent)
	}
	if got := strings.Count(listContent, "file '"); got != f.ranCount() {
		t.Fatalf("清单段数 %d ≠ 已跑段数 %d", got, f.ranCount())
	}
	if strings.Contains(listContent, "\\") {
		t.Error("清单路径未转正斜杠")
	}
}
