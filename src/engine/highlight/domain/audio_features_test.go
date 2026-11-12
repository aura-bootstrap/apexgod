package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func audioTestFloat(value float64) *float64 { return &value }

func audioTestLoudness() LoudnessMetrics {
	return LoudnessMetrics{
		Available: true,
		MeanDBFS:  audioTestFloat(-21.4),
		PeakDBFS:  audioTestFloat(-8.2),
		P90DBFS:   audioTestFloat(-17),
		ChangeDB:  audioTestFloat(0),
	}
}

func audioTestSpeechRate() SpeechRateMetrics {
	return SpeechRateMetrics{
		Available:         true,
		MeanUnitsPerSec:   audioTestFloat(4.8),
		MaxUnitsPerSec:    audioTestFloat(7.1),
		ChangeUnitsPerSec: audioTestFloat(1.2),
	}
}

func audioTestPitch() PitchMetrics {
	return PitchMetrics{
		Available: true,
		MedianHz:  audioTestFloat(182),
		P90Hz:     audioTestFloat(245),
		ChangeHz:  audioTestFloat(38),
	}
}

func audioTestUnitMetric() UnitAudioMetrics {
	return UnitAudioMetrics{
		UnitID: "u001", StartSec: 10.2, EndSec: 18.4,
		Loudness: audioTestLoudness(), SpeechRate: audioTestSpeechRate(), Pitch: audioTestPitch(),
	}
}

func TestAudioIntervalRejectsInvalidAndNonFiniteTime(t *testing.T) {
	if err := (AudioInterval{StartSec: 0, EndSec: 0.02}).Validate(); err != nil {
		t.Fatalf("valid interval rejected: %v", err)
	}
	for _, test := range []struct {
		name  string
		start float64
		end   float64
	}{
		{name: "negative start", start: -1, end: 2},
		{name: "negative end", start: 0, end: -1},
		{name: "equal", start: 1, end: 1},
		{name: "reversed", start: 2, end: 1},
		{name: "NaN start", start: math.NaN(), end: 1},
		{name: "NaN end", start: 0, end: math.NaN()},
		{name: "positive Inf start", start: math.Inf(1), end: 2},
		{name: "positive Inf end", start: 0, end: math.Inf(1)},
		{name: "negative Inf start", start: math.Inf(-1), end: 1},
		{name: "negative Inf end", start: 0, end: math.Inf(-1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (AudioInterval{StartSec: test.start, EndSec: test.end}).Validate()
			if !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("error = %v, want ErrInvalidAudioFeatures", err)
			}
		})
	}
}

