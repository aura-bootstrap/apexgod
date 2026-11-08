package audio

import (
	"context"
	"errors"
	"math"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func noiseAnalysisSamples(count int, amplitude int16, seed uint32) []int16 {
	samples := make([]int16, count)
	state := seed
	for index := range samples {
		state = 1664525*state + 1013904223
		value := int32(state>>16) % (2*int32(amplitude) + 1)
		samples[index] = int16(value - int32(amplitude))
	}
	return samples
}

func TestNoiseFloorAndVADQuietConstantNoiseAndDynamicSpeech(t *testing.T) {
	quietFrames, err := FramePCM(context.Background(), analysisTestPCM(make([]int16, AnalysisSampleRate)))
	if err != nil {
		t.Fatal(err)
	}
	quietFloor, err := EstimateNoiseFloor(quietFrames)
	if err != nil || quietFloor != SilenceDBFS {
		t.Fatalf("quiet noise floor = %v, %v", quietFloor, err)
	}
	quietVAD, err := DetectVAD(context.Background(), quietFrames)
	if err != nil || len(quietVAD.Speech) != 0 || len(quietVAD.Silence) != 1 {
		t.Fatalf("quiet VAD = %+v, %v", quietVAD, err)
	}

	noise := noiseAnalysisSamples(AnalysisSampleRate, 100, 7)
	noiseFrames, err := FramePCM(context.Background(), analysisTestPCM(noise))
	if err != nil {
		t.Fatal(err)
	}
	noiseVAD, err := DetectVAD(context.Background(), noiseFrames)
	if err != nil || len(noiseVAD.Speech) != 0 {
		t.Fatalf("constant noise became speech: %+v, %v", noiseVAD.Speech, err)
	}

	samples := make([]int16, 0, 3*AnalysisSampleRate)
	samples = append(samples, noiseAnalysisSamples(AnalysisSampleRate, 100, 11)...)
	samples = append(samples, sineAnalysisSamples(0.5, 160, 5000)...)
	samples = append(samples, noiseAnalysisSamples(AnalysisSampleRate, 100, 13)...)
	samples = append(samples, sineAnalysisSamples(0.5, 160, 1000)...)
	samples = append(samples, noiseAnalysisSamples(AnalysisSampleRate/2, 100, 17)...)
	frames, err := FramePCM(context.Background(), analysisTestPCM(samples))
	if err != nil {
		t.Fatal(err)
	}
	result, err := DetectVAD(context.Background(), frames)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Speech) != 2 {
		t.Fatalf("dynamic speech intervals = %+v, thresholds %.2f/%.2f", result.Speech, result.EnterThresholdDBFS, result.ExitThresholdDBFS)
	}
	if !finite(result.NoiseFloorDBFS) || result.NoiseFloorDBFS >= result.EnterThresholdDBFS || result.ExitThresholdDBFS > result.EnterThresholdDBFS {
		t.Fatalf("invalid controlled thresholds: %+v", result)
	}
	if result.Speech[0].EndSec > 2 || result.Speech[1].StartSec < 2.4 {
		t.Fatalf("dynamic loud/quiet speech not distinguished on timeline: %+v", result.Speech)
	}
}

func levelPCM(levels []float64) PCM {
	samples := make([]int16, 0, len(levels)*320)
	for _, level := range levels {
		amplitude := int16(math.Round(math.Pow(10, level/20) * 32768))
		samples = append(samples, constantAnalysisSamples(320, amplitude)...)
	}
	return analysisTestPCM(samples)
}

func repeatedLevels(level float64, count int) []float64 {
	levels := make([]float64, count)
	for index := range levels {
		levels[index] = level
	}
	return levels
}

