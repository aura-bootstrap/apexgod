package scoring

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

func audioTextCandidateForTest() CandidateInput {
	return CandidateInput{
		RequestID: "request-1", TaskID: "task-1", EpisodeNumber: 1, CandidateIndex: 0,
		StartSec: 10, EndSec: 80,
		AnalysisChain:     domain.AnalysisChainAudioTextV1,
		AudioFeatures:     &domain.CandidateAudioFeatures{Schema: domain.AudioFeatureSchemaV1},
		MinHighlightScore: DefaultMinHighlightScore, MinCompletenessScore: DefaultMinCompletenessScore,
	}
}

// TestCandidateInputOldJSONSemanticsRemainUnchanged 钉住 V2 线协议:旧调用方的
// 无链 JSON 仍解码为 legacy 语义,零值省略与字段集不得被本次删除污染。
func TestCandidateInputOldJSONSemanticsRemainUnchanged(t *testing.T) {
	var decoded CandidateInput
	oldJSON := `{"request_id":"old-request","task_id":"old-task","episode":1,"candidate_index":0,"candidate_start_sec":0,"candidate_end_sec":60,"audio_summary":"legacy audio","shot_summary":"legacy shots","image":{"mime_type":"image/jpeg","data_base64":"AA=="},"min_highlight_score":0.7,"min_completeness_score":0.8}`
	if err := json.Unmarshal([]byte(oldJSON), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.AnalysisChain != "" || decoded.AudioFeatures != nil || decoded.Image == nil {
		t.Fatalf("old JSON semantics changed: %+v", decoded)
	}
	if err := decoded.ValidateAnalysisInput(); err != nil {
		t.Fatalf("old JSON rejected: %v", err)
	}
}

func TestCandidateInputAnalysisChainIsolation(t *testing.T) {
	if err := audioTextCandidateForTest().ValidateAnalysisInput(); err != nil {
		t.Fatalf("valid audio-text input rejected: %v", err)
	}
	legacy := audioTextCandidateForTest()
	legacy.AnalysisChain = domain.AnalysisChainLegacyContactSheetV1
	legacy.AudioFeatures = nil
	legacy.Image = &ImageInput{MIMEType: "image/jpeg", DataBase64: "AA=="}
	legacy.ContactSheetPath = `C:\legacy\contact.jpg`
	legacy.AudioSummary = "legacy audio summary"
	legacy.ShotSummary = "legacy shot summary"
	if err := legacy.ValidateAnalysisInput(); err != nil {
		t.Fatalf("explicit legacy input rejected: %v", err)
	}

	for _, test := range []struct {
		name   string
		mutate func(*CandidateInput)
		code   string
	}{
		{name: "unknown chain", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.AnalysisChain = "AUDIO_TEXT_V1" }},
		{name: "empty chain with audio features", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.AnalysisChain = "" }},
		{name: "legacy with audio features", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.AnalysisChain = domain.AnalysisChainLegacyContactSheetV1 }},
		{name: "audio chain without features", code: CodeAudioFeaturesInvalid, mutate: func(input *CandidateInput) { input.AudioFeatures = nil }},
		{name: "unknown feature schema", code: CodeAudioFeaturesInvalid, mutate: func(input *CandidateInput) { input.AudioFeatures.Schema = "audio_features_v2" }},
		{name: "empty feature schema", code: CodeAudioFeaturesInvalid, mutate: func(input *CandidateInput) { input.AudioFeatures.Schema = "" }},
		{name: "image", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.Image = &ImageInput{MIMEType: "image/jpeg", DataBase64: "AA=="} }},
		{name: "contact sheet path", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.ContactSheetPath = `C:\private\contact.jpg` }},
		{name: "legacy audio summary", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.AudioSummary = "legacy" }},
		{name: "legacy shot summary", code: CodeAnalysisChainInvalid, mutate: func(input *CandidateInput) { input.ShotSummary = "legacy" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := audioTextCandidateForTest()
			test.mutate(&input)
			err := input.ValidateAnalysisInput()
			var classified *Error
			if !errors.As(err, &classified) || classified.Code != test.code {
				t.Fatalf("error = %#v, want code %s", err, test.code)
			}
			if strings.Contains(err.Error(), `C:\private`) {
				t.Fatalf("sensitive path leaked in error: %v", err)
			}
		})
	}
}

func TestCandidateInputAudioTextJSONContainsOnlyNewStructuredFields(t *testing.T) {
	input := audioTextCandidateForTest()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	if string(object["analysis_chain"]) != `"audio_text_v1"` {
		t.Fatalf("analysis chain missing from new JSON: %s", data)
	}
	var features map[string]json.RawMessage
	if err := json.Unmarshal(object["audio_features"], &features); err != nil {
		t.Fatal(err)
	}
	if string(features["schema"]) != `"audio_features_v1"` {
		t.Fatalf("audio feature schema missing from new JSON: %s", data)
	}
	for _, field := range []string{"image", "audio_summary", "shot_summary", "contact_sheet_path"} {
		if _, exists := object[field]; exists {
			t.Fatalf("new audio-text JSON contains legacy field %q: %s", field, data)
		}
	}
}
