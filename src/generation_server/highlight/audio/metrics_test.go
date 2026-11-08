package audio

import (
	"context"
	"math"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func metricTestFrames(t *testing.T, amplitudes ...int16) []PCMFrame {
	t.Helper()
	samples := make([]int16, 0, len(amplitudes)*AnalysisSampleRate)
	for _, amplitude := range amplitudes {
		samples = append(samples, constantAnalysisSamples(AnalysisSampleRate, amplitude)...)
	}
	frames, err := FramePCM(context.Background(), analysisTestPCM(samples))
	if err != nil {
		t.Fatal(err)
	}
	return frames
}

func fullSpeech(duration float64) []domain.AudioInterval {
	return []domain.AudioInterval{{StartSec: 0, EndSec: duration}}
}

func TestStatementAndCandidateLoudnessMatchAndUseContext(t *testing.T) {
	frames := metricTestFrames(t, 1000, 4000, 1000)
	request := CandidateMetricRequest{
		Window:        domain.AudioInterval{StartSec: 1, EndSec: 2},
		EligibleUnits: []domain.SpeechUnit{{ID: "U002", StartSec: 1, EndSec: 2, Text: "四个字符"}},
		ContextUnits: []domain.SpeechUnit{
			{ID: "U001", StartSec: 0, EndSec: 1, Text: "前文"},
			{ID: "U003", StartSec: 2, EndSec: 3, Text: "后文"},
		},
		TextSource: "sidecar:test.srt",
	}
	metrics, err := CalculateCandidateMetrics(frames, fullSpeech(3), request)
	if err != nil {
		t.Fatal(err)
	}
	wantMean := amplitudeDBFS(4000.0 / 32768.0)
	wantBaseline := amplitudeDBFS(1000.0 / 32768.0)
	if !metrics.Loudness.Available || math.Abs(*metrics.Loudness.MeanDBFS-wantMean) > 1e-9 ||
		math.Abs(*metrics.Loudness.PeakDBFS-wantMean) > 1e-9 || math.Abs(*metrics.Loudness.P90DBFS-wantMean) > 1e-9 ||
		math.Abs(*metrics.Loudness.ChangeDB-(wantMean-wantBaseline)) > 1e-9 {
		t.Fatalf("candidate loudness = %+v", metrics.Loudness)
	}
	if len(metrics.UnitMetrics) != 1 {
		t.Fatalf("unit metrics = %+v", metrics.UnitMetrics)
	}
	unit := metrics.UnitMetrics[0]
	if unit.UnitID != "U002" || unit.StartSec != 1 || unit.EndSec != 2 || !unit.Loudness.Available ||
		math.Abs(*unit.Loudness.MeanDBFS-*metrics.Loudness.MeanDBFS) > 1e-9 ||
		math.Abs(*unit.Loudness.PeakDBFS-*metrics.Loudness.PeakDBFS) > 1e-9 ||
		math.Abs(*unit.Loudness.P90DBFS-*metrics.Loudness.P90DBFS) > 1e-9 {
		t.Fatalf("statement/candidate loudness mismatch: %+v / %+v", unit, metrics.Loudness)
	}

	withoutContext := request
	withoutContext.ContextUnits = nil
	degraded, err := CalculateCandidateMetrics(frames, fullSpeech(3), withoutContext)
	if err != nil {
		t.Fatal(err)
	}
	if degraded.Loudness.Available || degraded.Loudness.Reason != ReasonContextUnavailable || degraded.Loudness.MeanDBFS != nil ||
		degraded.UnitMetrics[0].Loudness.Available || degraded.UnitMetrics[0].Loudness.Reason != ReasonContextUnavailable {
		t.Fatalf("missing context fabricated loudness change: %+v", degraded)
	}
}

func TestStatementAndCandidateSpeechRateAndSource(t *testing.T) {
	if got := EffectiveTextCharacters("甲， 乙！123"); got != 5 {
		t.Fatalf("effective text characters = %d, want 5", got)
	}
	frames := metricTestFrames(t, 1000, 1000, 1000, 1000)
	request := CandidateMetricRequest{
		Window: domain.AudioInterval{StartSec: 1, EndSec: 3},
		EligibleUnits: []domain.SpeechUnit{
			{ID: "U003", StartSec: 2, EndSec: 3, Text: "一二三四五六七八"},
			{ID: "U002", StartSec: 1, EndSec: 2, Text: "四个字符"},
		},
		ContextUnits: []domain.SpeechUnit{
			{ID: "U001", StartSec: 0, EndSec: 1, Text: "前文"},
			{ID: "U004", StartSec: 3, EndSec: 4, Text: "后文四字"},
		},
		TextSource: "subtitle:episode.srt",
	}
	metrics, err := CalculateCandidateMetrics(frames, fullSpeech(4), request)
	if err != nil {
		t.Fatal(err)
	}
	if !metrics.SpeechRate.Available || math.Abs(*metrics.SpeechRate.MeanUnitsPerSec-6) > 1e-9 ||
		math.Abs(*metrics.SpeechRate.MaxUnitsPerSec-8) > 1e-9 || math.Abs(*metrics.SpeechRate.ChangeUnitsPerSec-3) > 1e-9 ||
		metrics.TextSource != request.TextSource {
		t.Fatalf("candidate speech rate = %+v, source %q", metrics.SpeechRate, metrics.TextSource)
	}
	if len(metrics.UnitMetrics) != 2 || math.Abs(*metrics.UnitMetrics[0].SpeechRate.MeanUnitsPerSec-4) > 1e-9 ||
		math.Abs(*metrics.UnitMetrics[1].SpeechRate.MeanUnitsPerSec-8) > 1e-9 {
		t.Fatalf("statement speech rates = %+v", metrics.UnitMetrics)
	}

	zeroSpeech, err := CalculateCandidateMetrics(frames, nil, request)
	if err != nil {
		t.Fatal(err)
	}
	if zeroSpeech.SpeechRate.Available || zeroSpeech.SpeechRate.Reason != ReasonZeroSpeechDuration ||
		zeroSpeech.SpeechRate.MeanUnitsPerSec != nil || zeroSpeech.UnitMetrics[0].SpeechRate.Reason != ReasonZeroSpeechDuration {
		t.Fatalf("zero speech duration was encoded as a measurement: %+v", zeroSpeech.SpeechRate)
	}

	withoutSource := request
	withoutSource.TextSource = ""
	unavailable, err := CalculateCandidateMetrics(frames, fullSpeech(4), withoutSource)
	if err != nil {
		t.Fatal(err)
	}
	if unavailable.SpeechRate.Available || unavailable.SpeechRate.Reason != ReasonTranscriptUnavailable ||
		unavailable.UnitMetrics[0].SpeechRate.Reason != ReasonTranscriptUnavailable {
		t.Fatalf("missing subtitle source not explicit: %+v", unavailable.SpeechRate)
	}
}
