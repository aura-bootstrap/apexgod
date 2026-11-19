package duration

import (
	"errors"
	"math"
	"strconv"
	"testing"
)

func span(a, b float64) Interval { return Interval{EpisodeID: "ep1", Start: a, End: b} }
func request(target int) Request {
	return Request{Episode: span(0, 700), Events: []Event{{Interval: span(5, 6), Verified: true}}, ScoredWindow: span(0, 700), SafeCuts: []Interval{span(0, 700)}, TargetSeconds: target, FPS: FrameRate{Num: 25, Den: 1}}
}
func TestPlanTargets(t *testing.T) {
	for _, target := range []int{1, 20, 37, 60, 120, 599, 600} {
		t.Run(stringName(target), func(t *testing.T) {
			r := request(target)
			plans, err := Plan(r)
			if err != nil || len(plans) == 0 || len(plans) > 3 {
				t.Fatalf("plans=%+v err=%v", plans, err)
			}
			for _, p := range plans {
				if p.EndFrame <= p.StartFrame || p.StartSeconds > 5 || p.EndSeconds < 6 || math.Abs(p.EndSeconds-p.StartSeconds-float64(target)) > 0.04+1e-10 {
					t.Fatalf("bad plan: %+v", p)
				}
				if p.RequiresRescore || !p.RequiresReconfirmation {
					t.Fatalf("invented approval: %+v", p)
				}
			}
		})
	}
}
func TestPlanVariableDurationUsesShortestCompleteEventInterval(t *testing.T) {
	for _, tc := range []struct {
		name       string
		event      Interval
		wantTarget int
	}{
		{name: "minimum", event: span(5, 6), wantTarget: 3},
		{name: "event span", event: span(5, 12.01), wantTarget: 8},
		{name: "maximum", event: span(5, 65), wantTarget: 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(0)
			r.MinSeconds, r.MaxSeconds = 3, 60
			r.Events = []Event{{Interval: tc.event, Verified: true}}
			plans, err := Plan(r)
			if err != nil || len(plans) == 0 {
				t.Fatalf("plans=%+v err=%v", plans, err)
			}
			for _, plan := range plans {
				if plan.TargetSeconds != tc.wantTarget || plan.StartSeconds > tc.event.Start || plan.EndSeconds < tc.event.End {
					t.Fatalf("not shortest complete interval: %+v", plan)
				}
				if math.Abs(plan.EndSeconds-plan.StartSeconds-float64(tc.wantTarget)) > 0.04+1e-10 {
					t.Fatalf("duration outside frame tolerance: %+v", plan)
				}
			}
		})
	}
}

func TestPlanVariableDurationRejectsLongEventsAndInvalidBounds(t *testing.T) {
	r := request(0)
	r.MinSeconds, r.MaxSeconds = 3, 60
	r.Events = []Event{{Interval: span(5, 65.01), Verified: true}}
	if plans, err := Plan(r); !errors.Is(err, ErrUnachievable) || len(plans) != 0 {
		t.Fatalf("plans=%+v err=%v", plans, err)
	}
	for _, change := range []func(*Request){
		func(r *Request) { r.TargetSeconds = 3 },
		func(r *Request) { r.MinSeconds = 0 },
		func(r *Request) { r.MinSeconds = 2 },
		func(r *Request) { r.MinSeconds = 61 },
		func(r *Request) { r.MaxSeconds = 901 },
	} {
		r = request(0)
		r.MinSeconds, r.MaxSeconds = 3, 60
		change(&r)
		if plans, err := Plan(r); !errors.Is(err, ErrInvalidInput) || len(plans) != 0 {
			t.Fatalf("plans=%+v err=%v", plans, err)
		}
	}
}

