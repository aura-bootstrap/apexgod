package subtitleproc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecore/media"
)

type countingCleaner struct{ calls int }

func (c *countingCleaner) Remove(context.Context, CleanRequest, CleanOptions, func(float64)) (CleanReport, error) {
	c.calls++
	return CleanReport{Engine: "legacy"}, nil
}

type fakeCenterCleaner struct {
	calls    int
	mode     string
	ocr      string
	identity string
	err      error
}

func (c *fakeCenterCleaner) SubtitleResourceIdentity() string { return c.identity }
func (c *fakeCenterCleaner) RemoveVideo(ctx context.Context, input, output, mode, ocr string, band float64, progress func(float64) error) error {
	c.calls++
	c.mode, c.ocr = mode, ocr
	if c.err != nil {
		return c.err
	}
	if progress != nil {
		if err := progress(.5); err != nil {
			return err
		}
	}
	return os.WriteFile(output, []byte("video"), 0600)
}

func routingFixture(t *testing.T, center *fakeCenterCleaner) (*RoutingCleaner, *countingCleaner, CleanRequest) {
	t.Helper()
	core := &countingCleaner{}
	cleaner := &RoutingCleaner{Core: core, Center: center}
	cleaner.runFFmpeg = func(ctx context.Context, args ...string) error {
		if len(args) > 0 && filepath.Ext(args[len(args)-1]) == ".mp4" {
			return os.WriteFile(args[len(args)-1], []byte("input"), 0600)
		}
		return nil
	}
	cleaner.probe = func(context.Context, string) (*media.MediaInfo, error) {
		return &media.MediaInfo{Duration: 2}, nil
	}
	dir := t.TempDir()
	return cleaner, core, CleanRequest{Input: filepath.Join(dir, "source.mp4"), Output: filepath.Join(dir, "output.mp4"), WorkDir: dir, SourceStart: 1, SourceEnd: 3}
}

func TestRoutingCleanerEmptyModeKeepsLegacyCore(t *testing.T) {
	cleaner, core, req := routingFixture(t, &fakeCenterCleaner{identity: "remove"})
	report, err := cleaner.Remove(context.Background(), req, CleanOptions{}, nil)
	if err != nil || report.Engine != "legacy" || core.calls != 1 {
		t.Fatalf("legacy route: report=%+v calls=%d err=%v", report, core.calls, err)
	}
}

func TestRoutingCleanerModelModesNeverFallBack(t *testing.T) {
	for _, mode := range []string{"sttn-auto", "sttn-det", "lama", "propainter", "opencv"} {
		t.Run(mode, func(t *testing.T) {
			center := &fakeCenterCleaner{identity: "remove"}
			cleaner, core, req := routingFixture(t, center)
			var stages []string
			report, err := cleaner.RemoveStructured(context.Background(), req, CleanOptions{InpaintMode: mode, OCRModel: "PP_OCRv5_SERVER", BandStart: .75}, func(update Progress) {
				stages = append(stages, update.StageID)
			})
			if err != nil {
				t.Fatal(err)
			}
			if center.calls != 1 || core.calls != 0 || center.mode != mode || center.ocr != "PP_OCRv5_SERVER" {
				t.Fatalf("center=%d core=%d mode=%q ocr=%q", center.calls, core.calls, center.mode, center.ocr)
			}
			if report.Engine != "model-center/vsr-runner" || report.AlgorithmVersion != "subtitle_remove/v1" || report.OutputDuration != 2 {
				t.Fatalf("report = %+v", report)
			}
			if len(stages) < 4 || stages[0] != StageDetect || stages[len(stages)-1] != StageRepair {
				t.Fatalf("stages = %v", stages)
			}
		})
	}
}

func TestRoutingCleanerRejectsUnknownAndFailedCenterWithoutCore(t *testing.T) {
	center := &fakeCenterCleaner{identity: "remove", err: errors.New("subtitle_remove_failed")}
	cleaner, core, req := routingFixture(t, center)
	if _, err := cleaner.Remove(context.Background(), req, CleanOptions{InpaintMode: "unknown", OCRModel: "PP_OCRv5_SERVER"}, nil); err == nil {
		t.Fatal("expected unknown mode failure")
	}
	if center.calls != 0 || core.calls != 0 {
		t.Fatal("unknown mode reached a backend")
	}
	if _, err := cleaner.Remove(context.Background(), req, CleanOptions{InpaintMode: "lama", OCRModel: "PP_OCRv5_SERVER"}, nil); err == nil {
		t.Fatal("expected center failure")
	}
	if center.calls != 1 || core.calls != 0 {
		t.Fatal("center failure fell back to core")
	}
}

func TestRemoveCacheIdentityTracksCenterBinding(t *testing.T) {
	center := &fakeCenterCleaner{identity: "binding-a"}
	cleaner, _, _ := routingFixture(t, center)
	processor := &Processor{Cleaner: cleaner, ResourceRevision: "base"}
	req := Request{Config: Config{Mode: ModeRemove, Detection: DetectionConfig{InpaintMode: "sttn-auto"}}}
	first, err := processor.cacheResourceRevision(req)
	if err != nil {
		t.Fatal(err)
	}
	center.identity = "binding-b"
	second, err := processor.cacheResourceRevision(req)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || first == "base" {
		t.Fatalf("identity did not change: %q %q", first, second)
	}
	req.Config.Detection.InpaintMode = ""
	legacy, err := processor.cacheResourceRevision(req)
	if err != nil || legacy != "base" {
		t.Fatalf("legacy revision = %q, %v", legacy, err)
	}
}
