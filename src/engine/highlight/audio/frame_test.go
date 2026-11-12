package audio

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func analysisTestPCM(samples []int16) PCM {
	return PCM{Format: AnalysisFormat(), Samples: samples, DurationSec: float64(len(samples)) / AnalysisSampleRate}
}

func constantAnalysisSamples(count int, value int16) []int16 {
	samples := make([]int16, count)
	for index := range samples {
		samples[index] = value
	}
	return samples
}

func sineAnalysisSamples(seconds, frequency, amplitude float64) []int16 {
	count := int(math.Round(seconds * AnalysisSampleRate))
	samples := make([]int16, count)
	for index := range samples {
		samples[index] = int16(math.Round(amplitude * math.Sin(2*math.Pi*frequency*float64(index)/AnalysisSampleRate)))
	}
	return samples
}

func TestFramePCMFixed20msMeasurementsAndTail(t *testing.T) {
	samples := make([]int16, 800)
	for index := 0; index < 320; index++ {
		samples[index] = 16384
	}
	for index := 320; index < 640; index++ {
		if index%2 == 0 {
			samples[index] = 10000
		} else {
			samples[index] = -10000
		}
	}
	frames, err := FramePCM(context.Background(), analysisTestPCM(samples))
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 3 {
		t.Fatalf("frame count = %d, want 3", len(frames))
	}
	if frames[0].StartSec != 0 || frames[0].EndSec != 0.02 || frames[1].StartSec != 0.02 || frames[2].EndSec != 0.05 {
		t.Fatalf("frame timeline = %+v", frames)
	}
	if math.Abs(frames[0].RMS-0.5) > 1e-12 || math.Abs(frames[0].DBFS-20*math.Log10(0.5)) > 1e-12 ||
		math.Abs(frames[0].PeakDBFS-20*math.Log10(0.5)) > 1e-12 || frames[0].ZeroCrossingRate != 0 {
		t.Fatalf("constant frame measurements = %+v", frames[0])
	}
	if frames[1].ZeroCrossingRate != 1 || math.Abs(frames[1].RMS-10000.0/32768.0) > 1e-12 {
		t.Fatalf("alternating frame measurements = %+v", frames[1])
	}
	if frames[2].StartSample != 640 || frames[2].EndSample != 800 || frames[2].RMS != 0 ||
		frames[2].DBFS != SilenceDBFS || frames[2].PeakDBFS != SilenceDBFS || !finite(frames[2].DBFS) {
		t.Fatalf("tail frame measurements = %+v", frames[2])
	}
	if _, err := json.Marshal(frames[0]); !errors.Is(err, ErrLocalMediaSerialization) {
		t.Fatalf("local frame escaped into JSON: %v", err)
	}
}

func TestFramePCMRejectsEmptyExcessAndCancellation(t *testing.T) {
	if _, err := FramePCM(context.Background(), analysisTestPCM(nil)); !errors.Is(err, ErrEmptyAudio) {
		t.Fatalf("empty PCM error = %v", err)
	}
	if _, err := FramePCM(context.Background(), analysisTestPCM(make([]int16, 641)), FramingOptions{MaxFrames: 2}); !errors.Is(err, ErrResourceLimit) {
		t.Fatalf("frame limit error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FramePCM(ctx, analysisTestPCM(make([]int16, 320))); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
}
