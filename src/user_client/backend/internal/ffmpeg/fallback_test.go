package ffmpeg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type recCall struct {
	codec, preset string
	hwEncoding    string
	cpuLimited    bool
}

func argAfter(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

type fakeEnv struct {
	r       *Runner
	out     string
	calls   []recCall
	logs    []string
	probes  []string
	probeOK map[string]bool
	runOK   map[string]bool
	frames  int64
}

func newFake(t *testing.T, probeOK, runOK map[string]bool) *fakeEnv {
	t.Helper()
	e := &fakeEnv{
		r: NewRunner(t.TempDir()), out: filepath.Join(t.TempDir(), "out.mp4"),
		probeOK: probeOK, runOK: runOK,
	}
	e.r.probeFn = func(_ context.Context, codec string) bool {
		e.probes = append(e.probes, codec)
		return e.probeOK[codec]
	}
	e.r.runFn = func(_ context.Context, args []string, _ float64, frames int64, _ func(float64), _ string, cpuLimited bool) error {
		e.frames = frames
		codec := argAfter(args, "-c:v")
		e.calls = append(e.calls, recCall{codec, argAfter(args, "-preset"), argAfter(args, "-hw_encoding"), cpuLimited})
		if e.runOK[codec] {
			return os.WriteFile(e.out, []byte("full-"+codec), 0o644)
		}
		_ = os.WriteFile(e.out, []byte("partial"), 0o644)
		return errors.New("encode failed")
	}
	return e
}

func (e *fakeEnv) build(codec, preset string, _ bool) []string {
	args := []string{"-y"}
	args = append(args, VideoEncoderArgs(codec, preset)...)
	return append(args, e.out)
}

func (e *fakeEnv) run(t *testing.T, codec string) error {
	t.Helper()
	return e.runCtx(t, context.Background(), codec)
}

func (e *fakeEnv) runCtx(t *testing.T, ctx context.Context, codec string) error {
	t.Helper()
	return e.r.RunEncode(ctx, codec, "p6", e.build, nil, 10, 765, nil,
		filepath.Join(t.TempDir(), "encode.log"), e.out,
		func(message string) { e.logs = append(e.logs, message) })
}

func TestHardwareClassificationAndMFArgs(t *testing.T) {
	for codec, want := range map[string]bool{
		"h264_nvenc": true, "h264_qsv": true, "h264_amf": true, MFCodec: true,
		CPUCodec: false, "libx265": false,
	} {
		if got := IsHardwareCodec(codec); got != want {
			t.Errorf("IsHardwareCodec(%q)=%v want %v", codec, got, want)
		}
	}
	args := VideoEncoderArgs(MFCodec, "p6")
	if argAfter(args, "-hw_encoding") != "1" || argAfter(args, "-preset") != "" {
		t.Fatalf("MF args=%v", args)
	}
	if SupportsCRF(MFCodec) {
		t.Fatal("MF must not receive CRF")
	}
	if VideoPixelFormat(MFCodec) != "nv12" || VideoPixelFormat(CPUCodec) != "yuv420p" {
		t.Fatalf("unexpected pixel formats: mf=%s cpu=%s", VideoPixelFormat(MFCodec), VideoPixelFormat(CPUCodec))
	}
}

func TestResolveEncodeFallbacksToMF(t *testing.T) {
	e := newFake(t, map[string]bool{"h264_nvenc": false, MFCodec: true}, nil)
	codec, preset, fellBack := e.r.ResolveEncode(context.Background(), "h264_nvenc", "p6")
	if !fellBack || codec != MFCodec || preset != "" {
		t.Fatalf("ResolveEncode=(%q,%q,%v)", codec, preset, fellBack)
	}
	if e.r.ActualCodec("h264_nvenc") != MFCodec || e.r.EncodeMode("h264_nvenc") != "gpu" {
		t.Fatalf("actual=%q mode=%q", e.r.ActualCodec("h264_nvenc"), e.r.EncodeMode("h264_nvenc"))
	}
	if strings.Join(e.probes, ",") != "h264_nvenc,h264_mf" {
		t.Fatalf("probes=%v", e.probes)
	}
}

func TestResolveEncodeFallbacksToCPU(t *testing.T) {
	e := newFake(t, map[string]bool{}, nil)
	codec, preset, fellBack := e.r.ResolveEncode(context.Background(), "h264_nvenc", "p6")
	if !fellBack || codec != CPUCodec || preset != CPUPreset {
		t.Fatalf("ResolveEncode=(%q,%q,%v)", codec, preset, fellBack)
	}
	if e.r.ActualCodec("h264_nvenc") != CPUCodec || e.r.EncodeMode("h264_nvenc") != "cpu" {
		t.Fatalf("actual=%q mode=%q", e.r.ActualCodec("h264_nvenc"), e.r.EncodeMode("h264_nvenc"))
	}
}

func TestRunEncodeVendorProbeFailRunsMFOnly(t *testing.T) {
	e := newFake(t, map[string]bool{"h264_nvenc": false, MFCodec: true}, map[string]bool{MFCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	want := recCall{MFCodec, "", "1", false}
	if len(e.calls) != 1 || e.calls[0] != want {
		t.Fatalf("calls=%v want=%v", e.calls, want)
	}
}

func TestRunEncodeAllHardwareProbeFailRunsCPUOnly(t *testing.T) {
	e := newFake(t, map[string]bool{}, map[string]bool{CPUCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	want := recCall{CPUCodec, CPUPreset, "", true}
	if len(e.calls) != 1 || e.calls[0] != want {
		t.Fatalf("calls=%v want=%v", e.calls, want)
	}
}

func TestRunEncodeVendorFailureThenMFSuccess(t *testing.T) {
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{MFCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 2 || e.calls[0].codec != "h264_nvenc" || e.calls[1] != (recCall{MFCodec, "", "1", false}) {
		t.Fatalf("calls=%v", e.calls)
	}
	if e.r.ActualCodec("h264_nvenc") != MFCodec || e.r.EncodeMode("h264_nvenc") != "gpu" {
		t.Fatalf("actual=%q mode=%q", e.r.ActualCodec("h264_nvenc"), e.r.EncodeMode("h264_nvenc"))
	}
}

func TestRunEncodeGPUColorFailureRetriesSameCodecWithoutOpenCL(t *testing.T) {
	r := NewRunner(t.TempDir())
	out := filepath.Join(t.TempDir(), "out.mp4")
	r.probeFn = func(_ context.Context, codec string) bool { return codec == GPUCodec }
	var calls []string
	r.runFn = func(_ context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		joined := strings.Join(args, " ")
		calls = append(calls, joined)
		if strings.Contains(joined, "program_opencl") {
			return errors.New("program_opencl failed")
		}
		return os.WriteFile(out, []byte("ok"), 0o644)
	}
	var logs []string
	build := func(codec, preset string, allowGPUColor bool) []string {
		args := []string{"-y"}
		if allowGPUColor {
			args = append(args, "-filter_complex", "format=rgba,hwupload,program_opencl=source=kernel.cl:kernel=dedup_full,hwdownload")
		}
		args = append(args, VideoEncoderArgs(codec, preset)...)
		return append(args, out)
	}
	if err := r.RunEncode(context.Background(), GPUCodec, GPUPreset, build, nil, 10, 0, nil,
		filepath.Join(t.TempDir(), "encode.log"), out, func(msg string) { logs = append(logs, msg) }); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !strings.Contains(calls[0], "program_opencl") || strings.Contains(calls[1], "program_opencl") {
		t.Fatalf("calls=%v", calls)
	}
	if argAfter(strings.Fields(calls[0]), "-c:v") != GPUCodec || argAfter(strings.Fields(calls[1]), "-c:v") != GPUCodec {
		t.Fatalf("GPU encoder should be retained: %v", calls)
	}
	if r.ActualCodec(GPUCodec) != GPUCodec || r.EncodeMode(GPUCodec) != "gpu" {
		t.Fatalf("actual=%q mode=%q", r.ActualCodec(GPUCodec), r.EncodeMode(GPUCodec))
	}
	if !strings.Contains(strings.Join(logs, "\n"), "关闭该路径后保持编码器 h264_nvenc 重试") {
		t.Fatalf("logs=%v", logs)
	}
}

func TestRunEncodeVendorAndMFFailureThenCPUSuccess(t *testing.T) {
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{CPUCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 3 || e.calls[0].codec != "h264_nvenc" || e.calls[1].codec != MFCodec ||
		e.calls[2] != (recCall{CPUCodec, CPUPreset, "", true}) {
		t.Fatalf("calls=%v", e.calls)
	}
	if e.r.ActualCodec("h264_nvenc") != CPUCodec || e.r.EncodeMode("h264_nvenc") != "cpu" {
		t.Fatalf("actual=%q mode=%q", e.r.ActualCodec("h264_nvenc"), e.r.EncodeMode("h264_nvenc"))
	}
}

func TestRunEncodeCachesResolvedFallback(t *testing.T) {
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{MFCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	e.calls = nil
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != MFCodec {
		t.Fatalf("calls=%v", e.calls)
	}
	if strings.Join(e.probes, ",") != "h264_nvenc,h264_mf" {
		t.Fatalf("probes should be cached: %v", e.probes)
	}
}

func TestRunEncodeCancelDoesNotFallbackOrPoisonCache(t *testing.T) {
	e := newFake(t, map[string]bool{"h264_nvenc": true}, map[string]bool{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := e.r.RunEncode(ctx, "h264_nvenc", "p6", e.build, nil, 10, 0, nil,
		filepath.Join(t.TempDir(), "encode.log"), e.out, nil)
	if err == nil || len(e.calls) != 1 || e.calls[0].codec != "h264_nvenc" {
		t.Fatalf("err=%v calls=%v", err, e.calls)
	}
	e.calls = nil
	e.runOK["h264_nvenc"] = true
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != "h264_nvenc" || len(e.probes) != 1 {
		t.Fatalf("calls=%v probes=%v", e.calls, e.probes)
	}
}

func TestRunEncodeCancelDuringMFProbeStopsFallback(t *testing.T) {
	r := NewRunner(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	var probes []string
	r.probeFn = func(_ context.Context, codec string) bool {
		probes = append(probes, codec)
		if codec == MFCodec {
			cancel()
			return false
		}
		return true
	}
	var calls []string
	r.runFn = func(_ context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		calls = append(calls, argAfter(args, "-c:v"))
		return errors.New("encode failed")
	}

	err := r.RunEncode(ctx, GPUCodec, GPUPreset,
		func(codec, preset string, _ bool) []string { return VideoEncoderArgs(codec, preset) }, nil,
		10, 0, nil, filepath.Join(t.TempDir(), "encode.log"), "", nil)
	if !errors.Is(err, context.Canceled) || strings.Join(probes, ",") != "h264_nvenc,h264_mf" ||
		len(calls) != 1 || calls[0] != GPUCodec || r.ActualCodec(GPUCodec) != GPUCodec {
		t.Fatalf("err=%v probes=%v calls=%v actual=%q", err, probes, calls, r.ActualCodec(GPUCodec))
	}
}

func TestRunEncodeAllAttemptsFailCleansOutput(t *testing.T) {
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{})
	err := e.run(t, "h264_nvenc")
	if err == nil || !strings.Contains(err.Error(), "h264_nvenc 失败") ||
		!strings.Contains(err.Error(), "h264_mf 失败") || !strings.Contains(err.Error(), "libx264 失败") {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(e.out); !os.IsNotExist(statErr) {
		t.Fatal("failed output must be removed")
	}
	e.calls = nil
	e.runOK["h264_nvenc"] = true
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != "h264_nvenc" {
		t.Fatalf("all-failure path must not poison hardware cache: %v", e.calls)
	}
}

func TestSoftCodecDoesNotProbeOrFallback(t *testing.T) {
	e := newFake(t, nil, map[string]bool{})
	err := e.run(t, CPUCodec)
	if err == nil || len(e.probes) != 0 || len(e.calls) != 1 || e.calls[0].codec != CPUCodec {
		t.Fatalf("err=%v probes=%v calls=%v", err, e.probes, e.calls)
	}
}

func TestCodecUsableConcurrentCallsShareProbe(t *testing.T) {
	r := NewRunner(t.TempDir())
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	r.probeFn = func(context.Context, string) bool {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return true
	}

	const workers = 16
	results := make(chan bool, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- r.CodecUsable(context.Background(), GPUCodec)
		}()
	}
	<-started
	close(release)
	wg.Wait()
	close(results)
	for result := range results {
		if !result {
			t.Fatal("shared probe should succeed for every caller")
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("probe calls=%d want 1", got)
	}
}

func TestCodecUsableWaiterCanCancelIndependently(t *testing.T) {
	r := NewRunner(t.TempDir())
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	r.probeFn = func(context.Context, string) bool {
		calls.Add(1)
		close(started)
		<-release
		return true
	}

	ownerResult := make(chan bool, 1)
	go func() { ownerResult <- r.CodecUsable(context.Background(), GPUCodec) }()
	<-started
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	waiterResult := make(chan bool, 1)
	go func() { waiterResult <- r.CodecUsable(waiterCtx, GPUCodec) }()
	cancelWaiter()
	select {
	case result := <-waiterResult:
		if result {
			t.Fatal("canceled waiter should return false")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter did not return promptly")
	}
	close(release)
	if !<-ownerResult {
		t.Fatal("owner probe should still succeed")
	}
	if !r.CodecUsable(context.Background(), GPUCodec) || calls.Load() != 1 {
		t.Fatalf("successful owner probe was not cached; calls=%d", calls.Load())
	}
}

func TestCodecUsableCanceledOwnerDoesNotCacheFailure(t *testing.T) {
	r := NewRunner(t.TempDir())
	var calls atomic.Int32
	started := make(chan struct{})
	r.probeFn = func(ctx context.Context, _ string) bool {
		if calls.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			return false
		}
		return true
	}

	ctx, cancel := context.WithCancel(context.Background())
	firstResult := make(chan bool, 1)
	go func() { firstResult <- r.CodecUsable(ctx, GPUCodec) }()
	<-started
	cancel()
	if <-firstResult {
		t.Fatal("canceled owner probe should return false")
	}
	if !r.CodecUsable(context.Background(), GPUCodec) || calls.Load() != 2 {
		t.Fatalf("probe failure was cached after cancellation; calls=%d", calls.Load())
	}
}

func TestResolveEncodeCanceledProbeDoesNotFallbackOrResolve(t *testing.T) {
	r := NewRunner(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	r.probeFn = func(_ context.Context, codec string) bool {
		calls.Add(1)
		if codec == GPUCodec {
			cancel()
		}
		return false
	}

	codec, preset, fellBack := r.ResolveEncode(ctx, GPUCodec, GPUPreset)
	if codec != GPUCodec || preset != GPUPreset || fellBack {
		t.Fatalf("ResolveEncode=(%q,%q,%v)", codec, preset, fellBack)
	}
	if calls.Load() != 1 || r.ActualCodec(GPUCodec) != "" {
		t.Fatalf("canceled resolve continued or stored state: calls=%d actual=%q", calls.Load(), r.ActualCodec(GPUCodec))
	}
}

func TestCodecUsableLateProbeCannotOverrideRuntimeFailure(t *testing.T) {
	r := NewRunner(t.TempDir())
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	r.probeFn = func(context.Context, string) bool {
		calls.Add(1)
		close(started)
		<-release
		return true
	}

	result := make(chan bool, 1)
	go func() { result <- r.CodecUsable(context.Background(), GPUCodec) }()
	<-started
	r.markHardwareUnavailable(GPUCodec)
	close(release)
	if <-result || r.CodecUsable(context.Background(), GPUCodec) || calls.Load() != 1 {
		t.Fatalf("late probe overrode runtime failure; calls=%d", calls.Load())
	}
}

func TestPresetNormalization(t *testing.T) {
	for codec, want := range map[string]string{
		CPUCodec: "veryfast", "h264_qsv": "medium", "h264_amf": "balanced", "h264_nvenc": "p6", MFCodec: "",
	} {
		if got := normalizePreset(codec, "p6"); got != want {
			t.Errorf("normalizePreset(%q)= %q want %q", codec, got, want)
		}
	}
}

// shrinkSessionRetryDelays 把重试间隔缩到毫秒级,返回恢复函数(测试用)。
func shrinkSessionRetryDelays() func() {
	old := sessionRetryDelays
	sessionRetryDelays = []time.Duration{time.Millisecond, 2 * time.Millisecond}
	return func() { sessionRetryDelays = old }
}

func TestRunEncodeSessionLimitRetriesSameCodec(t *testing.T) {
	restore := shrinkSessionRetryDelays()
	defer restore()
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{"h264_nvenc": true, MFCodec: true})
	// 前两次建会话被拒(配额占满),第三次成功:全程不降级
	fails := 2
	e.r.runFn = func(_ context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		codec := argAfter(args, "-c:v")
		e.calls = append(e.calls, recCall{codec, argAfter(args, "-preset"), argAfter(args, "-hw_encoding"), false})
		if codec == "h264_nvenc" && fails > 0 {
			fails--
			return errors.New("ffmpeg 失败: exit status 1\n[h264_nvenc] OpenEncodeSessionEx failed: incompatible client key (21)")
		}
		return os.WriteFile(e.out, []byte("full-"+codec), 0o644)
	}
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 3 {
		t.Fatalf("calls=%v 应为 nvenc×3(原级重试)", e.calls)
	}
	for i, c := range e.calls {
		if c.codec != "h264_nvenc" {
			t.Fatalf("第 %d 次调用降级了: %v", i, e.calls)
		}
	}
	if !e.r.CodecUsable(context.Background(), "h264_nvenc") {
		t.Fatal("重试成功后不应落失败标记")
	}
	var retryLogs int
	for _, l := range e.logs {
		if strings.Contains(l, "原级重试") {
			retryLogs++
		}
	}
	if retryLogs != 2 {
		t.Fatalf("应有 2 条原级重试日志: %v", e.logs)
	}
}

func TestRunEncodeSessionLimitExhaustedDegradesWithDetail(t *testing.T) {
	restore := shrinkSessionRetryDelays()
	defer restore()
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{MFCodec: true})
	e.r.runFn = func(_ context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		codec := argAfter(args, "-c:v")
		e.calls = append(e.calls, recCall{codec, "", "", false})
		if codec == "h264_nvenc" {
			return errors.New("ffmpeg 失败: exit status 1\n[h264_nvenc @ 0] OpenEncodeSessionEx failed: incompatible client key (21): (no details)\nConversion failed!")
		}
		return os.WriteFile(e.out, []byte("full-"+codec), 0o644)
	}
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	// nvenc 初试 + 2 次原级重试 + MF 接管
	if len(e.calls) != 4 || e.calls[3].codec != MFCodec {
		t.Fatalf("calls=%v", e.calls)
	}
	var sawRetry, sawDetail bool
	for _, l := range e.logs {
		if strings.Contains(l, "原级重试") && strings.Contains(l, "incompatible client key") {
			sawRetry = true
		}
		if strings.Contains(l, "尝试下一级") && strings.Contains(l, "OpenEncodeSessionEx failed") {
			sawDetail = true
		}
	}
	if !sawRetry || !sawDetail {
		t.Fatalf("日志缺诊断: %v", e.logs)
	}
	// 配额重试耗尽后降级成功:nvenc 落失败标记(带 TTL,见下条用例)
	if e.r.CodecUsable(context.Background(), "h264_nvenc") {
		t.Fatal("降级成功后 nvenc 应在冷却期内不可用")
	}
}

func TestFailCooldownExpiryReprobes(t *testing.T) {
	e := newFake(t, map[string]bool{"h264_nvenc": true}, nil)
	e.r.failCooldown = 20 * time.Millisecond
	e.r.markHardwareUnavailable("h264_nvenc")
	if e.r.CodecUsable(context.Background(), "h264_nvenc") {
		t.Fatal("冷却期内应不可用")
	}
	if len(e.probes) != 0 {
		t.Fatalf("冷却期内不该重探测: %v", e.probes)
	}
	time.Sleep(30 * time.Millisecond)
	if !e.r.CodecUsable(context.Background(), "h264_nvenc") {
		t.Fatal("冷却期过后应重探测并恢复可用")
	}
	if strings.Join(e.probes, ",") != "h264_nvenc" {
		t.Fatalf("过期后应恰好重探测一次: %v", e.probes)
	}
}

func TestBriefErr(t *testing.T) {
	err := errors.New("ffmpeg 失败: exit status 1\n" +
		"[aost#0:1/aac @ 0] Non-monotonic DTS; previous: 1, current: 0\n" +
		"[h264_nvenc @ 0] OpenEncodeSessionEx failed: incompatible client key (21): (no details)\n" +
		"[h264_nvenc @ 0] No capable devices found\n" +
		"Conversion failed!")
	got := briefErr(err)
	if !strings.Contains(got, "exit status 1") ||
		!strings.Contains(got, "incompatible client key") ||
		!strings.Contains(got, "Conversion failed!") {
		t.Fatalf("briefErr=%q", got)
	}
	if strings.Contains(got, "Non-monotonic") {
		t.Fatalf("警告行不应进摘要: %q", got)
	}
	if len(got) > 320 {
		t.Fatalf("摘要过长: %d", len(got))
	}
}

// NVENC 槽位信号量:1 个槽位时两路并发 RunEncode 必须串行(排队而非抢会话)。
func TestRunEncodeGPUSlotSerializesNVENC(t *testing.T) {
	r := NewRunner(t.TempDir())
	r.probeFn = func(context.Context, string) bool { return true }
	r.SetHardwareEncodeSlots(1)
	var cur, maxSeen atomic.Int32
	r.runFn = func(ctx context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		n := cur.Add(1)
		if n > maxSeen.Load() {
			maxSeen.Store(n)
		}
		time.Sleep(50 * time.Millisecond)
		cur.Add(-1)
		return nil
	}
	run := func(errs chan<- error) {
		errs <- r.RunEncode(context.Background(), GPUCodec, GPUPreset,
			func(codec, preset string, _ bool) []string { return VideoEncoderArgs(codec, preset) }, nil,
			10, 0, nil, filepath.Join(t.TempDir(), "encode.log"), "", nil)
	}
	errs := make(chan error, 2)
	go run(errs)
	go run(errs)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if maxSeen.Load() != 1 {
		t.Fatalf("槽位=1 时并发峰值=%d,应为 1", maxSeen.Load())
	}
}

// 降级 CPU 软编必须提前释放 NVENC 槽位,让排队版本上位。
func TestRunEncodeCPUFallbackReleasesGPUSlot(t *testing.T) {
	e := newFake(t,
		map[string]bool{"h264_nvenc": true, MFCodec: true},
		map[string]bool{CPUCodec: true})
	e.r.SetHardwareEncodeSlots(1)
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 3 || e.calls[2].codec != CPUCodec {
		t.Fatalf("calls=%v", e.calls)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ch, _, ok := e.r.acquireGPUSlot(ctx, nil)
	if !ok || ch == nil {
		t.Fatal("降级 CPU 后槽位应已释放,可立即获取")
	}
	e.r.releaseGPUSlot(ch)
}

// totalFrames 透传:分段帧数口径一路传到 runFn/runWithProgress。
func TestRunEncodeForwardsTotalFrames(t *testing.T) {
	e := newFake(t, nil, map[string]bool{CPUCodec: true})
	if err := e.run(t, CPUCodec); err != nil {
		t.Fatal(err)
	}
	if e.frames != 765 {
		t.Fatalf("runFn 收到 totalFrames=%d, want 765", e.frames)
	}
}

func TestParseFrameLine(t *testing.T) {
	for line, want := range map[string]int64{
		"frame=0":    0,
		"frame= 123": 123,
		"frame=9999": 9999,
	} {
		if got, ok := ParseFrameLine(line); !ok || got != want {
			t.Errorf("ParseFrameLine(%q)=(%d,%v), want (%d,true)", line, got, ok, want)
		}
	}
	for _, line := range []string{"out_time_us=12", "drop_frames=3", "frame=", "frame=-1", "frame=abc"} {
		if _, ok := ParseFrameLine(line); ok {
			t.Errorf("ParseFrameLine(%q) 应失败", line)
		}
	}
}

// SetHardwareEncodeSlots <=0 解除限制;续跑重定容后旧通道释放不出幽灵槽位。
func TestGPUSlotResizeNoGhostSlot(t *testing.T) {
	r := NewRunner(t.TempDir())
	r.SetHardwareEncodeSlots(1)
	ch1, _, ok := r.acquireGPUSlot(context.Background(), nil)
	if !ok || ch1 == nil {
		t.Fatal("首次占槽失败")
	}
	r.SetHardwareEncodeSlots(1) // 续跑重定容:换通道
	r.releaseGPUSlot(ch1)       // 旧持槽者释放进旧通道,新通道不得多出席位
	ch2, _, ok := r.acquireGPUSlot(context.Background(), nil)
	if !ok || ch2 == nil {
		t.Fatal("重定容后占槽失败")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, ok := r.acquireGPUSlot(ctx, nil); ok {
		t.Fatal("新通道满员时不应再占到槽(幽灵槽位)")
	}
	r.releaseGPUSlot(ch2)
}

// 重试梯子(2026-09-10 拍板①):第二次清除失败冷却标记继续用 GPU。
func TestRunEncodeAttempt2ClearsFailureMark(t *testing.T) {
	e := newFake(t,
		map[string]bool{GPUCodec: true},
		map[string]bool{GPUCodec: true, CPUCodec: true})
	// 上次失败留下的冷却标记:第一次吃冷却,跳过 GPU 直走 CPU
	e.r.markHardwareUnavailable(GPUCodec)
	if err := e.run(t, GPUCodec); err != nil {
		t.Fatal(err)
	}
	if got := e.calls[len(e.calls)-1].codec; got != CPUCodec {
		t.Fatalf("冷却期内应走 CPU,实际 %q", got)
	}
	// 第二次尝试:清标记后重新探测并用上 GPU
	e.calls = nil
	if err := e.runCtx(t, WithEncodeAttempt(context.Background(), 2), GPUCodec); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != GPUCodec {
		t.Fatalf("第二次应继续用 GPU: calls=%v", e.calls)
	}
}

// 重试梯子(2026-09-10 拍板①):第三次直接从 CPU 软编起跑,不探测硬编。
func TestRunEncodeAttempt3ForcesCPU(t *testing.T) {
	e := newFake(t,
		map[string]bool{GPUCodec: true, MFCodec: true},
		map[string]bool{CPUCodec: true})
	if err := e.runCtx(t, WithEncodeAttempt(context.Background(), 3), GPUCodec); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != CPUCodec {
		t.Fatalf("第三次应直接 CPU 软编: calls=%v", e.calls)
	}
	if len(e.probes) != 0 {
		t.Fatalf("第三次不应探测硬编: probes=%v", e.probes)
	}
}

// 拍板②:GPU 槽位占满且 CPU 闲置时不排队,本版直接改 CPU 软编辅助。
func TestRunEncodeCPUAssistWhenSlotFullAndCPUIdle(t *testing.T) {
	e := newFake(t,
		map[string]bool{GPUCodec: true},
		map[string]bool{GPUCodec: true, CPUCodec: true})
	e.r.SetHardwareEncodeSlots(1)
	e.r.SetCPUIdleProbe(func() bool { return true })
	holder, _, ok := e.r.acquireGPUSlot(context.Background(), nil)
	if !ok || holder == nil {
		t.Fatal("占槽失败")
	}
	defer e.r.releaseGPUSlot(holder)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := e.runCtx(t, ctx, GPUCodec); err != nil {
		t.Fatalf("槽满+CPU 闲置不应阻塞等槽: %v", err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != CPUCodec {
		t.Fatalf("应改 CPU 软编辅助: calls=%v", e.calls)
	}
	if !strings.Contains(strings.Join(e.logs, "\n"), "CPU 闲置") {
		t.Fatalf("日志应说明 CPU 辅助: %v", e.logs)
	}
}

// 拍板②反面:槽满但 CPU 也忙时仍排队等槽,等到后继续 GPU。
func TestRunEncodeWaitsForSlotWhenCPUBusy(t *testing.T) {
	e := newFake(t,
		map[string]bool{GPUCodec: true},
		map[string]bool{GPUCodec: true})
	e.r.SetHardwareEncodeSlots(1)
	e.r.SetCPUIdleProbe(func() bool { return false })
	holder, _, ok := e.r.acquireGPUSlot(context.Background(), nil)
	if !ok || holder == nil {
		t.Fatal("占槽失败")
	}
	done := make(chan error, 1)
	go func() {
		done <- e.r.RunEncode(context.Background(), GPUCodec, GPUPreset, e.build, nil,
			10, 0, nil, filepath.Join(t.TempDir(), "encode.log"), e.out, nil)
	}()
	select {
	case <-done:
		t.Fatal("CPU 忙时应排队等槽,不应立即开跑")
	case <-time.After(200 * time.Millisecond):
	}
	e.r.releaseGPUSlot(holder)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != GPUCodec {
		t.Fatalf("等到槽后应继续 GPU: calls=%v", e.calls)
	}
}

// ProbeEncodeSessions 进度回调:fake 探测瞬时完成也应收尾回调 (max,max),
// 非硬编/非法 max 直接返回不回调——「出片准备」阶段进度条靠这个语义收尾。
func TestProbeEncodeSessionsProgressCallback(t *testing.T) {
	r := &Runner{sessionProbeFn: func(context.Context, string, int) int { return 3 }}
	calls, lastDone, lastTotal := 0, 0, 0
	cb := func(done, total int) { calls++; lastDone, lastTotal = done, total }
	if n := r.ProbeEncodeSessions(context.Background(), GPUCodec, 4, cb); n != 3 {
		t.Fatalf("fake 探测路数不符: %d", n)
	}
	if calls != 1 || lastDone != 4 || lastTotal != 4 {
		t.Fatalf("cb 应以 (max,max) 收尾: calls=%d last=%d/%d", calls, lastDone, lastTotal)
	}
	calls = 0
	if n := r.ProbeEncodeSessions(context.Background(), CPUCodec, 4, cb); n != 0 || calls != 0 {
		t.Fatalf("非硬编不应探测/回调: n=%d calls=%d", n, calls)
	}
	if n := r.ProbeEncodeSessions(context.Background(), GPUCodec, 0, cb); n != 0 || calls != 0 {
		t.Fatalf("非法 max 不应探测/回调: n=%d calls=%d", n, calls)
	}
}

func argAfterLast(args []string, flag string) string {
	v := ""
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			v = args[i+1]
		}
	}
	return v
}

// 整段软编线程放宽(2026-10-18):硬编计划(编码线程=1)运行时梯子落 CPU 后,
// 滤镜/编码线程必须放宽到 逻辑核×0.8(夹 [4,24]),解码线程保持原值;
// 否则分段并行不可用的剪辑模式会在 1 线程 x264 上磨到小时级(5076×2160 实测)。
func TestRunEncodeCPUFallbackRelaxesWholeSegmentThreads(t *testing.T) {
	want := runtime.NumCPU() * 4 / 5
	if want < 4 {
		want = 4
	}
	if want > 24 {
		want = 24
	}
	e := newFake(t, map[string]bool{GPUCodec: false, MFCodec: false}, map[string]bool{CPUCodec: true})
	var captured context.Context
	e.r.runFn = func(ctx context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		captured = ctx
		return os.WriteFile(e.out, []byte("full"), 0o644)
	}
	ctx := WithThreadConfig(context.Background(), ThreadConfig{Decoder: 2, Filter: 1, FilterComplex: 1, Encoder: 1})
	if err := e.runCtx(t, ctx, GPUCodec); err != nil {
		t.Fatalf("CPU 回落应成功: %v", err)
	}
	if captured == nil {
		t.Fatal("runFn 未被调用")
	}
	out := ThreadArgs(captured, []string{"-i", "x", "out.mp4"})
	if got := argAfter(out, "-filter_threads"); got != strconv.Itoa(want) {
		t.Fatalf("滤镜线程应放宽到 %d: %s", want, got)
	}
	if got := argAfter(out, "-filter_complex_threads"); got != strconv.Itoa(want) {
		t.Fatalf("复杂滤镜线程应放宽到 %d: %s", want, got)
	}
	if got := argAfterLast(out, "-threads"); got != strconv.Itoa(want) {
		t.Fatalf("编码线程应放宽到 %d: %s", want, got)
	}
	if got := argAfter(out, "-threads"); got != "2" {
		t.Fatalf("解码线程应保持原值 2: %s", got)
	}
}

// 原生 CPU 计划(无 GPU 机型直接配 libx264)不放宽:档位是 autoconc 按 CPU
// 线程档压好的,引擎侧保持原值。
func TestRunEncodeNativeCPUPlanKeepsConfiguredThreads(t *testing.T) {
	e := newFake(t, nil, map[string]bool{CPUCodec: true})
	var captured context.Context
	e.r.runFn = func(ctx context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		captured = ctx
		return os.WriteFile(e.out, []byte("full"), 0o644)
	}
	ctx := WithThreadConfig(context.Background(), ThreadConfig{Decoder: 2, Filter: 1, FilterComplex: 1, Encoder: 1})
	if err := e.runCtx(t, ctx, CPUCodec); err != nil {
		t.Fatalf("原生 CPU 计划应成功: %v", err)
	}
	if got := argAfterLast(ThreadArgs(captured, []string{"-i", "x", "out.mp4"}), "-threads"); got != "1" {
		t.Fatalf("原生 CPU 计划编码线程应保持 1: %s", got)
	}
}

// 硬编不放宽:NVENC 路径编码线程保持档位值。
func TestRunEncodeHardwareKeepsConfiguredThreads(t *testing.T) {
	e := newFake(t, map[string]bool{GPUCodec: true}, map[string]bool{GPUCodec: true})
	var captured context.Context
	e.r.runFn = func(ctx context.Context, args []string, _ float64, _ int64, _ func(float64), _ string, _ bool) error {
		captured = ctx
		return os.WriteFile(e.out, []byte("full"), 0o644)
	}
	ctx := WithThreadConfig(context.Background(), ThreadConfig{Decoder: 2, Filter: 1, FilterComplex: 1, Encoder: 1})
	if err := e.runCtx(t, ctx, GPUCodec); err != nil {
		t.Fatalf("硬编应成功: %v", err)
	}
	if got := argAfterLast(ThreadArgs(captured, []string{"-i", "x", "out.mp4"}), "-threads"); got != "1" {
		t.Fatalf("硬编编码线程应保持 1: %s", got)
	}
}
