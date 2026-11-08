package highlightapi

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

const (
	maxAudioTextUnits     = domain.MaxAudioFeatureUnits
	maxAudioUnitTextBytes = 64 << 10
)

func invalidAnalysisChainError() *Error {
	return &Error{Code: CodeAnalysisChainInvalid, Message: "highlight analysis chain is invalid", Status: 400}
}

func invalidAudioFeaturesError() *Error {
	return &Error{Code: CodeAudioFeaturesInvalid, Message: "highlight audio features are invalid", Status: 400}
}

func scoreValidationError(err error) *Error {
	var classified *Error
	if errors.As(err, &classified) {
		return classified
	}
	var shared *scoring.Error
	if errors.As(err, &shared) {
		switch shared.Kind {
		case scoring.ErrorKindAudioFeatures:
			return invalidAudioFeaturesError()
		case scoring.ErrorKindAnalysisChain:
			return invalidAnalysisChainError()
		}
	}
	return &Error{Code: CodeInvalidRequest, Message: "invalid highlight score request", Status: 400}
}

// validateCandidateAnalysis keeps legacy and audio_text_v1 disjoint. It runs
// before authorization, secret resolution, image decoding and Provider calls.
func validateCandidateAnalysis(input scoring.CandidateInput) error {
	switch input.AnalysisChain {
	case "":
		if input.AudioFeatures != nil {
			return invalidAnalysisChainError()
		}
		return nil
	case domain.AnalysisChainLegacyContactSheetV1:
		if input.AudioFeatures != nil {
			return invalidAnalysisChainError()
		}
		return nil
	case domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1:
		if input.Image != nil || input.ContactSheetPath != "" || input.AudioSummary != "" || input.ShotSummary != "" {
			return invalidAnalysisChainError()
		}
		if err := validateAudioTextUnits(input); err != nil {
			return err
		}
		if err := validateCandidateAudioFeatures(input); err != nil {
			return invalidAudioFeaturesError()
		}
		// Exercise the same public normalization and request constructor used by
		// local, direct and remote scoring before authorization or secret access.
		_, err := scoring.BuildTextRequest(input, scoring.ModelConfig{Model: "audio-text-validation"})
		return err
	default:
		return invalidAnalysisChainError()
	}
}

func validateAudioTextUnits(input scoring.CandidateInput) error {
	if len(input.EligibleUnits) == 0 || len(input.EligibleUnits) > maxAudioTextUnits || len(input.ContextUnits) > maxAudioTextUnits {
		return errors.New("highlight audio-text speech units are invalid")
	}
	if len(input.SourceSignals) > 128 {
		return errors.New("highlight candidate source signals are invalid")
	}
	for _, signal := range input.SourceSignals {
		if signal == "" || len(signal) > 128 || strings.TrimSpace(signal) != signal || !utf8.ValidString(signal) {
			return errors.New("highlight candidate source signals are invalid")
		}
	}
	seen := make(map[string]struct{}, len(input.EligibleUnits)+len(input.ContextUnits))
	textBytes := 0
	for _, group := range []struct {
		units    []domain.SpeechUnit
		eligible bool
	}{{input.EligibleUnits, true}, {input.ContextUnits, false}} {
		previousStart := -1.0
		previousEnd := -1.0
		for _, unit := range group.units {
			outOfOrder := unit.StartSec < previousStart
			if group.eligible {
				// Match the shared eligible-unit continuity rule: touching units are
				// valid, while overlap or unstable ordering is rejected.
				outOfOrder = unit.StartSec < previousEnd
			}
			if !validIdentifier(unit.ID) || strings.TrimSpace(unit.Text) == "" || !utf8.ValidString(unit.Text) || len(unit.Text) > maxAudioUnitTextBytes ||
				!domain.ValidRange(unit.StartSec, unit.EndSec) || outOfOrder {
				return errors.New("highlight audio-text speech units are invalid")
			}
			if _, exists := seen[unit.ID]; exists {
				return errors.New("highlight audio-text speech unit IDs are not unique")
			}
			seen[unit.ID] = struct{}{}
			previousStart = unit.StartSec
			previousEnd = unit.EndSec
			textBytes += len(unit.Text)
			if textBytes > 256<<10 {
				return errors.New("highlight audio-text speech text is too large")
			}
			if group.eligible {
				if !unit.AlignmentReliable || unit.StartSec < input.StartSec || unit.EndSec > input.EndSec {
					return errors.New("highlight eligible speech units are invalid")
				}
			}
			for _, word := range unit.Words {
				if err := word.Validate(); err != nil || word.StartSec < unit.StartSec || word.EndSec > unit.EndSec {
					return errors.New("highlight speech-unit word timing is invalid")
				}
			}
		}
	}
	return nil
}

