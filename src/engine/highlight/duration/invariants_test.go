package duration

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

// Exhaust the small grid to catch false-unachievable results and unsafe cuts.
func TestPlanMatchesExhaustiveGrid(t *testing.T) {
	for mask := 0; mask < 1<<9; mask++ {
		r := Request{Episode: span(0, 8), Events: []Event{{Interval: span(3, 4), Verified: true}}, ScoredWindow: span(2, 5), TargetSeconds: 4, FPS: FrameRate{1, 1}, Sentences: []Interval{span(5, 7)}}
		allowed := func(n int) bool { return mask&(1<<n) != 0 && n != 6 }
		for n := 0; n <= 8; n++ {
			if mask&(1<<n) != 0 {
				r.SafeCuts = append(r.SafeCuts, span(float64(n), float64(n)))
			}
		}
		possible := false
		for a := 0; a <= 3; a++ {
			for b := 4; b <= 8; b++ {
				if allowed(a) && allowed(b) && b-a >= 3 && b-a <= 5 {
					possible = true
				}
			}
		}
		plans, err := Plan(r)
		if !possible {
			if !errors.Is(err, ErrUnachievable) {
				t.Fatalf("mask %d: %+v %v", mask, plans, err)
			}
			continue
		}
		if err != nil || len(plans) == 0 {
			t.Fatalf("missed mask %d: %v", mask, err)
		}
		again, e := Plan(r)
		if e != nil || !reflect.DeepEqual(plans, again) {
			t.Fatal("non deterministic")
		}
		for _, p := range plans {
			a, b := int(p.StartFrame), int(p.EndFrame)
			if !allowed(a) || !allowed(b) || a > 3 || b < 4 || b-a < 3 || b-a > 5 || p.RequiresRescore != (a < 2 || b > 5) || !p.RequiresReconfirmation {
				t.Fatalf("mask %d: %+v", mask, p)
			}
		}
	}
}

func TestFractionalEpisodeBoundsAndCrossingWords(t *testing.T) {
	r := request(20)
	r.Episode = span(0.01, 25.99)
	r.ScoredWindow = r.Episode
	r.SafeCuts = []Interval{r.Episode}
	r.Words = []Interval{span(0.01, 1), span(22, 25.99)}
	plans, e := Plan(r)
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range plans {
		if p.StartSeconds < 1 || p.EndSeconds > 22 || p.EndSeconds-p.StartSeconds < 19.96 {
			t.Fatalf("unsafe %+v", p)
		}
	}
}

func TestMeasurementBoundariesAndProbeError(t *testing.T) {
	m := Measurements{VideoSeconds: 20.25, AudioSeconds: 20.25, ContainerSeconds: 20.25, FPS: FrameRate{8, 1}, AACSampleRate: 8192}
	if _, e := ValidateMeasurements(20, m); e != nil {
		t.Fatalf("exact inclusive tolerance: %v", e)
	}
	m.ContainerSeconds = math.Nextafter(20.25, math.Inf(1))
	report, e := ValidateMeasurements(20, m)
	if !errors.Is(e, ErrOutputDurationInvalid) || report.Measurements != m {
		t.Fatalf("lost failure evidence: %+v %v", report, e)
	}
	cause := errors.New("missing audio track")
	m.ProbeError = cause
	if _, e = ValidateMeasurements(20, m); !errors.Is(e, cause) || !errors.Is(e, ErrOutputDurationInvalid) {
		t.Fatalf("lost probe cause: %v", e)
	}
	for _, v := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		for track := 0; track < 3; track++ {
			m := Measurements{VideoSeconds: 20, AudioSeconds: 20, ContainerSeconds: 20, FPS: FrameRate{25, 1}, AACSampleRate: 48000}
			switch track {
			case 0:
				m.VideoSeconds = v
			case 1:
				m.AudioSeconds = v
			case 2:
				m.ContainerSeconds = v
			}
			if _, e := ValidateMeasurements(20, m); !errors.Is(e, ErrOutputDurationInvalid) {
				t.Fatalf("accepted track %d value %v", track, v)
			}
		}
	}
}
