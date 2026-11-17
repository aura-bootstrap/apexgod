package compose

import (
	"testing"

	"fengshen-slicer/engine/internal/user/config/configfixture"
)

func TestFullModeCPUAndGPUReadToEOF(t *testing.T) {
	cfg := configfixture.FullConfig()
	cfg.Encoding.GPUColorPipeline.Enabled = false
	for _, duration := range []float64{0.04, 0.48, 1.04, 981.4} {
		p := baseParams()
		p.FullDuration = duration
		p.HeadCut = 0
		p.TargetDuration = int(duration)
		cases := map[string][]string{
			"cpu": BuildArgs(p, cfg, "master.mp4", "out.mp4", t.TempDir(), TextLayers{}),
			"gpu": buildGPUArgs(p, cfg, "h264_nvenc", "p4", "master.mp4", "out.mp4", TextLayers{}, "kernel.cl"),
		}
		for name, args := range cases {
			foundInput := false
			for i, arg := range args {
				switch arg {
				case "-ss", "-t", "-to", "-shortest":
					t.Fatalf("%s full duration %v must read to EOF; unexpected %s: %v", name, duration, arg, args)
				case "-i":
					foundInput = i+1 < len(args) && args[i+1] == "master.mp4"
				}
			}
			if !foundInput {
				t.Fatalf("%s missing master input: %v", name, args)
			}
		}
	}
}

func TestWindowInputStillUsesRequestedInterval(t *testing.T) {
	args := sourceInputArgs(baseParams(), "master.mp4")
	want := []string{"-ss", "1.234", "-t", "980", "-i", "master.mp4"}
	if len(args) != len(want) {
		t.Fatalf("window input changed: %v", args)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("window input changed: %v", args)
		}
	}
}
