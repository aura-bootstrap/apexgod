package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	integration "fengshen-slicer/engine/modelclient"
)

func centerTimbreFixture(convert bool) FrozenCenterTimbre {
	s := FrozenCenterTimbre{Schema: 1, Separate: true, Convert: convert, Bindings: []CenterExecutionBinding{}}
	for _, v := range []struct{ scene, id, protocol string }{
		{"timbre.separate", "demucs-runner", integration.DemucsCLIProtocol},
		{"timbre.convert", "seedvc-runner", integration.SeedVCCLIProtocol},
	} {
		if v.scene == "timbre.convert" && !convert {
			continue
		}
		s.Bindings = append(s.Bindings, CenterExecutionBinding{
			Binding:   integration.ExecutionBindingRef{Scene: v.scene, Revision: 7, SHA256: strings.Repeat("a", 64)},
			Component: integration.ExecutionComponentRef{ID: v.id, Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: v.protocol},
		})
	}
	return s
}

func TestCenterTimbreRoundTrip(t *testing.T) {
	for _, s := range []FrozenCenterTimbre{centerTimbreFixture(false), centerTimbreFixture(true), {Schema: 1, Bindings: []CenterExecutionBinding{}}} {
		raw, err := MarshalFrozenCenterTimbre(s)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeFrozenCenterTimbre(raw)
		if err != nil || !reflect.DeepEqual(got, s) {
			t.Fatalf("round trip: %+v %v", got, err)
		}
		for _, mode := range []string{"", `"task_mode":"",`, `"task_mode":"standard",`} {
			old := `{ ` + mode + ` "untouched" : {"value":null}, "reference_audio":"legacy.wav" } `
			params, err := WithCenterTimbre(old, &s)
			if err != nil {
				t.Fatal(err)
			}
			end := strings.LastIndex(old, "}")
			want := old[:end] + `,"center_timbre":` + string(raw) + old[end:]
			if params != want {
				t.Fatal("embedding rewrote legacy bytes")
			}
			got, err := CenterTimbreFromTask(params)
			if err != nil || got == nil || !reflect.DeepEqual(*got, s) {
				t.Fatalf("task round trip: %+v %v", got, err)
			}
			same, err := WithCenterTimbre(params, &s)
			if err != nil || same != params {
				t.Fatalf("idempotence: %v", err)
			}
			var before, after map[string]json.RawMessage
			_ = json.Unmarshal([]byte(old), &before)
			_ = json.Unmarshal([]byte(params), &after)
			delete(after, "center_timbre")
			if !reflect.DeepEqual(before, after) {
				t.Fatal("existing fields changed")
			}
		}
	}
	// A nil Go slice must serialize as an empty array, never a forbidden JSON null.
	if raw, err := MarshalFrozenCenterTimbre(FrozenCenterTimbre{Schema: 1}); err != nil || !strings.Contains(string(raw), `"bindings":[]`) {
		t.Fatalf("DSP-only: %s %v", raw, err)
	}
}

func TestCenterTimbreInvalidContracts(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*FrozenCenterTimbre)
	}{
		{"schema", func(s *FrozenCenterTimbre) { s.Schema = 2 }},
		{"convert requires separate", func(s *FrozenCenterTimbre) { s.Separate = false }},
		{"wrong component", func(s *FrozenCenterTimbre) { s.Bindings[0].Component.ID = "seedvc-runner" }},
		{"wrong protocol", func(s *FrozenCenterTimbre) { s.Bindings[0].Component.Protocol = integration.SeedVCCLIProtocol }},
		{"convert protocol", func(s *FrozenCenterTimbre) { s.Bindings[1].Component.Protocol = integration.DemucsCLIProtocol }},
		{"revision missing", func(s *FrozenCenterTimbre) { s.Bindings[0].Binding.Revision = 0 }},
		{"binding hash missing", func(s *FrozenCenterTimbre) { s.Bindings[0].Binding.SHA256 = "" }},
		{"manifest hash missing", func(s *FrozenCenterTimbre) { s.Bindings[0].Component.ManifestSHA256 = "" }},
		{"version missing", func(s *FrozenCenterTimbre) { s.Bindings[0].Component.Version = "" }},
		{"duplicate scene", func(s *FrozenCenterTimbre) { s.Bindings = append(s.Bindings, s.Bindings[0]) }},
		{"missing scene", func(s *FrozenCenterTimbre) { s.Bindings = s.Bindings[:1] }},
		{"extra scene", func(s *FrozenCenterTimbre) { s.Bindings[1].Binding.Scene = "highlight.score" }},
		{"disabled scene", func(s *FrozenCenterTimbre) { s.Convert = false }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := centerTimbreFixture(true)
			tt.mutate(&s)
			if _, err := MarshalFrozenCenterTimbre(s); err == nil {
				t.Fatal("marshal accepted invalid contract")
			}
			raw, _ := json.Marshal(s)
			if _, err := DecodeFrozenCenterTimbre(raw); err == nil {
				t.Fatal("decode accepted invalid contract")
			}
		})
	}
}