func TestVADHysteresisShortBurstMergeAndTail(t *testing.T) {
	levels := make([]float64, 0)
	levels = append(levels, repeatedLevels(-100, 5)...)
	levels = append(levels, repeatedLevels(-10, 2)...) // isolated short burst
	levels = append(levels, repeatedLevels(-100, 5)...)
	levels = append(levels, repeatedLevels(-15, 4)...)
	levels = append(levels, repeatedLevels(-100, 2)...) // short gap is merged
	levels = append(levels, repeatedLevels(-15, 4)...)
	levels = append(levels, repeatedLevels(-100, 6)...)
	levels = append(levels, repeatedLevels(-15, 6)...) // active at EOF
	frames, err := FramePCM(context.Background(), levelPCM(levels))
	if err != nil {
		t.Fatal(err)
	}
	result, err := DetectVAD(context.Background(), frames, VADOptions{
		AbsoluteEnterDBFS: -30, AbsoluteExitDBFS: -45,
		EnterFrames: 2, ExitFrames: 2, MinSpeechDurationSec: 0.10, MergeSpeechGapSec: 0.05,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Speech) != 2 {
		t.Fatalf("hysteresis speech = %+v", result.Speech)
	}
	if math.Abs(result.Speech[0].StartSec-0.24) > 1e-9 || result.Speech[0].EndSec-result.Speech[0].StartSec > 0.30 {
		t.Fatalf("short burst was not removed or short gap not merged: %+v", result.Speech)
	}
	if got, want := result.Speech[len(result.Speech)-1].EndSec, frames[len(frames)-1].EndSec; got != want {
		t.Fatalf("tail speech end = %v, want %v", got, want)
	}
	previousEnd := 0.0
	for _, interval := range result.Silence {
		if err := interval.Validate(); err != nil || interval.StartSec < previousEnd {
			t.Fatalf("unstable silence intervals: %+v", result.Silence)
		}
		previousEnd = interval.EndSec
	}
}

func TestDerivePausesThresholdBoundaryAndInvalidSpeech(t *testing.T) {
	speech := []domain.AudioInterval{{StartSec: 0, EndSec: 1}, {StartSec: 1.5, EndSec: 2}, {StartSec: 2.3, EndSec: 3}}
	pauses, err := DerivePauses(speech, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if len(pauses) != 1 || pauses[0].StartSec != 1 || pauses[0].EndSec != 1.5 {
		t.Fatalf("pauses = %+v", pauses)
	}
	for _, pause := range pauses {
		for _, interval := range speech {
			if pause.StartSec < interval.EndSec && pause.EndSec > interval.StartSec {
				t.Fatalf("pause overlaps speech: %+v / %+v", pause, interval)
			}
		}
	}
	empty, err := DerivePauses([]domain.AudioInterval{{StartSec: 0, EndSec: 1}, {StartSec: 1, EndSec: 2}}, 0)
	if err != nil || len(empty) != 0 {
		t.Fatalf("contiguous speech pauses = %+v, %v", empty, err)
	}
	if _, err := DerivePauses([]domain.AudioInterval{{StartSec: 0, EndSec: 2}, {StartSec: 1, EndSec: 3}}, 0.2); !errors.Is(err, ErrTimeline) {
		t.Fatalf("overlap protection error = %v", err)
	}
	if _, err := DerivePauses(speech, math.NaN()); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("non-finite threshold error = %v", err)
	}
}

func TestNoSpeechEvidenceRequiresCompleteReliableVAD(t *testing.T) {
	analyzer := NewSignalAnalyzer()
	analysis, err := analyzer.analyzePCM(context.Background(), 2, analysisTestPCM(make([]int16, AnalysisSampleRate/2)), nil)
	if err != nil {
		t.Fatal(err)
	}
	evidence := NoSpeechEvidenceFor(analysis)
	if !evidence.ConfirmsNoSpeech() || evidence.Backend != EnergyVADBackend || analysis.NoSpeechEvidence == nil {
		t.Fatalf("complete silence evidence = %+v / %+v", evidence, analysis.NoSpeechEvidence)
	}

	partial := analysis
	partial.Coverage.EndSec /= 2
	if NoSpeechEvidenceFor(partial) != nil {
		t.Fatal("partial VAD coverage confirmed no speech")
	}
	unreliable := analysis
	unreliable.VAD.Reliable = false
	if NoSpeechEvidenceFor(unreliable) != nil {
		t.Fatal("unreliable VAD confirmed no speech")
	}
	speech := analysis
	speech.Speech = []domain.AudioInterval{{StartSec: 0, EndSec: 0.1}}
	if NoSpeechEvidenceFor(speech) != nil {
		t.Fatal("speech-bearing analysis confirmed no speech")
	}
	withoutFrames := analysis
	withoutFrames.Frames = nil
	if NoSpeechEvidenceFor(withoutFrames) != nil {
		t.Fatal("missing frame coverage confirmed no speech")
	}

	if _, err := analyzer.analyzePCM(context.Background(), 2, analysisTestPCM(nil), nil); !errors.Is(err, ErrEmptyAudio) {
		t.Fatalf("empty analysis error = %v", err)
	}
	emptyWhisper := domain.Transcript{}
	if emptyWhisper.ConfirmedNoSpeech || emptyWhisper.NoSpeechEvidence != nil {
		t.Fatal("empty Whisper output synthesized no-speech evidence")
	}
	if NoSpeechEvidenceFor(AudioAnalysis{}) != nil {
		t.Fatal("failed/zero analysis confirmed no speech")
	}
}
