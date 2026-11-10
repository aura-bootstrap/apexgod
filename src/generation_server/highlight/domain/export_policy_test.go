package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExportPolicyStrictWire(t *testing.T) {
	raw, hash, err := CanonicalExportPolicy(DraftExportPolicy())
	if err != nil || string(raw) != `{"schema":1,"export_duration_seconds":{"min":20,"max":120,"default":60}}` || len(hash) != 64 {
		t.Fatalf("canonical: %s %s %v", raw, hash, err)
	}
	for _, value := range []string{"null", "true", `"20"`, "20.0", "2e1", "9223372036854775808", "0", "-1", "601"} {
		bad := strings.Replace(string(raw), `"min":20`, `"min":`+value, 1)
		if _, err := DecodeExportPolicy([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, bad := range []string{"null", "[]", "{}", string(raw) + " {}", strings.Replace(string(raw), `"schema":1`, `"Schema":1`, 1), strings.Replace(string(raw), `"schema":1`, `"schema":1,"schema":1`, 1), strings.Replace(string(raw), `"min":20`, `"min":20,"min":20`, 1), strings.Replace(string(raw), `"min":20`, `"min":20,"extra":0`, 1), strings.Replace(string(raw), `"min":20,`, "", 1)} {
		if _, err := DecodeExportPolicy([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, p := range []ExportPolicy{{1, ExportDurationSeconds{1, 600, 1}}, {1, ExportDurationSeconds{1, 600, 600}}} {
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
	if json.Unmarshal([]byte(`{"schema":1,"export_duration_seconds":{"min":20,"min":21,"max":120,"default":60}}`), &p) == nil {
		t.Fatal("typed DTO accepted duplicate")
	}
}
