package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExportPolicyStrictWire(t *testing.T) {
	raw, hash, err := CanonicalExportPolicy(DraftExportPolicy())
	if err != nil || string(raw) != `{"schema":1,"export_duration_seconds":{"min":3,"max":60,"default":60}}` || len(hash) != 64 {
		t.Fatalf("canonical: %s %s %v", raw, hash, err)
	}
	for _, value := range []string{"null", "true", `"3"`, "3.0", "3e0", "9223372036854775808", "0", "2", "61"} {
		bad := strings.Replace(string(raw), `"min":3`, `"min":`+value, 1)
		if _, err := DecodeExportPolicy([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{"null", "[]", "{}", string(raw) + " {}", strings.Replace(string(raw), `"max":60`, `"max":901`, 1), strings.Replace(string(raw), `"schema":1`, `"Schema":1`, 1), strings.Replace(string(raw), `"schema":1`, `"schema":1,"schema":1`, 1), strings.Replace(string(raw), `"min":3`, `"min":3,"min":3`, 1), strings.Replace(string(raw), `"min":3`, `"min":3,"extra":0`, 1), strings.Replace(string(raw), `"min":3,`, "", 1)} {
		if _, err := DecodeExportPolicy([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, p := range []ExportPolicy{{1, ExportDurationSeconds{3, 60, 3}}, {1, ExportDurationSeconds{3, 60, 60}}, {1, ExportDurationSeconds{3, 900, 900}}} {
		data, _ := json.Marshal(p)
		if _, err := DecodeExportPolicy(data); err != nil {
			t.Fatal(err)
		}
	}
	ref := ExportPolicyRef{"highlight_export", 1, hash}
	if err := ref.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, r := range []ExportPolicyRef{{"wrong", 1, hash}, {"highlight_export", 0, hash}, {"highlight_export", 1, strings.ToUpper(hash)}, {"highlight_export", 1, "bad"}} {
		if r.Validate() == nil {
			t.Errorf("accepted ref %+v", r)
		}
	}
}

func TestExportPolicyUnmarshalIsStrict(t *testing.T) {
	var p ExportPolicy
	if json.Unmarshal([]byte(`{"schema":1,"export_duration_seconds":{"min":3,"min":4,"max":60,"default":60}}`), &p) == nil {
		t.Fatal("typed DTO accepted duplicate")
	}
}
