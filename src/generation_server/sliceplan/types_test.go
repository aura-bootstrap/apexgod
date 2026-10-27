package sliceplan

import (
	"encoding/json"
	"strings"
	"testing"
)

func validTestPlan() *Plan {
	return &Plan{
		SchemaVersion: SchemaVersion,
		Materials:     []Material{{ID: "a"}, {ID: "b"}},
		Operations: []Operation{
			{Type: OperationTrim, MaterialID: "a", StartMS: 100, EndMS: 1100},
			{Type: OperationCopy, MaterialID: "b", StartMS: 0, EndMS: 2000},
		},
		Output: Output{Width: 1280, Height: 720, FPS: 30, Format: "mp4"},
	}
}

func validLimits() Limits {
	return Limits{
		MaxMaterials: 3, MaxSourceDurationMS: 10000, MaxSegments: 4,
		MaxTotalDurationMS: 5000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
	}
}

func validActual() map[string]int64 { return map[string]int64{"a": 5000, "b": 2000} }

func TestValidVersionedPlan(t *testing.T) {
	data, err := json.Marshal(validTestPlan())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ParseAndValidate(data, validActual(), validLimits())
	if err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
	if plan.SchemaVersion != SchemaVersion || len(plan.Operations) != 2 {
		t.Fatalf("unexpected plan: %#v", plan)
	}
}

func TestRejectMalformedAndMaliciousPlans(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Plan, map[string]int64)
	}{
		{"unsupported schema", func(p *Plan, _ map[string]int64) { p.SchemaVersion = 2 }},
		{"unknown operation", func(p *Plan, _ map[string]int64) { p.Operations[0].Type = "exec" }},
		{"shell operation", func(p *Plan, _ map[string]int64) { p.Operations[0].Type = "shell" }},
		{"path material", func(p *Plan, _ map[string]int64) { p.Materials[0].ID = "../../etc/passwd" }},
		{"shell material", func(p *Plan, _ map[string]int64) { p.Materials[0].ID = "a;rm -rf" }},
		{"duplicate declaration", func(p *Plan, _ map[string]int64) { p.Materials[1].ID = "a" }},
		{"undeclared material", func(p *Plan, _ map[string]int64) { p.Operations[0].MaterialID = "missing" }},
		{"missing actual duration", func(_ *Plan, actual map[string]int64) { delete(actual, "a") }},
		{"actual duration above policy", func(_ *Plan, actual map[string]int64) { actual["a"] = 10001 }},
		{"negative start", func(p *Plan, _ map[string]int64) { p.Operations[0].StartMS = -1 }},
		{"empty range", func(p *Plan, _ map[string]int64) { p.Operations[0].StartMS = 1100 }},
		{"end beyond actual", func(p *Plan, _ map[string]int64) { p.Operations[0].EndMS = 5001 }},
		{"copy not complete", func(p *Plan, _ map[string]int64) { p.Operations[1].EndMS = 1999 }},
		{"no operations", func(p *Plan, _ map[string]int64) { p.Operations = nil }},
		{"too many operations", func(p *Plan, _ map[string]int64) {
			p.Operations = []Operation{
				{Type: OperationTrim, MaterialID: "a", StartMS: 0, EndMS: 1},
				{Type: OperationTrim, MaterialID: "a", StartMS: 0, EndMS: 1},
				{Type: OperationTrim, MaterialID: "a", StartMS: 0, EndMS: 1},
				{Type: OperationTrim, MaterialID: "a", StartMS: 0, EndMS: 1},
				{Type: OperationTrim, MaterialID: "a", StartMS: 0, EndMS: 1},
			}
		}},
		{"total duration above policy", func(p *Plan, _ map[string]int64) {
			p.Operations = []Operation{{Type: OperationTrim, MaterialID: "a", StartMS: 0, EndMS: 5001}}
		}},
		{"width above policy", func(p *Plan, _ map[string]int64) { p.Output.Width = 1922 }},
		{"odd width", func(p *Plan, _ map[string]int64) { p.Output.Width = 1279 }},
		{"height above policy", func(p *Plan, _ map[string]int64) { p.Output.Height = 1082 }},
		{"fps above policy", func(p *Plan, _ map[string]int64) { p.Output.FPS = 61 }},
		{"arbitrary format", func(p *Plan, _ map[string]int64) { p.Output.Format = "mp4;exec" }},
		{"zero fps", func(p *Plan, _ map[string]int64) { p.Output.FPS = 0 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := validTestPlan()
			actual := validActual()
			test.mutate(plan, actual)
			if err := plan.Validate(actual, validLimits()); err == nil {
				t.Fatal("malicious/invalid plan was accepted")
			}
		})
	}
}

func TestParseRejectsPathShellFilterAndTrailingData(t *testing.T) {
	valid, _ := json.Marshal(validTestPlan())
	for _, field := range []string{"path", "shell", "filter", "command", "endpoint", "upstream_token"} {
		t.Run(field, func(t *testing.T) {
			var object map[string]any
			if err := json.Unmarshal(valid, &object); err != nil {
				t.Fatal(err)
			}
			object[field] = "malicious"
			data, _ := json.Marshal(object)
			if _, err := Parse(data); err == nil || !strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("unknown %s field error = %v", field, err)
			}
		})
	}
	var object map[string]any
	_ = json.Unmarshal(valid, &object)
	operations := object["operations"].([]any)
	operations[0].(map[string]any)["filter"] = "system('x')"
	withNestedFilter, _ := json.Marshal(object)
	if _, err := Parse(withNestedFilter); err == nil {
		t.Fatal("free operation filter was accepted")
	}
	if _, err := Parse(append(valid, []byte(` {"another":true}`)...)); err == nil {
		t.Fatal("trailing JSON was accepted")
	}
	fractional := strings.Replace(string(valid), `"start_ms":100`, `"start_ms":100.5`, 1)
	if _, err := Parse([]byte(fractional)); err == nil {
		t.Fatal("non-integer time was accepted")
	}
}

func FuzzSlicePlanNeverPanics(f *testing.F) {
	valid, _ := json.Marshal(validTestPlan())
	f.Add(valid)
	f.Add([]byte(`{"schema_version":1,"path":"/tmp/x"}`))
	f.Add([]byte(`{"schema_version":1,"materials":[],"operations":[],"output":{}}`))
	f.Add([]byte{0, 1, 2, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		plan, err := Parse(data)
		if err != nil {
			return
		}
		_ = plan.Validate(validActual(), validLimits())
	})
}
