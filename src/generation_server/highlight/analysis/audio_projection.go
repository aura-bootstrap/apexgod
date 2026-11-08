package analysis

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"

	highlightaudio "fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
)

const DiagnosticSoundEventDegraded = "HIGHLIGHT_SOUND_EVENT_DEGRADED"

// AudioAnalysis aliases the complete per-episode analyzer result. Its Frames
// remain process-local and are consumed only by the reviewed metric calculator;
// they are never copied into CandidateAudioFeatures.
type AudioAnalysis = highlightaudio.AudioAnalysis

// EpisodeAudioAnalysis makes the per-episode scope explicit at call sites.
type EpisodeAudioAnalysis = highlightaudio.AudioAnalysis

// AudioProjectionRequest identifies one candidate and its read-only context.
// A zero Window selects the candidate range; a non-zero window must contain the
// candidate and remain inside the episode media timeline. TextSource controls
// speech-rate availability but is not itself serialized into audio features.
type AudioProjectionRequest struct {
	Episode       highlightaudio.AudioAnalysis
	Candidate     domain.CandidateSegment
	Window        domain.AudioInterval
	EligibleUnits []domain.SpeechUnit
	ContextUnits  []domain.SpeechUnit
	TextSource    string
}

// AudioProjectionResult carries safe structured features plus optional
// non-fatal degradation. Safety evidence is never silently truncated.
type AudioProjectionResult struct {
	Features    domain.CandidateAudioFeatures
	Diagnostics []domain.Diagnostic
}

// ProjectCandidateAudioFeatures projects one candidate without mutating the
// episode analysis or the caller's unit slices.
func ProjectCandidateAudioFeatures(episode highlightaudio.AudioAnalysis, candidate domain.CandidateSegment, window domain.AudioInterval, eligibleUnits []domain.SpeechUnit) (AudioProjectionResult, error) {
	return ProjectCandidateAudioFeaturesWithRequest(AudioProjectionRequest{
		Episode: episode, Candidate: candidate, Window: window, EligibleUnits: eligibleUnits,
	})
}

// ProjectCandidateAudioFeaturesWithRequest is the complete projection entry.
func ProjectCandidateAudioFeaturesWithRequest(request AudioProjectionRequest) (AudioProjectionResult, error) {
	episode := request.Episode
	candidate := request.Candidate
	if !domain.Finite(episode.DurationSec) || episode.DurationSec <= 0 {
		return AudioProjectionResult{}, fmt.Errorf("%w: episode audio duration is invalid", domain.ErrInvalidAudioFeatures)
	}
	if err := candidate.Validate(); err != nil || candidate.EndSec > episode.DurationSec {
		return AudioProjectionResult{}, fmt.Errorf("%w: candidate is outside the episode timeline", domain.ErrInvalidAudioFeatures)
	}
	window := request.Window
	if window == (domain.AudioInterval{}) {
		window = domain.AudioInterval{StartSec: candidate.StartSec, EndSec: candidate.EndSec}
	}
	if err := window.Validate(); err != nil || window.StartSec > candidate.StartSec ||
		window.EndSec < candidate.EndSec || window.EndSec > episode.DurationSec {
		return AudioProjectionResult{}, fmt.Errorf("%w: candidate context window is invalid", domain.ErrInvalidAudioFeatures)
	}
	if err := episode.VAD.Validate(); err != nil {
		return AudioProjectionResult{}, err
	}

	speech, err := projectAudioIntervals(episode.Speech, window)
	if err != nil {
		return AudioProjectionResult{}, err
	}
	silence, err := projectAudioIntervals(episode.Silence, window)
	if err != nil {
		return AudioProjectionResult{}, err
	}
	pauses, err := projectAudioIntervals(episode.Pauses, window)
	if err != nil {
		return AudioProjectionResult{}, err
	}
	overlaps, err := projectOverlapIntervals(episode.Overlaps, window)
	if err != nil {
		return AudioProjectionResult{}, err
	}
	for name, count := range map[string]int{
		"speech": len(speech), "silence": len(silence), "pauses": len(pauses), "overlaps": len(overlaps),
	} {
		if count > domain.MaxAudioFeatureIntervals {
			return AudioProjectionResult{}, fmt.Errorf("%w: %w: projected %s intervals", domain.ErrInvalidAudioFeatures, domain.ErrAudioFeatureResourceLimit, name)
		}
	}

	eligible := append([]domain.SpeechUnit(nil), request.EligibleUnits...)
	sort.SliceStable(eligible, func(i, j int) bool { return speechUnitLess(eligible[i], eligible[j]) })
	contextUnits := append([]domain.SpeechUnit(nil), request.ContextUnits...)
	sort.SliceStable(contextUnits, func(i, j int) bool { return speechUnitLess(contextUnits[i], contextUnits[j]) })
	if len(eligible) > domain.MaxAudioFeatureUnits || len(contextUnits) > domain.MaxAudioFeatureUnits {
		return AudioProjectionResult{}, fmt.Errorf("%w: %w: projected speech units", domain.ErrInvalidAudioFeatures, domain.ErrAudioFeatureResourceLimit)
	}
	metrics, err := highlightaudio.CalculateCandidateMetrics(episode.Frames, episode.Speech, highlightaudio.CandidateMetricRequest{
		Window:        domain.AudioInterval{StartSec: candidate.StartSec, EndSec: candidate.EndSec},
		EligibleUnits: eligible,
		ContextUnits:  contextUnits,
		TextSource:    request.TextSource,
	})
	if err != nil {
		return AudioProjectionResult{}, fmt.Errorf("%w: candidate audio metrics are invalid", domain.ErrInvalidAudioFeatures)
	}
	soundEvents, soundEventsDegraded := projectSoundEvents(episode.SoundEvents, window)
	features := domain.CandidateAudioFeatures{
		Schema: domain.AudioFeatureSchemaV1, Window: window, VAD: episode.VAD,
		Speech: speech, Silence: silence, Pauses: pauses, Overlaps: overlaps,
		Loudness: metrics.Loudness, SpeechRate: metrics.SpeechRate, Pitch: metrics.Pitch,
		UnitMetrics: metrics.UnitMetrics, SoundEvents: soundEvents,
	}
	for {
		encoded, marshalErr := json.Marshal(features)
		if marshalErr != nil {
			return AudioProjectionResult{}, fmt.Errorf("%w: projected features cannot be encoded", domain.ErrInvalidAudioFeatures)
		}
		if len(encoded) <= domain.MaxAudioFeatureJSONBytes {
			break
		}
		if len(features.SoundEvents) == 0 {
			return AudioProjectionResult{}, fmt.Errorf("%w: %w: projected audio feature JSON exceeds 64 KiB", domain.ErrInvalidAudioFeatures, domain.ErrAudioFeatureResourceLimit)
		}
		// Sound events are optional, non-safety evidence. Remove the latest events
		// deterministically and report degradation rather than dropping pauses or
		// overlap guards to fit the request.
		features.SoundEvents = features.SoundEvents[:len(features.SoundEvents)-1]
		soundEventsDegraded = true
	}
	validationWindow := domain.AudioFeatureValidationWindow{
		StartSec: window.StartSec, EndSec: window.EndSec, MediaDurationSec: episode.DurationSec,
		EligibleUnits: eligible, ContextUnits: contextUnits,
	}
	if err := domain.ValidateAudioFeatures(features, validationWindow); err != nil {
		return AudioProjectionResult{}, err
	}
	result := AudioProjectionResult{Features: features, Diagnostics: append([]domain.Diagnostic(nil), episode.Diagnostics...)}
	if result.Diagnostics == nil {
		result.Diagnostics = []domain.Diagnostic{}
	}
	if soundEventsDegraded {
		result.Diagnostics = append(result.Diagnostics, domain.Diagnostic{
			Code: DiagnosticSoundEventDegraded, Message: "可选声音事件已降级", EpisodeNumber: candidate.EpisodeNumber,
		})
	}
	return result, nil
}