func TestOverlapIntervalUsesCommonTimeAndFiniteConfidence(t *testing.T) {
	valid := OverlapInterval{AudioInterval: AudioInterval{StartSec: 31, EndSec: 31.8}, Confidence: 0.72}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"start_sec":31,"end_sec":31.8,"confidence":0.72}` {
		t.Fatalf("unexpected overlap wire JSON: %s", data)
	}
	for _, confidence := range []float64{-0.01, 1.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
		invalid := valid
		invalid.Confidence = confidence
		if err := invalid.Validate(); !errors.Is(err, ErrInvalidAudioFeatures) {
			t.Fatalf("confidence %v accepted: %v", confidence, err)
		}
	}
	invalid := valid
	invalid.EndSec = invalid.StartSec
	if err := invalid.Validate(); !errors.Is(err, ErrInvalidAudioFeatures) {
		t.Fatalf("invalid overlap time accepted: %v", err)
	}
}

func TestAudioMetricsRequireExplicitCompleteAvailability(t *testing.T) {
	for _, test := range []struct {
		name   string
		metric interface{ Validate() error }
	}{
		{name: "loudness available including explicit zero change", metric: audioTestLoudness()},
		{name: "speech rate available", metric: audioTestSpeechRate()},
		{name: "pitch available", metric: audioTestPitch()},
		{name: "loudness unavailable", metric: LoudnessMetrics{Reason: "insufficient_samples"}},
		{name: "speech rate unavailable", metric: SpeechRateMetrics{Reason: "zero_speech_duration"}},
		{name: "pitch unavailable", metric: PitchMetrics{Reason: "insufficient_voiced_frames"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.metric.Validate(); err != nil {
				t.Fatalf("valid metric rejected: %v", err)
			}
		})
	}

	missing := audioTestLoudness()
	missing.MeanDBFS = nil
	zero := 0.0
	unavailableZero := LoudnessMetrics{Reason: "insufficient_samples", MeanDBFS: &zero}
	nanRate := audioTestSpeechRate()
	nanRate.MaxUnitsPerSec = audioTestFloat(math.NaN())
	infPitch := audioTestPitch()
	infPitch.P90Hz = audioTestFloat(math.Inf(1))
	reasonWhenAvailable := audioTestPitch()
	reasonWhenAvailable.Reason = "insufficient_voiced_frames"
	for _, test := range []struct {
		name   string
		metric interface{ Validate() error }
	}{
		{name: "available missing value", metric: missing},
		{name: "unavailable zero is still a value", metric: unavailableZero},
		{name: "NaN", metric: nanRate},
		{name: "Inf", metric: infPitch},
		{name: "available with reason", metric: reasonWhenAvailable},
		{name: "unavailable without reason", metric: LoudnessMetrics{}},
		{name: "unavailable blank reason", metric: SpeechRateMetrics{Reason: " "}},
		{name: "unavailable untrimmed reason", metric: PitchMetrics{Reason: " insufficient_voiced_frames"}},
		{name: "unavailable speech rate value", metric: SpeechRateMetrics{Reason: "no_speech", MeanUnitsPerSec: &zero}},
		{name: "unavailable pitch value", metric: PitchMetrics{Reason: "insufficient_voiced_frames", ChangeHz: &zero}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.metric.Validate(); !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("invalid metric accepted: %v", err)
			}
		})
	}

	data, err := json.Marshal(PitchMetrics{Reason: "insufficient_voiced_frames"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"available":false,"reason":"insufficient_voiced_frames"}` {
		t.Fatalf("unavailable metric serialized a substitute measurement: %s", data)
	}
}

func TestValidateUnitAudioMetricsOwnershipAndTime(t *testing.T) {
	eligible := []SpeechUnit{
		{ID: "u001", StartSec: 10.2, EndSec: 18.4},
		{ID: "u002", StartSec: 20, EndSec: 25},
	}
	if err := ValidateUnitAudioMetrics([]UnitAudioMetrics{audioTestUnitMetric()}, eligible); err != nil {
		t.Fatalf("valid unit metrics rejected: %v", err)
	}

	unknown := audioTestUnitMetric()
	unknown.UnitID = "context-only"
	startMismatch := audioTestUnitMetric()
	startMismatch.StartSec += 0.001
	endMismatch := audioTestUnitMetric()
	endMismatch.EndSec += 0.001
	emptyID := audioTestUnitMetric()
	emptyID.UnitID = ""
	nanTime := audioTestUnitMetric()
	nanTime.StartSec = math.NaN()
	for _, test := range []struct {
		name    string
		metrics []UnitAudioMetrics
		units   []SpeechUnit
	}{
		{name: "duplicate ID", metrics: []UnitAudioMetrics{audioTestUnitMetric(), audioTestUnitMetric()}, units: eligible},
		{name: "unknown ID", metrics: []UnitAudioMetrics{unknown}, units: eligible},
		{name: "start mismatch", metrics: []UnitAudioMetrics{startMismatch}, units: eligible},
		{name: "end mismatch", metrics: []UnitAudioMetrics{endMismatch}, units: eligible},
		{name: "empty ID", metrics: []UnitAudioMetrics{emptyID}, units: eligible},
		{name: "NaN time", metrics: []UnitAudioMetrics{nanTime}, units: eligible},
		{name: "duplicate eligible ID", metrics: nil, units: []SpeechUnit{eligible[0], eligible[0]}},
		{name: "empty eligible ID", metrics: nil, units: []SpeechUnit{{ID: "", StartSec: 1, EndSec: 2}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateUnitAudioMetrics(test.metrics, test.units); !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("invalid unit metrics accepted: %v", err)
			}
		})
	}
}

