// Package pipeline builds traditional subtitle masks and executes cancellable
// removal, verification, and media publication.
package pipeline

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"fengshen-slicer/engine/internal/shared/subtitlecore/detect"
	"fengshen-slicer/engine/internal/shared/subtitlecore/events"
	"fengshen-slicer/engine/internal/shared/subtitlecore/imgx"
	"fengshen-slicer/engine/internal/shared/subtitlecore/mask"
	"fengshen-slicer/engine/internal/shared/subtitlecore/media"
)

type Band struct {
	Y int `json:"y"`
	H int `json:"h"`
}

// ComputeBand uses normalized (post-rotation) height and keeps the crop
// chroma-aligned for yuv420p while remaining valid for odd frame heights.
func ComputeBand(height int, startFrac float64) (Band, error) {
	if height < 4 {
		return Band{}, fmt.Errorf("band: frame height %d is too small", height)
	}
	if startFrac < 0.50 || startFrac >= 1 {
		return Band{}, fmt.Errorf("band: start %.3f outside [0.50,1)", startFrac)
	}
	y := int(float64(height)*startFrac + 0.5)
	y -= y % 2
	maxY := height - 4
	if y > maxY {
		y = maxY - maxY%2
	}
	if y < 0 {
		y = 0
	}
	h := height - y
	if h%2 != 0 {
		h--
	}
	if h < 2 {
		return Band{}, fmt.Errorf("band: empty crop for height %d", height)
	}
	return Band{Y: y, H: h}, nil
}

type Detection struct {
	Frames        int `json:"frames"`
	TextFrames    int `json:"text_frames"`
	Boxes         int `json:"boxes"`
	TextPixels    int `json:"text_pixels"`
	ResidueFrames int `json:"residue_frames,omitempty"`
	ResidueBoxes  int `json:"residue_boxes,omitempty"`
}

type Plan struct {
	W         int            `json:"width"`
	Events    []events.Event `json:"events"`
	Masks     []mask.Frame   `json:"-"`
	RawMasks  []mask.Frame   `json:"-"`
	Frames    []events.Frame `json:"-"`
	Detection Detection      `json:"detection"`
	Band      Band           `json:"band"`
	Params    detect.Params  `json:"params"`
	Cuts      []float64      `json:"cuts"`
	FPS       float64        `json:"fps"`
	ShotID    []int          `json:"-"`
}

type PlanOptions struct {
	Input        string
	W            int
	FPS          float64
	Clip         media.Range
	Band         Band
	Params       detect.Params
	Cuts         []float64
	MaxGap       int
	CloseGap     int
	CloseOverlap float64
	EdgePad      int
	Workers      int
	Progress     func(done, total int)
}

func ShotIDs(total int, cuts []float64, fps float64) []int {
	out := make([]int, total)
	if total <= 0 {
		return out
	}
	if fps <= 0 {
		fps = 25
	}
	sorted := append([]float64(nil), cuts...)
	sort.Float64s(sorted)
	s, ci := 0, 0
	for f := 0; f < total; f++ {
		t := float64(f) / fps
		for ci < len(sorted) && sorted[ci] <= t+1e-9 {
			s++
			ci++
		}
		out[f] = s
	}
	return out
}

func overlapRatio(a, b imgx.Rect) float64 {
	inter := a.Intersect(b)
	if inter.Empty() {
		return 0
	}
	small := min(a.Area(), b.Area())
	if small <= 0 {
		return 0
	}
	return float64(inter.Area()) / float64(small)
}

// CloseEvents bridges short detection gaps only when position and shot agree.
func CloseEvents(evs []events.Event, shotID []int, gap int, overlapThreshold float64) []events.Event {
	if len(evs) < 2 || gap < 0 {
		return append([]events.Event(nil), evs...)
	}
	if overlapThreshold <= 0 {
		overlapThreshold = 0.5
	}
	out := make([]events.Event, 0, len(evs))
	cur := evs[0]
	for _, ev := range evs[1:] {
		gapF := ev.StartF - cur.EndF - 1
		merge := gapF >= 0 && gapF <= gap && cur.EndF >= 0 && ev.StartF >= 0 &&
			cur.EndF < len(shotID) && ev.StartF < len(shotID) &&
			shotID[cur.EndF] == shotID[ev.StartF] && overlapRatio(cur.Box, ev.Box) >= overlapThreshold
		if merge {
			cur.EndF, cur.End = ev.EndF, ev.End
			cur.Box = cur.Box.Union(ev.Box)
			cur.Frames = cur.EndF - cur.StartF + 1
			continue
		}
		out = append(out, cur)
		cur = ev
	}
	return append(out, cur)
}

