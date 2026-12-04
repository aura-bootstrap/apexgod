package subtitleproc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/modelclient"
)

type CenterRewriter struct {
	Rewriter *modelclient.Rewriter

	mu       sync.Mutex
	evidence ModelEvidence
}

func (r *CenterRewriter) SubtitleResourceIdentity() string {
	if r == nil || r.Rewriter == nil {
		return ""
	}
	raw, _ := json.Marshal(struct {
		Binding   modelclient.ExecutionBindingRef   `json:"binding"`
		Component modelclient.ExecutionComponentRef `json:"component"`
	}{r.Rewriter.Binding, r.Rewriter.Component})
	digest := sha256.Sum256(raw)
	return "rewrite:" + hex.EncodeToString(digest[:])
}

func (r *CenterRewriter) Rewrite(ctx context.Context, cues []subtitlecue.Cue) ([]string, error) {
	if r == nil || r.Rewriter == nil {
		return nil, fmt.Errorf("模型中心台词改写器未配置")
	}
	input := make([]modelclient.SubtitleCue, len(cues))
	for i, cue := range cues {
		input[i] = modelclient.SubtitleCue{
			ID: cue.ID, StartSec: cue.Start, EndSec: cue.End,
			// The modelclient rewriter consumes SourceText as its request text.
			// Feed the cleaned current text here; the immutable original remains
			// on subtitlecue.Cue and in the structured report.
			SourceText: cue.FinalText, Text: cue.FinalText, Origin: modelclient.SubtitleCueOrigin(cue.Origin),
		}
	}
	rewriter := *r.Rewriter
	progress := rewriter.Progress
	rewriter.Progress = func(update modelclient.RuntimeProgress) error {
		pct := -1.0
		if update.Total > 0 {
			pct = float64(update.Completed) / float64(update.Total)
		}
		report := Progress{StageID: StageText, Stage: "rewrite", Pct: pct, EventsDone: update.Completed, EventsTotal: update.Total}
		if update.Stage == "cues" {
			report.Stage = "rewrite_cues"
			report.EventsDone, report.EventsTotal = 0, 0
			report.CuesDone, report.CuesTotal = update.Completed, update.Total
		}
		reportStageProgress(ctx, report, 0, 1)
		if progress != nil {
			return progress(update)
		}
		return nil
	}
	complete := rewriter.Complete
	rewriter.Complete = func(completion modelclient.RuntimeCompletion) error {
		r.mu.Lock()
		r.evidence = ModelEvidence{
			Operation: "rewrite", SessionID: completion.Snapshot.SessionID, JobID: completion.Snapshot.ID, Receipt: completion.Snapshot.BodySHA256,
			BindingRevision: completion.Snapshot.Binding.Revision, BindingSHA256: completion.Snapshot.Binding.SHA256,
			ComponentID: completion.Body.Component.ID, ComponentVersion: completion.Body.Component.Version,
			ComponentRevision: completion.Body.Component.ManifestSHA256, ComponentProtocol: completion.Body.Component.Protocol,
		}
		r.mu.Unlock()
		if complete != nil {
			return complete(completion)
		}
		return nil
	}
	output, err := rewriter.Rewrite(ctx, input)
	if err != nil {
		return nil, err
	}
	if len(output) != len(cues) {
		return nil, fmt.Errorf("模型中心改写条数不一致")
	}
	texts := make([]string, len(output))
	for i := range output {
		if output[i].ID != cues[i].ID {
			return nil, fmt.Errorf("模型中心改写顺序不一致")
		}
		texts[i] = output[i].Text
	}
	return texts, nil
}

func (r *CenterRewriter) Evidence() ModelEvidence {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence
}

type SegmentTranscriber interface {
	TranscribeSegment(context.Context, subtitlecue.SourceSegment) ([]modelclient.RuntimeTranscriptItem, error)
}

type CenterCues struct {
	Sidecar     modelclient.SidecarSubtitleSource
	Highlight   modelclient.HighlightTranscriptSubtitleSource
	Transcriber SegmentTranscriber
}

func (p *CenterCues) SubtitleResourceIdentity() string {
	if p == nil {
		return ""
	}
	return resourceIdentity(p.Transcriber)
}

func (p *CenterCues) Evidence() ModelEvidence {
	if p != nil {
		if provider, ok := p.Transcriber.(interface{ TranscriptionEvidence() ModelEvidence }); ok {
			return provider.TranscriptionEvidence()
		}
	}
	return ModelEvidence{}
}