func projectAudioIntervals(source []domain.AudioInterval, window domain.AudioInterval) ([]domain.AudioInterval, error) {
	projected := make([]domain.AudioInterval, 0, len(source))
	for _, interval := range source {
		if err := interval.Validate(); err != nil {
			return nil, err
		}
		clipped, intersects := clipAudioInterval(interval, window)
		if intersects {
			projected = append(projected, clipped)
		}
	}
	sort.SliceStable(projected, func(i, j int) bool {
		if projected[i].StartSec != projected[j].StartSec {
			return projected[i].StartSec < projected[j].StartSec
		}
		return projected[i].EndSec < projected[j].EndSec
	})
	return projected, nil
}

func projectOverlapIntervals(source []domain.OverlapInterval, window domain.AudioInterval) ([]domain.OverlapInterval, error) {
	projected := make([]domain.OverlapInterval, 0, len(source))
	for _, interval := range source {
		if err := interval.Validate(); err != nil {
			return nil, err
		}
		clipped, intersects := clipAudioInterval(interval.AudioInterval, window)
		if intersects {
			projected = append(projected, domain.OverlapInterval{AudioInterval: clipped, Confidence: interval.Confidence})
		}
	}
	sort.SliceStable(projected, func(i, j int) bool {
		if projected[i].StartSec != projected[j].StartSec {
			return projected[i].StartSec < projected[j].StartSec
		}
		return projected[i].EndSec < projected[j].EndSec
	})
	return projected, nil
}

func clipAudioInterval(interval, window domain.AudioInterval) (domain.AudioInterval, bool) {
	start := math.Max(interval.StartSec, window.StartSec)
	end := math.Min(interval.EndSec, window.EndSec)
	if end <= start {
		return domain.AudioInterval{}, false
	}
	return domain.AudioInterval{StartSec: start, EndSec: end}, true
}

func projectSoundEvents(source []domain.SoundEvent, window domain.AudioInterval) ([]domain.SoundEvent, bool) {
	projected := make([]domain.SoundEvent, 0, len(source))
	degraded := false
	for _, event := range source {
		interval := domain.AudioInterval{StartSec: event.StartSec, EndSec: event.EndSec}
		if interval.Validate() != nil {
			degraded = true
			continue
		}
		clipped, intersects := clipAudioInterval(interval, window)
		if !intersects {
			continue
		}
		clippedEvent := domain.SoundEvent{Type: event.Type, StartSec: clipped.StartSec, EndSec: clipped.EndSec, Confidence: event.Confidence}
		if clippedEvent.Validate() != nil {
			degraded = true
			continue
		}
		projected = append(projected, clippedEvent)
	}
	projected = domain.SortedSoundEvents(projected)
	if len(projected) > domain.MaxAudioSoundEvents {
		projected = projected[:domain.MaxAudioSoundEvents]
		degraded = true
	}
	return projected, degraded
}

func speechUnitLess(left, right domain.SpeechUnit) bool {
	if left.StartSec != right.StartSec {
		return left.StartSec < right.StartSec
	}
	if left.EndSec != right.EndSec {
		return left.EndSec < right.EndSec
	}
	return left.ID < right.ID
}