func audioFeatureValidationWindow(input scoring.CandidateInput, featureWindow domain.AudioInterval) domain.AudioFeatureValidationWindow {
	return domain.AudioFeatureValidationWindow{
		StartSec: featureWindow.StartSec, EndSec: featureWindow.EndSec,
		// ScoreRequest has no independent media-duration field. The feature-window
		// end is the conservative upper bound available on this wire.
		MediaDurationSec: featureWindow.EndSec,
		EligibleUnits:    input.EligibleUnits, ContextUnits: input.ContextUnits,
	}
}

func validateFeatureWindowContainsCandidate(input scoring.CandidateInput, featureWindow domain.AudioInterval) error {
	if featureWindow.StartSec > input.StartSec || featureWindow.EndSec < input.EndSec {
		return errors.New("audio feature window does not contain candidate")
	}
	return nil
}

func validateCandidateAudioFeatures(input scoring.CandidateInput) error {
	if input.AudioFeatures == nil {
		return errors.New("audio features are required")
	}
	if err := validateFeatureWindowContainsCandidate(input, input.AudioFeatures.Window); err != nil {
		return err
	}
	encoded, err := json.Marshal(input.AudioFeatures)
	if err != nil {
		return errors.New("audio feature JSON is invalid")
	}
	_, err = domain.DecodeCandidateAudioFeaturesJSON(encoded, audioFeatureValidationWindow(input, input.AudioFeatures.Window))
	return err
}

// validateAudioTextWire applies the shared strict feature decoder before the
// general request decoder. Unknown, case-variant or duplicate feature fields
// therefore receive the stable audio-feature error before authorization.
func validateAudioTextWire(body []byte) error {
	var wire struct {
		Candidate struct {
			AnalysisChain domain.AnalysisChain `json:"analysis_chain"`
			StartSec      float64              `json:"candidate_start_sec"`
			EndSec        float64              `json:"candidate_end_sec"`
			EligibleUnits []domain.SpeechUnit  `json:"eligible_units"`
			ContextUnits  []domain.SpeechUnit  `json:"context_units"`
			AudioFeatures json.RawMessage      `json:"audio_features"`
		} `json:"candidate"`
	}
	if err := json.Unmarshal(body, &wire); err != nil || !domain.IsAudioTextAnalysis(wire.Candidate.AnalysisChain) {
		return nil
	}
	candidate := scoring.CandidateInput{
		AnalysisChain: wire.Candidate.AnalysisChain, StartSec: wire.Candidate.StartSec, EndSec: wire.Candidate.EndSec,
		EligibleUnits: wire.Candidate.EligibleUnits, ContextUnits: wire.Candidate.ContextUnits,
	}
	// Preserve the existing base-candidate error classification. The general
	// request validator below reports these failures as HIGHLIGHT_INVALID_REQUEST.
	if !finite(candidate.StartSec) || !finite(candidate.EndSec) || candidate.StartSec < 0 || candidate.EndSec <= candidate.StartSec || validateAudioTextUnits(candidate) != nil {
		return nil
	}
	var envelope struct {
		Window domain.AudioInterval `json:"window"`
	}
	if err := json.Unmarshal(wire.Candidate.AudioFeatures, &envelope); err != nil || validateFeatureWindowContainsCandidate(candidate, envelope.Window) != nil {
		return invalidAudioFeaturesError()
	}
	if _, err := domain.DecodeCandidateAudioFeaturesJSON(wire.Candidate.AudioFeatures, audioFeatureValidationWindow(candidate, envelope.Window)); err != nil {
		return invalidAudioFeaturesError()
	}
	return nil
}

func validateAuthorizedAnalysis(input scoring.CandidateInput, config PublicConfig) error {
	configChain := config.analysisChain()
	switch input.AnalysisChain {
	case "", domain.AnalysisChainLegacyContactSheetV1:
		if configChain != domain.AnalysisChainLegacyContactSheetV1 {
			return errors.New("legacy request does not match the fixed config")
		}
	case domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1:
		if configChain != input.AnalysisChain || input.AudioFeatures == nil || config.AudioFeatureSchema != input.AudioFeatures.Schema {
			return errors.New("audio-text request does not match the fixed config")
		}
	default:
		return errors.New("unknown request analysis chain")
	}
	return nil
}
