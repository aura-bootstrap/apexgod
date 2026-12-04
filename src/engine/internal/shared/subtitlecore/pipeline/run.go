package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fengshen-slicer/engine/internal/shared/subtitlecore/detect"
	"fengshen-slicer/engine/internal/shared/subtitlecore/events"
	"fengshen-slicer/engine/internal/shared/subtitlecore/imgx"
	"fengshen-slicer/engine/internal/shared/subtitlecore/media"
	"fengshen-slicer/engine/internal/shared/subtitlecore/repair"
)

const AlgorithmVersion = "traditional-subtitlecore-v1"

// Progress is emitted from real completed work. Event progress is derived from
// completed repair frames, never from a timer.
type Progress struct {
	Stage       string  `json:"stage"`
	FramesDone  int     `json:"frames_done"`
	FramesTotal int     `json:"frames_total"`
	EventsDone  int     `json:"events_done"`
	EventsTotal int     `json:"events_total"`
	Percent     float64 `json:"percent"`
}

type ProgressFunc func(Progress)

type RemoveRequest struct {
	Input       string  `json:"input"`
	Output      string  `json:"output"`
	SourceStart float64 `json:"source_start"`
	SourceEnd   float64 `json:"source_end"`
	WorkDir     string  `json:"work_dir,omitempty"`
}

type RemoveOptions struct {
	BandStart      float64 `json:"band_start"`
	SceneThreshold float64 `json:"scene_threshold"`
	CloseGap       int     `json:"close_gap"`
	EdgePad        int     `json:"edge_pad"`
	Motion         bool    `json:"motion"`
	Alpha          bool    `json:"alpha"`
	Grain          bool    `json:"grain"`
	CRF            int     `json:"crf"`
	Verify         bool    `json:"verify"`
	Engine         string  `json:"engine,omitempty"`
	Workers        int     `json:"workers,omitempty"`
	Neighbors      int     `json:"neighbors,omitempty"`
	ContextSeconds float64 `json:"context_seconds,omitempty"`
	Preset         string  `json:"preset,omitempty"`
	CrossShot      bool    `json:"cross_shot,omitempty"`
	RiskCoverage   float64 `json:"risk_coverage,omitempty"`
}

func DefaultOptions() RemoveOptions {
	return RemoveOptions{BandStart: 0.58, SceneThreshold: 0.35, CloseGap: 24,
		EdgePad: 2, Motion: true, Alpha: true, Grain: true, CRF: 18,
		Verify: true, Engine: "temporal", Neighbors: 6, ContextSeconds: 3,
		Preset: "medium", RiskCoverage: 0.65}
}

func normalizeOptions(o RemoveOptions) (RemoveOptions, error) {
	d := DefaultOptions()
	if o.BandStart == 0 {
		o.BandStart = d.BandStart
	}
	if o.SceneThreshold == 0 {
		o.SceneThreshold = d.SceneThreshold
	}
	if o.CloseGap == 0 {
		o.CloseGap = d.CloseGap
	}
	if o.EdgePad == 0 {
		o.EdgePad = d.EdgePad
	}
	if o.CRF == 0 {
		o.CRF = d.CRF
	}
	if o.Engine == "" {
		o.Engine = d.Engine
	}
	if o.Neighbors == 0 {
		o.Neighbors = d.Neighbors
	}
	if o.ContextSeconds == 0 {
		o.ContextSeconds = d.ContextSeconds
	}
	if o.Preset == "" {
		o.Preset = d.Preset
	}
	if o.RiskCoverage == 0 {
		o.RiskCoverage = d.RiskCoverage
	}
	if o.BandStart < 0.5 || o.BandStart >= 1 || math.IsNaN(o.BandStart) {
		return o, fmt.Errorf("options: band_start must be in [0.50,1)")
	}
	if o.SceneThreshold < 0 || o.SceneThreshold > 1 || math.IsNaN(o.SceneThreshold) {
		return o, fmt.Errorf("options: scene_threshold must be in [0,1]")
	}
	if o.CloseGap < 0 || o.CloseGap > 300 || o.EdgePad < 0 || o.EdgePad > 120 {
		return o, fmt.Errorf("options: invalid close_gap or edge_pad")
	}
	if o.CRF < 0 || o.CRF > 51 || o.Neighbors < 1 || o.Neighbors > 31 {
		return o, fmt.Errorf("options: invalid crf or neighbors")
	}
	if o.Workers < 0 || o.Workers > 64 || o.ContextSeconds < 0 || o.ContextSeconds > 60 {
		return o, fmt.Errorf("options: invalid workers or context duration")
	}
	if o.RiskCoverage < 0 || o.RiskCoverage > 1 {
		return o, fmt.Errorf("options: risk_coverage must be in [0,1]")
	}
	switch strings.ToLower(o.Engine) {
	case "temporal", "delogo":
		o.Engine = strings.ToLower(o.Engine)
	default:
		return o, fmt.Errorf("options: unsupported engine %q; only temporal and delogo are available", o.Engine)
	}
	return o, nil
}

