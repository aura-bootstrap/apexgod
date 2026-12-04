package compose

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitlefont"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

type subtitleSources struct {
	processor  *subtitleproc.Processor
	sourceCues []subtitlecue.Cue
	prepared   *subtitleproc.Prepared
}

func (s *subtitleSources) prepare(ctx context.Context, r *ffmpeg.Runner, p *dedup.Params, seq int, cfg *config.Config, masterPath, workDir string, finish *finishPlan, layers TextLayers) (*dedup.Params, string, error) {
	processorConfig := cfg.Subtitle.ProcessorConfig()
	if processorConfig.Mode == subtitleproc.ModeOff || processorConfig.Mode == "" {
		s.prepared = &subtitleproc.Prepared{Request: subtitleproc.Request{Config: processorConfig}}
		return p, masterPath, nil
	}
	plan, err := subtitleCompositionPlan(p, seq, masterPath)
	if err != nil {
		return nil, "", err
	}
	if finish != nil && finish.intro != nil {
		for i := range plan.Segments {
			plan.Segments[i].OutputStart += finish.intro.duration
			plan.Segments[i].OutputEnd += finish.intro.duration
		}
		plan.Duration += finish.intro.duration
	}
	if finish != nil && finish.outro != nil {
		plan.Duration += finish.outro.duration
	}
	width, height, _, err := r.ProbeVideoStream(ctx, masterPath)
	if err != nil {
		return nil, "", fmt.Errorf("字幕画面尺寸探测失败: %w", err)
	}
	bottom := p.BarBottomHeight
	for _, layer := range []TextLayer{layers.BottomScroll, layers.BottomTitle} {
		if layer.Height > bottom {
			bottom = layer.Height
		}
	}
	var reserved []subtitlefont.ReservedArea
	if bottom > 0 {
		top := height - bottom - cfg.Subtitle.Style.BottomMargin
		if top < 0 {
			top = 0
		}
		reserved = append(reserved, subtitlefont.ReservedArea{Top: top, Bottom: height})
	}
	s.prepared, err = s.processor.Prepare(ctx, subtitleproc.Request{
		VersionID: plan.VersionID, Plan: plan, Config: processorConfig, SourceCues: s.sourceCues,
		Width: width, Height: height, WorkDir: workDir, Reserved: reserved,
	})
	if err != nil {
		return nil, "", err
	}
	updated, path := s.apply(p, masterPath)
	return updated, path, nil
}

func finishSubtitleVersion(ctx context.Context, processor *subtitleproc.Processor, prepared *subtitleproc.Prepared, composedPath, finalOutPath string) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		target, err := uniqueSubtitleTarget(finalOutPath, prepared.Request.Config)
		if err != nil {
			return "", err
		}
		result, err := processor.Finish(ctx, prepared, composedPath, target)
		if err == nil {
			return result.VideoPath, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("字幕输出文件发布冲突: %s", finalOutPath)
}

func uniqueSubtitleTarget(target string, cfg subtitleproc.Config) (string, error) {
	ext := filepath.Ext(target)
	base := strings.TrimSuffix(target, ext)
	for attempt := 1; attempt <= 1000; attempt++ {
		candidate := target
		if attempt > 1 {
			candidate = fmt.Sprintf("%s-%d%s", base, attempt, ext)
		}
		candidateBase := strings.TrimSuffix(candidate, ext)
		paths := []string{candidate, candidateBase + ".subtitle-report.json"}
		if cfg.Mode == subtitleproc.ModeRemaster {
			if cfg.Output.WriteSRT {
				paths = append(paths, candidateBase+".srt")
			}
			if cfg.Output.WriteASS {
				paths = append(paths, candidateBase+".ass")
			}
		}
		available := true
		for _, path := range paths {
			if _, err := os.Lstat(path); err == nil {
				available = false
				break
			} else if !os.IsNotExist(err) {
				return "", err
			}
		}
		if available {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("字幕输出文件名已用尽: %s", target)
}

func (s *subtitleSources) apply(p *dedup.Params, masterPath string) (*dedup.Params, string) {
	if s == nil || s.prepared == nil || len(s.prepared.Sources) == 0 {
		return p, masterPath
	}
	clone := *p
	if len(p.Segments) == 0 {
		media := s.prepared.Sources[0]
		clone.HeadCut = 0
		clone.FullDuration = media.SourceEnd - media.SourceStart
		if p.FullDuration <= 0 {
			clone.TargetDuration = int(clone.FullDuration + 0.5)
		}
		return &clone, media.Path
	}
	clone.Segments = append([]dedup.Segment(nil), p.Segments...)
	for i := range clone.Segments {
		media := s.prepared.Sources[i]
		clone.Segments[i].Path = media.Path
		clone.Segments[i].InputDur = media.SourceEnd - media.SourceStart
	}
	return &clone, masterPath
}
