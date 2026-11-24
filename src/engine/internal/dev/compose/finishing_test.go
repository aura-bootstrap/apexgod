package compose

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/shared/fusion"
)

func TestFinishGraphOrdersBookendsAndDelaysBodyTemplate(t *testing.T) {
	p := &finishPlan{intro: &finishMedia{path: "intro.mp4", duration: 1, audio: true}, outro: &finishMedia{path: "outro.mp4", duration: 2}, template: "alpha.png", templateW: 80, templateH: 60, anim: fusion.NewAnimation(1), skip: 0.5, opacity: 0.25}
	body := finishMedia{path: "body.mp4", duration: 3.24, width: 320, height: 240, fps: "25/1", audio: true}
	cfg := configfixture.FullConfig()
	args, total := buildFinishArgs(p, body, baseParams(), cfg, "libx264", "fast", "result.mp4")
	got := strings.Join(args, " ")
	if total != 6.24 {
		t.Fatalf("duration=%v", total)
	}
	for _, want := range []string{"loop=loop=-1:size=1", "fps=15", "rotate='", "crop=80:60:", "colorchannelmixer=aa=0.250000000", "setpts=PTS+0.500000000/TB", "[v1][a1][vbody][a0][v2][a2]concat=n=3:v=1:a=1", "anullsrc=", "force_original_aspect_ratio=decrease", "-t 6.240000000"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "[3:a") {
		t.Fatal("template audio must not be included")
	}
	cfg.Overlay.TemplateFusion.Mode = "mode2"
	args, _ = buildFinishArgs(p, body, baseParams(), cfg, "libx264", "fast", "result.mp4")
	if want := fmt.Sprintf("noise=alls=%d:allf=t+u:all_seed=%d", p.anim.NoiseLevel, p.anim.NoiseSeed); !strings.Contains(strings.Join(args, " "), want) {
		t.Fatalf("mode2 missing deterministic noise %q", want)
	}
	cfg.Overlay.TemplateFusion.Mode = "mode1"
	p.skip = 100
	args, _ = buildFinishArgs(p, body, baseParams(), cfg, "libx264", "fast", "result.mp4")
	if strings.Contains(strings.Join(args, " "), "loop=loop") {
		t.Fatal("skip covering body should omit template")
	}
}
func TestPrepareFinishingDisabledAndMissingFiles(t *testing.T) {
	cfg := configfixture.FullConfig()
	cfg.Overlay.TemplateFusion.Enabled = false
	ctx := context.Background()
	got, err := PrepareFinishing(ctx, cfg)
	if err != nil || got != ctx {
		t.Fatalf("disabled: %v", err)
	}
	cfg.Master.Bookends.IntroEnabled = true
	cfg.Master.Bookends.IntroPath = filepath.Join(t.TempDir(), "missing.mp4")
	if _, err := PrepareFinishing(ctx, cfg); err == nil {
		t.Fatal("missing intro accepted")
	}
	for _, path := range []string{"https://example.invalid/a.mp4", `\\server\share\clip.mp4`} {
		if localMediaFile(path) == nil {
			t.Fatal("nonlocal media accepted")
		}
	}
}
func TestFinishRejectsSourceOutputCollisionBeforeOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keep.mp4")
	if err := os.WriteFile(path, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := configfixture.FullConfig()
	cfg.Overlay.TemplateFusion.Enabled = false
	cfg.Master.Bookends.IntroEnabled = true
	cfg.Master.Bookends.IntroPath = path
	_, err := prepareFinishPlan(context.Background(), nil, cfg, 1, "master.mp4", path)
	if err == nil || !IsFinishingError(err) || !strings.Contains(err.Error(), "相同") {
		t.Fatalf("collision: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "untouched" {
		t.Fatal("source changed")
	}
}

func TestFinishTemplatesFollowVersionOrder(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.png", "b.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := configfixture.FullConfig()
	cfg.Overlay.TemplateFusion.Enabled = true
	pool, err := fusion.NewPool(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &finishSession{pool: pool, selected: make(map[int]string)}
	three := s.selectTemplate(3)
	one := s.selectTemplate(1)
	two := s.selectTemplate(2)
	if one == two || two == three {
		t.Fatalf("out-of-order worker arrival repeated adjacent templates: %q %q %q", one, two, three)
	}
	if three != s.selectTemplate(3) {
		t.Fatal("retry changed template")
	}
}

func TestPrepareBundledModesAndMissingPackage(t *testing.T) {
	root := t.TempDir()
	fusion.SetAssetsRoot(filepath.Join(root, "data", "template_fusion"))
	t.Cleanup(func() { fusion.SetAssetsRoot("") })
	cfg := configfixture.FullConfig()
	cfg.Overlay.TemplateFusion.Enabled = true
	for _, mode := range []string{"mode1", "mode2"} {
		cfg.Overlay.TemplateFusion.Mode = mode
		if _, err := prepareFinishingAt(context.Background(), cfg, root); err == nil || !strings.Contains(err.Error(), "完整程序包") {
			t.Fatalf("missing bundle should give actionable error: %v", err)
		}
		directory, _ := fusion.BundledDirectory(root, mode)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		expected := filepath.Join(directory, mode+".png")
		if err := os.WriteFile(expected, []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, err := prepareFinishingAt(context.Background(), cfg, root)
		if err != nil {
			t.Fatal(err)
		}
		if got := ctx.Value(finishSessionKey{}).(*finishSession).selectTemplate(1); got != expected {
			t.Fatalf("wrong mode template: %q", got)
		}
	}
}
