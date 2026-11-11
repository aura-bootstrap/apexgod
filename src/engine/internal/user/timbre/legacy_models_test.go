package timbre

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
)

func TestModelsLegacySeparationFallback(t *testing.T) {
	r := mediaRunner(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := locateSidecar(filepath.Dir(exe)); err == nil {
		t.Skip("test executable has an external sidecar")
	}
	for _, policy := range []string{"dsp", "original"} {
		cfg := config.AudioTimbreCfg{Enabled: true, Fallback: policy}
		cfg.StemSeparation.Enabled = true
		out, rep := Process(context.Background(), r, cfg, "master.mp4", t.TempDir(), "", quiet)
		if out != "master.mp4" || rep.Stage != "separate" || rep.Fallback != policy {
			t.Fatalf("legacy changed: %s %+v", out, rep)
		}
		_, rep, err = ProcessWithModels(context.Background(), r, cfg, "master.mp4", t.TempDir(), "", quiet, nil)
		if err == nil || rep.Stage != "separate" || rep.Fallback != "" {
			t.Fatalf("injected must not fallback: %+v %v", rep, err)
		}
	}
}

func TestModelsPreCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := config.AudioTimbreCfg{Enabled: true}
	cfg.VoiceConversion.Enabled = true
	out, rep, err := ProcessWithModels(ctx, nil, cfg, "master.mp4", t.TempDir(), "", quiet, fakeModels{})
	if out != "master.mp4" || rep.Stage != "separate" || !errors.Is(err, context.Canceled) || rep.Device != "" {
		t.Fatalf("%s %+v %v", out, rep, err)
	}
}
