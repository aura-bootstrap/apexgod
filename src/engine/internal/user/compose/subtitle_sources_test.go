package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/user/dedup"
)

func TestUniqueSubtitleTargetSkipsWholeArtifactGroup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "movie.mp4")
	for _, name := range []string{"movie.ass", "movie-2.subtitle-report.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("existing"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := subtitleproc.Config{Mode: subtitleproc.ModeRemaster, Output: subtitleproc.OutputConfig{WriteASS: true, WriteSRT: true}}
	got, err := uniqueSubtitleTarget(target, cfg)
	if err != nil || got != filepath.Join(dir, "movie-3.mp4") {
		t.Fatalf("target=%q err=%v", got, err)
	}
}

func TestUniqueSubtitleTargetRemoveIgnoresTextSidecars(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "movie.mp4")
	if err := os.WriteFile(filepath.Join(dir, "movie.srt"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := uniqueSubtitleTarget(target, subtitleproc.Config{Mode: subtitleproc.ModeRemove})
	if err != nil || got != target {
		t.Fatalf("target=%q err=%v", got, err)
	}
}

func TestSubtitleSourcesNilKeepsOriginalPipeline(t *testing.T) {
	p := &dedup.Params{HeadCut: 3, TargetDuration: 8}
	got, path := (*subtitleSources)(nil).apply(p, "master.mp4")
	if got != p || path != "master.mp4" {
		t.Fatalf("nil source changed pipeline: %#v %q", got, path)
	}
}

func TestSubtitleSourcesSingleUsesZeroBasedCleanMedia(t *testing.T) {
	p := &dedup.Params{HeadCut: 7, TargetDuration: 12}
	sources := &subtitleSources{prepared: &subtitleproc.Prepared{Sources: []subtitleproc.SourceMedia{{Path: "clean.mp4", SourceStart: 7, SourceEnd: 19}}}}
	got, path := sources.apply(p, "master.mp4")
	if path != "clean.mp4" || got.HeadCut != 0 || got.TargetDuration != 12 || got.FullDuration != 12 {
		t.Fatalf("unexpected clean input: %#v %q", got, path)
	}
	if p.HeadCut != 7 || p.FullDuration != 0 {
		t.Fatalf("original params mutated: %#v", p)
	}
}

func TestSubtitleSourcesPreserveNominalSegmentsAndTransitionOffsets(t *testing.T) {
	p := &dedup.Params{FPS: "25", Segments: []dedup.Segment{{Start: 0, Dur: 10}, {Start: 9, Dur: 10}}, Transitions: []dedup.Transition{{AfterSeg: 0, Kind: "fade", Frames: 25}}}
	sources := &subtitleSources{prepared: &subtitleproc.Prepared{Sources: []subtitleproc.SourceMedia{
		{Path: "clean-a.mp4", SourceStart: 0, SourceEnd: 10},
		{Path: "clean-b.mp4", SourceStart: 8, SourceEnd: 19},
	}}}
	got, _ := sources.apply(p, "master.mp4")
	if got.Segments[1].Start != 9 || got.Segments[1].Dur != 10 {
		t.Fatalf("nominal segment changed: %#v", got.Segments[1])
	}
	args := strings.Join(transitionInputs(transitionWindows(got), "master.mp4"), " ")
	for _, want := range []string{"clean-a.mp4", "clean-b.mp4", "-ss 0", "-t 11"} {
		if !strings.Contains(args, want) {
			t.Fatalf("transition args %q missing %q", args, want)
		}
	}
	if strings.Contains(args, "master.mp4") || strings.Contains(args, "-ss 8") {
		t.Fatalf("clean windows were shifted twice: %s", args)
	}
}

func TestSubtitleSourcesWriteMixedPathConcatAndAudioInputs(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "parts.ffconcat")
	segments := []dedup.Segment{
		{Start: 2, Dur: 4, Path: "clean-a.mp4", InputDur: 4},
		{Start: 9, Dur: 5, Path: "clean-b.mp4", InputDur: 5},
	}
	if err := writeSegmentList(list, "master.mp4", segments); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"clean-a.mp4", "clean-b.mp4", "inpoint 0", "outpoint 4", "outpoint 5"} {
		if !strings.Contains(text, want) {
			t.Fatalf("concat list missing %q:\n%s", want, text)
		}
	}
	audio := strings.Join(segmentsAudioInputs(&dedup.Params{Segments: segments}, "master.mp4"), " ")
	if strings.Contains(audio, "master.mp4") || !strings.Contains(audio, "clean-b.mp4") {
		t.Fatalf("audio did not use clean media: %s", audio)
	}
}