func TestPlanVariableDurationAcceptsNineHundredSecondCeiling(t *testing.T) {
	r := request(0)
	r.Episode = span(0, 1000)
	r.ScoredWindow = span(0, 1000)
	r.SafeCuts = []Interval{span(0, 1000)}
	r.Events = []Event{{Interval: span(5, 905), Verified: true}}
	r.MinSeconds, r.MaxSeconds = 3, 900
	plans, err := Plan(r)
	if err != nil || len(plans) == 0 || plans[0].TargetSeconds != 900 {
		t.Fatalf("plans=%+v err=%v", plans, err)
	}
}

func stringName(n int) string { return strconv.Itoa(n) }

func TestPlanUnachievable(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Request)
	}{
		{"source short", func(r *Request) {
			r.Episode = span(0, 19)
			r.ScoredWindow = span(0, 19)
			r.SafeCuts = []Interval{span(0, 19)}
		}},
		{"event too long even within frame tolerance", func(r *Request) { r.Events = []Event{{Interval: span(0, 20.01), Verified: true}} }},
		{"no cut evidence", func(r *Request) { r.SafeCuts = nil }},
		{"unverified event", func(r *Request) { r.Events[0].Verified = false }},
		{"no events", func(r *Request) { r.Events = nil }},
		{"sentence crossing", func(r *Request) {
			r.SafeCuts = []Interval{span(0, 0), span(20, 20)}
			r.Sentences = []Interval{span(19, 21)}
		}},
		{"word crossing", func(r *Request) {
			r.SafeCuts = []Interval{span(0, 0), span(20, 20)}
			r.Words = []Interval{span(19.9, 20.1)}
		}},
		{"nonframe safe points", func(r *Request) { r.SafeCuts = []Interval{span(0.01, 0.01), span(20.01, 20.01)} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := request(20)
			c.change(&r)
			p, e := Plan(r)
			if !errors.Is(e, ErrUnachievable) || len(p) != 0 {
				t.Fatalf("plans=%+v error=%v", p, e)
			}
		})
	}
}

func TestPlanEdgesRescoreAndSpeech(t *testing.T) {
	for _, event := range []Interval{span(0, 2), span(98, 100)} {
		r := request(20)
		r.Episode = span(0, 100)
		r.Events = []Event{{Interval: event, Verified: true}}
		r.ScoredWindow = event
		r.SafeCuts = []Interval{span(0, 100)}
		plans, e := Plan(r)
		if e != nil {
			t.Fatal(e)
		}
		for _, p := range plans {
			if !p.RequiresRescore || p.StartSeconds < 0 || p.EndSeconds > 100 || p.StartSeconds > event.Start || p.EndSeconds < event.End {
				t.Fatalf("bad edge %+v", p)
			}
		}
	}
	r := request(20)
	r.SafeCuts = []Interval{span(0, 0), span(20, 20)}
	r.Sentences = []Interval{span(0, 20)}
	r.Words = []Interval{span(0, 1), span(19, 20)}
	p, e := Plan(r)
	if e != nil || len(p) != 1 || p[0].StartFrame != 0 || p[0].EndFrame != 500 {
		t.Fatalf("exact boundaries: %+v %v", p, e)
	}
	// Adjacent events must both survive; no selecting only the convenient event.
	r.Events = append(r.Events, Event{Interval: span(19, 20), Verified: true})
	if _, e = Plan(r); e != nil {
		t.Fatal(e)
	}
	r.Events = append(r.Events, Event{Interval: span(21, 22), Verified: true})
	if _, e = Plan(r); !errors.Is(e, ErrUnachievable) {
		t.Fatal(e)
	}
}

func TestPlanRationalFrameRate(t *testing.T) {
	r := request(20)
	r.FPS = FrameRate{30000, 1001}
	r.SafeCuts = []Interval{span(0, 0), span(19.98, 20.03)}
	p, e := Plan(r)
	if e != nil || len(p) == 0 {
		t.Fatalf("%+v %v", p, e)
	}
	if p[0].EndFrame != 599 || p[0].FPS != r.FPS || math.Abs(p[0].EndSeconds-599*1001.0/30000) > 1e-12 {
		t.Fatalf("not rational quantized: %+v", p[0])
	}
}

