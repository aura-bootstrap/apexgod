package fingerprint

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strconv"

	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/scan"
	"fengshen-slicer/engine/internal/user/store"
)

// Opts 重叠检测参数（对应 config.OverlapDetectionCfg）。
type Opts struct {
	Window     int     // 检测窗口（秒）
	SampleFPS  int     // 采样帧率
	HashSize   int     // 哈希图尺寸
	HammingMax int     // 同帧判据（汉明距离上限）
	MinOverlap float64 // 最小重叠（秒），小于则按 0
}

// AHash 计算 hash_size×hash_size 灰度帧的均值感知哈希。
// 循环移位折叠:像素超过 64 个(hash_size>8)时前部像素回绕仍参与哈希;
// ≤64 像素与纯左移位级等价(第 64 步才首次有位到达 bit63,此前回绕恒为 0)。
func AHash(gray []byte) uint64 {
	var sum int
	for _, b := range gray {
		sum += int(b)
	}
	mean := sum / len(gray)
	var h uint64
	for _, b := range gray {
		h = h<<1 | h>>63
		if int(b) >= mean {
			h |= 1
		}
	}
	return h
}

// PHash 计算正方形灰度帧的 32×32 DCT 感知哈希。
func PHash(gray []byte) uint64 {
	side := int(math.Sqrt(float64(len(gray))))
	if side == 0 || side*side != len(gray) {
		return 0
	}
	pixels := resizeGray(gray, side, 32)
	var total float64
	for _, pixel := range pixels {
		total += float64(pixel)
	}
	mean := total / float64(len(pixels))
	var coeff [64]float64
	for v := 0; v < 8; v++ {
		for u := 0; u < 8; u++ {
			var sum float64
			for y := 0; y < 32; y++ {
				cy := math.Cos(float64((2*y+1)*v) * math.Pi / 64)
				for x := 0; x < 32; x++ {
					cx := math.Cos(float64((2*x+1)*u) * math.Pi / 64)
					sum += (float64(pixels[y*32+x]) - mean) * cx * cy
				}
			}
			coeff[v*8+u] = sum
		}
	}
	values := append([]float64(nil), coeff[1:]...)
	sort.Float64s(values)
	median := values[len(values)/2]
	var hash uint64
	for i, value := range coeff {
		if i > 0 && value >= median {
			hash |= uint64(1) << i
		}
	}
	return hash
}

func resizeGray(src []byte, srcSide, dstSide int) []byte {
	if srcSide == dstSide {
		return append([]byte(nil), src...)
	}
	dst := make([]byte, dstSide*dstSide)
	for y := 0; y < dstSide; y++ {
		sy := y * srcSide / dstSide
		for x := 0; x < dstSide; x++ {
			sx := x * srcSide / dstSide
			dst[y*dstSide+x] = src[sy*srcSide+sx]
		}
	}
	return dst
}

// Hamming 两个 64 位哈希的汉明距离。
func Hamming(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// Align 评分对齐:候选 k=尾 k 帧 vs 头 k 帧,匹配率(逐帧汉明 ≤ maxHamming 的占比)
// ≥0.9 者中取平均汉明距离最小者,并列取更长 k。
// 不能取"全过阈的最长 k":低信息量画面(静帧/黑场/合成图)错位帧也能全过阈,
// 会把重叠虚报数倍;真重叠帧近似同源,平均距离显著更低,评分制稳定锁定真重叠。
func Align(tail, head []uint64, maxHamming int) int {
	return AlignMasked(tail, head, nil, nil, maxHamming)
}

// LowInfoMask 标记低信息量帧位置(R2.B.19):AHash==0(纯色/黑帧)或与前一帧同哈希(静帧)。
// 这些帧错位也能全过阈,必须从最长匹配评分中剔除,否则重叠被虚报(上方注释记录的坑)。
func LowInfoMask(hashes []uint64) []bool {
	m := make([]bool, len(hashes))
	for i, h := range hashes {
		if h == 0 || (i > 0 && h == hashes[i-1]) {
			m[i] = true
		}
	}
	return m
}

// AlignMasked 同 Align,但任一侧被掩码标记的帧位置不参与评分(既不计入匹配数也不计入平均距离)。
// 掩码 nil 或短于哈希列时视为全不掩,与 Align 逐字一致。
func AlignMasked(tail, head []uint64, tailMask, headMask []bool, maxHamming int) int {
	kmax := len(tail)
	if len(head) < kmax {
		kmax = len(head)
	}
	bestK, bestSum, bestN := 0, 0, 0
	for k := 1; k <= kmax; k++ {
		off := len(tail) - k
		matches, sum, n := 0, 0, 0
		for i := 0; i < k; i++ {
			if (off+i < len(tailMask) && tailMask[off+i]) || (i < len(headMask) && headMask[i]) {
				continue
			}
			n++
			d := Hamming(tail[off+i], head[i])
			sum += d
			if d <= maxHamming {
				matches++
			}
		}
		if n == 0 || matches*10 < n*9 {
			continue
		}
		if bestK == 0 || sum*bestN <= bestSum*n { // 平均距离更小,或持平取更长 k
			bestK, bestSum, bestN = k, sum, n
		}
	}
	return bestK
}

// ExtractRawFrames 用重叠检测的同一 ffmpeg 通路抽取定长原始小图帧。
func ExtractRawFrames(ctx context.Context, r *ffmpeg.Runner, file string, start, span float64, fps, size int, pixelFormat string) ([][]byte, error) {
	channels := 1
	if pixelFormat == "rgb24" {
		channels = 3
	} else if pixelFormat != "gray" {
		return nil, fmt.Errorf("不支持的抽帧像素格式: %s", pixelFormat)
	}
	args := []string{
		"-v", "error", "-ss", strconv.FormatFloat(start, 'f', 3, 64),
		"-t", strconv.FormatFloat(span, 'f', 3, 64),
		"-i", file,
		"-vf", fmt.Sprintf("fps=%d,scale=%d:%d,format=%s", fps, size, size, pixelFormat),
		"-f", "rawvideo", "-",
	}
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg, ffmpeg.ThreadArgs(ctx, args)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("抽帧失败: %v %.200s", err, stderr.Bytes())
	}
	frameBytes := size * size * channels
	frames := make([][]byte, 0, len(out)/frameBytes)
	for i := 0; i+frameBytes <= len(out); i += frameBytes {
		frames = append(frames, append([]byte(nil), out[i:i+frameBytes]...))
	}
	return frames, nil
}

// ExtractFrames 用 ffmpeg 抽 span 秒灰度小图帧（每帧 hashSize² 字节）。
func ExtractFrames(ctx context.Context, r *ffmpeg.Runner, file string, start, span float64, opts Opts) ([]uint64, error) {
	frames, err := ExtractRawFrames(ctx, r, file, start, span, opts.SampleFPS, opts.HashSize, "gray")
	if err != nil {
		return nil, err
	}
	hashes := make([]uint64, len(frames))
	for i, frame := range frames {
		hashes[i] = AHash(frame)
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
				return &scan.EpisodeFailure{Num: prev.Num, Stage: "重叠检测尾部抽帧", Err: err}
			}
			head, err := ExtractFrames(actx, r, next.Path, 0, spanN, opts)
			if err != nil {
				return &scan.EpisodeFailure{Num: next.Num, Stage: "重叠检测片头抽帧", Err: err}
			}
			secs = float64(AlignMasked(tail, head, LowInfoMask(tail), LowInfoMask(head), opts.HammingMax)) / float64(opts.SampleFPS)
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
