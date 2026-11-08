package audio

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

type legacyAnalyzerFunc func(context.Context, PreparedAudio) (AudioAnalysis, error)

func (f legacyAnalyzerFunc) Analyze(ctx context.Context, prepared PreparedAudio) (AudioAnalysis, error) {
	return f(ctx, prepared)
}

func TestLegacyAnalyzerInterfaceAndSignalDefaultsRemainCompatible(t *testing.T) {
	want := AudioAnalysis{EpisodeNumber: 7}
	var legacy Analyzer = legacyAnalyzerFunc(func(context.Context, PreparedAudio) (AudioAnalysis, error) {
		return want, nil
	})
	if _, configurable := legacy.(ConfigurableAnalyzer); configurable {
		t.Fatal("legacy-only analyzer unexpectedly requires AnalyzeWithOptions")
	}
	got, err := legacy.Analyze(context.Background(), PreparedAudio{})
	if err != nil || got.EpisodeNumber != want.EpisodeNumber {
		t.Fatalf("legacy analyzer result = %+v, %v", got, err)
	}

	prepared := preparedAnalyzerFixture(t, 2)
	analyzer := NewSignalAnalyzer()
	legacyResult, err := analyzer.Analyze(context.Background(), prepared)
	if err != nil {
		t.Fatal(err)
	}
	zeroOptionsResult, err := analyzer.AnalyzeWithOptions(context.Background(), prepared, AnalysisOptions{})
	if err != nil {
		t.Fatal(err)
	}
	explicitDefaultsResult, err := analyzer.AnalyzeWithOptions(context.Background(), prepared, DefaultAnalysisOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacyResult, zeroOptionsResult) || !reflect.DeepEqual(legacyResult, explicitDefaultsResult) {
		t.Fatalf("default configurable analysis differs from legacy Analyze")
	}
	if len(legacyResult.Frames) == 0 || legacyResult.Frames[0].EndSec-legacyResult.Frames[0].StartSec != FrameDurationSec || FrameDurationSec != 0.020 {
		t.Fatal("configurable analysis changed the fixed 20 ms framing")
	}
}

