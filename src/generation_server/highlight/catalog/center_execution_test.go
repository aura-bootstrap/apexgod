package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func bareCenterExecution(chain domain.AnalysisChain) Execution {
	return Execution{
		AnalysisChain: chain, AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion:  domain.AudioTextPromptV1,
		ModelExecution: domain.ModelExecutionCenter, ScoreRoute: domain.ScoreRouteCenter,
	}
}

func centerLegacyIdentityMutations() []struct {
	name   string
	mutate func(*Execution)
} {
	return []struct {
		name   string
		mutate func(*Execution)
	}{
		{"server config ref", func(e *Execution) {
			e.ServerConfigRef = &ConfigRef{Track: "traditional", Version: 1, SHA256: strings.Repeat("a", 64)}
		}},
		{"development version", func(e *Execution) { e.DevelopmentConfigVersion = 1 }},
		{"negative development version", func(e *Execution) { e.DevelopmentConfigVersion = -1 }},
		{"secret revision", func(e *Execution) { e.SecretRevision = "opaque-revision" }},
		{"local version", func(e *Execution) { e.LocalConfigVersion = 1 }},
		{"negative local version", func(e *Execution) { e.LocalConfigVersion = -1 }},
		{"local hash", func(e *Execution) { e.LocalConfigSHA256 = strings.Repeat("b", 64) }},
		{"local vision", func(e *Execution) {
			e.LocalVision = &LocalVisionExecution{
				ConfigVersion: 1, ConfigSHA256: strings.Repeat("c", 64),
				Model: "vision", BaseURL: "http://127.0.0.1:11434/v1",
			}
		}},
	}
}

type centerTestBinding struct {
	Scene            string `json:"scene"`
	Component        string `json:"component"`
	ComponentVersion string `json:"component_version"`
	Protocol         string `json:"protocol"`
	Version          int64  `json:"version"`
	SemanticSHA256   string `json:"semantic_sha256"`
}

type centerTestSnapshot = domain.FrozenCenterExecution[map[string]int, centerTestBinding]

func validCenterSnapshot(t *testing.T, chain domain.AnalysisChain) centerTestSnapshot {
	t.Helper()
	policy := domain.DraftExportPolicy()
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	component, protocol := "whisper-batch", domain.CenterWhisperBatchProtocol
	if chain == domain.AnalysisChainAudioTextStreamV1 {
		component, protocol = "whisper-stream", domain.CenterWhisperStreamProtocol
	}
	return centerTestSnapshot{
		Schema: 2, AnalysisChain: string(chain), AudioFeatureSchema: domain.AudioFeatureSchemaV1,
		PromptVersion: domain.AudioTextPromptV1, ModelExecution: "center", ScoreRoute: "center",
		Analysis:   map[string]int{"candidate_window_sec": 30},
		Media:      domain.CenterMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		VADEnabled: true, VisionEnabled: true,
		Bindings: []centerTestBinding{
			{Scene: "highlight.transcribe", Component: component, ComponentVersion: "1.0.0", Protocol: protocol, Version: 1, SemanticSHA256: strings.Repeat("a", 64)},
			{Scene: "highlight.score", Component: "llama-runtime", ComponentVersion: "1.0.0", Protocol: domain.CenterLlamaProtocol, Version: 2, SemanticSHA256: strings.Repeat("b", 64)},
			{Scene: "highlight.vision", Component: "llama-runtime", ComponentVersion: "1.0.0", Protocol: domain.CenterLlamaProtocol, Version: 3, SemanticSHA256: strings.Repeat("c", 64)},
		},
		Export: domain.FrozenExport{
			DurationSec: 60, Policy: policy,
			PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: 7, SHA256: hash},
		},
	}
}

