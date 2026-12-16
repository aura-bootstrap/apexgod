package subtitleproc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"fengshen-slicer/engine/internal/shared/subtitlecore/media"
	"fengshen-slicer/engine/modelclient"
)

// CenterVideoCleaner is implemented by the replaceable app-level center. The
// input is already a controlled local MP4 clip, never an arbitrary remote path.
type CenterVideoCleaner interface {
	RemoveVideo(context.Context, string, string, string, string, float64, func(float64) error) error
}

// RoutingCleaner preserves the legacy core only for an empty InpaintMode. Every
// configured model mode is fail-closed and must use the model center.
type RoutingCleaner struct {
	Core    Cleaner
	Center  CenterVideoCleaner
	FFmpeg  string
	FFprobe string

	runFFmpeg func(context.Context, ...string) error
	probe     func(context.Context, string) (*media.MediaInfo, error)
}

func (c *RoutingCleaner) AlgorithmVersion() string { return modelclient.SubtitleRemoveProtocol }
func (c *RoutingCleaner) SubtitleResourceIdentity() string {
	if c == nil {
		return ""
	}
	return resourceIdentity(c.Center)
}

func (c *RoutingCleaner) Remove(ctx context.Context, req CleanRequest, opts CleanOptions, progress func(float64)) (CleanReport, error) {
	return c.remove(ctx, req, opts, func(update Progress) {
		if progress != nil {
			progress(update.Pct)
		}
	})
}

func (c *RoutingCleaner) RemoveStructured(ctx context.Context, req CleanRequest, opts CleanOptions, progress func(Progress)) (CleanReport, error) {
	return c.remove(ctx, req, opts, progress)
}

