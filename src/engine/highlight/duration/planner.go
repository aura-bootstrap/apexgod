// Package duration provides pure, conservative same-episode export planning.
// It neither scores content nor approves completeness nor changes task state.
package duration

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
)

var (
	ErrInvalidInput          = errors.New("highlight_export_duration_invalid")
	ErrUnachievable          = errors.New("highlight_export_unachievable")
	ErrOutputDurationInvalid = errors.New("highlight_output_duration_invalid")
)

// FrameRate is the output (not necessarily source) rational frames per second.
// All returned frame indices use the episode's zero-based output frame grid.
type FrameRate struct{ Num, Den int64 }

// Interval uses episode-relative seconds. Non-point intervals are [Start, End).
type Interval struct {
	EpisodeID  string
	Start, End float64
}

// Event must have been verified by the caller; this package cannot verify it.
// Every supplied event must remain wholly inside every returned plan.
type Event struct {
	Interval
	Verified bool
}

type Request struct {
	Episode Interval
	Events  []Event
	// ScoredWindow must cover all events. It is not itself a safety certificate.
	ScoredWindow Interval
	// SafeCuts are explicitly evidenced legal cut points (Start == End) or
	// continuous legal cut ranges, e.g. verified silence. Do not derive them
	// merely from missing transcript text. Source edges also require evidence.
	SafeCuts []Interval
	// Sentences and Words veto cuts strictly inside their intervals, even if a
	// SafeCut claims otherwise. Supply full crossing utterances, not clipped ones.
	Sentences, Words []Interval
	TargetSeconds    int
	MinSeconds       int
	MaxSeconds       int
	FPS              FrameRate
}

// Candidate is a fixed, frame-quantized proposal, NOT a high-score or
// completeness approval. The caller must reconfirm every proposal; if
// RequiresRescore is true it must also score the entire new interval anew.
type Candidate struct {
	EpisodeID                string
	StartFrame, EndFrame     int64
	StartSeconds, EndSeconds float64
	TargetSeconds            int
	FPS                      FrameRate
	RequiresRescore          bool
	RequiresReconfirmation   bool
}

type frameRange struct{ lo, hi int64 }

const maxFrame = int64(1 << 52)

