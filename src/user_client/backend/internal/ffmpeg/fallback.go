package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	CPUCodec  = "libx264"
	CPUPreset = "veryfast"
	GPUCodec  = "h264_nvenc"
	GPUPreset = "p6"
	MFCodec   = "h264_mf"
)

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
			r.mu.Unlock()
			return ok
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
	r.codecCap[codec] = false
	r.mu.Unlock()
}

func (r *Runner) RunEncode(ctx context.Context, codec, preset string,
	build func(codec, preset string) []string, totalSec float64, cb func(pct float64),
	stderrFile, outPath string, onLog func(msg string)) error {

	run := func(actualCodec string, args []string, logPath string) error {
		cpuLimited := !IsHardwareCodec(actualCodec)
		if r.runFn != nil {
			return r.runFn(ctx, args, totalSec, cb, logPath, cpuLimited)
		}
		return r.runWithProgress(ctx, args, totalSec, cb, logPath, cpuLimited)
	}
	cleanup := func() {
		if outPath != "" {
			os.Remove(outPath)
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
	var failures []string
	var failedHardware []string
	attempt := 0
	for {
		logPath := stderrFile
		if attempt > 0 {
			logPath = fmt.Sprintf("%s.fallback%d", stderrFile, attempt)
		}
		err := run(actualCodec, build(actualCodec, actualPreset), logPath)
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
		if !IsHardwareCodec(codec) || !IsHardwareCodec(actualCodec) {
			return fmt.Errorf("编码失败: %s", strings.Join(failures, "; "))
		}
		failedHardware = append(failedHardware, actualCodec)
		if onLog != nil {
			onLog(fmt.Sprintf("编码器 %s 转码失败,清理半成品后尝试下一级", actualCodec))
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
		attempt++
	}
}