// PadEvents covers fade-in/out without allowing adjacent events to overlap.
func PadEvents(evs []events.Event, pad, total int, fps float64) []events.Event {
	out := append([]events.Event(nil), evs...)
	if pad <= 0 || fps <= 0 {
		return out
	}
	prevEnd := -1
	for i, ev := range out {
		lo := max(0, ev.StartF-pad)
		lo = max(lo, prevEnd+1)
		hi := min(total-1, ev.EndF+pad)
		if i+1 < len(out) {
			hi = min(hi, out[i+1].StartF-1)
		}
		if hi < lo {
			hi = lo
		}
		out[i].StartF, out[i].EndF = lo, hi
		out[i].Start, out[i].End = float64(lo)/fps, float64(hi+1)/fps
		out[i].Frames = hi - lo + 1
		prevEnd = hi
	}
	return out
}

func makeMasksEventWide(masks []mask.Frame, evs []events.Event) {
	for _, ev := range evs {
		if ev.StartF < 0 || ev.StartF >= len(masks) {
			continue
		}
		end := min(ev.EndF, len(masks)-1)
		var union mask.Frame
		for f := ev.StartF; f <= end; f++ {
			union = union.Union(masks[f])
		}
		if union.Empty() {
			continue
		}
		for f := ev.StartF; f <= end; f++ {
			masks[f] = union
		}
	}
}

func limitMasks(masks []mask.Frame, evs []events.Event, pad, bandH int) {
	for _, ev := range evs {
		y0, y1 := max(0, ev.Box.Y-pad), min(bandH, ev.Box.Bottom()+pad)
		for f := max(0, ev.StartF); f <= ev.EndF && f < len(masks); f++ {
			masks[f] = masks[f].ClipRows(y0, y1)
		}
	}
}

func EventBoxAt(evs []events.Event, frame int) *imgx.Rect {
	for i := range evs {
		if frame >= evs[i].StartF && frame <= evs[i].EndF {
			return &evs[i].Box
		}
	}
	return nil
}

