package audio

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestBoundedPitchMedianP90AndContextChange(t *testing.T) {
	samples := make([]int16, 0, 3*AnalysisSampleRate)
	samples = append(samples, sineAnalysisSamples(1, 180, 10000)...)
	samples = append(samples, sineAnalysisSamples(1, 240, 10000)...)
	samples = append(samples, sineAnalysisSamples(1, 180, 10000)...)
	pcm := analysisTestPCM(samples)
	frames, err := FramePCM(context.Background(), pcm)
	if err != nil {
		t.Fatal(err)
	}
	pitched, err := EstimatePitch(context.Background(), pcm, frames)
	if err != nil {
		t.Fatal(err)
	}
	valid := 0
	for _, frame := range pitched {
		if frame.PitchValid {
			valid++
			if !finite(frame.PitchHz) || frame.PitchHz < 70 || frame.PitchHz > 350 || frame.PitchConfidence <= 0 {
				t.Fatalf("invalid bounded pitch frame: %+v", frame)
			}
		}
	}
	if valid < 100 {
		t.Fatalf("voiced pitch frames = %d, want at least 100", valid)
	}
	request := CandidateMetricRequest{
		Window:        domain.AudioInterval{StartSec: 1, EndSec: 2},
		EligibleUnits: []domain.SpeechUnit{{ID: "U002", StartSec: 1, EndSec: 2, Text: "四个字符"}},
		ContextUnits: []domain.SpeechUnit{
			{ID: "U001", StartSec: 0, EndSec: 1, Text: "前文"},
			{ID: "U003", StartSec: 2, EndSec: 3, Text: "后文"},
		},
		TextSource: "whisper-cli:test",
	}
	metrics, err := CalculateCandidateMetrics(pitched, fullSpeech(3), request)
	if err != nil {
		t.Fatal(err)
	}
	if !metrics.Pitch.Available || math.Abs(*metrics.Pitch.MedianHz-240) > 1.5 ||
		math.Abs(*metrics.Pitch.P90Hz-240) > 2 || math.Abs(*metrics.Pitch.ChangeHz-60) > 2 {
		t.Fatalf("bounded pitch metrics = %+v", metrics.Pitch)
	}
}

func TestPitchUnavailableForSilenceNoiseAndLowConfidence(t *testing.T) {
	for _, test := range []struct {
		name    string
		samples []int16
	}{
		{name: "silence", samples: make([]int16, AnalysisSampleRate)},
		{name: "high zero crossing noise", samples: func() []int16 {
			samples := make([]int16, AnalysisSampleRate)
			for index := range samples {
				if index%2 == 0 {
					samples[index] = 16000
				} else {
					samples[index] = -16000
				}
			}
			return samples
		}()},
		{name: "low periodic confidence", samples: func() []int16 {
			samples := make([]int16, AnalysisSampleRate)
			state := uint32(99)
			value := int16(0)
			for index := range samples {
				if index%16 == 0 {
					state = 1664525*state + 1013904223
					value = int16(int32(state>>16)%24001 - 12000)
				}
				samples[index] = value
			}
			return samples
		}()},
		{name: "too short for bounded period", samples: sineAnalysisSamples(0.005, 180, 10000)},
	} {
		t.Run(test.name, func(t *testing.T) {
			pcm := analysisTestPCM(test.samples)
			frames, err := FramePCM(context.Background(), pcm)
			if err != nil {
				t.Fatal(err)
			}
			pitched, err := EstimatePitch(context.Background(), pcm, frames)
			if err != nil {
				t.Fatal(err)
			}
			for _, frame := range pitched {
				if frame.PitchValid {
					t.Fatalf("unvoiced frame produced pitch: %+v", frame)
				}
			}
			window := domain.AudioInterval{StartSec: 0, EndSec: pcm.DurationSec}
			metric := calculatePitch(pitched, window, nil)
			if metric.Available || metric.Reason != ReasonInsufficientVoicedFrames || metric.MedianHz != nil {
				t.Fatalf("unavailable pitch fabricated a value: %+v", metric)
			}
		})
	}
	if _, err := EstimatePitch(context.Background(), analysisTestPCM(make([]int16, 320)), nil, PitchOptions{MinHz: 10}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid pitch bounds error = %v", err)
	}
}

