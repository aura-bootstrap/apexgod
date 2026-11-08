package domain

import (
	"errors"
	"testing"
)

func TestValidateAnalysisVersions(t *testing.T) {
	for _, test := range []struct {
		name   string
		chain  AnalysisChain
		schema string
		prompt string
	}{
		{name: "audio text v1", chain: AnalysisChainAudioTextV1, schema: AudioFeatureSchemaV1, prompt: AudioTextPromptV1},
		{name: "audio text stream v1", chain: AnalysisChainAudioTextStreamV1, schema: AudioFeatureSchemaV1, prompt: AudioTextPromptV1},
		{name: "legacy has no audio text versions", chain: AnalysisChainLegacyContactSheetV1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateAnalysisVersions(test.chain, test.schema, test.prompt); err != nil {
				t.Fatalf("valid version combination rejected: %v", err)
			}
		})
	}
	if AudioFeatureSchemaV1 != "audio_features_v1" || AudioTextPromptV1 != "audio_text_prompt_v1" {
		t.Fatal("wire version constants changed")
	}
}

func TestValidateAnalysisVersionsRejectsUnsupportedOrMixedVersions(t *testing.T) {
	for _, test := range []struct {
		name   string
		chain  AnalysisChain
		schema string
		prompt string
	}{
		{name: "empty chain", schema: AudioFeatureSchemaV1, prompt: AudioTextPromptV1},
		{name: "unknown chain", chain: "unknown", schema: AudioFeatureSchemaV1, prompt: AudioTextPromptV1},
		{name: "uppercase chain", chain: "AUDIO_TEXT_V1", schema: AudioFeatureSchemaV1, prompt: AudioTextPromptV1},
		{name: "empty schema", chain: AnalysisChainAudioTextV1, prompt: AudioTextPromptV1},
		{name: "unknown schema", chain: AnalysisChainAudioTextV1, schema: "audio_features_v2", prompt: AudioTextPromptV1},
		{name: "uppercase schema", chain: AnalysisChainAudioTextV1, schema: "AUDIO_FEATURES_V1", prompt: AudioTextPromptV1},
		{name: "empty prompt", chain: AnalysisChainAudioTextV1, schema: AudioFeatureSchemaV1},
		{name: "unknown prompt", chain: AnalysisChainAudioTextV1, schema: AudioFeatureSchemaV1, prompt: "audio_text_prompt_v2"},
		{name: "legacy with schema", chain: AnalysisChainLegacyContactSheetV1, schema: AudioFeatureSchemaV1},
		{name: "legacy with prompt", chain: AnalysisChainLegacyContactSheetV1, prompt: AudioTextPromptV1},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateAnalysisVersions(test.chain, test.schema, test.prompt)
			if !errors.Is(err, ErrInvalidAnalysisVersions) {
				t.Fatalf("error = %v, want ErrInvalidAnalysisVersions", err)
			}
		})
	}
}