func executionForCenterSnapshot(t *testing.T, snapshot centerTestSnapshot) Execution {
	t.Helper()
	err := snapshot.Validate(func(analysis map[string]int) error {
		if analysis["candidate_window_sec"] < 1 {
			return domain.ErrCenterExecutionInvalid
		}
		return nil
	}, func(binding centerTestBinding) (string, string, string, error) {
		if binding.Version < 1 || binding.ComponentVersion == "" || !ValidSHA256(binding.SemanticSHA256) {
			return "", "", "", domain.ErrCenterExecutionInvalid
		}
		return binding.Scene, binding.Component, binding.Protocol, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	hash, err := PublicConfigSHA256(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	execution := bareCenterExecution(domain.AnalysisChain(snapshot.AnalysisChain))
	execution.Center = &CenterExecutionIdentity{SnapshotSHA256: hash, Export: snapshot.Export}
	return execution
}

func TestCenterExecutionSchemaRoundTrip(t *testing.T) {
	for _, test := range []struct {
		chain  domain.AnalysisChain
		schema int
	}{
		{domain.AnalysisChainAudioTextV1, SchemaVersion},
		{domain.AnalysisChainAudioTextStreamV1, StreamSchemaVersion},
	} {
		t.Run(string(test.chain), func(t *testing.T) {
			execution := validCenterExecution(t, test.chain)
			if schema, err := SchemaVersionForExecution(execution); err != nil || schema != test.schema {
				t.Fatalf("schema = %d, err = %v; want %d", schema, err, test.schema)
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
				t.Fatalf("center identity did not round trip: %s", data)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			var centerFields map[string]json.RawMessage
			if err := json.Unmarshal(fields["center"], &centerFields); err != nil {
				t.Fatal(err)
			}
			if len(centerFields) != 2 || centerFields["snapshot_sha256"] == nil || centerFields["export"] == nil {
				t.Fatalf("unexpected center wire identity: %s", fields["center"])
			}
			batch := validCatalog("center-task")
			batch.SchemaVersion, batch.Execution = SchemaVersion, execution
			stream := StreamCatalog{
				SchemaVersion: StreamSchemaVersion, TaskID: batch.TaskID, TaskMode: batch.TaskMode,
				InputFingerprint: batch.InputFingerprint, Execution: execution,
				Analysis: StreamAnalysisState{State: StreamStateRunning},
			}
			if test.schema == SchemaVersion {
				if err := batch.Validate(); err != nil {
					t.Fatal(err)
				}
				if err := stream.Validate(); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("batch center accepted by stream schema: %v", err)
				}
			} else {
				if err := stream.Validate(); err != nil {
					t.Fatal(err)
				}
				if err := batch.Validate(); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("stream center accepted by batch schema: %v", err)
				}
			}
		})
	}
}

func TestCenterExecutionRejectsInvalidIdentity(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*CenterExecutionIdentity)
	}{
		{"zero identity", func(c *CenterExecutionIdentity) { *c = CenterExecutionIdentity{} }},
		{"missing hash", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = "" }},
		{"short hash", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = strings.Repeat("a", 63) }},
		{"long hash", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = strings.Repeat("a", 65) }},
		{"uppercase hash", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = strings.Repeat("A", 64) }},
		{"non hex hash", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = strings.Repeat("g", 64) }},
		{"hash whitespace", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = " " + strings.Repeat("a", 63) }},
		{"missing export", func(c *CenterExecutionIdentity) { c.Export = domain.FrozenExport{} }},
		{"zero duration", func(c *CenterExecutionIdentity) { c.Export.DurationSec = 0 }},
		{"below min duration", func(c *CenterExecutionIdentity) { c.Export.DurationSec = 2 }},
		{"above max duration", func(c *CenterExecutionIdentity) { c.Export.DurationSec = 61 }},
		{"policy schema", func(c *CenterExecutionIdentity) { c.Export.Policy.Schema = 2 }},
		{"policy range", func(c *CenterExecutionIdentity) { c.Export.Policy.ExportDurationSeconds.Min = 61 }},
		{"missing policy ref", func(c *CenterExecutionIdentity) { c.Export.PolicyRef = domain.ExportPolicyRef{} }},
		{"policy ref kind", func(c *CenterExecutionIdentity) { c.Export.PolicyRef.Kind = "traditional" }},
		{"policy ref version", func(c *CenterExecutionIdentity) { c.Export.PolicyRef.Version = 0 }},
		{"negative policy ref version", func(c *CenterExecutionIdentity) { c.Export.PolicyRef.Version = -1 }},
		{"policy ref hash", func(c *CenterExecutionIdentity) { c.Export.PolicyRef.SHA256 = strings.Repeat("A", 64) }},
		{"policy hash mismatch", func(c *CenterExecutionIdentity) { c.Export.PolicyRef.SHA256 = strings.Repeat("f", 64) }},
	}
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		for _, test := range tests {
			t.Run(string(chain)+"/"+test.name, func(t *testing.T) {
				execution := validCenterExecution(t, chain)
				test.mutate(execution.Center)
				if err := execution.Center.Validate(); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("invalid center identity accepted: %v", err)
				}
				if _, err := SchemaVersionForExecution(execution); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("invalid center execution accepted: %v", err)
				}
			})
		}
	}
}

