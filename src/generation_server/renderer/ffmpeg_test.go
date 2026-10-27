package renderer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/sliceplan"
)

func rendererPlan() *sliceplan.Plan {
	return &sliceplan.Plan{
		SchemaVersion: sliceplan.SchemaVersion,
		Materials:     []sliceplan.Material{{ID: "a"}, {ID: "b"}},
		Operations: []sliceplan.Operation{
			{Type: sliceplan.OperationTrim, MaterialID: "a", StartMS: 100, EndMS: 1100},
			{Type: sliceplan.OperationTrim, MaterialID: "b", StartMS: 0, EndMS: 500},
		},
		Output: sliceplan.Output{Width: 64, Height: 64, FPS: 10, Format: "mp4"},
	}
}

func rendererLimits() sliceplan.Limits {
	return sliceplan.Limits{
		MaxMaterials: 4, MaxSourceDurationMS: 10000, MaxSegments: 8,
		MaxTotalDurationMS: 10000, MaxWidth: 128, MaxHeight: 128, MaxFPS: 30,
	}
}

func TestBuildArgsUsesControlledArgv(t *testing.T) {
	inputs := map[string]string{
		"a": `C:\media\a; calc.exe`,
		"b": `$(touch hacked)`,
	}
	output := `output & whoami.mp4`
	args, err := BuildArgs(rendererPlan(), inputs, output, map[string]int64{"a": 5000, "b": 2000}, rendererLimits())
	if err != nil {
		t.Fatal(err)
	}
	if args[len(args)-1] != output {
		t.Fatalf("output is not the final argv: %#v", args)
	}
	inputCount := 0
	filter := ""
	for index, arg := range args {
		if arg == "-i" {
			inputCount++
			if index+1 >= len(args) || (args[index+1] != inputs["a"] && args[index+1] != inputs["b"]) {
				t.Fatalf("unsafe/unexpected input argv at %d: %#v", index, args)
			}
		}
		if arg == "-filter_complex" && index+1 < len(args) {
			filter = args[index+1]
		}
	}
	if inputCount != 2 || filter == "" {
		t.Fatalf("missing controlled inputs/filter: %#v", args)
	}
	for _, injected := range []string{"calc.exe", "touch hacked", "whoami", "$(", `C:\`} {
		if strings.Contains(filter, injected) {
			t.Fatalf("local path/shell text leaked into filter %q", filter)
		}
	}
	if !strings.Contains(filter, "trim=start=0.100:end=1.100") || !strings.Contains(filter, "concat=n=2:v=1:a=0") {
		t.Fatalf("unexpected controlled filter %q", filter)
	}
}

func TestBuildArgsRejectsInvalidPlansAndPaths(t *testing.T) {
	unknown := rendererPlan()
	unknown.Operations[0].Type = "exec"
	if _, err := BuildArgs(unknown, map[string]string{"a": "a.mp4", "b": "b.mp4"}, "out.mp4", map[string]int64{"a": 5000, "b": 2000}, rendererLimits()); err == nil {
		t.Fatal("unknown operation reached argv construction")
	}
	beyond := rendererPlan()
	beyond.Operations[0].EndMS = 5001
	if _, err := BuildArgs(beyond, map[string]string{"a": "a.mp4", "b": "b.mp4"}, "out.mp4", map[string]int64{"a": 5000, "b": 2000}, rendererLimits()); err == nil {
		t.Fatal("time overrun reached argv construction")
	}
	if _, err := BuildArgs(rendererPlan(), map[string]string{"a": "a.mp4", "b": "b.mp4"}, "a.mp4", map[string]int64{"a": 5000, "b": 2000}, rendererLimits()); err == nil {
		t.Fatal("input overwrite was accepted")
	}
	if _, err := BuildArgs(rendererPlan(), map[string]string{"a": "a.mp4", "b": "b.mp4", "extra": "extra.mp4"}, "out.mp4", map[string]int64{"a": 5000, "b": 2000}, rendererLimits()); err == nil {
		t.Fatal("undeclared local input was accepted")
	}
	var nilPlan *sliceplan.Plan
	if _, err := BuildArgs(nilPlan, nil, "out.mp4", nil, rendererLimits()); err == nil {
		t.Fatal("nil plan was accepted")
	}
}

func TestRenderRejectsBeforeMediaProcess(t *testing.T) {
	plan := rendererPlan()
	plan.Operations[0].Type = "shell"
	renderer := Renderer{FFmpegPath: "missing-ffmpeg-must-not-run", FFprobePath: "missing-ffprobe-must-not-run"}
	err := renderer.Render(context.Background(), plan, map[string]string{"a": "a", "b": "b"}, "out.mp4", rendererLimits())
	if err == nil || !strings.Contains(err.Error(), "unknown operation") {
		t.Fatalf("malicious plan did not fail before process execution: %v", err)
	}
}

func TestBundledFFmpegIntegration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("repository integration binary is Windows ffmpeg.exe")
	}
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate renderer test")
	}
	moduleRoot := filepath.Dir(filepath.Dir(filename))
	ffmpeg := filepath.Join(moduleRoot, "..", "user_client", "backend", "bin", "ffmpeg.exe")
	ffprobe := filepath.Join(moduleRoot, "..", "user_client", "backend", "bin", "ffprobe.exe")
	for _, binary := range []string{ffmpeg, ffprobe} {
		if _, err := os.Stat(binary); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				t.Skipf("bundled ffmpeg tools not present: %v", err)
			}
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	temporary := t.TempDir()
	input := filepath.Join(temporary, "input.mp4")
	output := filepath.Join(temporary, "output.mp4")
	generate := exec.CommandContext(ctx, ffmpeg,
		"-y", "-f", "lavfi", "-i", "testsrc=size=64x64:rate=10",
		"-t", "2", "-an", "-c:v", "libx264", "-pix_fmt", "yuv420p", input,
	)
	if combined, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generate integration input: %v\n%s", err, combined)
	}
	plan := &sliceplan.Plan{
		SchemaVersion: sliceplan.SchemaVersion, Materials: []sliceplan.Material{{ID: "source"}},
		Operations: []sliceplan.Operation{{Type: sliceplan.OperationTrim, MaterialID: "source", StartMS: 250, EndMS: 1250}},
		Output:     sliceplan.Output{Width: 64, Height: 64, FPS: 10, Format: "mp4"},
	}
	renderer := Renderer{FFmpegPath: ffmpeg, FFprobePath: ffprobe}
	if err := renderer.Render(ctx, plan, map[string]string{"source": input}, output, rendererLimits()); err != nil {
		t.Fatalf("render with bundled ffmpeg: %v", err)
	}
	header, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(header) < 12 || string(header[4:8]) != "ftyp" {
		t.Fatalf("output is not an MP4 file (%d bytes)", len(header))
	}
	duration, err := renderer.probe(ctx, output)
	if err != nil {
		t.Fatal(err)
	}
	if duration < 900 || duration > 1100 {
		t.Fatalf("rendered duration = %dms, want approximately 1000ms", duration)
	}
}
