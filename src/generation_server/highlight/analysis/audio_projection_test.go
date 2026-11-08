package analysis

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	highlightaudio "fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
)

func audioProjectionUnit(id string, start, end float64) domain.SpeechUnit {
	return domain.SpeechUnit{ID: id, StartSec: start, EndSec: end, Text: "台词。", AlignmentReliable: true}
}

func audioProjectionContextUnit() domain.SpeechUnit {
	return domain.SpeechUnit{ID: "U00004", StartSec: 25, EndSec: 26.5, Text: "上下文", AlignmentReliable: true}
}

func audioProjectionFrames() []highlightaudio.PCMFrame {
	frames := make([]highlightaudio.PCMFrame, 200)
	for index := range frames {
		start := float64(index) * 0.5
		rms := 0.05
		pitch := 100.0
		if start >= 10 && start < 20 {
			rms = 0.2
		}
		if start >= 25 && start < 26.5 {
			rms = 0.1
			pitch = 200
		}
		dbfs := 20 * math.Log10(rms)
		frames[index] = highlightaudio.PCMFrame{
			StartSec: start, EndSec: start + 0.5, RMS: rms, DBFS: dbfs, PeakDBFS: dbfs + 6,
			ZeroCrossingRate: 0.1, Speech: true, PitchValid: true, PitchHz: pitch, PitchConfidence: 0.9,
		}
	}
	return frames
}

func audioProjectionEpisode() highlightaudio.AudioAnalysis {
	return highlightaudio.AudioAnalysis{
		EpisodeNumber: 2, DurationSec: 100, VAD: domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:  []domain.AudioInterval{{StartSec: 0, EndSec: 5}, {StartSec: 8, EndSec: 12}, {StartSec: 13, EndSec: 15}, {StartSec: 25, EndSec: 26.5}, {StartSec: 90, EndSec: 95}},
		Silence: []domain.AudioInterval{{StartSec: 5, EndSec: 8}, {StartSec: 12, EndSec: 13}, {StartSec: 15, EndSec: 20}},
		Pauses:  []domain.AudioInterval{{StartSec: 7, EndSec: 9}, {StartSec: 12, EndSec: 13}, {StartSec: 80, EndSec: 81}},
		Overlaps: []domain.OverlapInterval{
			{AudioInterval: domain.AudioInterval{StartSec: 7.5, EndSec: 8.5}, Confidence: 0.7},
			{AudioInterval: domain.AudioInterval{StartSec: 9, EndSec: 11}, Confidence: 0.8},
		},
		SoundEvents: []domain.SoundEvent{
			{Type: domain.SoundEventTypeApplause, StartSec: 95, EndSec: 96, Confidence: 0.9},
			{Type: domain.SoundEventTypeMusicClimax, StartSec: 11, EndSec: 12, Confidence: 0.75},
			{Type: domain.SoundEventTypeLaughter, StartSec: 7.5, EndSec: 8.5, Confidence: 0.85},
		},
		Frames: audioProjectionFrames(),
	}
}