func TestCenterExecutionRejectsWrongRoutesAndUnknownExecution(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		for _, route := range []domain.ScoreRoute{"", domain.ScoreRouteLoopback, domain.ScoreRouteHighlightAPI, domain.ScoreRouteDirect, "unknown"} {
			t.Run(string(chain)+"/"+string(route), func(t *testing.T) {
				execution := validCenterExecution(t, chain)
				execution.ScoreRoute = route
				if _, err := SchemaVersionForExecution(execution); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("center execution accepted route %q: %v", route, err)
				}
			})
		}
	}
	for _, model := range []domain.ModelExecution{"", "unknown"} {
		execution := validCenterExecution(t, domain.AnalysisChainAudioTextV1)
		execution.ModelExecution = model
		if _, err := SchemaVersionForExecution(execution); !errors.Is(err, ErrAmbiguousExecution) {
			t.Fatalf("unknown execution accepted: %v", err)
		}
	}
}

func TestOldExecutionsRejectCenterIdentity(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		for _, route := range []domain.ScoreRoute{domain.ScoreRouteLoopback, domain.ScoreRouteHighlightAPI, domain.ScoreRouteDirect} {
			t.Run(string(chain)+"/"+string(route), func(t *testing.T) {
				execution := audioTextCatalog("old-task").Execution
				execution.AnalysisChain, execution.ScoreRoute = chain, route
				if route != domain.ScoreRouteLoopback {
					execution.ModelExecution = domain.ModelExecutionCloud
					execution.LocalVision = nil
				}
				if route == domain.ScoreRouteHighlightAPI {
					execution.ServerConfigRef = &ConfigRef{Track: "traditional", Version: 7, SHA256: strings.Repeat("d", 64)}
					execution.DevelopmentConfigVersion, execution.LocalConfigVersion, execution.LocalConfigSHA256 = 0, 0, ""
				}
				if _, err := SchemaVersionForExecution(execution); err != nil {
					t.Fatalf("old execution fixture is invalid: %v", err)
				}
				for _, center := range []*CenterExecutionIdentity{{}, validCenterExecution(t, chain).Center} {
					execution.Center = center
					if _, err := SchemaVersionForExecution(execution); !errors.Is(err, ErrAmbiguousExecution) {
						t.Fatalf("old execution accepted center identity: %v", err)
					}
				}
			})
		}
	}
	legacy := Execution{DevelopmentConfigVersion: 7, Center: &CenterExecutionIdentity{}}
	if !legacy.hasAudioTextIdentity() {
		t.Fatal("center-only identity was not recognized as audio-text")
	}
	if _, err := SchemaVersionForExecution(legacy); !errors.Is(err, ErrAmbiguousExecution) {
		t.Fatalf("legacy execution accepted center-only identity: %v", err)
	}
}