func TestSoundEventValidation(t *testing.T) {
	for _, value := range []string{"laughter", "applause", "music_climax"} {
		parsed, err := ParseSoundEventType(value)
		if err != nil || parsed != SoundEventType(value) {
			t.Fatalf("ParseSoundEventType(%q) = %q, %v", value, parsed, err)
		}
		event := SoundEvent{Type: parsed, StartSec: 42, EndSec: 43.1, Confidence: 0.88}
		if err := event.Validate(); err != nil {
			t.Fatalf("valid sound event rejected: %v", err)
		}
	}
	for _, value := range []string{"", "unknown", "LAUGHTER", " laughter", "laughter ", "speech"} {
		if parsed, err := ParseSoundEventType(value); !errors.Is(err, ErrInvalidSoundEventType) || parsed != "" {
			t.Fatalf("ParseSoundEventType(%q) = %q, %v", value, parsed, err)
		}
	}
	valid := SoundEvent{Type: SoundEventTypeLaughter, StartSec: 42, EndSec: 43.1, Confidence: 0.88}
	for _, test := range []struct {
		name   string
		mutate func(*SoundEvent)
	}{
		{name: "illegal type", mutate: func(event *SoundEvent) { event.Type = "cheer" }},
		{name: "negative time", mutate: func(event *SoundEvent) { event.StartSec = -1 }},
		{name: "reverse time", mutate: func(event *SoundEvent) { event.EndSec = 1 }},
		{name: "NaN time", mutate: func(event *SoundEvent) { event.EndSec = math.NaN() }},
		{name: "negative confidence", mutate: func(event *SoundEvent) { event.Confidence = -0.1 }},
		{name: "high confidence", mutate: func(event *SoundEvent) { event.Confidence = 1.1 }},
		{name: "NaN confidence", mutate: func(event *SoundEvent) { event.Confidence = math.NaN() }},
		{name: "Inf confidence", mutate: func(event *SoundEvent) { event.Confidence = math.Inf(1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := valid
			test.mutate(&event)
			if err := event.Validate(); !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("invalid sound event accepted: %v", err)
			}
		})
	}
}

func TestNoSpeechConfirmationRequiresReliableVAD(t *testing.T) {
	for _, test := range []struct {
		name     string
		evidence *NoSpeechEvidence
		valid    bool
	}{
		{name: "nil evidence"},
		{name: "unreliable", evidence: &NoSpeechEvidence{Backend: "energy_v1"}},
		{name: "empty backend", evidence: &NoSpeechEvidence{Backend: "", Reliable: true}},
		{name: "blank backend", evidence: &NoSpeechEvidence{Backend: " ", Reliable: true}},
		{name: "reliable evidence", evidence: &NoSpeechEvidence{Backend: "energy_v1", Reliable: true}, valid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			transcript := Transcript{ConfirmedNoSpeech: true, NoSpeechEvidence: test.evidence}
			err := transcript.Validate()
			if test.valid && err != nil {
				t.Fatalf("reliable no-speech evidence rejected: %v", err)
			}
			if !test.valid && err == nil {
				t.Fatal("no-speech confirmation accepted without reliable VAD")
			}
			if got := test.evidence.ConfirmsNoSpeech(); got != test.valid {
				t.Fatalf("ConfirmsNoSpeech = %t, want %t", got, test.valid)
			}
		})
	}
	if err := (VADStatus{Backend: "energy_v1"}).Validate(); err != nil {
		t.Fatalf("unreliable VAD status must remain representable: %v", err)
	}
	if err := (VADStatus{}).Validate(); !errors.Is(err, ErrInvalidAudioFeatures) {
		t.Fatalf("empty VAD backend accepted: %v", err)
	}
}

