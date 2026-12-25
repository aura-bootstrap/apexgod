package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/components"
	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

type dialectLedgerFile struct {
	Routes map[string]struct {
		Models     []string `json:"models"`
		UsesModels []string `json:"uses_models"`
		CodeDeps   []string `json:"code_deps"`
		Components []string `json:"components"`
		Scenes     []string `json:"scenes"`
	} `json:"routes"`
}

func TestDialectLedgerMatchesCompiledRegistries(t *testing.T) {
	p := filepath.Join("..", "..", "external", "dialect", "dialect_experiment_ledger.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ledger read failed: %v", err)
	}
	var l dialectLedgerFile
	if json.Unmarshal(raw, &l) != nil {
		t.Fatal("ledger invalid json")
	}
	if len(l.Routes) == 0 {
		t.Skip("all dialect routes removed")
	}
	modelIDs := map[string]bool{}
	for _, m := range catalog() {
		modelIDs[m.ID] = true
	}
	compIDs := map[string]bool{}
	for _, id := range components.IDs {
		compIDs[id] = true
	}
	sceneIDs := map[string]bool{}
	for _, s := range integration.RuntimeScenes() {
		sceneIDs[s.ID] = true
	}
	seenScene := map[string]bool{}
	seenModel := map[string]bool{}
	for rk, r := range l.Routes {
		ownM := map[string]bool{}
		for _, m := range r.Models {
			if !modelIDs[m] {
				t.Fatalf("route %s ledger model %s missing from catalog()", rk, m)
			}
			if seenModel[m] {
				t.Fatalf("model %s duplicated across routes", m)
			}
			seenModel[m] = true
			ownM[m] = true
		}
		for _, m := range r.UsesModels {
			if !modelIDs[m] {
				t.Fatalf("route %s uses_models %s missing from catalog()", rk, m)
			}
			if ownM[m] {
				t.Fatalf("route %s model %s listed in both models and uses_models", rk, m)
			}
		}
		for _, dep := range r.CodeDeps {
			if dep == rk {
				t.Fatalf("route %s code_deps self dependency", rk)
			}
			if _, ok := l.Routes[dep]; !ok {
				t.Fatalf("route %s code_deps %s not an active ledger route", rk, dep)
			}
		}
		for _, c := range r.Components {
			if !compIDs[c] {
				t.Fatalf("route %s ledger component %s missing from components.IDs", rk, c)
			}
		}
		for _, s := range r.Scenes {
			if !sceneIDs[s] {
				t.Fatalf("route %s ledger scene %s missing from RuntimeScenes()", rk, s)
			}
			seenScene[s] = true
		}
	}
	for id := range sceneIDs {
		// Any scene prefixed with dialect. must be accounted for in ledger.
		if len(id) > 8 && id[:8] == "dialect." && !seenScene[id] {
			t.Fatalf("compiled dialect scene %s not recorded in ledger", id)
		}
	}
}
