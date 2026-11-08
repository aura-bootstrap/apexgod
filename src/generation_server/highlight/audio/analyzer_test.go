package audio

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

type fakeSoundEventDetector struct {
	events   []domain.SoundEvent
	err      error
	calls    int
	prepared PreparedAudio
}

func (f *fakeSoundEventDetector) Detect(_ context.Context, prepared PreparedAudio) ([]domain.SoundEvent, error) {
	f.calls++
	f.prepared = prepared
	return append([]domain.SoundEvent(nil), f.events...), f.err
}

func preparedAnalyzerFixture(t *testing.T, episode int) PreparedAudio {
	t.Helper()
	path := filepath.Join(t.TempDir(), "analysis.wav")
	if err := writeTestWAV(path, sineAnalysisSamples(1, 160, 3000)); err != nil {
		t.Fatal(err)
	}
	pcm, err := ReadWAV(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	prepared := validPrepared(path, pcm.DurationSec)
	prepared.EpisodeNumber = episode
	prepared.SampleCount = int64(len(pcm.Samples))
	prepared.ContentSHA256 = pcm.ContentSHA256
	return prepared
}

func hasDiagnostic(diagram []domain.Diagnostic, code string) bool {
	for _, diagnostic := range diagram {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}

func TestOptionalSoundEventsInjectedSortedAndValidated(t *testing.T) {
	prepared := preparedAnalyzerFixture(t, 3)
	detector := &fakeSoundEventDetector{events: []domain.SoundEvent{
		{Type: domain.SoundEventTypeMusicClimax, StartSec: 0.7, EndSec: 0.9, Confidence: 0.75},
		{Type: domain.SoundEventTypeLaughter, StartSec: 0.1, EndSec: 0.2, Confidence: 0.85},
		{Type: domain.SoundEventTypeApplause, StartSec: 0.3, EndSec: 0.4, Confidence: 0.80},
	}}
	analyzer := NewSignalAnalyzer()
	analyzer.SoundEventDetector = detector
	analysis, err := analyzer.Analyze(context.Background(), prepared)
	if err != nil {
		t.Fatal(err)
	}
	if detector.calls != 1 || detector.prepared.ContentSHA256 != prepared.ContentSHA256 || detector.prepared.EpisodeNumber != 3 {
		t.Fatalf("detector prepared identity/calls = %+v / %d", detector.prepared, detector.calls)
	}
	if len(analysis.SoundEvents) != 3 || analysis.SoundEvents[0].Type != domain.SoundEventTypeLaughter ||
		analysis.SoundEvents[1].Type != domain.SoundEventTypeApplause || analysis.SoundEvents[2].Type != domain.SoundEventTypeMusicClimax {
		t.Fatalf("sound events were not injected in stable order: %+v", analysis.SoundEvents)
	}
	if hasDiagnostic(analysis.Diagnostics, SoundEventsFailedDiagnostic) || hasDiagnostic(analysis.Diagnostics, SoundEventsUnavailableDiagnostic) {
		t.Fatalf("valid optional events produced degradation: %+v", analysis.Diagnostics)
	}
	for _, event := range analysis.SoundEvents {
		if err := event.Validate(); err != nil || event.EndSec > analysis.DurationSec {
			t.Fatalf("invalid event on analysis timeline: %+v", event)
		}
	}
}

func TestOptionalSoundEventAbsenceFailureAndInvalidResultsDoNotBlock(t *testing.T) {
	for _, test := range []struct {
		name         string
		configure    func(*SignalAnalyzer, *fakeSoundEventDetector)
		wantCode     string
		wantDetector bool
	}{
		{name: "not configured", wantCode: SoundEventsUnavailableDiagnostic},
		{name: "detector failure", wantCode: SoundEventsFailedDiagnostic, wantDetector: true, configure: func(analyzer *SignalAnalyzer, detector *fakeSoundEventDetector) {
			detector.err = errors.New("sensitive raw detector output")
			analyzer.SoundEventDetector = detector
		}},
		{name: "invalid event", wantCode: SoundEventsFailedDiagnostic, wantDetector: true, configure: func(analyzer *SignalAnalyzer, detector *fakeSoundEventDetector) {
			detector.events = []domain.SoundEvent{{Type: domain.SoundEventTypeLaughter, StartSec: 0.1, EndSec: 0.2, Confidence: math.NaN()}}
			analyzer.SoundEventDetector = detector
		}},
		{name: "outside timeline", wantCode: SoundEventsFailedDiagnostic, wantDetector: true, configure: func(analyzer *SignalAnalyzer, detector *fakeSoundEventDetector) {
			detector.events = []domain.SoundEvent{{Type: domain.SoundEventTypeApplause, StartSec: 0.8, EndSec: 1.2, Confidence: 0.8}}
			analyzer.SoundEventDetector = detector
		}},
		{name: "resource bound", wantCode: SoundEventsFailedDiagnostic, wantDetector: true, configure: func(analyzer *SignalAnalyzer, detector *fakeSoundEventDetector) {
			detector.events = []domain.SoundEvent{
				{Type: domain.SoundEventTypeLaughter, StartSec: 0.1, EndSec: 0.2, Confidence: 0.8},
				{Type: domain.SoundEventTypeApplause, StartSec: 0.3, EndSec: 0.4, Confidence: 0.8},
			}
			analyzer.SoundEventDetector = detector
			analyzer.MaxSoundEvents = 1
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			prepared := preparedAnalyzerFixture(t, 5)
			analyzer := NewSignalAnalyzer()
			detector := &fakeSoundEventDetector{}
			if test.configure != nil {
				test.configure(analyzer, detector)
			}
			analysis, err := analyzer.Analyze(context.Background(), prepared)
			if err != nil {
				t.Fatalf("optional sound event failure blocked main chain: %v", err)
			}
			if !analysis.VAD.Reliable || analysis.DurationSec != 1 || len(analysis.SoundEvents) != 0 || !hasDiagnostic(analysis.Diagnostics, test.wantCode) {
				t.Fatalf("sound event degradation = %+v", analysis)
			}
			for _, diagnostic := range analysis.Diagnostics {
				if diagnostic.EpisodeNumber != 5 || strings.Contains(diagnostic.Message, "sensitive") || strings.Contains(diagnostic.Message, "raw detector") {
					t.Fatalf("unsafe or unidentified diagnostic: %+v", diagnostic)
				}
			}
			if detector.calls != 0 && !test.wantDetector {
				t.Fatal("unconfigured detector was called")
			}
		})
	}
}

func TestSoundEventHardLimitIsValidatedBeforeDetector(t *testing.T) {
	prepared := preparedAnalyzerFixture(t, 6)
	detector := &fakeSoundEventDetector{}
	analyzer := NewSignalAnalyzer()
	analyzer.SoundEventDetector = detector
	analyzer.MaxSoundEvents = DefaultMaxSoundEvents + 1
	if _, err := analyzer.Analyze(context.Background(), prepared); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("sound event hard limit bypass error = %v", err)
	}
	if detector.calls != 0 {
		t.Fatal("detector ran before its hard resource limit was validated")
	}
}

func TestSoundEventCancellationAndPreparedIdentityFailure(t *testing.T) {
	prepared := preparedAnalyzerFixture(t, 6)
	analyzer := NewSignalAnalyzer()
	analyzer.SoundEventDetector = &fakeSoundEventDetector{err: context.Canceled}
	if _, err := analyzer.Analyze(context.Background(), prepared); !errors.Is(err, context.Canceled) {
		t.Fatalf("sound event cancellation error = %v", err)
	}

	analyzer.SoundEventDetector = nil
	prepared.ContentSHA256 = strings.Repeat("0", 64)
	analysis, err := analyzer.Analyze(context.Background(), prepared)
	if !errors.Is(err, ErrTimeline) || analysis.NoSpeechEvidence != nil {
		t.Fatalf("changed WAV identity error/evidence = %v / %+v", err, analysis.NoSpeechEvidence)
	}
}
