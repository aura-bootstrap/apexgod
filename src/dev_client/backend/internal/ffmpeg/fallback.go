package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	CPUCodec  = "libx264"
	CPUPreset = "veryfast"
	GPUCodec  = "h264_nvenc"
	GPUPreset = "p6"
	MFCodec   = "h264_mf"

	// defaultFailCooldown 硬编失败标记的有效期。会话配额被挤占/驱动瞬断都是
	// 暂时现象,过期后 CodecUsable 重新探测而不是永久判死刑——曾经失败标记
	// 终身有效,一次启动探测撞上 NVENC 配额耗尽(被桌面串流/显卡 Overlay 占满)
	// 就整个进程生命周期走软编。
	defaultFailCooldown = 3 * time.Minute
)

// sessionLimitMarkers 建硬编会话撞消费卡并发配额上限的特征串
// (实测 RTX 4060 Ti 驱动 596.49:上限 12 路,第 13 路报
// "OpenEncodeSessionEx failed: incompatible client key (21)")。
// 这类失败是暂时性的——会话被本机其他程序/本引擎在制版本占着,
// 释放后原级重试即可成功,与"编码器真坏"不同,不应直接降级。
var sessionLimitMarkers = []string{
	"incompatible client key", "OpenEncodeSessionEx failed", "No capable devices found",
}

func looksLikeSessionLimit(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for _, m := range sessionLimitMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// sessionRetryDelays 会话配额失败的原级重试间隔:等正在跑的版本释放会话。
var sessionRetryDelays = []time.Duration{5 * time.Second, 15 * time.Second}

// briefErr 把 ffmpeg 失败错误(首行退出码 + stderr 尾部 3KB)提炼成一行日志:
// 首行 + 含 Error/failed 的末两行。Non-monotonic DTS 警告刷屏时根因行仍在末尾。
func briefErr(err error) string {
	var head string
	var hits []string
	for _, ln := range strings.Split(strings.TrimSpace(err.Error()), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if head == "" {
			head = ln
			continue
		}
		if strings.Contains(ln, "rror") || strings.Contains(ln, "ailed") {
			hits = append(hits, ln)
		}
	}
	if len(hits) > 2 {
		hits = hits[len(hits)-2:]
	}
	out := head
	for _, h := range hits {
		if h != head {
			out += " | " + h
		}
	}
	const maxBrief = 300
	if len(out) > maxBrief {
		out = out[:maxBrief] + "…"
	}
	return out
}

func IsHardwareCodec(codec string) bool {
	if codec == MFCodec {
		return true
	}
	for _, suf := range []string{"_nvenc", "_qsv", "_amf"} {
		if strings.HasSuffix(codec, suf) {
			return true
		}
	}
	return false
}

func VideoEncoderArgs(codec, preset string) []string {
	args := []string{"-c:v", codec}
	if codec == MFCodec {
		return append(args, "-hw_encoding", "1")
	}
	if preset != "" {
		args = append(args, "-preset", preset)
	}
	return args
}

func SupportsCRF(codec string) bool {
	return codec != MFCodec
}

func VideoPixelFormat(codec string) string {
	if codec == MFCodec {
		return "nv12"
	}
	return "yuv420p"
}

func normalizePreset(codec, preset string) string {
	if codec == MFCodec {
		return ""
	}
	if !isNvencPreset(preset) {
		return preset
	}
	switch {
	case codec == CPUCodec:
		return CPUPreset
	case strings.HasSuffix(codec, "_qsv"):
		return "medium"
	case strings.HasSuffix(codec, "_amf"):
		return "balanced"
	default:
		return preset
	}
}

type codecProbeCall struct {
	done chan struct{}
}

func (r *Runner) CodecUsable(ctx context.Context, codec string) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		r.mu.Lock()
		if r.codecCap == nil {
			r.codecCap = map[string]bool{}
		}
		if ok, hit := r.codecCap[codec]; hit {
			// 失败标记只在 failCooldown 内有效:配额挤占是暂时现象,
			// 过期后摘除重探测;成功标记不过期(硬件能力不会中途消失,
			// 真跑失败由 markHardwareUnavailable 另行置否)。
			fresh := ok || time.Since(r.codecFailAt[codec]) < r.failCooldown
			if fresh {
				r.mu.Unlock()
				return ok
			}
			delete(r.codecCap, codec)
			delete(r.codecFailAt, codec)
		}
		if r.codecProbe == nil {
			r.codecProbe = map[string]*codecProbeCall{}
		}
		if call := r.codecProbe[codec]; call != nil {
			r.mu.Unlock()
			select {
			case <-call.done:
				continue
			case <-ctx.Done():
				return false
			}
		}
		call := &codecProbeCall{done: make(chan struct{})}
		r.codecProbe[codec] = call
		r.mu.Unlock()

		ok := r.probeCodec(ctx, codec)
		cacheable := ctx.Err() == nil
		result := ok
		r.mu.Lock()
		if cacheable {
			if marked, exists := r.codecCap[codec]; exists {
				result = marked
			} else {
				r.codecCap[codec] = ok
				if r.codecFailAt == nil {
					r.codecFailAt = map[string]time.Time{}
				}
				if ok {
					delete(r.codecFailAt, codec)
				} else {
					r.codecFailAt[codec] = time.Now()
				}
			}
		}
		if r.codecProbe[codec] == call {
			delete(r.codecProbe, codec)
			close(call.done)
		}
		r.mu.Unlock()
		if !cacheable {
			return false
		}
		return result
	}
}

