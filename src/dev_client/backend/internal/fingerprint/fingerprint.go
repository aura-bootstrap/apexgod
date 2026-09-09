package fingerprint

import (
	"bytes"
	"context"
	"fmt"
	"math/bits"
	"strconv"

	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/scan"
	"fengshen-slicer/internal/store"
)

// Opts 重叠检测参数（对应 config.ConcatCfg）。
type Opts struct {
	Window     int     // 检测窗口（秒）
	SampleFPS  int     // 采样帧率
	HashSize   int     // 哈希图尺寸
	HammingMax int     // 同帧判据（汉明距离上限）
	MinOverlap float64 // 最小重叠（秒），小于则按 0
}

// AHash 计算 hash_size×hash_size 灰度帧的均值感知哈希。
func AHash(gray []byte) uint64 {
	var sum int
	for _, b := range gray {
		sum += int(b)
	}
	mean := sum / len(gray)
	var h uint64
	for _, b := range gray {
		h <<= 1
		if int(b) >= mean {
			h |= 1
		}
	}
	return h
}

// Hamming 两个 64 位哈希的汉明距离。
func Hamming(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// Align 找最长 k：tail 的末尾 k 帧与 head 的开头 k 帧逐帧汉明距离 ≤ maxHamming。
// 返回重叠帧数（0=无重叠）。
func Align(tail, head []uint64, maxHamming int) int {
	kmax := len(tail)
	if len(head) < kmax {
		kmax = len(head)
	}
	for k := kmax; k > 0; k-- {
		ok := true
		off := len(tail) - k
		for i := 0; i < k; i++ {
			if Hamming(tail[off+i], head[i]) > maxHamming {
				ok = false
				break
			}
		}
		if ok {
			return k
		}
	}
	return 0
}

// ExtractFrames 用 ffmpeg 抽 span 秒灰度小图帧（每帧 hashSize² 字节）。
func ExtractFrames(ctx context.Context, r *ffmpeg.Runner, file string, start, span float64, opts Opts) ([]uint64, error) {
	args := []string{
		"-v", "error", "-ss", strconv.FormatFloat(start, 'f', 3, 64),
		"-t", strconv.FormatFloat(span, 'f', 3, 64),
		"-i", file,
		"-vf", fmt.Sprintf("fps=%d,scale=%d:%d,format=gray", opts.SampleFPS, opts.HashSize, opts.HashSize),
		"-f", "rawvideo", "-",
	}
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg, ffmpeg.ThreadArgs(ctx, args)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("抽帧失败: %v %.200s", err, stderr.Bytes())
	}
	fb := opts.HashSize * opts.HashSize
	var hashes []uint64
	for i := 0; i+fb <= len(out); i += fb {
		hashes = append(hashes, AHash(out[i:i+fb]))
	}
	return hashes, nil
}

// DetectOverlaps 对相邻剧集逐对检测重叠秒数，结果缓存（key "prev>next"）。
// onPct 逐对上报进度 0~1（含缓存命中），可为 nil。
func DetectOverlaps(ctx context.Context, r *ffmpeg.Runner, plan []scan.Episode, opts Opts, cachePath string, onLog func(msg string), onPct func(pct float64)) (map[string]float64, error) {
	cache, err := store.LoadJSON(cachePath, map[string]float64{})
	if err != nil {
		cache = map[string]float64{}
	}
	overlaps := map[string]float64{}
	win := float64(opts.Window)
	pairs := len(plan) - 1
	report := func(i int) {
		if onPct != nil && pairs > 0 {
			onPct(float64(i) / float64(pairs))
		}
	}
	for i := 1; i < len(plan); i++ {
		prev, next := plan[i-1], plan[i]
		key := strconv.Itoa(prev.Num) + ">" + strconv.Itoa(next.Num)
		if v, ok := cache[key]; ok {
			overlaps[key] = v
			report(i)
			continue
		}
		spanP := win
		if prev.Dur < spanP {
			spanP = prev.Dur
		}
		spanN := win
		if next.Dur < spanN {
			spanN = next.Dur
		}
		var secs float64
		if err := ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
			tail, err := ExtractFrames(actx, r, prev.Path, prev.Dur-spanP, spanP, opts)
			if err != nil {
				return err
			}
			head, err := ExtractFrames(actx, r, next.Path, 0, spanN, opts)
			if err != nil {
				return err
			}
			secs = float64(Align(tail, head, opts.HammingMax)) / float64(opts.SampleFPS)
			return nil
		}, func(n int, e error) {
			if onLog != nil {
				onLog(fmt.Sprintf("重叠检测 第%d集→第%d集 第 %d 次失败,以最低并发重试: %v", prev.Num, next.Num, n, e))
			}
		}); err != nil {
			return overlaps, err
		}
		if secs < opts.MinOverlap {
			secs = 0
		}
		overlaps[key] = secs
		cache[key] = secs
		if err := store.SaveJSON(cachePath, cache); err != nil {
			return overlaps, err
		}
		if onLog != nil {
			onLog(fmt.Sprintf("重叠检测 第%d集→第%d集: %.1fs", prev.Num, next.Num, secs))
		}
		report(i)
	}
	return overlaps, nil
}