func TestCandidateAudioFeaturesComposesModelValidation(t *testing.T) {
	features := CandidateAudioFeatures{
		Schema:   AudioFeatureSchemaV1,
		Window:   AudioInterval{StartSec: 10, EndSec: 80},
		VAD:      VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:   []AudioInterval{{StartSec: 10.2, EndSec: 18.4}},
		Silence:  []AudioInterval{{StartSec: 18.4, EndSec: 19.1}},
		Pauses:   []AudioInterval{{StartSec: 18.4, EndSec: 19.1}},
		Overlaps: []OverlapInterval{{AudioInterval: AudioInterval{StartSec: 31, EndSec: 31.8}, Confidence: 0.72}},
		Loudness: audioTestLoudness(), SpeechRate: audioTestSpeechRate(), Pitch: audioTestPitch(),
		UnitMetrics: []UnitAudioMetrics{audioTestUnitMetric()},
		SoundEvents: []SoundEvent{{Type: SoundEventTypeLaughter, StartSec: 42, EndSec: 43.1, Confidence: 0.88}},
	}
	eligible := []SpeechUnit{{ID: "u001", StartSec: 10.2, EndSec: 18.4}}
	if err := features.Validate(eligible); err != nil {
		t.Fatalf("valid features rejected: %v", err)
	}
	features.Schema = "audio_features_v2"
	if err := features.Validate(eligible); !errors.Is(err, ErrInvalidAudioFeatures) {
		t.Fatalf("unknown schema accepted: %v", err)
	}
	features.Schema = AudioFeatureSchemaV1
	features.SoundEvents[0].Confidence = math.NaN()
	if err := features.Validate(eligible); !errors.Is(err, ErrInvalidAudioFeatures) || strings.Contains(err.Error(), "NaN") {
		t.Fatalf("nested non-finite event not safely rejected: %v", err)
	}
}

func audioFeatureSharedFixture() (CandidateAudioFeatures, AudioFeatureValidationWindow) {
	eligible := []SpeechUnit{{ID: "u001", StartSec: 10.2, EndSec: 18.4}}
	features := CandidateAudioFeatures{
		Schema: AudioFeatureSchemaV1, Window: AudioInterval{StartSec: 10, EndSec: 80},
		VAD:      VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:   []AudioInterval{{StartSec: 10.2, EndSec: 18.4}},
		Silence:  []AudioInterval{{StartSec: 18.4, EndSec: 19.1}},
		Pauses:   []AudioInterval{{StartSec: 18.4, EndSec: 19.1}},
		Overlaps: []OverlapInterval{{AudioInterval: AudioInterval{StartSec: 31, EndSec: 31.8}, Confidence: 0.72}},
		Loudness: audioTestLoudness(), SpeechRate: audioTestSpeechRate(), Pitch: audioTestPitch(),
		UnitMetrics: []UnitAudioMetrics{audioTestUnitMetric()},
		SoundEvents: []SoundEvent{{Type: SoundEventTypeLaughter, StartSec: 42, EndSec: 43.1, Confidence: 0.88}},
	}
	window := AudioFeatureValidationWindow{
		StartSec: 10, EndSec: 80, MediaDurationSec: 100, EligibleUnits: eligible,
		ContextUnits: []SpeechUnit{{ID: "u-context", StartSec: 70, EndSec: 71}},
	}
	return features, window
}

func cloneAudioFeatureFixture(t *testing.T, features CandidateAudioFeatures) CandidateAudioFeatures {
	t.Helper()
	data, err := json.Marshal(features)
	if err != nil {
		t.Fatal(err)
	}
	var clone CandidateAudioFeatures
	if err := json.Unmarshal(data, &clone); err != nil {
		t.Fatal(err)
	}
	return clone
}