// ProbeOpenCL 判定 GPU 色彩流水线是否真的可用。
// 必须真跑一次最小 program_opencl 管线:只查"设备存在"不够——驱动不全、
// OpenCL 运行时缺失、kernel 编译失败都只在运行期暴露,那时已经在出片了。
// 任何失败都返回 false,调用方据此回退 CPU 滤镜链。
func (r *Runner) ProbeOpenCL(ctx context.Context) bool {
	dir, err := os.MkdirTemp("", "fengshen_ocl")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	kernel := filepath.Join(dir, "probe.cl")
	src := `__kernel void probe(__write_only image2d_t dst, unsigned int index,
                    __read_only image2d_t src) {
    const sampler_t s = CLK_NORMALIZED_COORDS_FALSE | CLK_FILTER_NEAREST |
                        CLK_ADDRESS_CLAMP_TO_EDGE;
    int2 p = (int2)(get_global_id(0), get_global_id(1));
    write_imagef(dst, p, read_imagef(src, s, p));
}
`
	if err := os.WriteFile(kernel, []byte(src), 0o644); err != nil {
		return false
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// source 只能用文件名:Windows 绝对路径的盘符冒号会被当作滤镜参数分隔符
	// (报 "No option name near"),与 compose.buildGPUArgs 同源的坑。
	args := []string{"-y", "-v", "error",
		"-init_hw_device", "opencl=ocl", "-filter_hw_device", "ocl",
		"-f", "lavfi", "-i", "color=size=64x64:duration=0.1:rate=10",
		"-filter_complex",
		"[0:v]format=rgba,hwupload[g];[g]program_opencl=source=" +
			filepath.Base(kernel) +
			":kernel=probe[o];[o]hwdownload,format=rgba[out]",
		"-map", "[out]", "-f", "null", "-"}
	cmd := HiddenCommand(tctx, r.FFmpeg, args...)
	cmd.Dir = dir // 配合相对文件名
	return cmd.Run() == nil
}

func (r *Runner) probeCodec(ctx context.Context, codec string) bool {
	if r.probeFn != nil {
		return r.probeFn(ctx, codec)
	}
	tmp := filepath.Join(os.TempDir(), "fengshen_probe_"+codec+".mp4")
	defer os.Remove(tmp)
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	probe := []string{
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "color=size=256x256:duration=0.2:rate=10",
	}
	probe = append(probe, VideoEncoderArgs(codec, normalizePreset(codec, ""))...)
	probe = append(probe, "-pix_fmt", VideoPixelFormat(codec), tmp)
	if err := HiddenCommand(tctx, r.FFmpeg, ThreadArgs(tctx, probe)...).Run(); err != nil {
		return false
	}
	st, err := os.Stat(tmp)
	return err == nil && st.Size() > 0
}

func (r *Runner) setResolvedCodec(requested, actual string) {
	r.mu.Lock()
	if r.resolvedCodec == nil {
		r.resolvedCodec = map[string]string{}
	}
	previous, existed := r.resolvedCodec[requested]
	r.resolvedCodec[requested] = actual
	r.mu.Unlock()
	if existed && previous != actual && r.OnModeChange != nil {
		r.OnModeChange(requested)
	}
}

func (r *Runner) ResolveEncode(ctx context.Context, codec, preset string) (string, string, bool) {
	if !IsHardwareCodec(codec) {
		actualPreset := normalizePreset(codec, preset)
		r.setResolvedCodec(codec, codec)
		return codec, actualPreset, false
	}
	if r.CodecUsable(ctx, codec) {
		r.setResolvedCodec(codec, codec)
		return codec, normalizePreset(codec, preset), false
	}
	if ctx.Err() != nil {
		return codec, normalizePreset(codec, preset), false
	}
	if codec != MFCodec && r.CodecUsable(ctx, MFCodec) {
		r.setResolvedCodec(codec, MFCodec)
		return MFCodec, "", true
	}
	if ctx.Err() != nil {
		return codec, normalizePreset(codec, preset), false
	}
	r.setResolvedCodec(codec, CPUCodec)
	return CPUCodec, CPUPreset, true
}

func isNvencPreset(preset string) bool {
	return len(preset) == 2 && preset[0] == 'p' && preset[1] >= '0' && preset[1] <= '9'
}

func (r *Runner) ActualCodec(codec string) string {
	if !IsHardwareCodec(codec) {
		return codec
	}
	r.mu.Lock()
	actual := r.resolvedCodec[codec]
	r.mu.Unlock()
	return actual
}

func (r *Runner) EncodeMode(codec string) string {
	actual := r.ActualCodec(codec)
	if actual == "" {
		return ""
	}
	if IsHardwareCodec(actual) {
		return "gpu"
	}
	return "cpu"
}

func (r *Runner) markHardwareUnavailable(codec string) {
	if !IsHardwareCodec(codec) {
		return
	}
	r.mu.Lock()
	if r.codecCap == nil {
		r.codecCap = map[string]bool{}
	}
	if r.codecFailAt == nil {
		r.codecFailAt = map[string]time.Time{}
	}
	r.codecCap[codec] = false
	r.codecFailAt[codec] = time.Now()
	r.mu.Unlock()
}

// ClearHardwareFailureMark 摘除硬编失败冷却标记(重试梯子第二次专用,
// 2026-09-10 拍板①):上次失败留下的 3 分钟冷却会让 ResolveEncode 跳过 GPU
// 直走 MF/CPU,与"第二次继续用 GPU"冲突;只摘失败项,成功/未探测不受影响。
func (r *Runner) ClearHardwareFailureMark(codec string) {
	if !IsHardwareCodec(codec) {
		return
	}
	r.mu.Lock()
	if ok, hit := r.codecCap[codec]; hit && !ok {
		delete(r.codecCap, codec)
		delete(r.codecFailAt, codec)
	}
	r.mu.Unlock()
}

// ProbeEncodeSessions 并发起 max 路最小编码,返回成功路数 = 当前硬编会话余量。
// 消费级 GeForce 的 NVENC 有并发会话硬上限(实测 4060 Ti = 12),且被桌面合成、
// 显卡 Overlay 即时重放等常驻程序挤占(空闲机器实测被占 1 路)——上报该余量,
// 服务端按实时配额收缩版本并发,避免 12 路 burst 建会话超限失败。
// 必须在引擎空闲时探测(任务开跑前):运行期探测会把自己在制的会话也算成占用。
// ctx 取消返回 0(调用方视为未上报)。
// cb 非 nil 时每路探测结束(无论成败)回调一次,done 单调递增——探测本身
// 秒级静默,调用方据此把这段等待接进进度条(「出片准备」阶段)。
func (r *Runner) ProbeEncodeSessions(ctx context.Context, codec string, max int, cb func(done, total int)) int {
	if !IsHardwareCodec(codec) || max <= 0 {
		return 0
	}
	if r.sessionProbeFn != nil {
		n := r.sessionProbeFn(ctx, codec, max)
		if cb != nil {
			cb(max, max)
		}
		return n
	}
	tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var okCount atomic.Int32
	var doneCount atomic.Int32
	var wg sync.WaitGroup
	for range max {
		wg.Add(1)
		go func() {
			defer wg.Done()
			args := []string{"-y", "-v", "error",
				"-f", "lavfi", "-i", "color=size=64x64:duration=0.2:rate=5"}
			args = append(args, VideoEncoderArgs(codec, normalizePreset(codec, ""))...)
			args = append(args, "-pix_fmt", VideoPixelFormat(codec), "-f", "null", "-")
			if HiddenCommand(tctx, r.FFmpeg, args...).Run() == nil {
				okCount.Add(1)
			}
			if cb != nil {
				cb(int(doneCount.Add(1)), max)
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return 0
	}
	return int(okCount.Load())
}

func usesOpenCLFilter(args []string) bool {
	for _, arg := range args {
		if strings.Contains(arg, "program_opencl") {
			return true
		}
	}
	return false
}

// wholeSegmentCPUThreads 整段软编的线程放宽。并发档位是按 GPU 流水线拍板的
// (编码线程=1,吞吐靠多路 NVENC 并行),运行时梯子回落 CPU 后若原样保留,
// 单进程单线程磨 4K+ 宽片是小时级(2026-10-18 实测 5076×2160 母带 CPU 仅 4%)。
// 分段并行路径不在此列(每段进程四类线程全 1 是设计使然);这里只管分段
// 不可用时的整段软编:滤镜/编码线程放宽到 逻辑核×0.8(夹 [4,24]),解码线程
// 保持原值。整机 80% CPU 硬上限(Job 对象)不因放宽改变。
func wholeSegmentCPUThreads(ctx context.Context) ThreadConfig {
	cfg, _ := ctx.Value(threadConfigKey{}).(ThreadConfig)
	cfg = normalizeThreadConfig(cfg)
	n := runtime.NumCPU() * 4 / 5
	if n < 4 {
		n = 4
	}
	if n > 24 {
		n = 24
	}
	cfg.Filter = n
	cfg.FilterComplex = n
	cfg.Encoder = n
	return cfg
}

func (r *Runner) RunEncode(ctx context.Context, codec, preset string,
	build func(codec, preset string, allowGPUColor bool) []string, chunkBuild ChunkBuild,
	totalSec float64, totalFrames int64, cb func(pct float64),
	stderrFile, outPath string, onLog func(msg string)) error {

	// requestedHW 记录梯子入口的配置编码器是否硬编:只有"硬编计划、运行时落 CPU"
	// 才放宽整段线程;原生 CPU 计划(无 GPU 机型)的档位是 autoconc 按 CPU 线程档
	// 压好的,保持原值不动。
	requestedHW := IsHardwareCodec(codec)
	run := func(actualCodec string, args []string, logPath string) error {
		cpuLimited := !IsHardwareCodec(actualCodec)
		runCtx := ctx
		if cpuLimited && requestedHW {
			tc := wholeSegmentCPUThreads(ctx)
			if onLog != nil {
				onLog(fmt.Sprintf("整段软编放宽线程: 滤镜/编码 %d 路(硬编计划回落 CPU,80%% 上限不变)", tc.Encoder))
			}
			runCtx = WithThreadConfig(ctx, tc)
		}
		if r.runFn != nil {
			return r.runFn(runCtx, args, totalSec, totalFrames, cb, logPath, cpuLimited)
		}
		return r.runWithProgress(runCtx, args, totalSec, totalFrames, cb, logPath, cpuLimited)
	}
	cleanup := func() {
		if outPath != "" {
			os.Remove(outPath)
		}
	}

	// 重试梯子(2026-09-10 拍板①):第二次摘除上次失败的冷却标记继续用 GPU;
	// 第三次直接从 CPU 软编起跑(跳过硬编探测与槽位占用)。
	switch EncodeAttempt(ctx) {
	case 2:
		r.ClearHardwareFailureMark(codec)
	case 3:
		if IsHardwareCodec(codec) {
			if onLog != nil {
				onLog(fmt.Sprintf("重试第三次:改用 %s 软编辅助执行", CPUCodec))
			}
			codec, preset = CPUCodec, CPUPreset
		}
	}
	actualCodec, actualPreset, fellBack := r.ResolveEncode(ctx, codec, preset)
	if fellBack && onLog != nil {
		if actualCodec == MFCodec {
			onLog(fmt.Sprintf("编码器 %s 不可用,改用兼容 GPU 硬编 %s", codec, MFCodec))
		} else {
			onLog(fmt.Sprintf("GPU 编码器不可用,改用 %s 软编", CPUCodec))
		}
	}
	// NVENC 会话槽位:占用期间其他版本排队(引擎空闲期已按实测余量定容),
	// 降级 MF/CPU 后立即释放。MF 不走 NVENC 客户端密钥配额,不占槽。
	// 槽满且 CPU 闲置时(拍板②)不排队,本版直接改 CPU 软编辅助执行。
	var slotCh chan struct{}
	if strings.HasSuffix(actualCodec, "_nvenc") {
		ch, cpuAssist, ok := r.acquireGPUSlot(ctx, onLog)
		if !ok {
			return ctx.Err()
		}
		if cpuAssist {
			actualCodec, actualPreset = CPUCodec, CPUPreset
		} else {
			slotCh = ch
		}
	}
	// 闭包延迟取 slotCh 当前值:降级 MF/CPU 时已提前释放并置 nil,不能二次释放
	defer func() { r.releaseGPUSlot(slotCh) }()
	var failures []string
	var failedHardware []string
	attempt := 0
	sessionRetries := 0
	allowGPUColor := true
	for {
		logPath := stderrFile
		if attempt > 0 {
			logPath = fmt.Sprintf("%s.fallback%d", stderrFile, attempt)
		}
		args := build(actualCodec, actualPreset, allowGPUColor)
		var err error
		if actualCodec == CPUCodec && chunkBuild != nil {
			// CPU 软编优先分段并行(核数×0.8 路,占用仍受共享 Job 80% 硬上限约束);
			// 不满足门槛/调用方不支持时静默走整段,分段真失败则日志后整段兜底。
			err = r.runChunkedCPU(ctx, chunkBuild, actualCodec, actualPreset, totalSec, cb, logPath, outPath, onLog)
			if err != nil && ctx.Err() == nil {
				if !errors.Is(err, errChunkUnsupported) {
					cleanup()
					if onLog != nil {
						onLog(fmt.Sprintf("%v;退回整段软编兜底", err))
					}
				}
				err = run(actualCodec, args, logPath)
			}
		} else {
			err = run(actualCodec, args, logPath)
		}
		if err == nil {
			for _, failedCodec := range failedHardware {
				r.markHardwareUnavailable(failedCodec)
			}
			r.setResolvedCodec(codec, actualCodec)
			return nil
		}
		cleanup()
		if ctx.Err() != nil {
			return err
		}
		failures = append(failures, fmt.Sprintf("%s 失败: %v", actualCodec, err))
		// 会话配额失败(消费卡 NVENC 并发上限被在制版本/其他程序挤占)是暂时现象:
		// 等几秒原级重试,不降级——12 路并发下降级软编的代价是每版十几分钟,
		// 而配额随任一版本完成即释放。
		if looksLikeSessionLimit(err) && sessionRetries < len(sessionRetryDelays) {
			d := sessionRetryDelays[sessionRetries]
			sessionRetries++
			if onLog != nil {
				onLog(fmt.Sprintf("编码器 %s 建会话被拒(NVENC 并发配额占满),%ds 后原级重试(%d/%d): %s",
					actualCodec, int(d/time.Second), sessionRetries, len(sessionRetryDelays), briefErr(err)))
			}
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return ctx.Err()
			}
			attempt++
			continue
		}
		if allowGPUColor && usesOpenCLFilter(args) && !looksLikeSessionLimit(err) {
			allowGPUColor = false
			if onLog != nil {
				onLog(fmt.Sprintf("GPU 色彩流水线路径转码失败: %s;关闭该路径后保持编码器 %s 重试", briefErr(err), actualCodec))
			}
			attempt++
			continue
		}
		if !IsHardwareCodec(codec) || !IsHardwareCodec(actualCodec) {
			return fmt.Errorf("编码失败: %s", strings.Join(failures, "; "))
		}
		failedHardware = append(failedHardware, actualCodec)
		if onLog != nil {
			onLog(fmt.Sprintf("编码器 %s 转码失败: %s;清理半成品后尝试下一级", actualCodec, briefErr(err)))
		}
		if actualCodec != MFCodec {
			if r.CodecUsable(ctx, MFCodec) {
				actualCodec, actualPreset = MFCodec, ""
			} else if ctx.Err() != nil {
				return ctx.Err()
			} else {
				actualCodec, actualPreset = CPUCodec, CPUPreset
			}
		} else {
			actualCodec, actualPreset = CPUCodec, CPUPreset
		}
		if slotCh != nil && !strings.HasSuffix(actualCodec, "_nvenc") {
			r.releaseGPUSlot(slotCh)
			slotCh = nil
		}
		attempt++
	}
}
