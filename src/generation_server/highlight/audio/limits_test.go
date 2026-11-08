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

func TestAnalysisResourceAndTimelineLimits(t *testing.T) {
	if _, err := FramePCM(context.Background(), analysisTestPCM(make([]int16, 320)), FramingOptions{MaxFrames: DefaultMaxFrames + 1}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("hard frame limit bypass error = %v", err)
	}
	frames := metricTestFrames(t, 1000)
	tooMany := make([]domain.SpeechUnit, DefaultMaxMetricUnits+1)
	for index := range tooMany {
		tooMany[index] = domain.SpeechUnit{ID: "duplicate", StartSec: 0, EndSec: 1, Text: "字"}
	}
	_, err := CalculateCandidateMetrics(frames, fullSpeech(1), CandidateMetricRequest{
		Window: domain.AudioInterval{StartSec: 0, EndSec: 1}, EligibleUnits: tooMany,
	})
	if !errors.Is(err, ErrResourceLimit) {
		t.Fatalf("metric statement limit error = %v", err)
	}

	overlapping := []domain.SpeechUnit{
		{ID: "U001", StartSec: 0.1, EndSec: 0.5, Text: "前"},
		{ID: "U002", StartSec: 0.4, EndSec: 0.8, Text: "后"},
	}
	_, err = CalculateCandidateMetrics(frames, fullSpeech(1), CandidateMetricRequest{
		Window: domain.AudioInterval{StartSec: 0, EndSec: 1}, EligibleUnits: overlapping, TextSource: "sidecar:test",
	})
	if !errors.Is(err, ErrTimeline) {
		t.Fatalf("overlapping statement metrics error = %v", err)
	}

	if _, err := DetectVAD(context.Background(), frames, VADOptions{EnterOffsetDB: math.Inf(1)}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("non-finite VAD option error = %v", err)
	}
	if _, err := DetectVAD(context.Background(), frames, VADOptions{MinSpeechDurationSec: math.MaxFloat64}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unbounded VAD option error = %v", err)
	}

	pcm := analysisTestPCM(make([]int16, AnalysisSampleRate))
	if _, err := EstimatePitch(context.Background(), pcm, frames, PitchOptions{MaxFrames: 1}); !errors.Is(err, ErrResourceLimit) {
		t.Fatalf("pitch work limit error = %v", err)
	}
	misaligned := append([]PCMFrame(nil), frames...)
	misaligned[0].StartSec += 0.01
	if _, err := EstimatePitch(context.Background(), pcm, misaligned); !errors.Is(err, ErrTimeline) {
		t.Fatalf("pitch frame timeline mismatch error = %v", err)
	}
}

func TestOverlapSafetyResourceFailureDoesNotDegrade(t *testing.T) {
	analyzer := NewSignalAnalyzer()
	analyzer.OverlapDetector = overlapDetectorFunc(func(context.Context, []PCMFrame) ([]domain.OverlapInterval, error) {
		return nil, ErrResourceLimit
	})
	if _, err := analyzer.analyzePCM(context.Background(), 1, analysisTestPCM(make([]int16, AnalysisSampleRate/10)), nil); !errors.Is(err, ErrResourceLimit) {
		t.Fatalf("overlap safety resource error was degraded: %v", err)
	}
}

func TestPopulatedAnalysisJSONContainsNoFramesOrSpeakerIdentity(t *testing.T) {
	analyzer := NewSignalAnalyzer()
	analysis, err := analyzer.analyzePCM(context.Background(), 1, analysisTestPCM(sineAnalysisSamples(0.2, 180, 3000)), nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(analysis)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(data))
	for _, forbidden := range []string{"frames", "rms", "pitchhz", "start_sample", "samples", "wav", "sha256", "speaker", "diarization"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("analysis JSON contains %q: %s", forbidden, data)
		}
	}
}