func TestCandidateAudioProjectionUsesBoundedContextWindow(t *testing.T) {
	episode := audioProjectionEpisode()
	originalFirst := episode.Speech[0]
	candidate := domain.CandidateSegment{EpisodeNumber: 2, StartSec: 10, EndSec: 20}
	eligible := []domain.SpeechUnit{audioProjectionUnit("U00002", 13, 15), audioProjectionUnit("U00001", 10, 12)}
	result, err := ProjectCandidateAudioFeaturesWithRequest(AudioProjectionRequest{
		Episode: episode, Candidate: candidate, Window: domain.AudioInterval{StartSec: 8, EndSec: 30},
		EligibleUnits: eligible, ContextUnits: []domain.SpeechUnit{audioProjectionContextUnit()}, TextSource: "subtitle:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	features := result.Features
	if features.Window.StartSec != 8 || features.Window.EndSec != 30 || features.Schema != domain.AudioFeatureSchemaV1 {
		t.Fatalf("wrong projection identity/window: %+v", features)
	}
	if len(features.Speech) != 3 || features.Speech[0].StartSec != 8 || features.Speech[0].EndSec != 12 || features.Speech[1].StartSec != 13 {
		t.Fatalf("window included out-of-window speech or failed to clip: %+v", features.Speech)
	}
	if len(features.UnitMetrics) != 2 || features.UnitMetrics[0].UnitID != "U00001" || features.UnitMetrics[1].UnitID != "U00002" {
		t.Fatalf("eligible metrics are not deterministic: %+v", features.UnitMetrics)
	}
	for _, metric := range features.UnitMetrics {
		if metric.UnitID == "U00000" || metric.UnitID == "U00004" || metric.UnitID == "U00099" {
			t.Fatalf("context/outside metric entered eligible projection: %+v", metric)
		}
	}
	if episode.Speech[0] != originalFirst || eligible[0].ID != "U00002" {
		t.Fatal("projection mutated caller-owned analysis or units")
	}
	for _, interval := range append(append([]domain.AudioInterval{}, features.Speech...), features.Silence...) {
		if interval.StartSec < 8 || interval.EndSec > 30 {
			t.Fatalf("interval escaped projection window: %+v", interval)
		}
	}
	encoded, err := json.Marshal(features)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"frames", "pcm", "spectrum", "wav_path", "base64"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("process-local audio data leaked into projection: %s", encoded)
		}
	}
}

func TestCandidateAudioProjectionPreservesEmptySoundEventArray(t *testing.T) {
	episode := audioProjectionEpisode()
	episode.SoundEvents = nil
	result, err := ProjectCandidateAudioFeatures(episode, domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}, domain.AudioInterval{}, []domain.SpeechUnit{audioProjectionUnit("U00001", 10, 12), audioProjectionUnit("U00002", 13, 15)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Features.SoundEvents == nil {
		t.Fatal("absent optional sound-event detector produced a null required array")
	}
}

func TestCandidateAudioProjectionDefaultsToCandidateWindow(t *testing.T) {
	result, err := ProjectCandidateAudioFeatures(audioProjectionEpisode(), domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}, domain.AudioInterval{}, []domain.SpeechUnit{audioProjectionUnit("U00001", 10, 12), audioProjectionUnit("U00002", 13, 15)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Features.Window.StartSec != 10 || result.Features.Window.EndSec != 20 || result.Features.Speech[0].StartSec != 10 {
		t.Fatalf("zero window did not select clipped candidate range: %+v", result.Features)
	}
	if result.Features.SpeechRate.Available || result.Features.SpeechRate.Reason != "transcript_unavailable" {
		t.Fatalf("missing text source was replaced by a zero speech rate: %+v", result.Features.SpeechRate)
	}
}

func TestCandidateAudioProjectionClipsAndSortsSafetyIntervals(t *testing.T) {
	result, err := ProjectCandidateAudioFeaturesWithRequest(AudioProjectionRequest{
		Episode: audioProjectionEpisode(), Candidate: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20},
		Window: domain.AudioInterval{StartSec: 8, EndSec: 30}, EligibleUnits: []domain.SpeechUnit{audioProjectionUnit("U00001", 10, 12), audioProjectionUnit("U00002", 13, 15)},
	})
	if err != nil {
		t.Fatal(err)
	}
	features := result.Features
	if len(features.Pauses) != 2 || features.Pauses[0].StartSec != 8 || features.Pauses[0].EndSec != 9 || features.Pauses[1].StartSec != 12 {
		t.Fatalf("pause guard was dropped or not clipped: %+v", features.Pauses)
	}
	if len(features.Overlaps) != 2 || features.Overlaps[0].StartSec != 8 || features.Overlaps[0].EndSec != 8.5 {
		t.Fatalf("overlap guard was dropped or not clipped: %+v", features.Overlaps)
	}
	for _, intervals := range [][]domain.AudioInterval{features.Speech, features.Silence, features.Pauses} {
		for index := 1; index < len(intervals); index++ {
			if intervals[index].StartSec < intervals[index-1].StartSec {
				t.Fatalf("intervals not sorted: %+v", intervals)
			}
		}
	}
}

func TestCandidateAudioProjectionRejectsSafetyIntervalOverflow(t *testing.T) {
	for _, kind := range []string{"pauses", "overlaps"} {
		t.Run(kind, func(t *testing.T) {
			episode := highlightaudio.AudioAnalysis{
				DurationSec: 1000, VAD: domain.VADStatus{Backend: "energy_v1", Reliable: true},
				Speech: []domain.AudioInterval{}, Silence: []domain.AudioInterval{}, Pauses: []domain.AudioInterval{}, Overlaps: []domain.OverlapInterval{}, SoundEvents: []domain.SoundEvent{},
			}
			for index := 0; index < domain.MaxAudioFeatureIntervals+1; index++ {
				start := float64(index) * 0.03
				if kind == "pauses" {
					episode.Pauses = append(episode.Pauses, domain.AudioInterval{StartSec: start, EndSec: start + 0.01})
				} else {
					episode.Overlaps = append(episode.Overlaps, domain.OverlapInterval{AudioInterval: domain.AudioInterval{StartSec: start, EndSec: start + 0.01}, Confidence: 0.8})
				}
			}
			_, err := ProjectCandidateAudioFeatures(episode, domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 100}, domain.AudioInterval{}, nil)
			if !errors.Is(err, domain.ErrAudioFeatureResourceLimit) {
				t.Fatalf("safety interval overflow was truncated or accepted: %v", err)
			}
		})
	}
}

