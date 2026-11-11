package dedup

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/duration"
	"fengshen-slicer/engine/internal/user/config"
)

func TestReserveActualFPSFeasibility(t *testing.T) {
	for _, tc := range []struct {
		fps    string
		master float64
		ok     bool
	}{
		{"25", 60.025, true}, {"25", 60.045, false},
		{"24000/1001", 60.025, true}, {"24000/1001", 60.07, false},
		{"18.5", 60.045, true}, {"18.5", 60.09, false},
		{"25", 59.975, true}, {"25", 59.955, false},
		{"25", 0, false}, {"25", math.NaN(), false}, {"25", math.Inf(1), false},
	} {
		for _, scanned := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%g/%v", tc.fps, tc.master, scanned), func(t *testing.T) {
				c := config.Default()
				c.FixedExportDurationSec = 60
				c.Spec.OutputSpec.AudioSampleRateHz = 48000
				c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{tc.fps}
				c.Dedup.TemporalProcessing.DropProbability = 0
				assertFPSReserve(t, c, tc.master, scanned, tc.ok)
			})
		}
	}
}

func TestReserveInvalidFPSNoSideEffects(t *testing.T) {
	for _, fps := range []string{"", "0", "-25", "NaN", "Inf", "25/0", "25/-1", "0/1", "1/Inf", "1/NaN", "1/1/1", "1001", "1e99999999", "0x1p2"} {
		t.Run(fps, func(t *testing.T) {
			c := config.Default()
			c.FixedExportDurationSec = 60
			c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{fps}
			c.Dedup.TemporalProcessing.DropProbability = 0
			assertFPSReserve(t, c, 60, false, false)
		})
	}
	for _, sr := range []int{0, -1} {
		c := config.Default()
		c.FixedExportDurationSec = 60
		c.Spec.OutputSpec.AudioSampleRateHz = sr
		assertFPSReserve(t, c, 60, false, false)
	}
}

func TestReserveRetriesActualFPSIncludingDrop(t *testing.T) {
	for _, drop := range []bool{false, true} {
		c := config.Default()
		c.FixedExportDurationSec = 60
		c.Spec.OutputSpec.AudioSampleRateHz = 48000
		c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25", "18.5"}
		c.Dedup.TemporalProcessing.InterpolationProbability = 1
		c.Dedup.TemporalProcessing.InterpolationMode = "duplicate"
		c.Dedup.TemporalProcessing.DropProbability = 0
		if drop {
			c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
			c.Dedup.TemporalProcessing.DropProbability = 1
			c.Dedup.TemporalProcessing.DropCandidatesFPS = []string{"25", "18.5"}
		}
		for i := 0; i < 10; i++ {
			p := assertFPSReserve(t, c, 60.045, i%2 == 0, true)
			if p.FPS != "18.5" || p.FPSDrop != drop || p.FPSInterp == drop {
				t.Fatalf("did not retain feasible random effects: %+v", p)
			}
		}
	}
	// A slow candidate that was never drawn must not authorize the fast result.
	c := config.Default()
	c.FixedExportDurationSec = 60
	c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
	c.Dedup.TemporalProcessing.DropProbability = 0
	c.Dedup.TemporalProcessing.DropCandidatesFPS = []string{"18.5"}
	assertFPSReserve(t, c, 60.045, false, false)
}

func TestReserveFPSBudgetDoesNotSpendToleranceTwice(t *testing.T) {
	// At 25fps: tolerance=0.061333..., but audio must reserve 0.021333...
	// and the possible video frame endpoints must independently fit that limit.
	for _, delta := range []float64{0.061, -0.061, 0.08} {
		c := config.Default()
		c.FixedExportDurationSec = 60
		c.Spec.OutputSpec.AudioSampleRateHz = 48000
		c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
		c.Dedup.TemporalProcessing.DropProbability = 0
		assertFPSReserve(t, c, 60+delta, false, false)
	}
}

func TestFixedFPSAdmissionExactBoundaries(t *testing.T) {
	for _, tc := range []struct {
		fps   string
		upper float64
	}{
		{"25", 1501.0 / 25},
		{"24000/1001", 60 + 1001.0/24000},
		{"18.5", 1111.0 * 2 / 37},
	} {
		// Stay either side of the exact output-frame boundary, not an epsilon
		// expansion of the final tolerance.
		below := math.Nextafter(tc.upper, math.Inf(-1))
		above := math.Nextafter(tc.upper, math.Inf(1))
		if !fixedExportFeasible(below, 60, 48000, tc.fps) || fixedExportFeasible(above, 60, 48000, tc.fps) {
			t.Fatalf("%s boundary %.17g not conservative", tc.fps, tc.upper)
		}
	}
}

func TestReserveImpossiblePreservesExistingDiskState(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.FixedExportDurationSec = 60
	c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"25"}
	c.Dedup.TemporalProcessing.DropProbability = 0
	if _, err := st.Reserve(1, 60, c); err != nil {
		t.Fatal(err)
	}
	beforeP, err := os.ReadFile(filepath.Join(dir, "params_db.json"))
	if err != nil {
		t.Fatal(err)
	}
	beforeC, err := os.ReadFile(filepath.Join(dir, "content_db.json"))
	if err != nil {
		t.Fatal(err)
	}
	if p, err := st.ReserveWithScan(2, 60.08, c, nil, nil, nil); p != nil || !errors.Is(err, duration.ErrUnachievable) {
		t.Fatalf("got %+v %v", p, err)
	}
	for name, before := range map[string][]byte{"params_db.json": beforeP, "content_db.json": beforeC} {
		after, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(after) != string(before) {
			t.Fatalf("%s modified: %v", name, err)
		}
	}
	if len(st.params) != 1 || len(st.content) != 1 {
		t.Fatal("failed candidate entered in-memory hash tables")
	}
}

func TestReserveLegacyFPSUnchecked(t *testing.T) {
	c := config.Default()
	c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"invalid"}
	c.Dedup.TemporalProcessing.DropProbability = 0
	assertFPSReserve(t, c, 80, false, true)
}

func assertFPSReserve(t *testing.T, c *config.Config, master float64, scanned, ok bool) *Params {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var p *Params
	if scanned {
		p, err = st.ReserveWithScan(1, master, c, nil, nil, nil)
	} else {
		p, err = st.Reserve(1, master, c)
	}
	if !ok {
		if p != nil || !errors.Is(err, duration.ErrUnachievable) {
			t.Fatalf("want unachievable, got params=%+v err=%v", p, err)
		}
		after, readErr := os.ReadDir(dir)
		if readErr != nil || !reflect.DeepEqual(before, after) || len(st.params) != 0 || len(st.content) != 0 || len(st.done) != 0 || len(st.skipped) != 0 {
			t.Fatalf("failed reserve changed store: %v, %v", after, readErr)
		}
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"params_db.json": "v12:" + PHashV12(p), "content_db.json": "v12:" + CHashV4(p)} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var entries map[string]string
		if err := json.Unmarshal(b, &entries); err != nil {
			t.Fatal(err)
		}
		if entries["1"] != want {
			t.Fatalf("%s=%v want %s", name, entries, want)
		}
	}
	return p
}