func TestAnalyzeWithOptionsAppliesExplicitVADAndPitchConfiguration(t *testing.T) {
	prepared := preparedAnalyzerFixture(t, 3)
	analyzer := NewSignalAnalyzer()

	vadOptions := DefaultAnalysisOptions()
	vadOptions.VAD.EnterOffsetDB = 0
	vadOptions.VAD.ExitOffsetDB = 0
	vadOptions.VAD.AbsoluteEnterDBFS = 0
	vadOptions.VAD.AbsoluteExitDBFS = 0
	vadAnalysis, err := analyzer.AnalyzeWithOptions(context.Background(), prepared, vadOptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(vadAnalysis.Speech) != 0 || vadAnalysis.NoSpeechEvidence == nil {
		t.Fatalf("explicit absolute VAD threshold was not applied: %+v", vadAnalysis.Speech)
	}

	pitchOptions := DefaultAnalysisOptions()
	// A constant tone is also the noise-floor estimate. Zero offsets keep the
	// fixture speech-bearing so this subtest isolates the explicit pitch range.
	pitchOptions.VAD.EnterOffsetDB = 0
	pitchOptions.VAD.ExitOffsetDB = 0
	pitchOptions.Pitch.MinHz = 200
	pitchOptions.Pitch.MaxHz = 350 // The fixture contains a 160 Hz fundamental.
	pitchAnalysis, err := analyzer.AnalyzeWithOptions(context.Background(), prepared, pitchOptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(pitchAnalysis.Speech) == 0 {
		t.Fatal("pitch-only configuration unexpectedly changed VAD speech")
	}
	for _, frame := range pitchAnalysis.Frames {
		if frame.PitchValid {
			t.Fatalf("out-of-range pitch remained valid with explicit options: %+v", frame)
		}
	}
}

func TestAnalyzeWithOptionsPreservesExplicitZeroVADOffsets(t *testing.T) {
	options := DefaultAnalysisOptions()
	options.VAD.EnterOffsetDB = 0
	options.VAD.ExitOffsetDB = 0
	options.VAD.AbsoluteEnterDBFS = SilenceDBFS
	options.VAD.AbsoluteExitDBFS = SilenceDBFS
	options.VAD.EnterFrames = 1
	options.VAD.ExitFrames = 1
	options.VAD.MinSpeechDurationSec = 0
	options.VAD.MergeSpeechGapSec = 0
	options.VAD.PauseThresholdSec = 0
	analysis, err := NewSignalAnalyzer().analyzePCMWithOptions(
		context.Background(), 1, analysisTestPCM(make([]int16, AnalysisSampleRate/5)), nil, &options,
	)
	if err != nil {
		t.Fatal(err)
	}
	// At the documented -120 dBFS absolute boundary and zero offsets, even the
	// finite digital-silence floor meets the threshold. Legacy defaults would
	// replace both zero offsets and produce no speech instead.
	if len(analysis.Speech) != 1 || analysis.Speech[0].StartSec != 0 || analysis.Speech[0].EndSec != analysis.DurationSec {
		t.Fatalf("explicit zero VAD offsets were erased: %+v", analysis.Speech)
	}
}

func TestAnalyzeWithOptionsConfiguresConservativeOverlapOnly(t *testing.T) {
	pcm := analysisTestPCM(mixedSineSamples(1.5, 120, 210, 7500))
	analyzer := NewSignalAnalyzer()
	defaults := DefaultAnalysisOptions()
	defaults.VAD.EnterOffsetDB = 0
	defaults.VAD.ExitOffsetDB = 0
	baseline, err := analyzer.analyzePCMWithOptions(context.Background(), 1, pcm, nil, &defaults)
	if err != nil {
		t.Fatal(err)
	}
	if len(baseline.Overlaps) == 0 {
		t.Fatal("overlap fixture did not produce default overlap_possible evidence")
	}
	configured := defaults
	configured.Overlap.MinConsecutiveFrames = 100
	analysis, err := analyzer.analyzePCMWithOptions(context.Background(), 1, pcm, nil, &configured)
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Overlaps) != 0 {
		t.Fatalf("explicit overlap run threshold was not applied: %+v", analysis.Overlaps)
	}
	if OverlapPossible != "overlap_possible" {
		t.Fatalf("unexpected overlap classification %q", OverlapPossible)
	}
}

func TestConfiguredAnalysisFeedsCandidateMetricsWithoutRawPCM(t *testing.T) {
	samples := make([]int16, 0, 3*AnalysisSampleRate)
	samples = append(samples, sineAnalysisSamples(1, 180, 10000)...)
	samples = append(samples, sineAnalysisSamples(1, 240, 10000)...)
	samples = append(samples, sineAnalysisSamples(1, 180, 10000)...)
	options := DefaultAnalysisOptions()
	options.VAD.EnterOffsetDB = 0
	options.VAD.ExitOffsetDB = 0
	analysis, err := NewSignalAnalyzer().analyzePCMWithOptions(context.Background(), 1, analysisTestPCM(samples), nil, &options)
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := CalculateCandidateMetrics(analysis.Frames, analysis.Speech, CandidateMetricRequest{
		Window:        domain.AudioInterval{StartSec: 1, EndSec: 2},
		EligibleUnits: []domain.SpeechUnit{{ID: "U002", StartSec: 1, EndSec: 2, Text: "四个字符"}},
		ContextUnits: []domain.SpeechUnit{
			{ID: "U001", StartSec: 0, EndSec: 1, Text: "前文"},
			{ID: "U003", StartSec: 2, EndSec: 3, Text: "后文四字"},
		},
		TextSource: "sidecar:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !metrics.Loudness.Available || !metrics.SpeechRate.Available || !metrics.Pitch.Available {
		t.Fatalf("configured analysis did not project candidate metrics: %+v", metrics)
	}
	encodedAnalysis, err := json.Marshal(analysis)
	if err != nil {
		t.Fatal(err)
	}
	encodedMetrics, err := json.Marshal(metrics)
	if err != nil {
		t.Fatal(err)
	}
	combined := strings.ToLower(string(encodedAnalysis) + string(encodedMetrics))
	for _, forbidden := range []string{"samples", "frames", "rms", "pitchhz", "wav", "sha256", "speaker", "diarization", "emotion"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("raw PCM or unreviewed label %q escaped into JSON: %s", forbidden, combined)
		}
	}
}

func TestAnalyzeWithOptionsRejectsResourceOverrideBeforeReadingWAV(t *testing.T) {
	options := DefaultAnalysisOptions()
	options.Pitch.MaxFrames = 1
	prepared := PreparedAudio{EpisodeNumber: 9, WAVPath: "must-not-be-read.wav"}
	_, err := NewSignalAnalyzer().AnalyzeWithOptions(context.Background(), prepared, options)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("resource override error = %v, want ErrInvalidRequest", err)
	}
}