func TestCandidateAudioProjectionKeepsContextOutOfUnitMetrics(t *testing.T) {
	episode := audioProjectionEpisode()
	result, err := ProjectCandidateAudioFeaturesWithRequest(AudioProjectionRequest{
		Episode: episode, Candidate: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}, Window: domain.AudioInterval{StartSec: 8, EndSec: 30},
		EligibleUnits: []domain.SpeechUnit{audioProjectionUnit("U00001", 10, 12)}, ContextUnits: []domain.SpeechUnit{audioProjectionContextUnit()}, TextSource: "subtitle:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Features.UnitMetrics) != 1 || result.Features.UnitMetrics[0].UnitID != "U00001" {
		t.Fatalf("context unit became selectable metric: %+v", result.Features.UnitMetrics)
	}
	metric := result.Features.UnitMetrics[0]
	if metric.StartSec != 10 || metric.EndSec != 12 || metric.UnitID != "U00001" {
		t.Fatalf("unit metric lost its exact time association: %+v", metric)
	}
}

func TestCandidateAudioProjectionAggregatesFiniteValuesAndReasons(t *testing.T) {
	request := AudioProjectionRequest{
		Episode: audioProjectionEpisode(), Candidate: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}, Window: domain.AudioInterval{StartSec: 8, EndSec: 30},
		EligibleUnits: []domain.SpeechUnit{audioProjectionUnit("U00001", 10, 12), audioProjectionUnit("U00002", 13, 15)},
		ContextUnits:  []domain.SpeechUnit{audioProjectionContextUnit()}, TextSource: "subtitle:test",
	}
	result, err := ProjectCandidateAudioFeaturesWithRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	features := result.Features
	wantDBFS := 20 * math.Log10(0.2)
	wantChange := 20 * math.Log10(2)
	if !features.Loudness.Available || math.Abs(*features.Loudness.MeanDBFS-wantDBFS) > 1e-9 ||
		math.Abs(*features.Loudness.P90DBFS-wantDBFS) > 1e-9 || math.Abs(*features.Loudness.ChangeDB-wantChange) > 1e-9 {
		t.Fatalf("unexpected loudness aggregate: %+v", features.Loudness)
	}
	if !features.SpeechRate.Available || *features.SpeechRate.MeanUnitsPerSec != 1 || *features.SpeechRate.MaxUnitsPerSec != 1 || *features.SpeechRate.ChangeUnitsPerSec != -1 {
		t.Fatalf("unexpected speech-rate aggregate: %+v", features.SpeechRate)
	}
	if !features.Pitch.Available || *features.Pitch.MedianHz != 100 || *features.Pitch.P90Hz != 100 || *features.Pitch.ChangeHz != -100 {
		t.Fatalf("unexpected pitch aggregate: %+v", features.Pitch)
	}
	for _, value := range []*float64{features.Loudness.MeanDBFS, features.Loudness.PeakDBFS, features.Loudness.P90DBFS, features.Loudness.ChangeDB,
		features.SpeechRate.MeanUnitsPerSec, features.SpeechRate.MaxUnitsPerSec, features.SpeechRate.ChangeUnitsPerSec,
		features.Pitch.MedianHz, features.Pitch.P90Hz, features.Pitch.ChangeHz} {
		if value == nil || !domain.Finite(*value) {
			t.Fatalf("aggregate contains a non-finite or missing value: %+v", features)
		}
	}

	unavailable := audioProjectionEpisode()
	for index := range unavailable.Frames {
		unavailable.Frames[index].PitchValid = false
		unavailable.Frames[index].PitchHz = 0
	}
	request.Episode = unavailable
	result, err = ProjectCandidateAudioFeaturesWithRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Features.Pitch.Available || result.Features.Pitch.Reason != "insufficient_voiced_frames" || result.Features.Pitch.MedianHz != nil {
		t.Fatalf("unavailable pitch used a zero substitute or lost its reason: %+v", result.Features.Pitch)
	}

	nonFinite := audioProjectionEpisode()
	nonFinite.Frames[20].RMS = math.Inf(1)
	request.Episode = nonFinite
	if _, err := ProjectCandidateAudioFeaturesWithRequest(request); !errors.Is(err, domain.ErrInvalidAudioFeatures) {
		t.Fatalf("non-finite aggregate input accepted: %v", err)
	}
}

