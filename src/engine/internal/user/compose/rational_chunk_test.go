package compose

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config/configfixture"
)

func TestRationalChunkFrameGrid(t *testing.T) {
	p := baseParams()
	p.FPS, p.FullDuration, p.Atempo = "24000/1001", 20, 1
	p.FPSInterp, p.FPSInterpMode, p.BlackRatio, p.BlackSeed = true, "black", 0.2, 1000
	before := *p
	c := configfixture.FullConfig()
	const fps = 24000.0 / 1001
	for i := 0; i < 3; i++ {
		args := buildChunkArgs(p, c, "libx264", "ultrafast", "master.mp4", "chunk.mp4", TextLayers{}, i, 3, 20)
		start, dur := chunkTiling(i, 3, 20, fps)
		if i == 2 {
			dur += 0.5
		}
		joined := strings.Join(args, " ")
		for _, want := range []string{
			"-ss " + trimFloat(start, 3), "-t " + trimFloat(dur, 3),
			"setpts=PTS+" + trimFloat(start, 6) + "/TB,",
			fmt.Sprintf("random(n+%d)", 1000+int64(math.Round(start*fps))),
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("chunk %d missing %s in %s", i, want, joined)
			}
		}
	}
	if !reflect.DeepEqual(*p, before) {
		t.Fatal("chunk builder mutated params")
	}
}
