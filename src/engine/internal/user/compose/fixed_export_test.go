package compose

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
)

func TestFixedExportComposeKeepsWholeMasterAndCompensatedPitch(t *testing.T) {
	for _, target := range []int{1, 37, 60, 600} {
		c := config.Default()
		c.FixedExportDurationSec = target
		c.Encoding.GPUColorPipeline.Enabled = false
		c.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: 0.5, Max: 0.5}
		p := dedup.GenParams(rand.New(rand.NewSource(7)), c, float64(target)+0.025, nil, nil, nil)
		before := *p
		args := buildArgs(p, c, "libx264", "fast", "raw.mp4", "", "out.mp4", t.TempDir(), TextLayers{})
		for _, arg := range args {
			if arg == "-ss" || arg == "-t" || strings.Contains(arg, "apad") || strings.Contains(arg, "atrim") {
				t.Fatalf("fixed export must not trim/pad master: %v", args)
			}
		}
		if got := sourceInputArgs(p, "raw.mp4"); !reflect.DeepEqual(got, []string{"-i", "raw.mp4"}) {
			t.Fatalf("input args=%v", got)
		}
		if vf := BuildVideoChain(p); strings.Contains(vf, "setpts=PTS/") {
			t.Fatalf("video was retimed: %s", vf)
		}
		af := BuildAudioChain(p)
		if !strings.Contains(af, "asetrate=") || !strings.Contains(af, "aresample=") || !strings.Contains(af, "atempo="+trimFloat(float64(p.Aresample)/p.Asetrate, 6)) || strings.Count(af, "atempo=") != 1 {
			t.Fatalf("duration-neutral pitch compensation missing: %s", af)
		}
		if !reflect.DeepEqual(*p, before) {
			t.Fatal("compose mutated reserved params after hash")
		}
	}
}
