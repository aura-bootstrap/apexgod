// Package subtitlecore exposes traditional, cancellable hard-subtitle removal.
// It has no Python, model-center, OCR, or generative-video dependency.
package subtitlecore

import (
	"context"

	"fengshen-slicer/engine/internal/shared/subtitlecore/pipeline"
)

const AlgorithmVersion = pipeline.AlgorithmVersion

type RemoveRequest = pipeline.RemoveRequest
type RemoveOptions = pipeline.RemoveOptions
type RemoveReport = pipeline.RemoveReport
type Risk = pipeline.Risk
type EventCoverage = pipeline.EventCoverage
type Progress = pipeline.Progress
type ProgressFunc = pipeline.ProgressFunc

func DefaultOptions() RemoveOptions { return pipeline.DefaultOptions() }

func Remove(ctx context.Context, req RemoveRequest, opts RemoveOptions, progress ProgressFunc) (RemoveReport, error) {
	return pipeline.Remove(ctx, req, opts, progress)
}

func Verify(ctx context.Context, input string, opts RemoveOptions) ([]Risk, error) {
	return pipeline.Verify(ctx, input, opts)
}
