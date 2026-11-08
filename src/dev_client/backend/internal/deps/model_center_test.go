package deps

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func goodSnapshot() Snapshot {
	now := time.Now().UTC()
	s := Snapshot{Schema: 1, InstanceID: "instance", Build: "build", Installed: true, Accessible: true, Identity: "confirmed", Health: "healthy", UIAssetsReady: true, ObservedAt: now, InventoryID: "inventory", InventoryInstanceID: "instance", FinishedAt: now, Complete: true, RegistryRevision: 2, InventoryRevision: 2}
	for _, id := range []string{"demucs-runner", "seedvc-runner", "whisper-batch", "whisper-stream", "haar-consumer"} {
		s.Components = append(s.Components, ComponentSummary{ID: id, Manifest: true, Platform: true, Files: true, Integrity: true, Startup: true, BuildBound: true, ProtocolVerified: true})
	}
	for _, id := range []string{"demucs", "demucs-ft", "seed-vc", "seed-whisper", "campplus", "bigvgan", "whisper-asr", "whisper-vad", "haar-frontal", "haar-profile"} {
		s.Models = append(s.Models, ModelSummary{ID: id, Discovered: true, NonEmpty: true, CompositionComplete: true, DependenciesComplete: true})
	}
	return s
}

func runCenter(t *testing.T, env Env) map[string]Result {
	t.Helper()
	r := NewProductionRegistry(env)
	got := map[string]Result{}
	for res := range r.Run(context.Background(), []string{IDModelCenter, IDModelComponents, IDModelWeights}) {
		if _, exists := got[res.ID]; exists {
			t.Fatalf("duplicate %s", res.ID)
		}
		got[res.ID] = res
	}
	if len(got) != 3 {
		t.Fatalf("results: %v", got)
	}
	return got
}

