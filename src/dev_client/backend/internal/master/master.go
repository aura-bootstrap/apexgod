package master

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/scan"
)

func ffpath(p string) string { return strings.ReplaceAll(p, `\`, `/`) }

// Build 构建母带：分段（裁重叠、统一重编码）→ concat 重编码合成。
// 分段/母带已存在且有效则复用。返回母带路径。
// onPct 上报整体进度 0~1（分段数 + concat 共 len(plan)+1 步），可为 nil。
func Build(ctx context.Context, r *ffmpeg.Runner, plan []scan.Episode, overlaps map[string]float64, enc config.EncodeCfg, spec config.SpecCfg, workDir string, onLog func(msg string), onPct func(pct float64)) (string, error) {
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
		return "", fmt.Errorf("读取首集视频参数失败: %v", err)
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
		build := func(codec, preset string) []string {
			args := []string{"-y"}
			if trim > 0 {
				args = append(args, "-ss", strconv.FormatFloat(trim, 'f', 2, 64))
			}
			args = append(args,
				"-i", ffpath(ep.Path),
				"-vf", fmt.Sprintf("scale=%d:%d:flags=bicubic,fps=%s", w, h, fps))
			args = append(args, ffmpeg.VideoEncoderArgs(codec, preset)...)
			return append(args,
				"-b:v", spec.Bitrate, "-maxrate:v", spec.Maxrate, "-bufsize:v", spec.Bufsize,
				"-pix_fmt", ffmpeg.VideoPixelFormat(codec), "-c:a", "aac", "-b:a", spec.AudioBitrate,
				"-ar", strconv.Itoa(spec.AudioSampleRate), "-ac", "2",
				"-map", "0:v:0", "-map", "0:a:0?", ffpath(seg))
		}
		// 硬编失败自动回退软编(RunEncode 内清理半成品 seg,防下轮断点复用残片);
		// 子任务统一重试:三次尝试,第 2/3 次最低并发
		if err := ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
			return r.RunEncode(actx, enc.Codec, enc.Preset, build, segDur, 0, report,
				filepath.Join(segDir, fmt.Sprintf("seg_%03d.log", ep.Num)), seg, onLog)
		}, func(n int, e error) {
			if onLog != nil {
				onLog(fmt.Sprintf("分段 第%d集 第 %d 次失败,以最低并发重试: %v", ep.Num, n, e))
			}
		}); err != nil {
			return "", fmt.Errorf("分段 第%d集 失败: %v", ep.Num, err)
		}
		done++
		report(0)
		if onLog != nil {
			onLog(fmt.Sprintf("分段 第%d集 完成 (裁头%.1fs) 第%d/%d集", ep.Num, trim, i+1, len(plan)))
		}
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
	build := func(codec, preset string) []string {
		args := []string{"-y", "-f", "concat", "-safe", "0", "-i", ffpath(listPath)}
		args = append(args, ffmpeg.VideoEncoderArgs(codec, preset)...)
		return append(args,
			"-b:v", spec.Bitrate, "-maxrate:v", spec.Maxrate, "-bufsize:v", spec.Bufsize,
			"-pix_fmt", ffmpeg.VideoPixelFormat(codec), "-c:a", "aac", "-b:a", spec.AudioBitrate,
			"-ar", strconv.Itoa(spec.AudioSampleRate), "-ac", "2", ffpath(masterPath))
	}
	// 硬编失败自动回退软编(半成品 master 一并清理,防复用);子任务统一重试:三次,第 2/3 次最低并发
	if err := ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
		return r.RunEncode(actx, enc.Codec, enc.Preset, build, totalDur, 0, report,
			filepath.Join(segDir, "concat.log"), masterPath, onLog)
	}, func(n int, e error) {
		if onLog != nil {
			onLog(fmt.Sprintf("母带拼接 第 %d 次失败,以最低并发重试: %v", n, e))
		}
	}); err != nil {
		return "", fmt.Errorf("母带拼接失败: %v", err)
	}
	done++
	report(0)
	if onLog != nil {
		onLog("母带拼接完成，校验中")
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
