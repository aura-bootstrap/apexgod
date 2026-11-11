package dedup

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
)

func TestFixedExportGenParams(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		for _, target := range []int{1, 37, 60, 600} {
			t.Run(fmt.Sprintf("%s/%d", mode, target), func(t *testing.T) {
				c := config.Default()
				c.Clip.Cropping.Mode = mode
				c.Clip.Cropping.WindowDurationSec = config.RangeF{Min: 3, Max: 9}
				c.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 3, Max: 4}
				c.Dedup.AudioAdjustment.TempoJitterRatio = 0.1
				c.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: 0.5, Max: 0.5}
				c.Clip.Bookends.IntroEnabled = true
				c.Clip.Bookends.OutroEnabled = true
				c.Overlay.TemplateFusion.Enabled = true
				c.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 777, Max: 888}
				masterDur := float64(target) + 0.025
				for seed := int64(1); seed <= 20; seed++ {
					legacy := GenParams(rand.New(rand.NewSource(seed)), c, masterDur, nil, nil, nil)
					zero := *c
					zero.FixedExportDurationSec = 0
					if got := GenParams(rand.New(rand.NewSource(seed)), &zero, masterDur, nil, nil, nil); !reflect.DeepEqual(legacy, got) {
						t.Fatal("zero changed seeded legacy params")
					}
					fixed := *c
					fixed.FixedExportDurationSec = target
					got := GenParams(rand.New(rand.NewSource(seed)), &fixed, masterDur, nil, nil, nil)
					want := *legacy
					want.Atempo, want.HeadCut, want.FullDuration, want.TargetDuration = 1, 0, masterDur, target
					want.Segments, want.Transitions = nil, nil
					if !reflect.DeepEqual(&want, got) {
						t.Fatalf("fixed params changed other seeded effects: got %+v want %+v", got, &want)
					}
					if got.PitchSemitone == 0 || got.Asetrate == 0 || got.Aresample == 0 {
						t.Fatal("duration-neutral pitch was cleared")
					}
				}
			})
		}
	}
}

func TestFixedExportReserveHashesPersistAfterConstraint(t *testing.T) {
	for _, target := range []int{37, 60, 600} {
		t.Run(fmt.Sprint(target), func(t *testing.T) {
			dir := t.TempDir()
			st, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			c := config.Default()
			c.FixedExportDurationSec = target
			c.Clip.Cropping.Mode = "window"
			p, err := st.ReserveWithScan(1, float64(target)+0.025, c, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if p.TargetDuration != target || p.FullDuration != float64(target)+0.025 || p.Atempo != 1 || p.HeadCut != 0 || p.Segments != nil || p.Transitions != nil {
				t.Fatalf("not constrained: %+v", p)
			}
			for name, want := range map[string]string{"params_db.json": "v12:" + PHashV12(p), "content_db.json": "v12:" + CHashV4(p)} {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				var entries map[string]string
				if err := json.Unmarshal(data, &entries); err != nil {
					t.Fatal(err)
				}
				if entries["1"] != want {
					t.Fatalf("%s hash=%s want=%s", name, entries["1"], want)
				}
			}
		})
	}
}

func TestFixedExportInvalidReserveDoesNotWrite(t *testing.T) {
	for _, target := range []int{-1, 601} {
		for _, scanned := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%v", target, scanned), func(t *testing.T) {
				dir := t.TempDir()
				st, err := OpenStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				c := config.Default()
				c.FixedExportDurationSec = target
				if scanned {
					_, err = st.ReserveWithScan(1, 60, c, nil, nil, nil)
				} else {
					_, err = st.Reserve(1, 60, c)
				}
				if err == nil {
					t.Fatal("invalid runtime duration accepted")
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 0 || len(st.params) != 0 || len(st.content) != 0 {
					t.Fatalf("invalid duration wrote store: %v %v", entries, err)
				}
			})
		}
	}
}
