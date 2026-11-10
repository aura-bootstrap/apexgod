package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestCenterExecutionTimbreExactProtocols(t *testing.T) {
	type identity struct{ scene, component, protocol string }
	policy := DraftExportPolicy()
	_, hash, err := CanonicalExportPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, conversion := range []bool{false, true} {
		base := FrozenCenterExecution[struct{}, identity]{Schema: 2, AnalysisChain: string(AnalysisChainAudioTextV1), AudioFeatureSchema: AudioFeatureSchemaV1, PromptVersion: AudioTextPromptV1, ModelExecution: "center", ScoreRoute: "center", Media: CenterMediaConfig{SceneThreshold: 0.3}, Timbre: CenterTimbreConfig{Separate: true, Convert: conversion}, Export: FrozenExport{DurationSec: 60, Policy: policy, PolicyRef: ExportPolicyRef{Kind: "highlight_export", Version: 1, SHA256: hash}}}
		base.Bindings = []identity{{"highlight.transcribe", "whisper-batch", CenterWhisperBatchProtocol}, {"highlight.score", "llama-runtime", CenterLlamaProtocol}, {"timbre.separate", "demucs-runner", "fengshen.demucs.cli/v1"}}
		if conversion {
			base.Bindings = append(base.Bindings, identity{"timbre.convert", "seedvc-runner", "fengshen.seedvc.cli/v1"})
		}
		validate := func(s FrozenCenterExecution[struct{}, identity]) error {
			return s.Validate(func(struct{}) error { return nil }, func(b identity) (string, string, string, error) { return b.scene, b.component, b.protocol, nil })
		}
		if err := validate(base); err != nil {
			t.Fatalf("valid conversion=%v: %v", conversion, err)
		}
		for i := 2; i < len(base.Bindings); i++ {
			valid := base.Bindings[i].protocol
			cross := "fengshen.seedvc.cli/v1"
			if i == 3 {
				cross = "fengshen.demucs.cli/v1"
			}
			for _, protocol := range []string{"", "unknown/v1", "frozen/v1", strings.ToUpper(valid), " " + valid, valid + " ", "\t" + valid + "\n", cross, CenterWhisperBatchProtocol, CenterLlamaProtocol} {
				t.Run(base.Bindings[i].scene+"/"+protocol, func(t *testing.T) {
					bad := base
					bad.Bindings = append([]identity(nil), base.Bindings...)
					bad.Bindings[i].protocol = protocol
					if err := validate(bad); !errors.Is(err, ErrCenterExecutionInvalid) {
						t.Fatalf("protocol %q admitted: %v", protocol, err)
					}
				})
			}
		}
	}
}