func TestSharedAudioFeatureTimelineValidation(t *testing.T) {
	valid, window := audioFeatureSharedFixture()
	if err := ValidateAudioFeatures(valid, window); err != nil {
		t.Fatalf("valid shared fixture rejected: %v", err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*CandidateAudioFeatures, *AudioFeatureValidationWindow)
	}{
		{name: "unknown schema", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) { f.Schema = "audio_features_v2" }},
		{name: "window mismatch", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) { f.Window.EndSec = 79 }},
		{name: "window beyond media", mutate: func(f *CandidateAudioFeatures, w *AudioFeatureValidationWindow) {
			f.Window.EndSec = 101
			w.EndSec = 101
		}},
		{name: "invalid media duration", mutate: func(_ *CandidateAudioFeatures, w *AudioFeatureValidationWindow) { w.MediaDurationSec = math.NaN() }},
		{name: "speech outside window", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) { f.Speech[0].StartSec = 9 }},
		{name: "unsorted speech", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) {
			f.Speech = append(f.Speech, AudioInterval{StartSec: 10, EndSec: 10.1})
		}},
		{name: "silence overlap", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) {
			f.Silence = append(f.Silence, AudioInterval{StartSec: 18.5, EndSec: 20})
		}},
		{name: "pause overlap", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) {
			f.Pauses = append(f.Pauses, AudioInterval{StartSec: 18.5, EndSec: 20})
		}},
		{name: "duplicate overlap", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) {
			f.Overlaps = append(f.Overlaps, f.Overlaps[0])
		}},
		{name: "overlap outside window", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) { f.Overlaps[0].EndSec = 81 }},
		{name: "sound event outside window", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) { f.SoundEvents[0].EndSec = 81 }},
		{name: "eligible outside window", mutate: func(_ *CandidateAudioFeatures, w *AudioFeatureValidationWindow) { w.EligibleUnits[0].StartSec = 9 }},
		{name: "context outside window", mutate: func(_ *CandidateAudioFeatures, w *AudioFeatureValidationWindow) { w.ContextUnits[0].EndSec = 81 }},
		{name: "nil required array", mutate: func(f *CandidateAudioFeatures, _ *AudioFeatureValidationWindow) { f.Pauses = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			features, validationWindow := cloneAudioFeatureFixture(t, valid), window
			test.mutate(&features, &validationWindow)
			if err := ValidateAudioFeatures(features, validationWindow); !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("invalid shared timeline accepted: %v", err)
			}
		})
	}
}

