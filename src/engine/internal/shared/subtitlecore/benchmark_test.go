package subtitlecore

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func decodeRGB(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	im, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return im
}

func meanRGBDifference(a, b image.Image) float64 {
	if a.Bounds() != b.Bounds() {
		return 256
	}
	var total, count int64
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			for _, delta := range []int64{int64(ar>>8) - int64(br>>8), int64(ag>>8) - int64(bg>>8), int64(ab>>8) - int64(bb>>8)} {
				if delta < 0 {
					delta = -delta
				}
				total += delta
				count++
			}
		}
	}
	if count == 0 {
		return 256
	}
	return float64(total) / float64(count)
}

func TestRealSyntheticSubtitleGTBenchmark(t *testing.T) {
	ffmpeg, _ := bundledBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	input := makeRealSubtitleClip(t, ctx, ffmpeg, dir)
	output := filepath.Join(dir, "benchmark-clean.mp4")
	report, err := Remove(ctx, RemoveRequest{Input: input, Output: output, SourceStart: .3, SourceEnd: 1.7, WorkDir: dir}, testRemoveOptions(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Detection.Frames == 0 {
		t.Fatal("GT benchmark decoded no frames")
	}
	recall := float64(report.Detection.TextFrames) / float64(report.Detection.Frames)
	if recall < .9 || report.RepairedFrames == 0 {
		t.Fatalf("GT detection/repair regression: recall=%.3f repaired_frames=%d", recall, report.RepairedFrames)
	}
	risks, err := Verify(ctx, output, testRemoveOptions())
	if err != nil {
		t.Fatal(err)
	}
	sourceFrame := filepath.Join(dir, "source-outside.png")
	outputFrame := filepath.Join(dir, "output-outside.png")
	for _, item := range []struct {
		input, seek, output string
	}{{input, "0.3", sourceFrame}, {output, "0", outputFrame}} {
		if err := runRealFFmpeg(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", item.seek, "-i", item.input, "-frames:v", "1", "-vf", "crop=160:69:0:0", item.output); err != nil {
			t.Fatal(err)
		}
	}
	outsideDifference := meanRGBDifference(decodeRGB(t, sourceFrame), decodeRGB(t, outputFrame))
	if outsideDifference > 12 {
		t.Fatalf("mask-external pixels changed excessively: %.3f", outsideDifference)
	}
	pcm := filepath.Join(dir, "output.pcm")
	if err := runRealFFmpeg(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", output, "-map", "0:a:0", "-f", "s16le", "-ac", "1", "-ar", "16000", pcm); err != nil {
		t.Fatal(err)
	}
	samples, err := os.ReadFile(pcm)
	if err != nil {
		t.Fatal(err)
	}
	nonzero := 0
	for _, value := range samples {
		if value != 0 {
			nonzero++
		}
	}
	if len(samples) < 32000 || nonzero*20 < len(samples) {
		t.Fatalf("output audio missing or silent: bytes=%d nonzero=%d", len(samples), nonzero)
	}
	benchmark := struct {
		Schema                  string  `json:"schema"`
		GTTextFrameRecall       float64 `json:"gt_text_frame_recall"`
		RepairedFrames          int     `json:"repaired_frames"`
		MeanRepairCoverage      float64 `json:"mean_repair_coverage"`
		ResidualRiskCount       int     `json:"residual_risk_count"`
		ResidualVerifyFindings  int     `json:"residual_verify_findings"`
		MaskExternalMeanRGBDiff float64 `json:"mask_external_mean_rgb_diff"`
		AudioPCMBytes           int     `json:"audio_pcm_bytes"`
		Report                  any     `json:"remove_report"`
	}{"subtitle-gt-benchmark/v1", recall, report.RepairedFrames, report.MeanCoverage, len(report.ResidualRisk), len(risks), outsideDifference, len(samples), report}
	raw, err := json.MarshalIndent(benchmark, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := output + ".gt-benchmark.json"
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(path)
	if err != nil || len(encoded) == 0 {
		t.Fatalf("benchmark report unavailable: %v", err)
	}
	fmt.Printf("GT recall=%.3f coverage=%.3f residual=%d outside_diff=%.3f audio_bytes=%d\n", recall, report.MeanCoverage, len(risks), outsideDifference, len(samples))
}
