package engine

import (
	"context"
	"fmt"
	"path/filepath"

	"fengshen-slicer/engine/highlight/catalog"
)

// StreamOutputAdapter adapts a SourceSubmitter (DynamicSourceQueue) to the
// plan.StreamOutputQueue interface. Each catalog.Selected is converted to a
// SourceVersion using the task work directory as the base for raw clip paths.
type StreamOutputAdapter struct {
	queue     SourceSubmitter
	workDir   string
	subtitles SubtitleOptions
}

func NewStreamOutputAdapter(queue SourceSubmitter, workDir string) *StreamOutputAdapter {
	return NewStreamOutputAdapterWithSubtitles(queue, workDir, SubtitleOptions{})
}

func NewStreamOutputAdapterWithSubtitles(queue SourceSubmitter, workDir string, subtitles SubtitleOptions) *StreamOutputAdapter {
	return &StreamOutputAdapter{queue: queue, workDir: workDir, subtitles: subtitles}
}

func (a *StreamOutputAdapter) Submit(ctx context.Context, selected catalog.Selected) error {
	return a.queue.Submit(ctx, a.subtitles.AttachSource(SourceVersion{
		Seq: selected.Seq, HighlightID: selected.HighlightID,
		Path:       filepath.Join(a.workDir, filepath.FromSlash(selected.RawRelativePath)),
		Duration:   selected.EndSec - selected.StartSec,
		SourcePath: selected.SourcePath, SourceStart: selected.StartSec, SourceEnd: selected.EndSec,
		SourceCut: selected.SourceCut, SourceIdentity: fmt.Sprintf("%d:%d", selected.SourceSize, selected.SourceMTimeNS),
		CandidateFallback: selected.CandidateFallback,
	}))
}

func (a *StreamOutputAdapter) CloseAndWait(ctx context.Context) error {
	return a.queue.CloseAndWait(ctx)
}
