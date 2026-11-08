package domain

import (
	"errors"
	"testing"
)

func TestParseAnalysisChain(t *testing.T) {
	for _, value := range []string{
		"audio_text_v1",
		"audio_text_stream_v1",
		"legacy_contact_sheet_v1",
	} {
		chain, err := ParseAnalysisChain(value)
		if err != nil {
			t.Fatalf("ParseAnalysisChain(%q): %v", value, err)
		}
		if chain != AnalysisChain(value) {
			t.Fatalf("ParseAnalysisChain(%q) = %q", value, chain)
		}
	}
}

func TestParseAnalysisChainRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{
		"",
		"unknown",
		"audio_text_v2",
		"legacy_contact_sheet",
		"AUDIO_TEXT_V1",
		"LEGACY_CONTACT_SHEET_V1",
		"Audio_Text_V1",
		" audio_text_v1",
		"audio_text_v1 ",
	} {
		chain, err := ParseAnalysisChain(value)
		if !errors.Is(err, ErrInvalidAnalysisChain) {
			t.Fatalf("ParseAnalysisChain(%q) error = %v", value, err)
		}
		if chain != "" {
			t.Fatalf("ParseAnalysisChain(%q) returned %q on error", value, chain)
		}
	}
}
