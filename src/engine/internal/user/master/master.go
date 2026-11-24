package master

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/scan"
)

func ffpath(p string) string { return strings.ReplaceAll(p, `\`, `/`) }

func segmentEpisodeNumber(path string) (int, bool) {
	name := filepath.Base(path)
	if !strings.HasPrefix(name, "seg_") || !strings.HasSuffix(name, ".mp4") {
		return 0, false
	}
	num, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "seg_"), ".mp4"))
	return num, err == nil
}

// Build 构建母带：分段（裁重叠、统一重编码）→ concat 重编码合成。
// 分段/母带已存在且有效则复用。返回母带路径。
// onPct 上报整体进度 0~1（分段数 + concat 共 len(plan)+1 步），可为 nil。
func Build(ctx context.Context, r *ffmpeg.Runner, plan []scan.Episode, overlaps map[string]float64, enc config.EncodingCfg, spec config.SpecCfg, workDir string, onLog func(msg string), onPct func(pct float64)) (string, error) {
	segDir := filepath.Join(workDir, "segments")
	masterPath := filepath.Join(workDir, "master.mp4")
	if d, err := r.ProbeDuration(ctx, masterPath); err == nil && d > 0 {
		if onLog != nil {
			onLog("母带已存在，复用")
		}
		if onPct != nil {
			onPct(1)
		}
		return masterPath, nil
	}
	if len(plan) == 0 {
		return "", fmt.Errorf("拼接计划为空")
	}
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		return "", err
	}
	w, h, fps, err := r.ProbeVideoStream(ctx, plan[0].Path)
	if err != nil {
		return "", &scan.EpisodeFailure{Num: plan[0].Num, Stage: "视频参数读取", Err: err}
	}
	if onLog != nil {
		// 去敏:分辨率/帧率等参数不进运行日志(仅作进度展示)
		onLog("母带参数已统一,开始分段转码")
	}
	steps := float64(len(plan) + 1) // 分段数 + 最后 concat
	done := 0
	report := func(stepPct float64) {
		if onPct != nil {
			onPct((float64(done) + stepPct) / steps)
		}
	}
	var segs []string
	var totalDur float64
	for i, ep := range plan {
		seg := filepath.Join(segDir, fmt.Sprintf("seg_%03d.mp4", ep.Num))
		segs = append(segs, seg)
		trim := 0.0
		if i > 0 {
			trim = overlaps[strconv.Itoa(plan[i-1].Num)+">"+strconv.Itoa(ep.Num)]
		}
		segDur := ep.Dur - trim
		if segDur < 0 {
			segDur = 0
		}
		totalDur += segDur
		if d, err := r.ProbeDuration(ctx, seg); err == nil && d > 0 {
			if onLog != nil {
				onLog(fmt.Sprintf("分段 第%d集 已存在，跳过", ep.Num))
			}
			done++
			report(0)
			continue
		}
		audioDelta, avFix := 0.0, false
		if vStart, aStart, hasAudio, perr := streamStarts(ctx, r, ep.Path); perr == nil {
			if audioDelta, avFix = avOffsetFix(vStart, aStart, hasAudio); avFix {
				if onLog != nil {
					onLog(fmt.Sprintf("第%d集音画偏差 %.2fs,分段转码已纠偏", ep.Num, audioDelta))
				}
			}
		}
		build := func(codec, preset string, _ bool) []string {
			args := []string{"-y"}
			args = append(args, segmentInputArgs(ep.Path, trim, audioDelta, avFix)...)
			// 各集统一画布时保持显示宽高比:等比缩放后居中补边,并归一为方形像素。
			// 直接 scale=w:h 会写出异常 SAR,缩略图与后续链路可能呈现压扁/拉长。
			args = append(args,
				"-vf", fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1:flags=bicubic,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=%s", w, h, w, h, fps))
			args = append(args, ffmpeg.VideoEncoderArgs(codec, preset)...)
			args = append(args,
				"-b:v", spec.OutputSpec.VideoTargetBitrate, "-maxrate:v", spec.OutputSpec.VideoMaxBitrate, "-bufsize:v", spec.OutputSpec.VideoBufferSize,
				"-pix_fmt", ffmpeg.VideoPixelFormat(codec), "-c:a", "aac", "-b:a", spec.OutputSpec.AudioBitrate,
				"-ar", strconv.Itoa(spec.OutputSpec.AudioSampleRateHz), "-ac", "2")
			if avFix {
				return append(args, "-map", "0:v:0", "-map", "1:a:0", ffpath(seg))
			}
			return append(args, "-map", "0:v:0", "-map", "0:a:0?", ffpath(seg))
		}
		// 硬编失败自动回退软编(RunEncode 内清理半成品 seg,防下轮断点复用残片);
		// 子任务统一重试:三次尝试,第 2/3 次最低并发
		if err := ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
			return r.RunEncode(actx, enc.Encoder.Codec, enc.Encoder.Preset, build, nil, segDur, 0, report,
				filepath.Join(segDir, fmt.Sprintf("seg_%03d.log", ep.Num)), seg, onLog)
		}, func(n int, e error) {
			if onLog != nil {
				onLog(fmt.Sprintf("分段 第%d集 第 %d 次失败,以最低并发重试: %v", ep.Num, n, e))
			}
		}); err != nil {
			return "", &scan.EpisodeFailure{Num: ep.Num, Stage: "分段转码", Err: err}
		}
		done++
		report(0)
		if onLog != nil {
			onLog(fmt.Sprintf("分段 第%d集 完成 (裁头%.1fs) 第%d/%d集", ep.Num, trim, i+1, len(plan)))
		}
	}
	masterPath, err = concatSegments(ctx, r, segs, enc, spec, workDir, segDir, totalDur, report, onLog)
	if err != nil {
		return "", err
	}
	done++
	report(0)
	if onLog != nil {
		onLog("母带拼接完成，校验中")
	}
	return masterPath, nil
}

// concatSegments 逐段实测最长流时长定音频钳制目标,concat 重编码合成母带。
func concatSegments(ctx context.Context, r *ffmpeg.Runner, segs []string, enc config.EncodingCfg, spec config.SpecCfg, workDir, segDir string, totalDur float64, report func(float64), onLog func(msg string)) (string, error) {
	masterPath := filepath.Join(workDir, "master.mp4")
	// 母带音频钳制目标 = 各段"最长流时长"之和。
	// concat demuxer 按每段最长流对齐偏移:分段 AAC 补帧(~+0.02s/段)会把母带视频
	// 时间轴拉长到 Σ段音频时长;若只钳到 Σ段视频时长,音频反而比视频短 Σ补帧
	// (实测 14 段差 0.11s 超 0.1s 校验线,多集必败)。钳到 Σmax(v,a) 后音视各自
	// 只剩一帧级补齐(≤~0.05s),与段数无关。必须在拼接前逐段实测(帧率重采样后
	// 视频时长不可预判)。
	var clampDur float64
	for _, s := range segs {
		vd, ad, serr := streamDurations(ctx, r, s)
		if serr != nil {
			if num, ok := segmentEpisodeNumber(s); ok {
				return "", &scan.EpisodeFailure{Num: num, Stage: "分段音视时长读取", Err: serr}
			}
			return "", fmt.Errorf("读取分段音视时长失败: %w", serr)
		}
		clampDur += math.Max(vd, ad)
	}
	// concat list（正斜杠 + 单引号转义）
	listPath := filepath.Join(segDir, "list.txt")
	var sb strings.Builder
	for _, s := range segs {
		esc := strings.ReplaceAll(ffpath(s), `'`, `'\''`)
		sb.WriteString("file '" + esc + "'\n")
	}
	if err := os.WriteFile(listPath, []byte(sb.String()), 0o644); err != nil {
		return "", err
	}
	// 拼接必须重编码重建时间轴（-c copy 会在接缝产生时间戳跳变，实测坑）
	build := func(codec, preset string, _ bool) []string {
		args := []string{"-y", "-f", "concat", "-safe", "0", "-i", ffpath(listPath)}
		args = append(args, ffmpeg.VideoEncoderArgs(codec, preset)...)
		return append(args,
			"-b:v", spec.OutputSpec.VideoTargetBitrate, "-maxrate:v", spec.OutputSpec.VideoMaxBitrate, "-bufsize:v", spec.OutputSpec.VideoBufferSize,
			"-pix_fmt", ffmpeg.VideoPixelFormat(codec), "-c:a", "aac", "-b:a", spec.OutputSpec.AudioBitrate,
			"-ar", strconv.Itoa(spec.OutputSpec.AudioSampleRateHz), "-ac", "2",
			"-af", fmt.Sprintf("apad,atrim=duration=%.3f", clampDur), ffpath(masterPath))
	}
	// 硬编失败自动回退软编(半成品 master 一并清理,防复用);子任务统一重试:三次,第 2/3 次最低并发
	if err := ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
		return r.RunEncode(actx, enc.Encoder.Codec, enc.Encoder.Preset, build, nil, totalDur, 0, report,
			filepath.Join(segDir, "concat.log"), masterPath, onLog)
	}, func(n int, e error) {
		if onLog != nil {
			onLog(fmt.Sprintf("母带拼接 第 %d 次失败,以最低并发重试: %v", n, e))
		}
	}); err != nil {
		return "", fmt.Errorf("母带拼接失败: %v", err)
	}
	return masterPath, nil
}

// ValidateMaster 校验母带：时长 ≥ minDur 且音/视频流时长差 < 0.1s；不合格删除。
func ValidateMaster(ctx context.Context, r *ffmpeg.Runner, masterPath string, minDur float64) error {
	if err := validate(ctx, r, masterPath, minDur); err != nil {
		os.Remove(masterPath) // 拼接产物不合格即清理,防 Build 缓存复用坏母带
		return err
	}
	return nil
}

// ValidateExternal 校验用户自备的自定义母版：标准与 ValidateMaster 相同,但绝不删除文件。
func ValidateExternal(ctx context.Context, r *ffmpeg.Runner, masterPath string, minDur float64) error {
	return validate(ctx, r, masterPath, minDur)
}

// validate 母带校验统一重试:三次尝试,第 2/3 次最低并发;仍失败返回最后错误。
func validate(ctx context.Context, r *ffmpeg.Runner, masterPath string, minDur float64) error {
	return ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
		return validateOnce(actx, r, masterPath, minDur)
	}, nil)
}

func validateOnce(ctx context.Context, r *ffmpeg.Runner, masterPath string, minDur float64) error {
	dur, err := r.ProbeDuration(ctx, masterPath)
	if err != nil || dur <= 0 {
		return fmt.Errorf("母带时长读取失败: %v", err)
	}
	if dur < minDur {
		return fmt.Errorf("母带时长 %.0fs 小于裁剪下限 %.0fs", dur, minDur)
	}
	vd, ad, err := streamDurations(ctx, r, masterPath)
	if err != nil {
		return err
	}
	diff := vd - ad
	if diff < 0 {
		diff = -diff
	}
	if diff >= 0.1 {
		return fmt.Errorf("母带音/视频流时长差 %.2fs ≥ 0.1s（时间轴异常）", diff)
	}
	return nil
}

func streamDurations(ctx context.Context, r *ffmpeg.Runner, file string) (video, audio float64, err error) {
	out, err := execOutput(ctx, r.FFprobe,
		"-v", "error", "-show_entries", "stream=codec_type,duration", "-of", "json", file)
	if err != nil {
		return 0, 0, err
	}
	var res struct {
		Streams []struct {
			Type     string `json:"codec_type"`
			Duration string `json:"duration"`
		} `json:"streams"`
	}
	if err := jsonUnmarshal(out, &res); err != nil {
		return 0, 0, err
	}
	for _, s := range res.Streams {
		d, _ := strconv.ParseFloat(s.Duration, 64)
		switch s.Type {
		case "video":
			video = d
		case "audio":
			audio = d
		}
	}
	return video, audio, nil
}

// avOffsetFixThreshold 音/视频流起始差超过该值即判定源片音画错位,分段转码时纠偏。
// 正常文件的 AAC 起始偏移约 0.02~0.05s,阈值取 0.08s 容忍。
const avOffsetFixThreshold = 0.08

// avOffsetFix 返回源片音频相对视频的起始偏移(正=音频偏晚)及是否纠偏。
// 源片内部音画错位会被单输入转码原样带进母带(实测 ep 音频 +1.5s → 母带该集区间
// 音频晚 1.5s),而 ValidateMaster 的总时长差口径对"时长相等但内容错位"失明,
// 必须在分段转码时逐集纠偏。
func avOffsetFix(vStart, aStart float64, hasAudio bool) (float64, bool) {
	if !hasAudio {
		return 0, false
	}
	delta := aStart - vStart
	abs := delta
	if abs < 0 {
		abs = -abs
	}
	if abs < avOffsetFixThreshold {
		return 0, false
	}
	return delta, true
}

// segmentInputArgs 分段转码的输入段参数。fix 时音/视频各自 -ss 独立输入:
// 视频在 trim 处裁,音频在 trim+delta 处裁(同一内容点),消除源片音画起始偏移;
// 此时输入 0=视频、输入 1=音频,map 须用 1:a。
func segmentInputArgs(epPath string, trim, delta float64, fix bool) []string {
	if !fix {
		if trim > 0 {
			return []string{"-ss", strconv.FormatFloat(trim, 'f', 2, 64), "-i", ffpath(epPath)}
		}
		return []string{"-i", ffpath(epPath)}
	}
	aSeek := trim + delta
	if aSeek < 0 {
		aSeek = 0
	}
	return []string{
		"-ss", strconv.FormatFloat(trim, 'f', 2, 64), "-i", ffpath(epPath),
		"-ss", strconv.FormatFloat(aSeek, 'f', 2, 64), "-i", ffpath(epPath),
	}
}

// streamStarts 探测源片音/视频流起始时间与音轨存在性(纠偏依据)。
func streamStarts(ctx context.Context, r *ffmpeg.Runner, file string) (video, audio float64, hasAudio bool, err error) {
	out, err := execOutput(ctx, r.FFprobe,
		"-v", "error", "-show_entries", "stream=codec_type,start_time", "-of", "json", file)
	if err != nil {
		return 0, 0, false, err
	}
	var res struct {
		Streams []struct {
			Type  string `json:"codec_type"`
			Start string `json:"start_time"`
		} `json:"streams"`
	}
	if err := jsonUnmarshal(out, &res); err != nil {
		return 0, 0, false, err
	}
	for _, s := range res.Streams {
		d, _ := strconv.ParseFloat(s.Start, 64)
		switch s.Type {
		case "video":
			video = d
		case "audio":
			audio = d
			hasAudio = true
		}
	}
	return video, audio, hasAudio, nil
}