func TestCenterTimbreStrictJSON(t *testing.T) {
	raw, _ := MarshalFrozenCenterTimbre(centerTimbreFixture(true))
	for _, bad := range []string{
		`null`, `{}`, string(raw) + ` {}`, strings.Replace(string(raw), `"schema":1`, `"schema":1,"schema":1`, 1),
		strings.Replace(string(raw), `"separate":true`, `"separate":null`, 1),
		strings.Replace(string(raw), `"revision":7`, `"revision":7,"revision":7`, 1),
		strings.Replace(string(raw), `"revision":7,`, ``, 1),
		strings.Replace(string(raw), `"schema":1`, `"schema":1,"url":"http://private"`, 1),
		`{"schema":1,"separate":false,"convert":false,"bindings":null}`,
		`{"schema":1,"separate":false,"convert":false}`,
		`{"schema":1,"bindings":[]}`,
	} {
		if _, err := DecodeFrozenCenterTimbre([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
		var embedded struct {
			Snapshot FrozenCenterTimbre `json:"snapshot"`
		}
		if err := json.Unmarshal([]byte(`{"snapshot":`+bad+`}`), &embedded); err == nil {
			t.Fatalf("typed decode accepted %s", bad)
		}
	}
}

func TestCenterTimbreTaskGuards(t *testing.T) {
	s := centerTimbreFixture(false)
	raw, _ := MarshalFrozenCenterTimbre(s)
	for _, prefix := range []string{`"task_mode":"highlight",`, `"task_mode":"other",`, `"task_mode":null,`, `"task_mode":1,`, `"highlight_execution":{},`, `"highlight_center_execution":null,`} {
		old := `{` + prefix + `"keep":1}`
		if _, err := WithCenterTimbre(old, &s); err == nil {
			t.Fatalf("embed accepted %s", old)
		}
		params := `{` + prefix + `"center_timbre":` + string(raw) + `}`
		if _, err := CenterTimbreFromTask(params); err == nil {
			t.Fatalf("read accepted %s", params)
		}
	}
	for _, bad := range []string{`null`, `[]`, `{`, `{} {}`, `{"center_timbre":null}`, `{"center_timbre":{}}`, `{"center_timbre":false}`, `{"center_timbre":{},"center_timbre":` + string(raw) + `}`} {
		if _, err := CenterTimbreFromTask(bad); err == nil {
			t.Fatalf("read accepted %s", bad)
		}
		if _, err := WithCenterTimbre(bad, &s); err == nil {
			t.Fatalf("embed accepted %s", bad)
		}
		if _, err := WithCenterTimbre(bad, nil); err == nil {
			t.Fatalf("nil embed accepted %s", bad)
		}
	}
	params, err := WithCenterTimbre(`{}`, &s)
	if err != nil {
		t.Fatal(err)
	}
	changed := centerTimbreFixture(true)
	if _, err := WithCenterTimbre(params, &changed); err == nil {
		t.Fatal("rewrote frozen domain")
	}
	if same, err := WithCenterTimbre(params, nil); err != nil || same != params {
		t.Fatalf("nil changed domain: %v", err)
	}
}

func TestCenterTimbreLegacyUnchanged(t *testing.T) {
	for _, old := range []string{`{ } `, "{\n \"legacy\": null, \"number\": 1e3\n}\n", `{"task_mode":"highlight","highlight_execution":{"old":true}}`} {
		if got, err := CenterTimbreFromTask(old); err != nil || got != nil {
			t.Fatalf("legacy read: %+v %v", got, err)
		}
		if got, err := WithCenterTimbre(old, nil); err != nil || got != old {
			t.Fatalf("legacy changed: %q %v", got, err)
		}
	}
}
