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

type recCall struct {
	codec, preset string
	cpuLimited    bool
}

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
	e.r.runFn = func(_ context.Context, args []string, _ float64, _ func(float64), _ string, cpuLimited bool) error {
		codec, preset := argAfter(args, "-c:v"), argAfter(args, "-preset")
		e.calls = append(e.calls, recCall{codec, preset, cpuLimited})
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

func TestRunEncodeHardwareSuccessIsNotCPULimited(t *testing.T) {
	e := newFake(t, map[string]bool{"probe": true, "h264_nvenc": true})
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0] != (recCall{"h264_nvenc", "p6", false}) {
		t.Fatalf("calls=%v want only GPU cpuLimited=false", e.calls)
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
	if len(e.calls) != 1 || e.calls[0] != (recCall{CPUCodec, CPUPreset, true}) {
		t.Fatalf("calls=%v want only [%s %s cpuLimited=true]", e.calls, CPUCodec, CPUPreset)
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
	if len(e.calls) != 2 || e.calls[0] != (recCall{"h264_nvenc", "p6", false}) ||
		e.calls[1] != (recCall{CPUCodec, CPUPreset, true}) {
		t.Fatalf("calls=%v", e.calls)
	}
	if !anyLog(e.logs, "改用 "+CPUCodec+" 重跑") {
		t.Fatalf("logs=%v", e.logs)
	}
	if b, _ := os.ReadFile(e.out); string(b) != "full-"+CPUCodec {
		t.Fatalf("out=%q(半成品须被覆盖重编)", b)
	}
}

func TestRunEncodeBothFailReportsError(t *testing.T) {
	// 两种编码都失败(如输入损坏):报错包含两次尝试,半成品清干净
	e := newFake(t, map[string]bool{"probe": true})
	err := e.run(t, "h264_nvenc")
	if err == nil || !strings.Contains(err.Error(), "首选编码器 h264_nvenc 失败") ||
		!strings.Contains(err.Error(), "备选 "+CPUCodec+" 仍失败") {
		t.Fatalf("err=%v", err)
	}
	if _, serr := os.Stat(e.out); !os.IsNotExist(serr) {
		t.Fatal("两次都失败时半成品产物须删除")
	}
	e.calls = nil
	e.codecOK["h264_nvenc"] = true
	if err := e.run(t, "h264_nvenc"); err != nil {
		t.Fatal(err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != "h264_nvenc" {
		t.Fatalf("双失败不应污染硬编缓存,calls=%v", e.calls)
	}
}

func TestRunEncodeCPUCodecSuccessKeepsServerPreference(t *testing.T) {
	// 下发首选是软编且成功:不探测、不尝试 GPU
	e := newFake(t, map[string]bool{CPUCodec: true})
	if err := e.run(t, CPUCodec); err != nil {
		t.Fatal(err)
	}
	if e.probeCnt != 0 {
		t.Fatalf("软编成功不应探测 GPU,probeCnt=%d", e.probeCnt)
	}
	if len(e.calls) != 1 || e.calls[0] != (recCall{CPUCodec, CPUPreset, true}) {
		t.Fatalf("calls=%v want only server codec", e.calls)
	}
}

func TestRunEncodeCPUFailFallbackGPU(t *testing.T) {
	// 下发首选软编失败:清半成品,探测并改用配对 GPU 编码器及其档位
	e := newFake(t, map[string]bool{"probe": true, GPUCodec: true})
	if err := e.run(t, CPUCodec); err != nil {
		t.Fatal(err)
	}
	if e.probeCnt != 1 {
		t.Fatalf("probeCnt=%d want 1", e.probeCnt)
	}
	if len(e.calls) != 2 || e.calls[0] != (recCall{CPUCodec, CPUPreset, true}) ||
		e.calls[1] != (recCall{GPUCodec, GPUPreset, false}) {
		t.Fatalf("calls=%v", e.calls)
	}
	if !anyLog(e.logs, "改用 "+GPUCodec+" 重跑") {
		t.Fatalf("logs=%v", e.logs)
	}
	if b, _ := os.ReadFile(e.out); string(b) != "full-"+GPUCodec {
		t.Fatalf("out=%q(半成品须被覆盖重编)", b)
	}
}

func TestRunEncodeCPUFailGPUUnavailable(t *testing.T) {
	// 下发首选软编失败且备选 GPU 探测不可用:不盲目执行 GPU,清理半成品并说明两层原因
	e := newFake(t, map[string]bool{"probe": false})
	err := e.run(t, CPUCodec)
	if err == nil || !strings.Contains(err.Error(), "首选编码器 "+CPUCodec+" 失败") ||
		!strings.Contains(err.Error(), "备选编码器 "+GPUCodec+" 不可用") {
		t.Fatalf("err=%v", err)
	}
	if len(e.calls) != 1 || e.calls[0].codec != CPUCodec {
		t.Fatalf("GPU 不可用时不应执行备选,calls=%v", e.calls)
	}
	if _, serr := os.Stat(e.out); !os.IsNotExist(serr) {
		t.Fatal("无法回退时半成品产物须删除")
	}
}

func TestRunEncodeCancelNotCodecFault(t *testing.T) {
	// 手动暂停掐断的进程失败不是编码器故障:
	// 不毒化 codecCap(后续仍走硬编)、不回退软编、半成品仍清掉
	e := newFake(t, map[string]bool{"probe": true}) // 硬编真跑失败
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 已取消:模拟暂停中掐断
	err := e.r.RunEncode(ctx, "h264_nvenc", "p6", e.build, 10, nil,
		filepath.Join(t.TempDir(), "e.log"), e.out,
		func(m string) { e.logs = append(e.logs, m) })
	if err == nil {
		t.Fatal("中断应上抛错误")
	}
	if len(e.calls) != 1 || e.calls[0].codec != "h264_nvenc" {
		t.Fatalf("取消路径不应回退软编,calls=%v", e.calls)
	}
	if anyLog(e.logs, "回退") {
		t.Fatalf("取消路径不应打回退日志,logs=%v", e.logs)
	}
	if _, serr := os.Stat(e.out); !os.IsNotExist(serr) {
		t.Fatal("中断的半成品也须删除(防续跑复用残片)")
	}
	// codec 未被毒化:下一次(新 ctx)仍先走硬编
	e.calls = nil
	e2err := e.run(t, "h264_nvenc")
	if e2err == nil || len(e.calls) == 0 || e.calls[0].codec != "h264_nvenc" {
		t.Fatalf("暂停不应毒化硬编,calls=%v err=%v", e.calls, e2err)
	}
	if e.probeCnt != 1 {
		t.Fatalf("探针应只跑一次(缓存),probeCnt=%d", e.probeCnt)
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

func TestResolveEncodeRecordsMode(t *testing.T) {
	// 启动检查时判定并记录模式:探针可用 → GPU 模式原样返回;幂等不重复探
	e := newFake(t, map[string]bool{"probe": true})
	if got := e.r.EncodeMode("h264_nvenc"); got != "" {
		t.Fatalf("判定前 EncodeMode=%q want 空", got)
	}
	c, p, fb := e.r.ResolveEncode(context.Background(), "h264_nvenc", "p6")
	if fb || c != "h264_nvenc" || p != "p6" {
		t.Fatalf("ResolveEncode=(%s,%s,%v) want (h264_nvenc,p6,false)", c, p, fb)
	}
	if got := e.r.EncodeMode("h264_nvenc"); got != "gpu" {
		t.Fatalf("判定后 EncodeMode=%q want gpu", got)
	}
	e.r.ResolveEncode(context.Background(), "h264_nvenc", "p6")
	if e.probeCnt != 1 {
		t.Fatalf("重复判定应读缓存,probeCnt=%d want 1", e.probeCnt)
	}
}

func TestResolveEncodeProbeFailRecordsCPU(t *testing.T) {
	// 探测不可用 → 记录 CPU 模式并落软编
	e := newFake(t, map[string]bool{"probe": false})
	c, p, fb := e.r.ResolveEncode(context.Background(), "hevc_amf", "p6")
	if !fb || c != CPUCodec || p != CPUPreset {
		t.Fatalf("ResolveEncode=(%s,%s,%v) want (%s,%s,true)", c, p, fb, CPUCodec, CPUPreset)
	}
	if got := e.r.EncodeMode("hevc_amf"); got != "cpu" {
		t.Fatalf("EncodeMode=%q want cpu", got)
	}
}

func TestResolveEncodeSoftCodecPresetNormalize(t *testing.T) {
	// 软编 + nvenc 档位(配置残留 pN):归一为软编档位,不算回退;合法软编档位原样
	e := newFake(t, map[string]bool{"probe": true})
	c, p, fb := e.r.ResolveEncode(context.Background(), CPUCodec, "p6")
	if fb || c != CPUCodec || p != CPUPreset {
		t.Fatalf("ResolveEncode=(%s,%s,%v) want (%s,%s,false)", c, p, fb, CPUCodec, CPUPreset)
	}
	if c, p, fb = e.r.ResolveEncode(context.Background(), CPUCodec, "slow"); fb || c != CPUCodec || p != "slow" {
		t.Fatalf("ResolveEncode=(%s,%s,%v) want (libx264,slow,false)", c, p, fb)
	}
}

func TestEncodeModeSoftCodecAndModeSwitch(t *testing.T) {
	// 软编源直接 cpu 模式(不探测);硬编真跑失败后模式切换 gpu→cpu 并触发回调
	e := newFake(t, map[string]bool{"probe": true, "h264_nvenc": false, CPUCodec: true})
	var switched []string
	e.r.OnModeChange = func(codec string) { switched = append(switched, codec) }
	if got := e.r.EncodeMode(CPUCodec); got != "cpu" {
		t.Fatalf("软编 EncodeMode=%q want cpu", got)
	}
	if got := e.r.EncodeMode("h264_nvenc"); got != "" {
		t.Fatalf("未判定 EncodeMode=%q want 空", got)
	}
	if err := e.run(t, "h264_nvenc"); err != nil { // 探测过但真跑失败 → 回退成功
		t.Fatal(err)
	}
	if got := e.r.EncodeMode("h264_nvenc"); got != "cpu" {
		t.Fatalf("真跑失败后 EncodeMode=%q want cpu(模式已切换)", got)
	}
	if len(switched) != 1 || switched[0] != "h264_nvenc" {
		t.Fatalf("OnModeChange 应以硬编名回调一次,got=%v", switched)
	}
}
