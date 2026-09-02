package ffmpeg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 两级保底的编排逻辑测试:经 probeFn/runFn 测试缝仿真各编码器行为,
// 不 spawn 真实进程(跨平台,Windows 主机可跑;真机行为在发布验收覆盖)。

type recCall struct{ codec, preset string }

func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// fakeEnv 记录 build/run 调用并按 codecOK 仿真成败;成功写满产物,失败写半成品。
type fakeEnv struct {
	r        *Runner
	out      string
	calls    []recCall
	logs     []string
	probeCnt int
	codecOK  map[string]bool
}

func newFake(t *testing.T, codecOK map[string]bool) *fakeEnv {
	t.Helper()
	e := &fakeEnv{r: NewRunner(t.TempDir()), out: filepath.Join(t.TempDir(), "out.mp4"), codecOK: codecOK}
	e.r.probeFn = func(context.Context, string) bool {
		e.probeCnt++
		return codecOK["probe"]
	}
	e.r.runFn = func(_ context.Context, args []string, _ float64, _ func(float64), _ string) error {
		codec, preset := argAfter(args, "-c:v"), argAfter(args, "-preset")
		e.calls = append(e.calls, recCall{codec, preset})
		if e.codecOK[codec] {
			return os.WriteFile(e.out, []byte("full-"+codec), 0o644)
		}
		os.WriteFile(e.out, []byte("partial"), 0o644) // 半成品
		return errors.New("exit status 0xffffffd8")
	}
	return e
}

func (e *fakeEnv) build(codec, preset string) []string {
	return []string{"-y", "-c:v", codec, "-preset", preset, e.out}
}

func (e *fakeEnv) run(t *testing.T, codec string) error {
	t.Helper()
	return e.r.RunEncode(context.Background(), codec, "p6", e.build, 10, nil,
		filepath.Join(t.TempDir(), "e.log"), e.out,
		func(m string) { e.logs = append(e.logs, m) })
}

func anyLog(logs []string, sub string) bool {
	for _, l := range logs {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

func TestIsHardwareCodec(t *testing.T) {
	for c, want := range map[string]bool{
		"h264_nvenc": true, "hevc_nvenc": true, "h264_qsv": true, "h264_amf": true,
		"libx264": false, "libx265": false, "h264": false, "libsvtav1": false,
	} {
		if got := IsHardwareCodec(c); got != want {
			t.Errorf("IsHardwareCodec(%q)=%v want %v", c, got, want)
		}
	}
}

func TestRunEncodeProbeFailGoesDirectCPU(t *testing.T) {
	// 探测不通过:不浪费一次硬编失败,直接 CPU 软编一把过
	e := newFake(t, map[string]bool{"probe": false, CPUCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if e.probeCnt != 1 {
		t.Fatalf("probeCnt=%d want 1", e.probeCnt)
	}
	if len(e.calls) != 1 || e.calls[0] != (recCall{CPUCodec, CPUPreset}) {
		t.Fatalf("calls=%v want only [%s %s]", e.calls, CPUCodec, CPUPreset)
	}
	if !anyLog(e.logs, "改用 "+CPUCodec+" 软编") {
		t.Fatalf("logs=%v", e.logs)
	}
	if b, _ := os.ReadFile(e.out); string(b) != "full-"+CPUCodec {
		t.Fatalf("out=%q", b)
	}
}

func TestRunEncodeRunFailFallbackCPU(t *testing.T) {
	// 探测通过但真跑失败:清半成品 → 回退软编成功
	e := newFake(t, map[string]bool{"probe": true, "h264_nvenc": false, CPUCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 2 || e.calls[0] != (recCall{"h264_nvenc", "p6"}) ||
		e.calls[1] != (recCall{CPUCodec, CPUPreset}) {
		t.Fatalf("calls=%v", e.calls)
	}
	if !anyLog(e.logs, "回退 "+CPUCodec) {
		t.Fatalf("logs=%v", e.logs)
	}
	if b, _ := os.ReadFile(e.out); string(b) != "full-"+CPUCodec {
		t.Fatalf("out=%q(半成品须被覆盖重编)", b)
	}
}

func TestRunEncodeBothFailReportsError(t *testing.T) {
	// 软编也失败(如输入损坏):报错上抛不误报成功,半成品清干净
	e := newFake(t, map[string]bool{"probe": true})
	err := e.run(t, "h264_nvenc")
	if err == nil || !strings.Contains(err.Error(), "回退 "+CPUCodec+" 仍失败") {
		t.Fatalf("err=%v", err)
	}
	if _, serr := os.Stat(e.out); !os.IsNotExist(serr) {
		t.Fatal("两次都失败时半成品产物须删除")
	}
}

func TestRunEncodeCPUCodecNoProbeNoRetry(t *testing.T) {
	// 主用就是软编:不探测,失败不重试
	e := newFake(t, map[string]bool{})
	err := e.run(t, CPUCodec)
	if err == nil {
		t.Fatal("软编失败应上抛")
	}
	if e.probeCnt != 0 {
		t.Fatalf("软编不应探测,probeCnt=%d", e.probeCnt)
	}
	if len(e.calls) != 1 {
		t.Fatalf("软编失败不应重试,calls=%v", e.calls)
	}
}

func TestRunEncodeFailurePoisonsCodecCache(t *testing.T) {
	// 真跑失败过一次后,同进程后续调用直接软编(不再各赔一次失败)
	e := newFake(t, map[string]bool{"probe": true, "h264_nvenc": false, CPUCodec: true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	e.calls = nil
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != CPUCodec {
		t.Fatalf("第二次调用应直接软编,calls=%v", e.calls)
	}
	if e.probeCnt != 1 {
		t.Fatalf("探针应只跑一次(缓存),probeCnt=%d", e.probeCnt)
	}
}