func mixedSineSamples(seconds, firstHz, secondHz, amplitude float64) []int16 {
	count := int(math.Round(seconds * AnalysisSampleRate))
	samples := make([]int16, count)
	for index := range samples {
		time := float64(index) / AnalysisSampleRate
		value := amplitude * (math.Sin(2*math.Pi*firstHz*time) + math.Sin(2*math.Pi*secondHz*time))
		if value > 32767 {
			value = 32767
		}
		if value < -32768 {
			value = -32768
		}
		samples[index] = int16(math.Round(value))
	}
	return samples
}

func pitchFramesForOverlap(t *testing.T, samples []int16) []PCMFrame {
	t.Helper()
	pcm := analysisTestPCM(samples)
	frames, err := FramePCM(context.Background(), pcm)
	if err != nil {
		t.Fatal(err)
	}
	for index := range frames {
		frames[index].Speech = true
	}
	pitched, err := EstimatePitch(context.Background(), pcm, frames)
	if err != nil {
		t.Fatal(err)
	}
	return pitched
}

func TestConservativeOverlapPossibleWithoutSpeakerIdentity(t *testing.T) {
	detector := ConservativeOverlapDetector{}
	single := pitchFramesForOverlap(t, sineAnalysisSamples(1, 180, 10000))
	overlaps, err := detector.DetectOverlap(context.Background(), single)
	if err != nil {
		t.Fatal(err)
	}
	if len(overlaps) != 0 {
		t.Fatalf("single fundamental became overlap: %+v", overlaps)
	}

	mixed := pitchFramesForOverlap(t, mixedSineSamples(1.5, 120, 210, 7500))
	multi, valid := 0, 0
	for _, frame := range mixed {
		if frame.PitchValid {
			valid++
		}
		if frame.pitch.hasMultiPitch {
			multi++
		}
	}
	if valid < 3 || multi < 3 {
		t.Fatalf("insufficient sustained multi-pitch frames: valid=%d multi=%d total=%d", valid, multi, len(mixed))
	}
	overlaps, err = detector.DetectOverlap(context.Background(), mixed)
	if err != nil {
		t.Fatal(err)
	}
	if len(overlaps) == 0 {
		t.Fatal("sustained non-harmonic multi-pitch evidence produced no overlap_possible interval")
	}
	for _, overlap := range overlaps {
		if err := overlap.Validate(); err != nil || overlap.Confidence <= 0 || overlap.Confidence > 0.95 {
			t.Fatalf("invalid conservative overlap: %+v, %v", overlap, err)
		}
	}
	data, err := json.Marshal(overlaps)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(data))
	if strings.Contains(lower, "speaker") || strings.Contains(lower, "identity") || strings.Contains(lower, "diarization") {
		t.Fatalf("overlap output forged speaker identity: %s", data)
	}
	if OverlapPossible != "overlap_possible" {
		t.Fatalf("overlap classification = %q", OverlapPossible)
	}
}

type overlapDetectorFunc func(context.Context, []PCMFrame) ([]domain.OverlapInterval, error)

func (f overlapDetectorFunc) DetectOverlap(ctx context.Context, frames []PCMFrame) ([]domain.OverlapInterval, error) {
	return f(ctx, frames)
}

func TestOverlapDetectorFailureDegradesAndInvalidSafetyOutputFails(t *testing.T) {
	analyzer := NewSignalAnalyzer()
	analyzer.OverlapDetector = overlapDetectorFunc(func(context.Context, []PCMFrame) ([]domain.OverlapInterval, error) {
		return nil, errors.New("sensitive detector failure")
	})
	analysis, err := analyzer.analyzePCM(context.Background(), 4, analysisTestPCM(make([]int16, AnalysisSampleRate/2)), nil)
	if err != nil {
		t.Fatalf("optional overlap failure blocked main analysis: %v", err)
	}
	if len(analysis.Overlaps) != 0 || len(analysis.Diagnostics) == 0 || analysis.Diagnostics[0].Code != OverlapUnavailableDiagnostic ||
		strings.Contains(analysis.Diagnostics[0].Message, "sensitive") || !analysis.VAD.Reliable {
		t.Fatalf("overlap degradation = %+v", analysis)
	}

	analyzer.OverlapDetector = overlapDetectorFunc(func(context.Context, []PCMFrame) ([]domain.OverlapInterval, error) {
		return []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 0, EndSec: 0.1}, Confidence: math.NaN()}}, nil
	})
	if _, err := analyzer.analyzePCM(context.Background(), 4, analysisTestPCM(make([]int16, AnalysisSampleRate/2)), nil); !errors.Is(err, ErrAnalysis) {
		t.Fatalf("invalid safety overlap was silently dropped: %v", err)
	}
}