func TestPlanInvalidInput(t *testing.T) {
	cases := []func(*Request){
		func(r *Request) { r.TargetSeconds = 0 }, func(r *Request) { r.TargetSeconds = 601 },
		func(r *Request) { r.FPS.Num = 0 }, func(r *Request) { r.FPS.Den = -1 },
		func(r *Request) { r.Episode.End = math.NaN() }, func(r *Request) { r.ScoredWindow.Start = math.Inf(1) },
		func(r *Request) { r.Events[0].Start = math.NaN() }, func(r *Request) { r.SafeCuts[0].End = math.Inf(-1) },
		func(r *Request) { r.Events[0].EpisodeID = "ep2" }, func(r *Request) { r.SafeCuts[0].EpisodeID = "ep2" },
		func(r *Request) { r.Episode.Start = -1 }, func(r *Request) { r.Words = []Interval{span(3, 2)} },
		func(r *Request) { r.Sentences = []Interval{span(0, 701)} }, func(r *Request) { r.Episode.End = 1e30 },
		func(r *Request) { r.Episode.EpisodeID = "" }, func(r *Request) { r.ScoredWindow = span(7, 8) },
	}
	for i, c := range cases {
		t.Run(stringName(i), func(t *testing.T) {
			r := request(20)
			c(&r)
			p, e := Plan(r)
			if !errors.Is(e, ErrInvalidInput) || len(p) != 0 {
				t.Fatalf("%+v %v", p, e)
			}
		})
	}
}

func TestMeasurementValidation(t *testing.T) {
	good := Measurements{VideoSeconds: 60, AudioSeconds: 60, ContainerSeconds: 60, FPS: FrameRate{30000, 1001}, AACSampleRate: 48000}
	for _, target := range []int{1, 20, 37, 60, 120, 600} {
		m := good
		m.VideoSeconds = float64(target)
		m.AudioSeconds = float64(target)
		m.ContainerSeconds = float64(target)
		result, e := ValidateMeasurements(target, m)
		if e != nil || result.ToleranceSeconds != 1001.0/30000+1024.0/48000 || result.Measurements != m {
			t.Fatalf("%+v %v", result, e)
		}
	}
	cases := []func(*Measurements){
		func(m *Measurements) { m.VideoSeconds = 60.2 }, func(m *Measurements) { m.AudioSeconds = 59.8 }, func(m *Measurements) { m.ContainerSeconds = 60.2 },
		func(m *Measurements) { m.VideoSeconds = math.NaN() }, func(m *Measurements) { m.AudioSeconds = math.Inf(1) }, func(m *Measurements) { m.ContainerSeconds = 0 },
		func(m *Measurements) { m.AACSampleRate = 0 }, func(m *Measurements) { m.FPS.Den = 0 },
		func(m *Measurements) { m.ProbeError = errors.New("probe failed") },
		// Each duration is within tolerance but A/V delta is >= 0.1.
		func(m *Measurements) { m.VideoSeconds = 60.05; m.AudioSeconds = 59.95 },
	}
	for i, c := range cases {
		t.Run(stringName(i), func(t *testing.T) {
			m := good
			c(&m)
			if _, e := ValidateMeasurements(60, m); !errors.Is(e, ErrOutputDurationInvalid) {
				t.Fatalf("accepted %+v: %v", m, e)
			}
		})
	}
	if _, e := ValidateMeasurements(0, good); !errors.Is(e, ErrInvalidInput) {
		t.Fatal(e)
	}
	// Strict equality to 0.1 is rejected even at a low fps allowing both measurements.
	m := good
	m.FPS = FrameRate{1, 1}
	m.VideoSeconds = 1.1
	m.AudioSeconds = 1
	m.ContainerSeconds = 1
	if _, e := ValidateMeasurements(1, m); !errors.Is(e, ErrOutputDurationInvalid) {
		t.Fatal(e)
	}
}