func TestSharedAudioFeatureAllMetricFields(t *testing.T) {
	valid, window := audioFeatureSharedFixture()
	for _, test := range []struct {
		name   string
		mutate func(*CandidateAudioFeatures)
	}{
		{name: "candidate loudness missing", mutate: func(f *CandidateAudioFeatures) { f.Loudness.MeanDBFS = nil }},
		{name: "candidate loudness NaN", mutate: func(f *CandidateAudioFeatures) { f.Loudness.P90DBFS = audioTestFloat(math.NaN()) }},
		{name: "candidate speech rate missing", mutate: func(f *CandidateAudioFeatures) { f.SpeechRate.MaxUnitsPerSec = nil }},
		{name: "candidate speech rate Inf", mutate: func(f *CandidateAudioFeatures) { f.SpeechRate.ChangeUnitsPerSec = audioTestFloat(math.Inf(1)) }},
		{name: "candidate pitch missing", mutate: func(f *CandidateAudioFeatures) { f.Pitch.MedianHz = nil }},
		{name: "candidate pitch NaN", mutate: func(f *CandidateAudioFeatures) { f.Pitch.ChangeHz = audioTestFloat(math.NaN()) }},
		{name: "candidate uncontrolled reason", mutate: func(f *CandidateAudioFeatures) { f.Pitch = PitchMetrics{Reason: "arbitrary_reason"} }},
		{name: "unit unknown ID", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].UnitID = "context-only" }},
		{name: "unit duplicate ID", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics = append(f.UnitMetrics, f.UnitMetrics[0]) }},
		{name: "unit start mismatch", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].StartSec += 0.01 }},
		{name: "unit end mismatch", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].EndSec += 0.01 }},
		{name: "unit loudness missing", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].Loudness.PeakDBFS = nil }},
		{name: "unit speech rate unavailable value", mutate: func(f *CandidateAudioFeatures) {
			f.UnitMetrics[0].SpeechRate = SpeechRateMetrics{Reason: "no_speech", MeanUnitsPerSec: audioTestFloat(0)}
		}},
		{name: "unit pitch NaN", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].Pitch.P90Hz = audioTestFloat(math.NaN()) }},
		{name: "unit available reason", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].Loudness.Reason = "insufficient_samples" }},
		{name: "unit uncontrolled reason", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].Pitch = PitchMetrics{Reason: "custom_text"} }},
		{name: "unsafe unit ID", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics[0].UnitID = "../../audio.wav" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			features := cloneAudioFeatureFixture(t, valid)
			test.mutate(&features)
			if err := ValidateAudioFeatures(features, window); !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("invalid metric field accepted: %v", err)
			}
		})
	}

	t.Run("unit metrics must be sorted", func(t *testing.T) {
		features, validationWindow := cloneAudioFeatureFixture(t, valid), window
		secondUnit := SpeechUnit{ID: "u002", StartSec: 20, EndSec: 25}
		secondMetric := audioTestUnitMetric()
		secondMetric.UnitID, secondMetric.StartSec, secondMetric.EndSec = secondUnit.ID, secondUnit.StartSec, secondUnit.EndSec
		validationWindow.EligibleUnits = append(validationWindow.EligibleUnits, secondUnit)
		features.UnitMetrics = []UnitAudioMetrics{secondMetric, features.UnitMetrics[0]}
		if err := ValidateAudioFeatures(features, validationWindow); !errors.Is(err, ErrInvalidAudioFeatures) {
			t.Fatalf("unsorted unit metrics accepted: %v", err)
		}
	})
}

