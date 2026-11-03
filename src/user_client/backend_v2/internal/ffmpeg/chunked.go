package ffmpeg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// ChunkRange 分段在输出时间轴上的区间(秒)。由 ChunkBuild 的实现方自行
// 帧格对齐(ffmpeg 包不知道输出帧率),各段区间必须无缝铺满 [0,totalSec)。
type ChunkRange struct {
	Start float64
	Dur   float64
}

// ChunkBuild 为第 i 段(共 n 段,输出总时长 totalSec)构建完整 ffmpeg 参数,
// 段产物必须写 chunkOut。返回 nil 表示该调用方不支持分段(如分段剪辑模式),
// 执行器据此退回整段。
// 实现方负责:-ss/-t 输入截取、时间轴偏移补偿(t 类滤镜相位连续)、段首帧号偏移。
type ChunkBuild func(codec, preset string, i, n int, totalSec float64, chunkOut string) []string

// errChunkUnsupported 调用方不支持分段/不满足门槛:RunEncode 退回整段软编。
var errChunkUnsupported = errors.New("分段并行不适用")

// 分段并行阈值(包级变量,测试可替换)。不新增服务器下发参数:行为由引擎常量自控。
var (
	chunkMinTotalSec = 90.0 // 输出短于此时长不值得分段(调度/合并开销占比过高)
	chunkMinSegSec   = 6.0  // 单段最短时长
	chunkMaxN        = 16   // 段数上限
	chunkCoresPct    = 0.8  // 段数 = 逻辑核 × 0.8
	// 合并校验容差:总时长 0.6s(各段视频 -t 帧格舍入累积,±1 帧/段);
	// 音画时长差 0.2s(分段舍入最坏单向累积 N×1帧,实测随机符号相消远小于此)。
	chunkMergeTotalTol = 0.6
	chunkMergeAVTol    = 0.2
)

// chunkCount 计算分段数:核数×0.8,受段数上限与最短段长约束;<2 返回 0(不分段)。
func chunkCount(totalSec float64, cores int) int {
	if totalSec < chunkMinTotalSec || cores < 4 {
		return 0
	}
	n := int(float64(cores) * chunkCoresPct)
	if n > chunkMaxN {
		n = chunkMaxN
	}
	if maxByDur := int(totalSec / chunkMinSegSec); n > maxByDur {
		n = maxByDur
	}
	if n < 2 {
		return 0
	}
	return n
}

// ChunkCount 对外暴露分段数计算( RunEncode 打日志用 )。
func ChunkCount(totalSec float64) int {
	return chunkCount(totalSec, runtime.NumCPU())
}

// SetChunkThresholdsForTest e2e 测试调低分段时长门槛(短视频也能触发分段);
// 返回还原函数。仅限测试使用,生产路径不得调用。
func SetChunkThresholdsForTest(minTotalSec float64) func() {
	old := chunkMinTotalSec
	chunkMinTotalSec = minTotalSec
	return func() { chunkMinTotalSec = old }
}

func chunkPath(outPath string, i int) string {
	return fmt.Sprintf("%s.chunk%02d.mp4", outPath, i)
}

func chunkListPath(outPath string) string {
	return outPath + ".chunks.ffconcat"
}

func removeChunks(outPath string, n int) {
	for i := 0; i < n; i++ {
		os.Remove(chunkPath(outPath, i))
	}
	os.Remove(chunkListPath(outPath))
}

