package core

import (
	"encoding/json"
	"testing"
)

func TestMediaDefaultsValidationAndOldClientAdaptation(t *testing.T) {
	raw, err := completeParamsPayload(json.RawMessage("{}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var defaults map[string]any
	json.Unmarshal(raw, &defaults)
	if nestedBool(objectAt(defaults, "dedup"), "display_matrix", "zero_key_values") {
		t.Fatal("matrix must default off")
	}
	if nestedBool(objectAt(defaults, "overlay"), "template_fusion", "enabled") {
		t.Fatal("fusion must default off")
	}
	for _, bad := range []string{
		`{"dedup":{"display_matrix":{"zero_key_values":"true"}}}`,
		`{"dedup":{"display_matrix":{"typo":true}}}`,
		`{"overlay":{"template_fusion":{"enabled":true,"opacity":0}}}`,
		`{"overlay":{"template_fusion":{"mode":"../mode1"}}}`,
		`{"overlay":{"template_fusion":{"skip_seconds":-1}}}`,
		`{"clip":{"bookends":{"intro_enabled":1}}}`,
	} {
		if _, err := completeParamsPayload(json.RawMessage(bad), nil); err == nil {
			t.Fatalf("bad save accepted: %s", bad)
		}
		var value map[string]any
		json.Unmarshal([]byte(bad), &value)
		if err := validateMediaFeatures(value); err == nil {
			t.Fatalf("bad stored payload accepted: %s", bad)
		}
	}
	for _, version := range []string{"", "2.12.17", "2.12.22", "2.12.23", "2.12.24", "2.13.0"} {
		var payload map[string]any
		json.Unmarshal(raw, &payload)
		adaptParamsForClient(payload, version)
		_, found := objectAt(payload, "dedup")["display_matrix"]
		if found != (compareVersion(version, "2.12.24") >= 0) {
			t.Fatalf("bad version adaptation: %s", version)
		}
	}
	current, _ := completeParamsPayload(json.RawMessage(`{"dedup":{"display_matrix":{"zero_key_values":true}}}`), raw)
	next, err := completeParamsPayload(json.RawMessage(`{"dedup":{"display_matrix":{"zero_key_values":false}}}`), current)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	json.Unmarshal(next, &value)
	if nestedBool(objectAt(value, "dedup"), "display_matrix", "zero_key_values") {
		t.Fatal("explicit false lost")
	}
}
