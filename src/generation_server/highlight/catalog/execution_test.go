package catalog

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestLegacyExecutionJSONRemainsByteCompatible(t *testing.T) {
	execution := Execution{DevelopmentConfigVersion: 7, SecretRevision: "revision-7"}
	data, err := json.Marshal(execution)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"development_config_version":7,"secret_revision":"revision-7"}`
	if string(data) != expected {
		t.Fatalf("legacy execution JSON changed:\n got %s\nwant %s", data, expected)
	}
	var decoded Execution
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !sameExecution(execution, decoded) {
		t.Fatalf("legacy execution did not round trip: %#v", decoded)
	}
	if decoded.AnalysisChain != "" || decoded.AudioFeatureSchema != "" || decoded.PromptVersion != "" || decoded.ModelExecution != "" || decoded.ScoreRoute != "" || decoded.LocalVision != nil {
		t.Fatalf("legacy execution gained new semantics: %+v", decoded)
	}
}

func TestAudioTextExecutionIdentityRoundTripAndComparison(t *testing.T) {
	execution := Execution{
		DevelopmentConfigVersion: 11,
		SecretRevision:           "development-revision",
		AnalysisChain:            domain.AnalysisChainAudioTextV1,
		AudioFeatureSchema:       domain.AudioFeatureSchemaV1,
		PromptVersion:            domain.AudioTextPromptV1,
		ModelExecution:           domain.ModelExecutionLocal,
		ScoreRoute:               domain.ScoreRouteLoopback,
		LocalConfigVersion:       12,
		LocalConfigSHA256:        strings.Repeat("a", 64),
		LocalVision: &LocalVisionExecution{
			ConfigVersion: 3, ConfigSHA256: strings.Repeat("b", 64),
			Model: "local-vision-model", BaseURL: "http://127.0.0.1:11434/v1", SecretRevision: "vision-revision",
		},
	}
	data, err := json.Marshal(execution)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Execution
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(execution, decoded) || !sameExecution(execution, decoded) {
		t.Fatalf("execution identity did not round trip:\n%#v\n%#v", execution, decoded)
	}
	for _, field := range []string{"analysis_chain", "audio_feature_schema", "prompt_version", "model_execution", "score_route", "local_config_version", "local_config_sha256", "local_vision"} {
		if !strings.Contains(string(data), `"`+field+`"`) {
			t.Fatalf("execution identity omitted %q: %s", field, data)
		}
	}
	changed := decoded
	changed.LocalConfigSHA256 = strings.Repeat("c", 64)
	if sameExecution(execution, changed) {
		t.Fatal("local public config hash is not part of execution identity")
	}
	changed = decoded
	changed.LocalVision = &LocalVisionExecution{}
	*changed.LocalVision = *decoded.LocalVision
	changed.LocalVision.Model = "changed-model"
	if sameExecution(execution, changed) {
		t.Fatal("local vision public identity is not part of execution identity")
	}
}

func TestExecutionIdentityContainsNoSecretOrMediaFields(t *testing.T) {
	for _, modelType := range []reflect.Type{reflect.TypeOf(Execution{}), reflect.TypeOf(LocalVisionExecution{})} {
		for _, field := range reflect.VisibleFields(modelType) {
			switch field.Name {
			case "APIKey", "ApiKey", "Secret", "SecretKey", "ContactSheetPath", "Image", "ImageBase64", "WAVPath", "AudioPath":
				t.Fatalf("%s contains forbidden secret/media field %s", modelType, field.Name)
			}
		}
	}
	execution := Execution{
		AnalysisChain:      domain.AnalysisChainAudioTextV1,
		AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:      domain.AudioTextPromptV1,
		ModelExecution:     domain.ModelExecutionLocal,
		ScoreRoute:         domain.ScoreRouteLoopback,
		LocalConfigVersion: 1,
		LocalConfigSHA256:  strings.Repeat("d", 64),
		SecretRevision:     "opaque-local-revision",
		LocalVision: &LocalVisionExecution{
			ConfigVersion: 1, ConfigSHA256: strings.Repeat("e", 64), Model: "vision", BaseURL: "http://[::1]:11434/v1", SecretRevision: "opaque-vision-revision",
		},
	}
	data, err := json.Marshal(execution)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(data))
	for _, forbidden := range []string{"api_key", "authorization", "contact_sheet", "data:image", "base64", "wav_path", "plaintext"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("execution serialized forbidden material %q: %s", forbidden, data)
		}
	}
	for _, revision := range []string{"opaque-local-revision", "opaque-vision-revision"} {
		if !strings.Contains(string(data), revision) {
			t.Fatalf("opaque secret revision %q was not preserved", revision)
		}
	}
}
