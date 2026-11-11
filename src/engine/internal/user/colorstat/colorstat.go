// Package colorstat 源色偏分析:抽帧统计源平均 R/G/B,推导 colorbalance 逐通道补偿。
// 逐源自动(非全局定值),结果按源路径缓存避免重复抽帧。
package colorstat

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"sync"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// RGB 源平均色(各通道 0..1)。
type RGB struct {
	R, G, B float64
}

// Analyze 用 ffmpeg 抽帧(scale=16:16 rgb24)计算源平均 R/G/B。
func Analyze(ctx context.Context, r *ffmpeg.Runner, file string) (RGB, error) {
	args := []string{
		"-v", "error", "-i", file,
		"-vf", "fps=0.2,scale=16:16,format=rgb24",
		"-frames:v", "64",
		"-f", "rawvideo", "-",
	}
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg, ffmpeg.ThreadArgs(ctx, args)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return RGB{}, fmt.Errorf("色偏抽帧失败: %v %.200s", err, stderr.Bytes())
	}
	const fb = 16 * 16 * 3
	var sr, sg, sb, n int
	for i := 0; i+fb <= len(out); i += fb {
		for j := 0; j < fb; j += 3 {
			sr += int(out[i+j])
			sg += int(out[i+j+1])
			sb += int(out[i+j+2])
		}
		n += fb / 3
	}
	if n == 0 {
		return RGB{}, fmt.Errorf("色偏抽帧无数据")
	}
	return RGB{
		R: float64(sr) / float64(n) / 255,
		G: float64(sg) / float64(n) / 255,
		B: float64(sb) / float64(n) / 255,
	}, nil
}

// Compensation 由源平均色与强度(0..1)生成逐通道补偿值。
// delta=(overall-chanMean)*strength;overall 为三通道均值。
// 源偏红的通道得到负补偿(减红),偏冷的通道得到正补偿,自动中和色偏。
func (c RGB) Compensation(strength float64) (r, g, b float64) {
	overall := (c.R + c.G + c.B) / 3
	return (overall - c.R) * strength, (overall - c.G) * strength, (overall - c.B) * strength
}

// Filter 组装 colorbalance 滤镜串(阴影/中间调/高光同值)。
func Filter(r, g, b float64) string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	return fmt.Sprintf("colorbalance=rs=%s:gs=%s:bs=%s:rm=%s:gm=%s:bm=%s:rh=%s:gh=%s:bh=%s",
		f(r), f(g), f(b), f(r), f(g), f(b), f(r), f(g), f(b))
}

var (
	mu       sync.Mutex
	cache    = map[string]RGB{}
	inflight = map[string]*analyzeCall{}
)

// analyzeFn 测试缝:默认 Analyze。
var analyzeFn = Analyze

type analyzeCall struct {
	done chan struct{}
	v    RGB
	err  error
}

// Cached 返回源的平均色(带进程内缓存)。
// 同路径并发 singleflight:出片开始时全部版本 worker 同时取同一母带的色偏,
// 各自跑一遍全片抽帧解码会白烧十几倍 CPU(进度为 0 的启动墙)——首调用算,
// 其余等同一份结果。
func Cached(ctx context.Context, r *ffmpeg.Runner, file string) (RGB, error) {
	mu.Lock()
	if v, ok := cache[file]; ok {
		mu.Unlock()
		return v, nil
	}
	if c := inflight[file]; c != nil {
		mu.Unlock()
		<-c.done
		return c.v, c.err
	}
	c := &analyzeCall{done: make(chan struct{})}
	inflight[file] = c
	mu.Unlock()

	v, err := analyzeFn(ctx, r, file)
	mu.Lock()
	if err == nil {
		cache[file] = v
	}
	c.v, c.err = v, err
	delete(inflight, file)
	close(c.done)
	mu.Unlock()
	return v, err
}