type ResidueBox struct {
	Frame int       `json:"frame"`
	Time  float64   `json:"time"`
	Box   imgx.Rect `json:"box"`
}

type Risk struct {
	Code        string     `json:"code"`
	Severity    string     `json:"severity"`
	Message     string     `json:"message"`
	Event       int        `json:"event,omitempty"`
	Start       float64    `json:"start,omitempty"`
	End         float64    `json:"end,omitempty"`
	Frame       int        `json:"frame,omitempty"`
	Box         *imgx.Rect `json:"box,omitempty"`
	Coverage    float64    `json:"coverage,omitempty"`
	Occurrences int        `json:"occurrences,omitempty"`
}

type EventCoverage struct {
	Event    int     `json:"event"`
	StartF   int     `json:"start_frame"`
	EndF     int     `json:"end_frame"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Masked   int     `json:"masked_pixels"`
	Real     int     `json:"real_pixels"`
	Coverage float64 `json:"coverage"`
}

type RemoveReport struct {
	Events           int             `json:"events"`
	RepairedFrames   int             `json:"repaired_frames"`
	MeanCoverage     float64         `json:"mean_coverage"`
	ResidualRisk     []Risk          `json:"residual_risk"`
	InputSHA256      string          `json:"input_sha256"`
	AlgorithmVersion string          `json:"algorithm_version"`
	Output           string          `json:"output,omitempty"`
	SourceStart      float64         `json:"source_start"`
	SourceEnd        float64         `json:"source_end"`
	Engine           string          `json:"engine"`
	Detection        Detection       `json:"detection"`
	Residual         *Detection      `json:"residual,omitempty"`
	Coverage         []EventCoverage `json:"coverage,omitempty"`
	SoftSubsRemoved  int             `json:"soft_subtitle_streams_removed"`
	OutputDuration   float64         `json:"output_duration,omitempty"`
	ReportPath       string          `json:"report_path,omitempty"`
}

type staging struct {
	dir string
}

func newStaging(output string) (*staging, error) {
	parent := filepath.Dir(output)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	d, err := os.MkdirTemp(parent, "."+filepath.Base(output)+".subtitle-*")
	if err != nil {
		return nil, err
	}
	return &staging{dir: d}, nil
}

func (s *staging) path(name string) string { return filepath.Join(s.dir, name) }
func (s *staging) cleanup()                { _ = os.RemoveAll(s.dir) }

func replaceFile(src, dst string) (err error) {
	if _, statErr := os.Stat(dst); errors.Is(statErr, os.ErrNotExist) {
		return os.Rename(src, dst)
	}
	backup := dst + fmt.Sprintf(".subtitle-backup-%d", time.Now().UnixNano())
	if err = os.Rename(dst, backup); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(dst)
			_ = os.Rename(backup, dst)
		} else {
			_ = os.Remove(backup)
		}
	}()
	err = os.Rename(src, dst)
	return err
}

func expandedRange(req RemoveRequest, info *media.MediaInfo, o RemoveOptions) media.Range {
	pad := o.ContextSeconds
	if pad <= 0 {
		pad = math.Max(2, float64(o.Neighbors+1)/info.FPS)
	}
	return media.Range{Start: math.Max(0, req.SourceStart-pad), End: math.Min(info.Duration, req.SourceEnd+pad)}
}

func emit(fn ProgressFunc, stage string, done, total int, evs []events.Event, fps float64) {
	if fn == nil {
		return
	}
	eventsDone := 0
	for _, ev := range evs {
		if done >= ev.EndF+1 {
			eventsDone++
		}
	}
	pct := 0.0
	if total > 0 {
		pct = math.Min(100, float64(done)*100/float64(total))
	}
	fn(Progress{Stage: stage, FramesDone: done, FramesTotal: total,
		EventsDone: eventsDone, EventsTotal: len(evs), Percent: pct})
}

func encodeCopy(ctx context.Context, input, output string, clip media.Range, info *media.MediaInfo, o RemoveOptions) error {
	codec, pixFmt, hdr := info.EncodeProfile()
	args := media.InputArgs(input, clip)
	args = append(args, "-y", "-map", "0:v:0", "-map", "0:a?", "-sn",
		"-vf", "format="+pixFmt)
	args = append(args, info.ColorEncodeArgs()...)
	args = append(args, hdr...)
	args = append(args, "-c:v", codec, "-crf", fmt.Sprint(o.CRF), "-preset", o.Preset,
		"-pix_fmt", pixFmt, "-c:a", "copy", "-movflags", "+faststart", output)
	return media.Run(ctx, args...)
}

func coverage(plan *Plan, stats []repair.FrameStat) ([]EventCoverage, float64, int) {
	out := make([]EventCoverage, 0, len(plan.Events))
	maskedAll, realAll, repaired := 0, 0, 0
	for i, ev := range plan.Events {
		c := EventCoverage{Event: i + 1, StartF: ev.StartF, EndF: ev.EndF, Start: ev.Start, End: ev.End}
		for f := max(0, ev.StartF); f <= ev.EndF && f < len(stats); f++ {
			c.Masked += stats[f].Masked
			c.Real += stats[f].Real
			if stats[f].Masked > 0 {
				repaired++
			}
		}
		if c.Masked > 0 {
			c.Coverage = float64(c.Real) / float64(c.Masked)
		}
		maskedAll += c.Masked
		realAll += c.Real
		out = append(out, c)
	}
	mean := 0.0
	if maskedAll > 0 {
		mean = float64(realAll) / float64(maskedAll)
	}
	return out, mean, repaired
}

func coverageRisks(covs []EventCoverage, threshold float64) []Risk {
	var risks []Risk
	for _, c := range covs {
		if c.Masked > 0 && c.Coverage < threshold {
			risks = append(risks, Risk{Code: "low_repair_coverage", Severity: "high",
				Message: "a large portion of this subtitle event required spatial diffusion",
				Event:   c.Event, Start: c.Start, End: c.End, Coverage: c.Coverage})
		}
	}
	return risks
}

func verifyAgainst(ctx context.Context, input string, clip media.Range, plan *Plan, workers int) (*Detection, []Risk, error) {
	frames, _, _, det, err := Measure(ctx, PlanOptions{Input: input, W: plan.DetectionWidth(), FPS: plan.FPS,
		Clip: clip, Band: plan.Band, Params: plan.Params, Workers: workers}, false)
	if err != nil {
		return nil, nil, err
	}
	counts := make(map[int]int)
	residueFrames := make(map[int]bool)
	first := make(map[int]ResidueBox)
	for i, f := range frames {
		for _, b := range f.Boxes {
			matched := false
			for j, ev := range plan.Events {
				if i < ev.StartF || i > ev.EndF || overlapRatio(b, ev.Box) < 0.15 {
					continue
				}
				counts[j]++
				residueFrames[i] = true
				if _, ok := first[j]; !ok {
					bb := b
					bb.Y += plan.Band.Y
					first[j] = ResidueBox{Frame: i, Time: float64(i) / plan.FPS, Box: bb}
				}
				matched = true
				break
			}
			if matched {
				det.ResidueBoxes++
			}
		}
	}
	det.ResidueFrames = len(residueFrames)
	risks := make([]Risk, 0, len(counts))
	keys := make([]int, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		ev := plan.Events[k]
		r := first[k]
		box := r.Box
		risks = append(risks, Risk{Code: "subtitle_residual", Severity: "high",
			Message: "output still contains text-like strokes overlapping the original subtitle event",
			Event:   k + 1, Start: ev.Start, End: ev.End, Frame: r.Frame, Box: &box, Occurrences: counts[k]})
	}
	return &det, risks, nil
}

// DetectionWidth is retained in Plan through Params' validation geometry. W is
// stored explicitly by BuildPlan callers that need verification.
func (p *Plan) DetectionWidth() int { return p.W }

func Remove(ctx context.Context, req RemoveRequest, opts RemoveOptions, progress ProgressFunc) (report RemoveReport, err error) {
	if err = ctx.Err(); err != nil {
		return report, err
	}
	o, err := normalizeOptions(opts)
	if err != nil {
		return report, err
	}
	if req.Input == "" || req.Output == "" {
		return report, errors.New("remove: input and output are required")
	}
	inAbs, _ := filepath.Abs(req.Input)
	outAbs, _ := filepath.Abs(req.Output)
	if strings.EqualFold(inAbs, outAbs) {
		return report, errors.New("remove: input and output must differ")
	}
	if req.SourceStart < 0 || req.SourceEnd < 0 || math.IsNaN(req.SourceStart) || math.IsNaN(req.SourceEnd) {
		return report, errors.New("remove: invalid source range")
	}
	info, err := media.Probe(ctx, req.Input)
	if err != nil {
		return report, err
	}
	if req.SourceEnd == 0 {
		req.SourceEnd = info.Duration
	}
	if req.SourceStart >= req.SourceEnd || req.SourceEnd > info.Duration+0.05 {
		return report, fmt.Errorf("remove: source range [%.3f,%.3f) outside duration %.3f", req.SourceStart, req.SourceEnd, info.Duration)
	}
	req.SourceEnd = math.Min(req.SourceEnd, info.Duration)
	report = RemoveReport{InputSHA256: "", AlgorithmVersion: AlgorithmVersion, Output: req.Output,
		SourceStart: req.SourceStart, SourceEnd: req.SourceEnd, Engine: o.Engine,
		SoftSubsRemoved: info.SubtitleStreams, ResidualRisk: []Risk{}}
	report.InputSHA256, err = media.SHA256(ctx, req.Input)
	if err != nil {
		return report, err
	}
	band, err := ComputeBand(info.H, o.BandStart)
	if err != nil {
		return report, err
	}
	clip := expandedRange(req, info, o)
	cuts, err := media.SceneCuts(ctx, req.Input, clip, o.SceneThreshold)
	if err != nil {
		return report, fmt.Errorf("scene detection: %w", err)
	}
	plan, err := BuildPlan(ctx, PlanOptions{Input: req.Input, W: info.W, FPS: info.FPS,
		Clip: clip, Band: band, Params: detect.DefaultParams(info.H), Cuts: cuts,
		MaxGap: max(2, o.CloseGap/2), CloseGap: o.CloseGap, EdgePad: o.EdgePad, Workers: o.Workers,
		Progress: func(done, total int) { emit(progress, "detect", done, total, nil, info.FPS) }})
	if err != nil {
		return report, err
	}
	plan.W = info.W
	report.Events, report.Detection = len(plan.Events), plan.Detection
	stage, err := newStaging(req.Output)
	if err != nil {
		return report, err
	}
	defer stage.cleanup()
	ext := filepath.Ext(req.Output)
	if ext == "" {
		ext = ".mp4"
	}
	repaired := stage.path("repaired" + ext)
	final := stage.path("output" + ext)
	codec, pixFmt, hdr := info.EncodeProfile()
	if len(plan.Events) == 0 {
		if err = encodeCopy(ctx, req.Input, repaired, clip, info, o); err != nil {
			return report, err
		}
	} else if o.Engine == "delogo" {
		full := make([]events.Event, len(plan.Events))
		for i, ev := range plan.Events {
			ev.Box.Y += band.Y
			full[i] = ev
		}
		err = repair.RunDelogo(ctx, repair.DelogoOptions{Input: req.Input, Output: repaired, Clip: clip,
			W: info.W, H: info.H, Events: full, Pad: o.EdgePad + 2, CRF: o.CRF, Preset: o.Preset,
			EncColor: info.ColorEncodeArgs(), EncCodec: codec, EncPixFmt: pixFmt, EncHDR: hdr})
	} else {
		stats := make([]repair.FrameStat, len(plan.Masks))
		err = repair.RunTemporal(ctx, repair.TemporalOptions{Input: req.Input, Output: repaired, Clip: clip,
			W: info.W, H: info.H, BandY: band.Y, BandH: band.H, FPS: info.FPS,
			Masks: plan.Masks, Cuts: cuts, CRF: o.CRF, Preset: o.Preset, Neighbors: o.Neighbors,
			RegionPad: plan.Params.MaskDilate * 2, Motion: o.Motion, Alpha: o.Alpha, Grain: o.Grain,
			CrossShot: o.CrossShot, CharH: plan.Params.CharH, Stats: stats,
			EncColor: info.ColorEncodeArgs(), EncCodec: codec, EncPixFmt: pixFmt, EncHDR: hdr,
			Progress: func(done, total int) { emit(progress, "repair", done+1, total, plan.Events, info.FPS) }})
		if err == nil {
			report.Coverage, report.MeanCoverage, report.RepairedFrames = coverage(plan, stats)
			report.ResidualRisk = append(report.ResidualRisk, coverageRisks(report.Coverage, o.RiskCoverage)...)
		}
	}
	if err != nil {
		return report, err
	}
	if o.Engine == "delogo" {
		report.RepairedFrames = plan.Detection.TextFrames
		covs, mean, _ := coverage(plan, make([]repair.FrameStat, len(plan.Masks)))
		report.Coverage, report.MeanCoverage = covs, mean
		report.ResidualRisk = append(report.ResidualRisk, coverageRisks(covs, o.RiskCoverage)...)
	}
	exact := media.Range{Start: req.SourceStart - clip.Start, End: req.SourceEnd - clip.Start}
	// The expanded repair is trimmed back with a final exact-duration encode;
	// no context frames can leak into the requested source interval.
	if err = encodeCopy(ctx, repaired, final, exact, info, o); err != nil {
		return report, err
	}
	validated, err := media.ValidateOutput(ctx, final, req.SourceEnd-req.SourceStart, info.HasAudio)
	if err != nil {
		return report, err
	}
	report.OutputDuration = validated.Duration
	if info.DoVi {
		report.ResidualRisk = append(report.ResidualRisk, Risk{Code: "dolby_vision_metadata", Severity: "medium",
			Message: "Dolby Vision RPU metadata cannot be preserved by traditional re-encoding"})
	}
	if band.Y > 0 {
		report.ResidualRisk = append(report.ResidualRisk, Risk{Code: "outside_detection_band", Severity: "info",
			Message: fmt.Sprintf("only normalized rows %d..%d were inspected", band.Y, band.Y+band.H)})
	}
	if o.Verify && len(plan.Events) > 0 {
		verificationPlan := *plan
		shift := int(math.Round(exact.Start * info.FPS))
		totalOut := int(math.Round(validated.Duration * info.FPS))
		verificationPlan.Events = nil
		for _, ev := range plan.Events {
			ev.StartF -= shift
			ev.EndF -= shift
			if ev.EndF < 0 || ev.StartF >= totalOut {
				continue
			}
			ev.StartF, ev.EndF = max(0, ev.StartF), min(totalOut-1, ev.EndF)
			ev.Start, ev.End = float64(ev.StartF)/info.FPS, float64(ev.EndF+1)/info.FPS
			verificationPlan.Events = append(verificationPlan.Events, ev)
		}
		residual, risks, verifyErr := verifyAgainst(ctx, final, media.Range{Start: 0, End: validated.Duration}, &verificationPlan, o.Workers)
		if verifyErr != nil {
			return report, verifyErr
		}
		report.Residual, report.ResidualRisk = residual, append(report.ResidualRisk, risks...)
	}
	report.ReportPath = req.Output + ".subtitle-report.json"
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return report, err
	}
	reportTmp := stage.path("report.json")
	if err = os.WriteFile(reportTmp, append(data, '\n'), 0o644); err != nil {
		return report, err
	}
	if err = replaceFile(final, req.Output); err != nil {
		return report, fmt.Errorf("publish video: %w", err)
	}
	if err = replaceFile(reportTmp, report.ReportPath); err != nil {
		_ = os.Remove(req.Output)
		return report, fmt.Errorf("publish report: %w", err)
	}
	emit(progress, "complete", plan.Detection.Frames, plan.Detection.Frames, plan.Events, info.FPS)
	return report, nil
}

func Verify(ctx context.Context, input string, opts RemoveOptions) ([]Risk, error) {
	o, err := normalizeOptions(opts)
	if err != nil {
		return nil, err
	}
	info, err := media.Probe(ctx, input)
	if err != nil {
		return nil, err
	}
	band, err := ComputeBand(info.H, o.BandStart)
	if err != nil {
		return nil, err
	}
	cuts, err := media.SceneCuts(ctx, input, media.Range{Start: 0, End: info.Duration}, o.SceneThreshold)
	if err != nil {
		return nil, err
	}
	plan, err := BuildPlan(ctx, PlanOptions{Input: input, W: info.W, FPS: info.FPS,
		Clip: media.Range{Start: 0, End: info.Duration}, Band: band,
		Params: detect.DefaultParams(info.H), Cuts: cuts, MaxGap: max(2, o.CloseGap/2),
		CloseGap: o.CloseGap, EdgePad: o.EdgePad, Workers: o.Workers})
	if err != nil {
		return nil, err
	}
	risks := make([]Risk, 0, len(plan.Events))
	for i, ev := range plan.Events {
		box := ev.Box
		box.Y += band.Y
		risks = append(risks, Risk{Code: "subtitle_residual", Severity: "high",
			Message: "text-like subtitle strokes remain in the output", Event: i + 1,
			Start: ev.Start, End: ev.End, Box: &box, Occurrences: ev.Frames})
	}
	return risks, nil
}