// runChunkedCPU 分段并行软编:N 段并发编码(每段四类线程全 1,进程加入共享
// Job 对象,整机 CPU 硬上限 80% 不变)→ concat -c copy 无损合并 → ffprobe 校验。
// 进度按各段平均值聚合。任一步失败清理分段残骸返回错误;ctx 取消不兜底。
func (r *Runner) runChunkedCPU(ctx context.Context, chunkBuild ChunkBuild, codec, preset string,
	totalSec float64, cb func(pct float64), stderrFile, outPath string, onLog func(msg string)) error {

	n := chunkCount(totalSec, runtime.NumCPU())
	if n < 2 {
		return errChunkUnsupported
	}
	segSec := totalSec / float64(n)
	if onLog != nil {
		onLog(fmt.Sprintf("CPU 软编分段并行: %d 路×约 %.1fs(占用上限仍为整机 CPU 80%%)", n, segSec))
	}

	var mu sync.Mutex
	prog := make([]float64, n)
	chunkCB := func(i int) func(float64) {
		return func(pct float64) {
			if cb == nil {
				return
			}
			// cb 必须持锁调用:算出 sum 后再排队等锁会把旧值插到新值之后,
			// 聚合进度出现回退(实测乱序 0.72→0.31)。
			mu.Lock()
			prog[i] = pct
			var sum float64
			for _, p := range prog {
				sum += p
			}
			cb(sum / float64(n))
			mu.Unlock()
		}
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	supported := true
	var firstArgs []string
	for i := 0; i < n; i++ {
		args := chunkBuild(codec, preset, i, n, totalSec, chunkPath(outPath, i))
		if len(args) == 0 {
			supported = false
			break
		}
		if i == 0 {
			firstArgs = append([]string{}, args...)
		}
		logPath := stderrFile
		if logPath != "" {
			logPath = fmt.Sprintf("%s.chunk%02d", stderrFile, i)
		}
		wg.Add(1)
		go func(i int, args []string, logPath string) {
			defer wg.Done()
			// 每段四类线程全 1:并行度由段数提供,单进程超订只会互抢缓存。
			segCtx := WithThreadConfig(ctx, ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
			if r.runFn != nil {
				errs[i] = r.runFn(segCtx, args, segSec, 0, chunkCB(i), logPath, true)
				return
			}
			errs[i] = r.runWithProgress(segCtx, args, segSec, 0, chunkCB(i), logPath, true)
		}(i, args, logPath)
	}
	wg.Wait()
	if !supported {
		removeChunks(outPath, n)
		return errChunkUnsupported
	}
	if ctx.Err() != nil {
		removeChunks(outPath, n)
		return ctx.Err()
	}
	for i, err := range errs {
		if err != nil {
			removeChunks(outPath, n)
			return fmt.Errorf("分段 %d/%d 编码失败: %v", i+1, n, err)
		}
	}

	if err := r.mergeChunks(ctx, outPath, n, stderrFile, argValue(firstArgs, "-b:a")); err != nil {
		removeChunks(outPath, n)
		os.Remove(outPath)
		return fmt.Errorf("分段合并失败: %v", err)
	}
	removeChunks(outPath, n)
	if err := r.validateMerged(ctx, outPath, totalSec); err != nil {
		os.Remove(outPath)
		return err
	}
	return nil
}

// argValue 取 flag 后的参数值(供合并端从段参数解析音频码率)。
func argValue(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// mergeChunks concat demuxer 合并:视频 -c copy(各段同编码器同参数,SPS/PPS 一致),
// 音频由分段 PCM 一次性重编 AAC(码率沿用段参数里的 -b:a,防接缝量化漂移)。
func (r *Runner) mergeChunks(ctx context.Context, outPath string, n int, stderrFile, audioBitrate string) error {
	listPath := chunkListPath(outPath)
	var b strings.Builder
	b.WriteString("ffconcat version 1.0\n")
	for i := 0; i < n; i++ {
		escaped := strings.ReplaceAll(filepath.ToSlash(chunkPath(outPath, i)), `'`, `'\''`)
		b.WriteString("file '" + escaped + "'\n")
	}
	if err := os.WriteFile(listPath, []byte(b.String()), 0o644); err != nil {
		return err
	}
	args := []string{"-y", "-f", "concat", "-safe", "0", "-i", filepath.ToSlash(listPath),
		"-c:v", "copy", "-c:a", "aac"}
	if audioBitrate != "" {
		args = append(args, "-b:a", audioBitrate)
	}
	args = append(args, "-movflags", "+faststart", filepath.ToSlash(outPath))
	logPath := ""
	if stderrFile != "" {
		logPath = stderrFile + ".merge"
	}
	if r.mergeFn != nil {
		return r.mergeFn(ctx, args, logPath)
	}
	return r.Run(ctx, args, logPath)
}

// validateMerged 合并产物双校验:总时长容差 + 音画流时长差。
func (r *Runner) validateMerged(ctx context.Context, file string, totalSec float64) error {
	if r.validateFn != nil {
		return r.validateFn(ctx, file, totalSec)
	}
	dur, err := r.ProbeDuration(ctx, file)
	if err != nil {
		return fmt.Errorf("合并产物时长探测失败: %v", err)
	}
	if totalSec > 0 && math.Abs(dur-totalSec) > chunkMergeTotalTol {
		return fmt.Errorf("合并产物时长 %.3fs 与预期 %.3fs 偏差超容差 %.1fs", dur, totalSec, chunkMergeTotalTol)
	}
	v, a, err := r.probeStreamDurations(ctx, file)
	if err != nil {
		return fmt.Errorf("合并产物流时长探测失败: %v", err)
	}
	if a > 0 && math.Abs(v-a) > chunkMergeAVTol {
		return fmt.Errorf("合并产物音画时长差 %.3fs 超容差 %.1fs", math.Abs(v-a), chunkMergeAVTol)
	}
	return nil
}

// probeStreamDurations 读首个视频流与首个音频流的时长(秒;无音频流时 a=0)。
func (r *Runner) probeStreamDurations(ctx context.Context, file string) (v, a float64, err error) {
	out, err := HiddenCommand(ctx, r.FFprobe,
		"-v", "error", "-show_entries", "stream=codec_type,duration", "-of", "json", file).Output()
	if err != nil {
		return 0, 0, err
	}
	var res struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Duration  string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return 0, 0, err
	}
	for _, s := range res.Streams {
		d, _ := strconv.ParseFloat(s.Duration, 64)
		switch s.CodecType {
		case "video":
			if v == 0 {
				v = d
			}
		case "audio":
			if a == 0 {
				a = d
			}
		}
	}
	if v == 0 {
		return 0, 0, fmt.Errorf("合并产物无视频流")
	}
	return v, a, nil
}
