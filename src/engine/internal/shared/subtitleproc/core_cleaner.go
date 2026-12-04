package subtitleproc

import (
	"context"
	"math"
	"os"

	"fengshen-slicer/engine/internal/shared/subtitlecore"
	"fengshen-slicer/engine/internal/shared/subtitlecore/media"
)

type CoreCleaner struct {
	FFmpeg  string
	FFprobe string
}

func (c CoreCleaner) AlgorithmVersion() string { return subtitlecore.AlgorithmVersion }

func (c CoreCleaner) Remove(ctx context.Context, req CleanRequest, opts CleanOptions, progress func(float64)) (CleanReport, error) {
	return c.remove(ctx, req, opts, func(update Progress) {
		if progress != nil {
			progress(update.Pct)
		}
	})
}

// RemoveStructured preserves frame/event counters and stage identity instead
// of flattening the core's structured progress into one percentage.
func (c CoreCleaner) RemoveStructured(ctx context.Context, req CleanRequest, opts CleanOptions, progress func(Progress)) (CleanReport, error) {
	return c.remove(ctx, req, opts, progress)
}

func (c CoreCleaner) remove(ctx context.Context, req CleanRequest, opts CleanOptions, progress func(Progress)) (CleanReport, error) {
	// subtitlecore writes this diagnostic beside its temporary output. The
	// processor report is the public evidence; never leak random low-level
	// reports into the persistent media cache on success or cancellation.
	defer os.Remove(req.Output + ".subtitle-report.json")
	ctx = media.WithBinaries(ctx, media.Binaries{FFmpeg: c.FFmpeg, FFprobe: c.FFprobe})
	contextSeconds := math.Max(req.SourceStart-req.ContextStart, req.ContextEnd-req.SourceEnd)
	report, err := subtitlecore.Remove(ctx, subtitlecore.RemoveRequest{
		Input: req.Input, Output: req.Output, SourceStart: req.SourceStart, SourceEnd: req.SourceEnd, WorkDir: req.WorkDir,
	}, subtitlecore.RemoveOptions{
		BandStart: opts.BandStart, SceneThreshold: opts.SceneThreshold, CloseGap: opts.CloseGap,
		EdgePad: opts.EdgePad, Motion: opts.Motion, Alpha: opts.Alpha, Grain: opts.Grain,
		CRF: opts.CRF, Verify: opts.Verify, ContextSeconds: contextSeconds,
	}, func(update subtitlecore.Progress) {
		if progress != nil {
			stageID := StageRepair
			if update.Stage == "detect" {
				stageID = StageDetect
			}
			progress(Progress{StageID: stageID, Stage: update.Stage, StagePct: update.Percent / 100,
				Pct: update.Percent / 100, FramesDone: update.FramesDone, FramesTotal: update.FramesTotal,
				EventsDone: update.EventsDone, EventsTotal: update.EventsTotal})
		}
	})
	if err != nil {
		return CleanReport{}, err
	}
	risks := make([]string, len(report.ResidualRisk))
	for i, risk := range report.ResidualRisk {
		risks[i] = risk.Code
	}
	return CleanReport{
		Frames: report.Detection.Frames, TextFrames: report.Detection.TextFrames,
		ResidueFrames: report.Detection.ResidueFrames, ResidueBoxes: report.Detection.ResidueBoxes,
		Events: report.Events, RepairedFrames: report.RepairedFrames, MeanCoverage: report.MeanCoverage,
		ResidualRisk: risks, AlgorithmVersion: report.AlgorithmVersion, Engine: report.Engine,
		OutputDuration: report.OutputDuration,
	}, nil
}