func (p *CenterCues) Cues(ctx context.Context, sourcePath string, plan subtitlecue.CompositionPlan, composedPath string) ([]subtitlecue.Cue, error) {
	if p == nil {
		return nil, fmt.Errorf("字幕台词来源未配置")
	}
	if len(plan.Segments) == 0 {
		return nil, subtitlecue.ErrEmpty
	}

	paths := make([]string, 0, len(plan.Segments))
	seenPaths := make(map[string]struct{}, len(plan.Segments))
	segmentPaths := make([]string, len(plan.Segments))
	for i, segment := range plan.Segments {
		path := segment.SourcePath
		if path == "" {
			path = sourcePath
		}
		segmentPaths[i] = path
		if _, seen := seenPaths[path]; !seen {
			seenPaths[path] = struct{}{}
			paths = append(paths, path)
		}
	}

	// Resolve every existing source before starting any supplementary ASR. A bad
	// sidecar in a later SourcePath therefore cannot be hidden by earlier ASR.
	resolved := make(map[string][]modelclient.SubtitleCue, len(paths))
	needsASR := make(map[string]bool, len(paths))
	for _, path := range paths {
		if p.Sidecar == nil && p.Highlight == nil {
			needsASR[path] = true
			continue
		}
		cues, err := modelclient.RouteSubtitleCuesForPath(ctx, path, modelclient.SubtitleSources{Sidecar: p.Sidecar, Highlight: p.Highlight})
		if errors.Is(err, modelclient.ErrSubtitleSourceNotFound) {
			needsASR[path] = true
			continue
		}
		if err != nil {
			return nil, err
		}
		resolved[path] = cues
	}

	existing := make([]subtitlecue.Cue, 0)
	multipleSources := len(paths) > 1
	for sourceIndex, path := range paths {
		cues := resolved[path]
		if len(cues) == 0 {
			continue
		}
		adapted := append([]modelclient.SubtitleCue(nil), cues...)
		if multipleSources {
			for i := range adapted {
				adapted[i].ID = fmt.Sprintf("source-%06d-%s", sourceIndex+1, adapted[i].ID)
			}
		}
		existing = append(existing, fromCenterCues(adapted, path)...)
	}
	mapped := make([]subtitlecue.Cue, 0, len(existing))
	if len(existing) > 0 {
		var err error
		mapped, err = subtitlecue.MapPlan(existing, plan)
		if err != nil {
			return nil, err
		}
	}

	if len(needsASR) > 0 {
		if p.Transcriber == nil {
			return nil, fmt.Errorf("模型中心转写器未配置")
		}
		if composedPath == "" {
			return nil, fmt.Errorf("最终成片补转写缺少媒体路径")
		}
		segment := subtitlecue.SourceSegment{
			SourcePath: composedPath, SourceStart: 0, SourceEnd: plan.Duration,
			OutputStart: 0, OutputEnd: plan.Duration, Speed: 1,
		}
		items, err := p.Transcriber.TranscribeSegment(ctx, segment)
		if err != nil {
			return nil, fmt.Errorf("最终成片模型中心转写失败: %w", err)
		}
		cues, err := modelclient.SubtitleCuesFromTranscript(items, plan.Duration)
		if err != nil {
			return nil, fmt.Errorf("最终成片模型中心转写结果无效: %w", err)
		}
		asr := fromCenterCues(cues, composedPath)
		if len(needsASR) < len(paths) {
			missing := make([]subtitlecue.SourceSegment, 0, len(plan.Segments))
			for i, planned := range plan.Segments {
				if !needsASR[segmentPaths[i]] {
					continue
				}
				missing = append(missing, subtitlecue.SourceSegment{
					SourcePath: composedPath, SourceStart: planned.OutputStart, SourceEnd: planned.OutputEnd,
					OutputStart: planned.OutputStart, OutputEnd: planned.OutputEnd,
					Speed: 1, TransitionIn: planned.TransitionIn,
				})
			}
			asr, err = subtitlecue.Map(asr, missing, plan.Duration)
			if err != nil {
				return nil, fmt.Errorf("合并成片补转写时间轴失败: %w", err)
			}
		}
		mapped = append(mapped, asr...)
	}
	if len(mapped) == 0 {
		return nil, subtitlecue.ErrEmpty
	}
	sort.SliceStable(mapped, func(i, j int) bool {
		if mapped[i].Start != mapped[j].Start {
			return mapped[i].Start < mapped[j].Start
		}
		return mapped[i].ID < mapped[j].ID
	})
	if err := subtitlecue.Validate(mapped, plan.Duration); err != nil {
		return nil, fmt.Errorf("字幕来源合并后的最终时间轴无效: %w", err)
	}
	return mapped, nil
}

func fromCenterCues(cues []modelclient.SubtitleCue, sourcePath string) []subtitlecue.Cue {
	result := make([]subtitlecue.Cue, len(cues))
	for i, cue := range cues {
		result[i] = subtitlecue.Cue{
			ID: cue.ID, SourceStart: cue.StartSec, SourceEnd: cue.EndSec, Start: cue.StartSec, End: cue.EndSec,
			SourceText: cue.SourceText, FinalText: cue.Text, Origin: subtitlecue.Origin(cue.Origin), SourcePath: sourcePath,
		}
	}
	return result
}