func TestSharedAudioFeatureResourceLimits(t *testing.T) {
	valid, window := audioFeatureSharedFixture()
	for _, test := range []struct {
		name   string
		mutate func(*CandidateAudioFeatures)
	}{
		{name: "speech array", mutate: func(f *CandidateAudioFeatures) { f.Speech = make([]AudioInterval, MaxAudioFeatureIntervals+1) }},
		{name: "silence array", mutate: func(f *CandidateAudioFeatures) { f.Silence = make([]AudioInterval, MaxAudioFeatureIntervals+1) }},
		{name: "pause array", mutate: func(f *CandidateAudioFeatures) { f.Pauses = make([]AudioInterval, MaxAudioFeatureIntervals+1) }},
		{name: "overlap array", mutate: func(f *CandidateAudioFeatures) { f.Overlaps = make([]OverlapInterval, MaxAudioFeatureIntervals+1) }},
		{name: "unit array", mutate: func(f *CandidateAudioFeatures) { f.UnitMetrics = make([]UnitAudioMetrics, MaxAudioFeatureUnits+1) }},
		{name: "sound event array", mutate: func(f *CandidateAudioFeatures) { f.SoundEvents = make([]SoundEvent, MaxAudioSoundEvents+1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			features := cloneAudioFeatureFixture(t, valid)
			test.mutate(&features)
			if err := ValidateAudioFeatures(features, window); !errors.Is(err, ErrAudioFeatureResourceLimit) {
				t.Fatalf("array limit not enforced: %v", err)
			}
		})
	}

	t.Run("encoded feature is independently limited to 64 KiB", func(t *testing.T) {
		features, validationWindow := cloneAudioFeatureFixture(t, valid), window
		features.Window = AudioInterval{StartSec: 0, EndSec: 5000}
		validationWindow.StartSec, validationWindow.EndSec, validationWindow.MediaDurationSec = 0, 5000, 5000
		features.Speech = make([]AudioInterval, 2000)
		for index := range features.Speech {
			features.Speech[index] = AudioInterval{StartSec: float64(index * 2), EndSec: float64(index*2 + 1)}
		}
		encoded, err := json.Marshal(features)
		if err != nil || len(encoded) <= MaxAudioFeatureJSONBytes {
			t.Fatalf("test fixture did not exceed 64 KiB: bytes=%d err=%v", len(encoded), err)
		}
		if err := ValidateAudioFeatures(features, validationWindow); !errors.Is(err, ErrAudioFeatureResourceLimit) {
			t.Fatalf("64 KiB limit not enforced: %v", err)
		}
		if _, err := DecodeAudioFeaturesJSON(bytes.Repeat([]byte(" "), MaxAudioFeatureJSONBytes+1), validationWindow); !errors.Is(err, ErrAudioFeatureResourceLimit) {
			t.Fatalf("wire 64 KiB limit not enforced before decode: %v", err)
		}
	})
}

func TestStrictAudioFeatureJSONPrivacyAttacks(t *testing.T) {
	valid, window := audioFeatureSharedFixture()
	validJSON, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		field string
	}{
		{name: "PCM samples", field: `,"pcm_samples":[0,1,-1]}`},
		{name: "spectral frames", field: `,"spectral_frames":[[1,2,3]]}`},
		{name: "WAV path", field: `,"wav_path":"C:\\private\\episode.wav"}`},
		{name: "base64 audio", field: `,"audio_base64":"QUJD"}`},
		{name: "generic sample array", field: `,"samples":[1,2,3]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			attack := append([]byte(nil), validJSON[:len(validJSON)-1]...)
			attack = append(attack, []byte(test.field)...)
			_, err := DecodeAudioFeaturesJSON(attack, window)
			if !errors.Is(err, ErrAudioFeaturePrivacy) {
				t.Fatalf("raw media smuggling accepted: %v", err)
			}
		})
	}

	for _, test := range []struct {
		name    string
		backend string
	}{
		{name: "known string WAV path", backend: `C:\private\episode.wav`},
		{name: "known string data URI", backend: "data:audio/wav;base64,QUJD"},
		{name: "known string canonical base64", backend: strings.Repeat("QUJD", 22)},
	} {
		t.Run(test.name, func(t *testing.T) {
			features := cloneAudioFeatureFixture(t, valid)
			features.VAD.Backend = test.backend
			attack, marshalErr := json.Marshal(features)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			_, err := DecodeAudioFeaturesJSON(attack, window)
			if !errors.Is(err, ErrAudioFeaturePrivacy) {
				t.Fatalf("known-field privacy attack accepted: %v", err)
			}
			if strings.Contains(err.Error(), test.backend) || strings.Contains(err.Error(), "private") {
				t.Fatalf("sensitive attack content leaked in error: %v", err)
			}
		})
	}
}

func TestStrictAudioFeatureJSONRejectsUnknownDuplicateAndTrailing(t *testing.T) {
	valid, window := audioFeatureSharedFixture()
	validJSON, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	withWhitespace := append(append([]byte("\n\t"), validJSON...), []byte(" \r\n")...)
	decoded, err := DecodeAudioFeaturesJSON(withWhitespace, window)
	if err != nil || decoded.Schema != AudioFeatureSchemaV1 || len(decoded.UnitMetrics) != 1 {
		t.Fatalf("valid strict JSON rejected: %+v err=%v", decoded, err)
	}

	unknown := append([]byte(nil), validJSON[:len(validJSON)-1]...)
	unknown = append(unknown, []byte(`,"future_field":true}`)...)
	unknownNested := bytes.Replace(validJSON, []byte(`"loudness":{`), []byte(`"loudness":{"future":0,`), 1)
	duplicate := bytes.Replace(validJSON, []byte(`{`), []byte(`{"schema":"audio_features_v1",`), 1)
	duplicateNested := bytes.Replace(validJSON, []byte(`"loudness":{`), []byte(`"loudness":{"available":true,`), 1)
	caseVariant := bytes.Replace(validJSON, []byte(`"schema":`), []byte(`"Schema":`), 1)
	caseDuplicate := bytes.Replace(validJSON, []byte(`{`), []byte(`{"Schema":"audio_features_v1",`), 1)
	deep := append([]byte(nil), validJSON[:len(validJSON)-1]...)
	deep = append(deep, []byte(`,"future":`)...)
	deep = append(deep, []byte(strings.Repeat("[", 70))...)
	deep = append(deep, []byte("0"+strings.Repeat("]", 70)+"}")...)
	for _, test := range []struct {
		name string
		data []byte
	}{
		{name: "unknown top-level field", data: unknown},
		{name: "unknown nested field", data: unknownNested},
		{name: "duplicate top-level field", data: duplicate},
		{name: "duplicate nested field", data: duplicateNested},
		{name: "case variant is not an alias", data: caseVariant},
		{name: "case variant duplicate", data: caseDuplicate},
		{name: "trailing object", data: append(append([]byte(nil), validJSON...), []byte(` {}`)...)},
		{name: "trailing null", data: append(append([]byte(nil), validJSON...), []byte(` null`)...)},
		{name: "truncated", data: validJSON[:len(validJSON)-1]},
		{name: "non-finite number overflow", data: bytes.Replace(validJSON, []byte(`"confidence":0.72`), []byte(`"confidence":1e999`), 1)},
		{name: "excessive nesting", data: deep},
		{name: "null root", data: []byte("null")},
		{name: "legacy visual JSON is not audio features", data: []byte(`{"analysis_chain":"","image":{"mime_type":"image/jpeg","data_base64":"AA=="},"audio_summary":"legacy"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			features, err := DecodeAudioFeaturesJSON(test.data, window)
			if err == nil {
				t.Fatalf("invalid or legacy JSON was swallowed as audio features: %+v", features)
			}
			if !errors.Is(err, ErrInvalidAudioFeatures) {
				t.Fatalf("wrong strict decode error classification: %v", err)
			}
		})
	}
}

func TestAudioFeatureSharedGoldenValidationFixtures(t *testing.T) {
	valid, window := audioFeatureSharedFixture()
	invalidSchema := cloneAudioFeatureFixture(t, valid)
	invalidSchema.Schema = "audio_features_v2"
	invalidTime := cloneAudioFeatureFixture(t, valid)
	invalidTime.Pauses[0].StartSec = invalidTime.Pauses[0].EndSec
	invalidMetric := cloneAudioFeatureFixture(t, valid)
	invalidMetric.UnitMetrics[0].Pitch.MedianHz = audioTestFloat(math.Inf(1))
	for _, test := range []struct {
		name     string
		features CandidateAudioFeatures
		valid    bool
	}{
		{name: "valid", features: valid, valid: true},
		{name: "invalid schema", features: invalidSchema},
		{name: "invalid time", features: invalidTime},
		{name: "invalid metric", features: invalidMetric},
	} {
		t.Run(test.name, func(t *testing.T) {
			localErr := ValidateAudioFeatures(test.features, window)
			serverErr := ValidateCandidateAudioFeatures(test.features, window)
			if (localErr == nil) != test.valid || (serverErr == nil) != test.valid {
				t.Fatalf("shared golden result diverged: local=%v server=%v", localErr, serverErr)
			}
			if (localErr == nil) != (serverErr == nil) || localErr != nil && !errors.Is(serverErr, ErrInvalidAudioFeatures) {
				t.Fatalf("local/server validation classification diverged: local=%v server=%v", localErr, serverErr)
			}
		})
	}
}
