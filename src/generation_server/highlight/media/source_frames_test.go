package media

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRealSourceFrames(t *testing.T) {
	bin := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if bin == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR")
	}
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mov")
	c := NewClient(filepath.Join(bin, "ffmpeg.exe"), filepath.Join(bin, "ffprobe.exe"), ExecRunner{})
	_, _, err := c.commandRunner().Run(ctx, c.ffmpegPath(), "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=24000/1001:duration=4", "-f", "lavfi", "-i", "sine=duration=4:sample_rate=48000", "-vf", "setpts=PTS+5/TB", "-af", "asetpts=PTS+5/TB", "-c:v", "libx264", "-c:a", "pcm_s16le", "-y", source)
	if err != nil {
		t.Fatal(err)
	}
	w, err := c.SourceFrames(ctx, source, .17, 2.6)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Frames) < 20 || w.OriginSeconds < 4.9 {
		t.Fatalf("bad origin/frames: %+v", w)
	}
	a, b := w.Frames[1], w.Frames[len(w.Frames)-2]
	e := w.Evidence(a, b)
	if err = c.ExportClip(ctx, ExportRequest{SourcePath: source, OutputPath: filepath.Join(dir, "cut.mp4"), StartSec: a.Seconds, EndSec: b.Seconds, SourceCut: e, SourceVersion: w.SourceVersion}); err != nil {
		t.Fatal(err)
	}
}

func TestRealVFRSourceFrames(t *testing.T) {
	bin := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if bin == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR")
	}
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "vfr.mov")
	c := NewClient(filepath.Join(bin, "ffmpeg.exe"), filepath.Join(bin, "ffprobe.exe"), ExecRunner{})
	_, _, err := c.commandRunner().Run(ctx, c.ffmpegPath(), "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=24000/1001:duration=4", "-f", "lavfi", "-i", "sine=duration=4:sample_rate=48000", "-vf", "select='not(eq(mod(n,5),2))'", "-fps_mode", "vfr", "-c:v", "libx264", "-bf", "0", "-c:a", "pcm_s16le", "-y", source)
	if err != nil {
		t.Fatal(err)
	}
	w, err := c.SourceFrames(ctx, source, .17, 2.6)
	if err != nil {
		t.Fatal(err)
	}
	varied := false
	for i := 2; i < len(w.Frames); i++ {
		if w.Frames[i].PTS-w.Frames[i-1].PTS != w.Frames[1].PTS-w.Frames[0].PTS {
			varied = true
		}
	}
	if !varied {
		t.Fatal("fixture not VFR")
	}
	a, b := w.Frames[1], w.Frames[len(w.Frames)-2]
	err = c.ExportClip(ctx, ExportRequest{SourcePath: source, OutputPath: filepath.Join(dir, "cut.mp4"), StartSec: a.Seconds, EndSec: b.Seconds, SourceCut: w.Evidence(a, b), SourceVersion: w.SourceVersion})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSourceFrameParsingRejectsUncertainEvidence(t *testing.T) {
	for _, frames := range []string{
		`[{"pts":100,"duration":40},{"pts":100,"duration":40},{"pts":180,"duration":40}]`,
		`[{"pts":100,"duration":40},{"pts":150,"duration":40},{"pts":190,"duration":40}]`,
		`[{"pts":140,"duration":40},{"pts":100,"duration":40}]`,
		`[{"pts":100,"duration":40}]`,
	} {
		if _, err := parseSourceFrames([]byte(`{"frames":`+frames+`}`), 0.11, 0.17, 1, 1000, 0); err == nil {
			t.Fatalf("accepted uncertain frames %s", frames)
		}
	}
}

func TestSourceFrameParsingFiltersKeyframePrerollAndUsesPTS(t *testing.T) {
	data := []byte(`{"frames":[{"pts":5000,"duration":41},{"pts":5041,"duration":42},{"pts":5083,"duration":67},{"pts":5150,"duration":50},{"pts":5200,"duration":41}]}`)
	got, err := parseSourceFrames(data, .04, .16, 1, 1000, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].PTS != 5041 || got[2].PTS != 5150 {
		t.Fatalf("not exact VFR boundaries: %+v", got)
	}
}