// Measure decodes only the subtitle band. Detection runs in a bounded worker
// pool; queues and buffer recycling all select on cancellation to avoid leaks.
func Measure(ctx context.Context, o PlanOptions, storeMasks bool) ([]events.Frame, []mask.Frame, []mask.Frame, Detection, error) {
	var det Detection
	if err := o.Params.Validate(o.W, o.Band.H); err != nil {
		return nil, nil, nil, det, err
	}
	if o.FPS <= 0 || o.Band.Y < 0 || o.Band.H <= 0 {
		return nil, nil, nil, det, fmt.Errorf("detect: invalid fps or band")
	}
	workers := o.Workers
	if workers <= 0 {
		workers = media.CPUWorkers()
	}
	workers = min(workers, 16)
	workers = max(workers, 1)
	vf := fmt.Sprintf("crop=%d:%d:0:%d,format=gray", o.W, o.Band.H, o.Band.Y)
	fr, err := media.NewFrameReader(ctx, o.Input, o.Clip, vf, o.W, o.Band.H, "gray")
	if err != nil {
		return nil, nil, nil, det, err
	}
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer fr.Close()

	type job struct {
		idx int
		buf []byte
	}
	type result struct {
		idx     int
		boxes   []imgx.Rect
		mask    mask.Frame
		raw     mask.Frame
		textPix int
	}
	jobs := make(chan job, workers*2)
	outs := make(chan result, workers*2)
	pool := make(chan []byte, workers)
	for i := 0; i < workers; i++ {
		pool <- make([]byte, o.W*o.Band.H)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-workerCtx.Done():
					return
				case j, ok := <-jobs:
					if !ok {
						return
					}
					res := detect.Detect(j.buf, o.W, o.Band.H, o.Params)
					r := result{idx: j.idx, boxes: res.Boxes, textPix: res.TextPix}
					if storeMasks {
						r.mask = mask.Encode(res.Mask, o.W, o.Band.H)
						r.raw = mask.Encode(res.Raw, o.W, o.Band.H)
					}
					select {
					case outs <- r:
					case <-workerCtx.Done():
						return
					}
					select {
					case pool <- j.buf:
					case <-workerCtx.Done():
						return
					}
				}
			}
		}()
	}
	readErr := make(chan error, 1)
	go func() {
		defer close(jobs)
		idx := 0
		for {
			var buf []byte
			select {
			case <-workerCtx.Done():
				readErr <- workerCtx.Err()
				return
			case buf = <-pool:
			}
			ok, err := fr.Next(buf)
			if err != nil || !ok {
				select {
				case pool <- buf:
				default:
				}
				readErr <- err
				return
			}
			select {
			case jobs <- job{idx: idx, buf: buf}:
				idx++
			case <-workerCtx.Done():
				readErr <- workerCtx.Err()
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(outs)
	}()

	var results []result
	done := 0
	total := int(o.Clip.Duration()*o.FPS + 0.5)
	for r := range outs {
		results = append(results, r)
		done++
		if o.Progress != nil {
			o.Progress(done, total)
		}
	}
	if err := <-readErr; err != nil {
		cancel()
		return nil, nil, nil, det, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, det, err
	}
	sort.Slice(results, func(i, j int) bool { return results[i].idx < results[j].idx })
	frames := make([]events.Frame, len(results))
	var masks, rawMasks []mask.Frame
	if storeMasks {
		masks, rawMasks = make([]mask.Frame, len(results)), make([]mask.Frame, len(results))
	}
	for i, r := range results {
		frames[i] = events.Frame{Boxes: r.boxes}
		if storeMasks {
			masks[i], rawMasks[i] = r.mask, r.raw
		}
		det.Frames++
		if len(r.boxes) > 0 {
			det.TextFrames++
			det.Boxes += len(r.boxes)
			det.TextPixels += r.textPix
		}
	}
	if o.Progress != nil && done == 0 {
		o.Progress(0, total)
	}
	return frames, masks, rawMasks, det, nil
}

func calibrateParams(frames []events.Frame, p detect.Params) (detect.Params, bool) {
	var heights []int
	for _, f := range frames {
		for _, b := range f.Boxes {
			heights = append(heights, b.H)
		}
	}
	if len(heights) < 20 {
		return p, false
	}
	sort.Ints(heights)
	need := max(20, len(heights)/5)
	estimate := -1
	for i := len(heights) - 1; i >= 0 && estimate < 0; i-- {
		if i+1 < len(heights) && heights[i] == heights[i+1] {
			continue
		}
		h := heights[i]
		lo, hi := h*6/7, h*8/7
		count, sum := 0, 0
		for _, v := range heights {
			if v >= lo && v <= hi {
				count++
				sum += v
			}
		}
		if count >= need {
			estimate = (sum + count/2) / count
		}
	}
	if estimate < 0 || (estimate*4 >= p.CharH*3 && estimate*3 <= p.CharH*4) {
		return p, false
	}
	ch := min(96, max(12, estimate))
	if ch == p.CharH {
		return p, false
	}
	np := p
	np.CharH = ch
	np.Stroke = max(2, ch/9)
	np.MinLineW = ch * 9 / 5
	np.MaskDilate = np.Stroke*2 + 1
	return np, true
}

func BuildPlan(ctx context.Context, o PlanOptions) (*Plan, error) {
	if o.CloseGap < 0 {
		o.CloseGap = 0
	}
	if o.CloseOverlap <= 0 {
		o.CloseOverlap = 0.5
	}
	frames, masks, rawMasks, det, err := Measure(ctx, o, true)
	if err != nil {
		return nil, err
	}
	if np, changed := calibrateParams(frames, o.Params); changed {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		o.Params = np
		frames, masks, rawMasks, det, err = Measure(ctx, o, true)
		if err != nil {
			return nil, err
		}
	}
	total := len(frames)
	evs := events.Build(frames, o.FPS, max(0, o.MaxGap), o.Cuts, o.Params.CharH)
	shotID := ShotIDs(total, o.Cuts, o.FPS)
	evs = CloseEvents(evs, shotID, o.CloseGap, o.CloseOverlap)
	evs = PadEvents(evs, o.EdgePad, total, o.FPS)
	makeMasksEventWide(masks, evs)
	limitMasks(masks, evs, o.Params.MaskDilate*2, o.Band.H)
	makeMasksEventWide(rawMasks, evs)
	limitMasks(rawMasks, evs, o.Params.MaskDilate*2, o.Band.H)
	return &Plan{W: o.W, Events: evs, Masks: masks, RawMasks: rawMasks, Frames: frames,
		Detection: det, Band: o.Band, Params: o.Params, Cuts: o.Cuts, FPS: o.FPS, ShotID: shotID}, nil
}