func TestCandidateAudioProjectionSoundEventsHaveControlledDegradation(t *testing.T) {
	episode := audioProjectionEpisode()
	episode.SoundEvents = append(episode.SoundEvents,
		domain.SoundEvent{Type: "unknown", StartSec: 14, EndSec: 15, Confidence: 0.9},
		domain.SoundEvent{Type: domain.SoundEventTypeApplause, StartSec: 16, EndSec: 17, Confidence: math.NaN()},
	)
	result, err := ProjectCandidateAudioFeatures(episode, domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}, domain.AudioInterval{StartSec: 8, EndSec: 30}, []domain.SpeechUnit{audioProjectionUnit("U00001", 10, 12), audioProjectionUnit("U00002", 13, 15)})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Features.SoundEvents) != 2 || result.Features.SoundEvents[0].Type != domain.SoundEventTypeLaughter || result.Features.SoundEvents[0].StartSec != 8 {
		t.Fatalf("valid events were not clipped/sorted with invalid events degraded: %+v", result.Features.SoundEvents)
	}
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != DiagnosticSoundEventDegraded {
		t.Fatalf("non-safety event degradation was not explicit: %+v", result.Diagnostics)
	}

	episode = audioProjectionEpisode()
	episode.SoundEvents = nil
	for index := 0; index < domain.MaxAudioSoundEvents+20; index++ {
		start := float64(index) * 0.1
		episode.SoundEvents = append(episode.SoundEvents, domain.SoundEvent{Type: domain.SoundEventTypeLaughter, StartSec: start, EndSec: start + 0.05, Confidence: 0.8})
	}
	result, err = ProjectCandidateAudioFeatures(episode, domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 40}, domain.AudioInterval{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Features.SoundEvents) != domain.MaxAudioSoundEvents || len(result.Diagnostics) != 1 {
		t.Fatalf("sound event cap is not deterministic and diagnosed: events=%d diagnostics=%+v", len(result.Features.SoundEvents), result.Diagnostics)
	}

	invalidSafety := audioProjectionEpisode()
	invalidSafety.Overlaps[0].Confidence = math.NaN()
	if _, err := ProjectCandidateAudioFeatures(invalidSafety, domain.CandidateSegment{EpisodeNumber: 1, StartSec: 10, EndSec: 20}, domain.AudioInterval{StartSec: 8, EndSec: 30}, nil); !errors.Is(err, domain.ErrInvalidAudioFeatures) {
		t.Fatalf("invalid safety overlap was degraded like an optional event: %v", err)
	}
}