func finite(v float64) bool     { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func (f FrameRate) valid() bool { return f.Num > 0 && f.Den > 0 }
func (f FrameRate) seconds(n int64) float64 {
	r := new(big.Rat).SetFrac(big.NewInt(f.Den), big.NewInt(f.Num))
	r.Mul(r, new(big.Rat).SetInt64(n))
	v, _ := r.Float64()
	return v
}

// floor/ceil conversion uses exact rational arithmetic, never epsilon-expanded
// evidence. Reject timestamps too large for distinct float64 frame positions.
func (f FrameRate) bounds(t float64) (int64, int64, bool) {
	r := new(big.Rat).SetFloat64(t)
	r.Mul(r, new(big.Rat).SetFrac(big.NewInt(f.Num), big.NewInt(f.Den)))
	q, rem := new(big.Int), new(big.Int)
	q.QuoRem(r.Num(), r.Denom(), rem)
	if !q.IsInt64() {
		return 0, 0, false
	}
	lo := q.Int64()
	hi := lo
	if rem.Sign() != 0 {
		hi++
	}
	return lo, hi, lo >= 0 && hi <= maxFrame
}

// Plan returns at most three deterministic legal proposals. Empty feasibility
// always returns ErrUnachievable; malformed input returns ErrInvalidInput.
// No time stretching, padding, cross-episode material or invented evidence is used.
func Plan(r Request) ([]Candidate, error) {
	invalid := func(why string) ([]Candidate, error) { return nil, fmt.Errorf("%w: %s", ErrInvalidInput, why) }
	impossible := func(why string) ([]Candidate, error) { return nil, fmt.Errorf("%w: %s", ErrUnachievable, why) }
	variable := r.MinSeconds != 0 || r.MaxSeconds != 0
	if variable {
		if r.TargetSeconds != 0 || r.MinSeconds < 3 || r.MinSeconds > r.MaxSeconds || r.MaxSeconds > 900 || !r.FPS.valid() {
			return invalid("variable duration requires 3..900 integer bounds, no fixed target and positive fps")
		}
	} else if r.TargetSeconds < 1 || r.TargetSeconds > 600 || !r.FPS.valid() {
		return invalid("target must be 1..600 integer seconds and fps positive")
	}
	maxSeconds := r.TargetSeconds
	if variable {
		maxSeconds = r.MaxSeconds
	}
	ep := r.Episode
	if ep.EpisodeID == "" || !finite(ep.Start) || !finite(ep.End) || ep.Start < 0 || ep.End <= ep.Start {
		return invalid("invalid episode bounds")
	}
	if _, _, ok := r.FPS.bounds(ep.End); !ok {
		return invalid("episode frame coordinates exceed exact supported range")
	}
	validInterval := func(v Interval, point bool) bool {
		return v.EpisodeID == ep.EpisodeID && finite(v.Start) && finite(v.End) && v.Start >= ep.Start && v.End <= ep.End && v.End >= v.Start && (point || v.End > v.Start)
	}
	if !validInterval(r.ScoredWindow, false) {
		return invalid("invalid scored window")
	}
	eventStart, eventEnd := ep.End, ep.Start
	verified := true
	for _, e := range r.Events {
		if !validInterval(e.Interval, false) || e.Start < r.ScoredWindow.Start || e.End > r.ScoredWindow.End {
			return invalid("event outside episode or scored window")
		}
		eventStart = math.Min(eventStart, e.Start)
		eventEnd = math.Max(eventEnd, e.End)
		verified = verified && e.Verified
	}
	for _, group := range [][]Interval{r.SafeCuts, r.Sentences, r.Words} {
		for _, v := range group {
			if !validInterval(v, true) {
				return invalid("boundary evidence outside episode or malformed")
			}
		}
	}
	if len(r.Events) == 0 || !verified {
		return impossible("verified complete event evidence required")
	}
	if eventEnd-eventStart > float64(maxSeconds) {
		return impossible("complete event span exceeds maximum duration")
	}
	cuts := make([]frameRange, 0, len(r.SafeCuts))
	for _, v := range r.SafeCuts {
		_, lo, _ := r.FPS.bounds(v.Start)
		hi, _, _ := r.FPS.bounds(v.End)
		if lo <= hi {
			cuts = append(cuts, frameRange{lo, hi})
		}
	}
	// Veto every strict utterance/word interior on the frame grid.
	for _, group := range [][]Interval{r.Sentences, r.Words} {
		for _, v := range group {
			if v.Start == v.End {
				continue
			}
			a, _, _ := r.FPS.bounds(v.Start)
			_, b, _ := r.FPS.bounds(v.End)
			a++
			b--
			if a > b {
				continue
			}
			next := make([]frameRange, 0, len(cuts))
			for _, c := range cuts {
				if b < c.lo || a > c.hi {
					next = append(next, c)
					continue
				}
				if c.lo < a {
					next = append(next, frameRange{c.lo, a - 1})
				}
				if b < c.hi {
					next = append(next, frameRange{b + 1, c.hi})
				}
			}
			cuts = next
		}
	}
	if len(cuts) == 0 {
		return impossible("no evidenced legal frame-aligned cuts")
	}
	targets := []int{r.TargetSeconds}
	if variable {
		firstTarget := max(r.MinSeconds, int(math.Ceil(eventEnd-eventStart)))
		targets = targets[:0]
		for target := firstTarget; target <= r.MaxSeconds; target++ {
			targets = append(targets, target)
		}
	}
	first, _, _ := r.FPS.bounds(eventStart)
	_, last, _ := r.FPS.bounds(eventEnd)
	result := make([]Candidate, 0, 3)
	for _, target := range targets {
		// Include every integer frame count within one frame of target, ordered by
		// duration error. Exact integer arithmetic also handles 30000/1001 fps.
		fl, ce, ok := r.FPS.bounds(float64(target))
		if !ok {
			return invalid("target frame count out of range")
		}
		lengths := []int64{fl, ce}
		if fl == ce {
			lengths = []int64{fl, fl - 1, fl + 1}
		}
		sort.SliceStable(lengths, func(i, j int) bool {
			return math.Abs(r.FPS.seconds(lengths[i])-float64(target)) < math.Abs(r.FPS.seconds(lengths[j])-float64(target))
		})
		for _, n := range lengths {
			if n <= 0 {
				continue
			}
			for _, s := range cuts {
				for _, e := range cuts {
					lo := max(s.lo, e.lo-n, last-n)
					hi := min(s.hi, e.hi-n, first)
					if lo > hi {
						continue
					}
					for _, start := range []int64{lo + (hi-lo)/2, lo, hi} {
						duplicate := false
						for _, p := range result {
							if p.StartFrame == start && p.EndFrame == start+n {
								duplicate = true
								break
							}
						}
						if duplicate {
							continue
						}
						a, b := r.FPS.seconds(start), r.FPS.seconds(start+n)
						// Conservatively ensure representable seconds agree with exact grid checks.
						if a > eventStart || b < eventEnd || a < ep.Start || b > ep.End {
							continue
						}
						result = append(result, Candidate{EpisodeID: ep.EpisodeID, StartFrame: start, EndFrame: start + n, StartSeconds: a, EndSeconds: b, TargetSeconds: target, FPS: r.FPS, RequiresRescore: a < r.ScoredWindow.Start || b > r.ScoredWindow.End, RequiresReconfirmation: true})
						if len(result) == 3 {
							return result, nil
						}
					}
				}
			}
		}
	}
	if len(result) == 0 {
		return impossible("no same-episode interval preserves events and legal cuts within the duration bounds")
	}
	return result, nil
}

// Measurements are independently measured track/container durations. Zero,
// missing, non-finite values and any upstream measurement error fail closed.
// The caller obtains these from real probing; this package runs no media tools.
type Measurements struct {
	VideoSeconds, AudioSeconds, ContainerSeconds float64
	FPS                                          FrameRate
	AACSampleRate                                int
	ProbeError                                   error
}

type MeasurementReport struct {
	Measurements     Measurements
	TargetSeconds    int
	ToleranceSeconds float64
	AVDeltaSeconds   float64
}

// ValidateMeasurements checks each duration against one video frame plus one
// AAC frame (1024 samples), and independently requires an A/V delta < 0.1s.
// A report is measurement evidence only, never permission to MarkDone. On
// failure the report still retains all original measurements for diagnostics.
func ValidateMeasurements(target int, m Measurements) (MeasurementReport, error) {
	report := MeasurementReport{Measurements: m, TargetSeconds: target}
	if target < 1 || target > 600 {
		return report, fmt.Errorf("%w: target must be 1..600", ErrInvalidInput)
	}
	fail := func(why string) (MeasurementReport, error) {
		return report, fmt.Errorf("%w: %s", ErrOutputDurationInvalid, why)
	}
	if m.ProbeError != nil {
		return report, fmt.Errorf("%w: measurement failed: %w", ErrOutputDurationInvalid, m.ProbeError)
	}
	if !m.FPS.valid() || m.AACSampleRate <= 0 {
		return fail("invalid output fps or AAC sample rate")
	}
	report.ToleranceSeconds = m.FPS.seconds(1) + 1024.0/float64(m.AACSampleRate)
	for _, v := range []float64{m.VideoSeconds, m.AudioSeconds, m.ContainerSeconds} {
		if !finite(v) || v <= 0 {
			return fail("missing or non-finite duration")
		}
		if math.Abs(v-float64(target)) > report.ToleranceSeconds {
			return fail("duration outside target tolerance")
		}
	}
	report.AVDeltaSeconds = math.Abs(m.VideoSeconds - m.AudioSeconds)
	// Compare the shortest round-trip decimal measurements exactly: binary
	// subtraction of e.g. 60.05 - 59.95 must not turn 0.1 into a pass.
	video, _ := new(big.Rat).SetString(strconv.FormatFloat(m.VideoSeconds, 'g', -1, 64))
	audio, _ := new(big.Rat).SetString(strconv.FormatFloat(m.AudioSeconds, 'g', -1, 64))
	delta := new(big.Rat).Sub(video, audio)
	delta.Abs(delta)
	if delta.Cmp(big.NewRat(1, 10)) >= 0 {
		return fail("A/V duration difference must be strictly below 0.1 seconds")
	}
	return report, nil
}