func TestModelCenterSharedPerRun(t *testing.T) {
	var calls atomic.Int32
	env := Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(ctx context.Context) (Snapshot, error) {
		calls.Add(1)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			t.Error("missing 3s deadline")
		}
		return goodSnapshot(), nil
	}}
	r := NewProductionRegistry(env)
	for i := 0; i < 2; i++ {
		for res := range r.Run(context.Background(), []string{IDModelCenter, IDModelComponents, IDModelWeights}) {
			if res.Status != StatusPass {
				t.Errorf("%+v", res)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestModelCenterEvidenceMapping(t *testing.T) {
	cases := []struct {
		name, id string
		change   func(*Snapshot)
	}{
		{"missing", IDModelCenter, func(s *Snapshot) { s.Installed = false }},
		{"not running", IDModelCenter, func(s *Snapshot) { s.Accessible = false }},
		{"identity", IDModelCenter, func(s *Snapshot) { s.Identity = "unknown" }},
		{"health", IDModelCenter, func(s *Snapshot) { s.Health = "read_only_error" }},
		{"ui", IDModelCenter, func(s *Snapshot) { s.UIAssetsReady = false }},
		{"schema", IDModelCenter, func(s *Snapshot) { s.Schema = 2 }},
		{"unbuilt", IDModelComponents, func(s *Snapshot) { s.Components[0].Manifest = false }},
		{"hash unverified", IDModelComponents, func(s *Snapshot) { s.Components[0].Integrity = false }},
		{"startup unverified", IDModelComponents, func(s *Snapshot) { s.Components[0].Startup = false }},
		{"build unbound", IDModelComponents, func(s *Snapshot) { s.Components[0].BuildBound = false }},
		{"stream protocol", IDModelComponents, func(s *Snapshot) { s.Components[3].ProtocolVerified = false }},
		{"no inventory", IDModelWeights, func(s *Snapshot) { s.InventoryID = "" }},
		{"stale", IDModelWeights, func(s *Snapshot) { s.FinishedAt = time.Now().Add(-6 * time.Minute) }},
		{"partial", IDModelWeights, func(s *Snapshot) { s.Complete = false }},
		{"revision", IDModelWeights, func(s *Snapshot) { s.InventoryRevision++ }},
		{"restart", IDModelWeights, func(s *Snapshot) { s.InventoryInstanceID = "old" }},
		{"empty", IDModelWeights, func(s *Snapshot) { s.Models[0].NonEmpty = false }},
		{"composition", IDModelWeights, func(s *Snapshot) { s.Models[1].CompositionComplete = false }},
		{"dependency", IDModelWeights, func(s *Snapshot) { s.Models[2].DependenciesComplete = false }},
		{"unknown", IDModelWeights, func(s *Snapshot) { s.Models = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := goodSnapshot()
			tc.change(&s)
			got := runCenter(t, Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }})
			if got[tc.id].Status != StatusDegraded {
				t.Fatalf("%+v", got[tc.id])
			}
		})
	}
	for _, env := range []Env{{}, {ModelCenter: func(context.Context) (Snapshot, error) { return Snapshot{}, errors.New("SECRET W:/private/token") }}} {
		for _, res := range runCenter(t, env) {
			if res.Status != StatusDegraded || strings.Contains(res.Detail, "SECRET") {
				t.Fatalf("%+v", res)
			}
		}
	}
}

func TestModelCenterModes(t *testing.T) {
	for _, edition := range []Edition{EditionUser, EditionDev} {
		for _, mode := range []string{ModeTraditional, ModeAI} {
			got := runCenter(t, Env{Mode: mode, Edition: edition, ModelCenter: func(context.Context) (Snapshot, error) {
				s := goodSnapshot()
				if mode == ModeAI {
					s.Components = s.Components[4:]
					s.Models = s.Models[8:]
				}
				return s, nil
			}})
			for _, res := range got {
				if res.Status != StatusPass {
					t.Errorf("%s/%s %+v", mode, edition, res)
				}
			}
			if mode == ModeAI && !strings.Contains(got[IDModelWeights].Detail, "不替代") {
				t.Fatal("must preserve remote face evidence")
			}
		}
	}
}

func TestModelCenterBoundaryAndIsolation(t *testing.T) {
	now := time.Now().UTC()
	s := goodSnapshot()
	s.ObservedAt = now
	s.FinishedAt = now.Add(-5 * time.Minute)
	if res := projectModelCenter(IDModelWeights, ModeAI, EditionUser, s, nil, now); res.Status != StatusPass {
		t.Fatal(res)
	}
	s.FinishedAt = s.FinishedAt.Add(-time.Nanosecond)
	if res := projectModelCenter(IDModelWeights, ModeAI, EditionUser, s, nil, now); res.Status != StatusDegraded {
		t.Fatal(res)
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.ObservedAt = time.Time{} },
		func(s *Snapshot) { s.ObservedAt = now.Add(time.Second) },
		func(s *Snapshot) { s.ComponentStale = true },
		func(s *Snapshot) { s.Components = append(s.Components, s.Components[0]) },
		func(s *Snapshot) { s.Components = make([]ComponentSummary, 65) },
	} {
		s := goodSnapshot()
		change(&s)
		if res := projectModelCenter(IDModelComponents, ModeTraditional, EditionUser, s, nil, time.Now()); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	for _, id := range []string{IDModelCenter, IDModelComponents, IDModelWeights, "unknown"} {
		if res := projectModelCenter(id, ModeAI, Edition("unknown"), goodSnapshot(), nil, now); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	// Center online does not manufacture component/weight evidence.
	s = goodSnapshot()
	s.Components = nil
	s.Models = nil
	got := runCenter(t, Env{Mode: ModeAI, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }})
	if got[IDModelCenter].Status != StatusPass || got[IDModelComponents].Status != StatusDegraded || got[IDModelWeights].Status != StatusDegraded {
		t.Fatal(got)
	}
	// The independent face probe still fails; local Haar evidence cannot replace it.
	r := NewProductionRegistry(Env{Mode: ModeAI, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return goodSnapshot(), nil }})
	for res := range r.Run(context.Background(), []string{IDFaceDetect, IDModelWeights}) {
		if res.ID == IDFaceDetect && res.Status != StatusFail {
			t.Fatal(res)
		}
	}
}

func TestModelCenterCallbackPanic(t *testing.T) {
	for _, res := range runCenter(t, Env{Edition: EditionUser, Mode: ModeAI, ModelCenter: func(context.Context) (Snapshot, error) { panic("SECRET") }}) {
		if res.Status != StatusDegraded || strings.Contains(res.Detail, "SECRET") {
			t.Fatal(res)
		}
	}
}

func TestModelCenterTimeoutAndCancel(t *testing.T) {
	env := Env{Mode: ModeAI, ModelCenter: func(ctx context.Context) (Snapshot, error) { <-ctx.Done(); return Snapshot{}, ctx.Err() }}
	start := time.Now()
	for _, res := range runCenter(t, env) {
		if res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	if elapsed := time.Since(start); elapsed < 2900*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("timeout %v", elapsed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range NewProductionRegistry(env).Run(ctx, []string{IDModelCenter, IDModelComponents, IDModelWeights}) {
		t.Fatal("result after cancel")
	}
}