func TestLegacyWireRejectsZeroCenterField(t *testing.T) {
	for _, value := range []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`{}`), json.RawMessage(`{"snapshot_sha256":"","export":{}}`)} {
		t.Run(string(value), func(t *testing.T) {
			data, err := json.Marshal(validCatalog("legacy-task"))
			if err != nil {
				t.Fatal(err)
			}
			var envelope map[string]json.RawMessage
			if err := json.Unmarshal(data, &envelope); err != nil {
				t.Fatal(err)
			}
			var execution map[string]json.RawMessage
			if err := json.Unmarshal(envelope["execution"], &execution); err != nil {
				t.Fatal(err)
			}
			execution["center"] = value
			envelope["execution"], err = json.Marshal(execution)
			if err != nil {
				t.Fatal(err)
			}
			data, err = json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateLegacyExecutionWire(data); !errors.Is(err, ErrAmbiguousExecution) {
				t.Fatalf("legacy wire accepted zero center field: %v", err)
			}
			store := NewStore(t.TempDir())
			if err := os.WriteFile(store.Path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(); !errors.Is(err, ErrAmbiguousExecution) {
				t.Fatalf("legacy store accepted zero center field: %v", err)
			}
		})
	}
}

func TestCenterIdentityChangesAffectComparisonHashAndResume(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		t.Run(string(chain), func(t *testing.T) {
			execution := validCenterExecution(t, chain)
			baseHash, err := execution.StreamIdentitySHA256()
			if err != nil {
				t.Fatal(err)
			}
			if stableHash, err := validCenterExecution(t, chain).StreamIdentitySHA256(); err != nil || stableHash != baseHash {
				t.Fatalf("identical snapshots have different hashes: %q, %v", stableHash, err)
			}
			value := validCatalog("center-task")
			value.SchemaVersion, value.Execution = SchemaVersion, execution
			var path string
			var resume func(Execution) error
			if chain == domain.AnalysisChainAudioTextV1 {
				store := NewStore(t.TempDir())
				if err := store.Create(value); err != nil {
					t.Fatal(err)
				}
				path = store.Path
				resume = func(e Execution) error {
					loaded, err := store.Resume(value.TaskID, value.InputFingerprint, e)
					if err == nil && !reflect.DeepEqual(loaded, value) {
						t.Fatal("batch center catalog did not round trip")
					}
					return err
				}
			} else {
				store := NewStreamStore(t.TempDir())
				created, err := store.Create(value.TaskID, value.InputFingerprint, execution)
				if err != nil {
					t.Fatal(err)
				}
				path = store.Path
				resume = func(e Execution) error {
					loaded, err := store.Resume(value.TaskID, value.InputFingerprint, e)
					if err == nil && !reflect.DeepEqual(loaded, created) {
						t.Fatal("stream center catalog did not round trip")
					}
					return err
				}
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			beforeInfo, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := resume(execution); err != nil {
				t.Fatalf("unchanged center identity did not resume: %v", err)
			}
			assertChanged := func(t *testing.T, changed Execution) {
				t.Helper()
				if _, err := SchemaVersionForExecution(changed); err != nil {
					t.Fatalf("changed identity must remain valid: %v", err)
				}
				if sameExecution(execution, changed) {
					t.Fatal("changed center identity compared equal")
				}
				if hash, err := changed.StreamIdentitySHA256(); err != nil || hash == baseHash {
					t.Fatalf("changed center identity did not change stream hash: %q, %v", hash, err)
				}
				if err := resume(changed); !errors.Is(err, ErrInvalid) {
					t.Fatalf("changed center identity resumed: %v", err)
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				afterInfo, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(before, after) || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
					t.Fatal("resume changed the persisted catalog")
				}
			}
			for _, test := range []struct {
				name   string
				mutate func(*centerTestSnapshot)
			}{
				{"analysis", func(s *centerTestSnapshot) { s.Analysis["candidate_window_sec"]++ }},
				{"media subtitle", func(s *centerTestSnapshot) { s.Media.SubtitleEnabled = false }},
				{"media threshold", func(s *centerTestSnapshot) { s.Media.SceneThreshold = 0.4 }},
				{"vad", func(s *centerTestSnapshot) { s.VADEnabled = false }},
				{"vision", func(s *centerTestSnapshot) { s.VisionEnabled = false; s.Bindings = s.Bindings[:2] }},
				{"binding version", func(s *centerTestSnapshot) { s.Bindings[1].Version++ }},
				{"binding semantic hash", func(s *centerTestSnapshot) { s.Bindings[1].SemanticSHA256 = strings.Repeat("d", 64) }},
				{"component version", func(s *centerTestSnapshot) { s.Bindings[0].ComponentVersion = "2.0.0" }},
				{"snapshot export duration", func(s *centerTestSnapshot) { s.Export.DurationSec-- }},
				{"snapshot export version", func(s *centerTestSnapshot) { s.Export.PolicyRef.Version++ }},
			} {
				t.Run(test.name, func(t *testing.T) {
					snapshot := validCenterSnapshot(t, chain)
					test.mutate(&snapshot)
					changed := executionForCenterSnapshot(t, snapshot)
					if execution.Center.SnapshotSHA256 == changed.Center.SnapshotSHA256 {
						t.Fatal("complete frozen snapshot change did not affect snapshot hash")
					}
					assertChanged(t, changed)
				})
			}
			for _, test := range []struct {
				name   string
				mutate func(*CenterExecutionIdentity)
			}{
				{"snapshot hash", func(c *CenterExecutionIdentity) { c.SnapshotSHA256 = strings.Repeat("e", 64) }},
				{"explicit export duration", func(c *CenterExecutionIdentity) { c.Export.DurationSec-- }},
				{"explicit export version", func(c *CenterExecutionIdentity) { c.Export.PolicyRef.Version++ }},
				{"explicit export policy", func(c *CenterExecutionIdentity) {
					c.Export.Policy.ExportDurationSeconds.Default--
					_, hash, err := domain.CanonicalExportPolicy(c.Export.Policy)
					if err != nil {
						t.Fatal(err)
					}
					c.Export.PolicyRef.SHA256 = hash
				}},
			} {
				t.Run(test.name, func(t *testing.T) {
					changed := validCenterExecution(t, chain)
					test.mutate(changed.Center)
					assertChanged(t, changed)
				})
			}
		})
	}
}

func validCenterExecution(t *testing.T, chain domain.AnalysisChain) Execution {
	t.Helper()
	return executionForCenterSnapshot(t, validCenterSnapshot(t, chain))
}

func TestCenterExecutionRejectsBareAndLegacyIdentities(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		t.Run(string(chain), func(t *testing.T) {
			t.Run("bare center", func(t *testing.T) {
				if _, err := SchemaVersionForExecution(bareCenterExecution(chain)); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("bare center execution accepted: %v", err)
				}
			})
			t.Run("all legacy identities", func(t *testing.T) {
				execution := validCenterExecution(t, chain)
				for _, test := range centerLegacyIdentityMutations() {
					test.mutate(&execution)
				}
				if _, err := SchemaVersionForExecution(execution); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("center execution with all legacy identities accepted: %v", err)
				}
			})
			for _, test := range centerLegacyIdentityMutations() {
				t.Run(test.name, func(t *testing.T) {
					execution := validCenterExecution(t, chain)
					test.mutate(&execution)
					if _, err := SchemaVersionForExecution(execution); !errors.Is(err, ErrAmbiguousExecution) {
						t.Fatalf("center execution with legacy identity accepted: %v", err)
					}
				})
			}
		})
	}
}