func (c *RoutingCleaner) remove(ctx context.Context, req CleanRequest, opts CleanOptions, progress func(Progress)) (report CleanReport, returnErr error) {
	if opts.InpaintMode == "" {
		if c == nil || c.Core == nil {
			return CleanReport{}, errors.New("旧字幕清理器未配置")
		}
		if structured, ok := c.Core.(interface {
			RemoveStructured(context.Context, CleanRequest, CleanOptions, func(Progress)) (CleanReport, error)
		}); ok {
			return structured.RemoveStructured(ctx, req, opts, progress)
		}
		return c.Core.Remove(ctx, req, opts, func(value float64) {
			if progress != nil {
				progress(Progress{StageID: StageRepair, Pct: value})
			}
		})
	}
	switch opts.InpaintMode {
	case "sttn-auto", "sttn-det", "lama", "propainter", "opencv":
	default:
		return CleanReport{}, fmt.Errorf("未知字幕修复模式 %q", opts.InpaintMode)
	}
	if c == nil || c.Center == nil {
		return CleanReport{}, errors.New("subtitle_remove_failed: 模型中心字幕清理器未配置")
	}
	if opts.OCRModel != "PP_OCRv5_MOBILE" && opts.OCRModel != "PP_OCRv5_SERVER" {
		return CleanReport{}, errors.New("subtitle_remove_failed: OCR 模型配置无效")
	}
	if !finitePositiveRange(req.SourceStart, req.SourceEnd) || req.Input == "" || req.Output == "" || req.WorkDir == "" {
		return CleanReport{}, errors.New("subtitle_remove_failed: 字幕清理区间或路径无效")
	}
	if err := ctx.Err(); err != nil {
		return CleanReport{}, err
	}
	if err := os.MkdirAll(req.WorkDir, 0o700); err != nil {
		return CleanReport{}, err
	}
	if err := os.MkdirAll(filepath.Dir(req.Output), 0o700); err != nil {
		return CleanReport{}, err
	}
	work, err := os.MkdirTemp(req.WorkDir, "center-remove-*")
	if err != nil {
		return CleanReport{}, err
	}
	defer os.RemoveAll(work)
	defer func() {
		if returnErr != nil {
			_ = os.Remove(req.Output)
		}
	}()
	ctx = media.WithBinaries(ctx, media.Binaries{FFmpeg: c.FFmpeg, FFprobe: c.FFprobe})
	run := c.runFFmpeg
	if run == nil {
		run = media.Run
	}
	probe := c.probe
	if probe == nil {
		probe = media.Probe
	}
	prepared := filepath.Join(work, "input.mp4")
	emit := func(update Progress) {
		if progress != nil {
			progress(update)
		}
	}
	emit(Progress{StageID: StageDetect, Stage: "prepare", Pct: 0, StagePct: 0})
	crf := opts.CRF
	if crf <= 0 {
		crf = 18
	}
	prepareInput := func(end float64) error {
		args := media.InputArgs(req.Input, media.Range{Start: req.SourceStart, End: end})
		args = append(args,
			"-map", "0:v:0", "-map", "0:a?", "-sn", "-dn",
			"-c:v", "libx264", "-preset", "veryfast", "-crf", strconv.Itoa(crf), "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-movflags", "+faststart", "-y", prepared,
		)
		return run(ctx, args...)
	}
	if err = prepareInput(req.SourceEnd); err != nil {
		return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 准备中心输入失败: %w", err)
	}
	expected := req.SourceEnd - req.SourceStart
	if _, err = probe(ctx, prepared); err != nil {
		prepareErr := err
		source, sourceErr := probe(ctx, req.Input)
		if sourceErr != nil || source.FPS <= 0 || expected > 1/source.FPS || req.SourceStart >= source.Duration {
			return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 中心输入无效（源区间 %.6f-%.6f）: %w", req.SourceStart, req.SourceEnd, prepareErr)
		}
		if retryErr := prepareInput(req.SourceEnd + 1/source.FPS); retryErr != nil {
			return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 准备中心微段输入失败: %w", retryErr)
		}
		if _, retryErr := probe(ctx, prepared); retryErr != nil {
			return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 中心微段输入无效（源区间 %.6f-%.6f）: %w", req.SourceStart, req.SourceEnd, retryErr)
		}
	}
	emit(Progress{StageID: StageDetect, Stage: "prepare", Pct: 1, StagePct: 1})
	emit(Progress{StageID: StageRepair, Stage: "vsr-runner", Pct: 0, StagePct: 0})
	if err = c.Center.RemoveVideo(ctx, prepared, req.Output, opts.InpaintMode, opts.OCRModel, opts.BandStart, func(value float64) error {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("center_result_invalid")
		}
		if value < 0 {
			value = 0
		} else if value > 1 {
			value = 1
		}
		emit(Progress{StageID: StageRepair, Stage: "vsr-runner", Pct: value, StagePct: value})
		return nil
	}); err != nil {
		return CleanReport{}, err
	}
	info, statErr := os.Lstat(req.Output)
	if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return CleanReport{}, errors.New("subtitle_remove_failed: 中心结果文件无效")
	}
	probed, err := probe(ctx, req.Output)
	if err != nil {
		return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 中心结果探测失败: %w", err)
	}
	if math.IsNaN(probed.Duration) || math.IsInf(probed.Duration, 0) || math.Abs(probed.Duration-expected) > .25 {
		return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 中心结果时长 %.3f 与目标 %.3f 不符", probed.Duration, expected)
	}
	if err = run(ctx, "-hide_banner", "-nostdin", "-loglevel", "error", "-i", req.Output, "-f", "null", "-"); err != nil {
		return CleanReport{}, fmt.Errorf("subtitle_remove_failed: 中心结果不可完整解码: %w", err)
	}
	emit(Progress{StageID: StageRepair, Stage: "vsr-runner", Pct: 1, StagePct: 1})
	return CleanReport{Engine: "model-center/vsr-runner", AlgorithmVersion: modelclient.SubtitleRemoveProtocol, OutputDuration: probed.Duration}, nil
}

func finitePositiveRange(start, end float64) bool {
	return !math.IsNaN(start) && !math.IsInf(start, 0) && !math.IsNaN(end) && !math.IsInf(end, 0) && start >= 0 && end > start && end <= 86400
}
