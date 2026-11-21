package config

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	integration "fengshen-slicer/engine/modelclient"
)

func centerExecutionFixture(t *testing.T) FrozenCenterExecution {
	t.Helper()
	policy := domain.DraftExportPolicy()
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	return FrozenCenterExecution{
		Schema: 2, AnalysisChain: string(domain.AnalysisChainAudioTextStreamV1),
		AudioFeatureSchema: domain.AudioFeatureSchemaV1, PromptVersion: domain.AudioTextPromptV1,
		ModelExecution: "center", ScoreRoute: "center",
		Analysis: DefaultHighlightStreamAnalysis(DefaultHighlightCore().HighlightAnalysisCfg),
		Media:    CenterMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		Bindings: []CenterExecutionBinding{
			{Binding: integration.ExecutionBindingRef{Scene: "highlight.transcribe", Revision: 2, SHA256: strings.Repeat("ab", 32)}, Component: integration.ExecutionComponentRef{ID: "whisper-stream", Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: "fengshen.whispercpp.stream/v1"}},
			{Binding: integration.ExecutionBindingRef{Scene: "highlight.score", Revision: 3, SHA256: strings.Repeat("ef", 32)}, Component: integration.ExecutionComponentRef{ID: "llama-runtime", Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: "llama.cpp.server.http/b12182"}},
		},
		Export: domain.FrozenExport{DurationSec: 60, Policy: policy, PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: 4, SHA256: hash}},
	}
}

func TestCenterExecutionRoundTripAndOldRecoveryGate(t *testing.T) {
	frozen := centerExecutionFixture(t)
	raw, err := MarshalFrozenCenterExecution(frozen)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeFrozenCenterExecution(raw)
	if err != nil || !reflect.DeepEqual(decoded, frozen) {
		t.Fatalf("round trip: %+v %v", decoded, err)
	}
	for _, field := range []string{"base_url", "secret_revision", "token", "cli_path", "model_path", "transcript_cache_dir", "config_ref"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("legacy/private field in schema2: %s", field)
		}
	}
	params, err := WithCenterHighlightExecution(`{"task_mode":"highlight","task_target":1,"unrelated":7}`, frozen)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := CenterHighlightExecutionFromTask(params)
	if err != nil || restored == nil || !reflect.DeepEqual(*restored, frozen) {
		t.Fatalf("task round trip: %+v %v", restored, err)
	}
	if _, err := HighlightExecutionFromTask(params); !errors.Is(err, domain.ErrCenterExecutionInvalid) {
		t.Fatalf("old recovery must fail closed: %v", err)
	}
	if same, err := WithCenterHighlightExecution(params, frozen); err != nil || same != params {
		t.Fatalf("idempotent freeze: %v", err)
	}
	changed := frozen
	changed.Export.DurationSec = 61
	if _, err := WithCenterHighlightExecution(params, changed); err == nil {
		t.Fatal("existing frozen duration rewritten")
	}
	if _, err := CenterHighlightExecutionFromTask(`{"highlight_execution":{},"highlight_center_execution":` + string(raw) + `}`); err == nil {
		t.Fatal("mixed recovery accepted")
	}
	if _, err := DecodeHighlightExecution(raw); err == nil {
		t.Fatal("schema2 accepted by old decoder")
	}
	if _, err := WithCenterHighlightExecution(`{"highlight_execution":{}}`, frozen); err == nil {
		t.Fatal("mixed task schemas accepted")
	}
	if _, err := WithCenterHighlightExecution(`null`, frozen); err == nil {
		t.Fatal("null task accepted")
	}
	legacy := HighlightExecutionSnapshot{Local: DefaultHighlightLocal(), Analysis: DefaultHighlightCore().HighlightAnalysisCfg, ConfigRef: HighlightConfigRef{Track: "traditional", Version: 1, SHA256: strings.Repeat("ab", 32), SecretRevision: "server-1"}}
	if _, err := withHighlightExecution(params, legacy); err == nil {
		t.Fatal("legacy visual snapshot accepted by old writer")
	}
	centerConfig := validUserHighlightConfig()
	centerConfig.Version = 1
	if _, err := withHighlightExecution(params, centerHighlightSnapshot(centerConfig)); !errors.Is(err, domain.ErrCenterExecutionInvalid) {
		t.Fatalf("old writer must not overwrite center snapshot: %v", err)
	}
}

func TestCenterExecutionDefaultsMissingEpisodeMinimum(t *testing.T) {
	frozen := centerExecutionFixture(t)
	raw, err := MarshalFrozenCenterExecution(frozen)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	var analysis map[string]json.RawMessage
	if err := json.Unmarshal(object["analysis"], &analysis); err != nil {
		t.Fatal(err)
	}
	var quality map[string]json.RawMessage
	if err := json.Unmarshal(analysis["quality"], &quality); err != nil {
		t.Fatal(err)
	}
	delete(quality, "min_highlights_per_episode")
	analysis["quality"], err = json.Marshal(quality)
	if err != nil {
		t.Fatal(err)
	}
	object["analysis"], err = json.Marshal(analysis)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeFrozenCenterExecution(missing)
	if err != nil || decoded.Analysis.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("missing episode minimum must stay zero: %+v %v", decoded.Analysis, err)
	}
	quality["min_highlights_per_episode"] = json.RawMessage(`0`)
	analysis["quality"], err = json.Marshal(quality)
	if err != nil {
		t.Fatal(err)
	}
	object["analysis"], err = json.Marshal(analysis)
	if err != nil {
		t.Fatal(err)
	}
	explicitZero, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	zeroDecoded, err := DecodeFrozenCenterExecution(explicitZero)
	if err != nil || zeroDecoded.Analysis.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("explicit zero episode minimum was not preserved: %+v %v", zeroDecoded.Analysis, err)
	}
	roundTrip, err := MarshalFrozenCenterExecution(zeroDecoded)
	if err != nil {
		t.Fatal(err)
	}
	again, err := DecodeFrozenCenterExecution(roundTrip)
	if err != nil || again.Analysis.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("explicit zero episode minimum lost on round trip: %+v %v", again.Analysis, err)
	}
}

func TestCenterTaskLocalRestoration(t *testing.T) {
	local, err := MarshalTaskSnapshot(DefaultLocal(), "highlight", 1)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		t.Fatal(err)
	}
	delete(object, "highlight")
	delete(object, "env")
	raw, _ := json.Marshal(object)
	frozen := centerExecutionFixture(t)
	params, err := WithCenterHighlightExecution(string(raw), frozen)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := DecodeCenterTaskLocal([]byte(params))
	if err != nil {
		t.Fatal(err)
	}
	want := HighlightLocalCfg{SubtitleEnabled: frozen.Media.SubtitleEnabled, SceneThreshold: frozen.Media.SceneThreshold}
	wantMedia := HighlightMediaCfg{SubtitleEnabled: frozen.Media.SubtitleEnabled, SceneThreshold: frozen.Media.SceneThreshold}
	if cfg.Highlight.Local != want || cfg.Highlight.Media != wantMedia || cfg.Env != (EnvCfg{}) {
		t.Fatalf("media settings restored: %+v %+v %+v", cfg.Highlight.Local, cfg.Highlight.Media, cfg.Env)
	}
	if _, err := DecodeLocal([]byte(params)); err == nil {
		t.Fatal("legacy decoder accepted center snapshot")
	}
	for name, mutate := range map[string]func(map[string]json.RawMessage){
		"env":       func(m map[string]json.RawMessage) { m["env"] = json.RawMessage(`{}`) },
		"highlight": func(m map[string]json.RawMessage) { m["highlight"] = json.RawMessage(`{}`) },
		"mixed":     func(m map[string]json.RawMessage) { m["highlight_execution"] = json.RawMessage(`{}`) },
		"unknown":   func(m map[string]json.RawMessage) { m["unknown"] = json.RawMessage(`1`) },
		"mode":      func(m map[string]json.RawMessage) { m["task_mode"] = json.RawMessage(`"traditional"`) },
		"missing":   func(m map[string]json.RawMessage) { delete(m, "highlight_center_execution") },
		"binding": func(m map[string]json.RawMessage) {
			m["highlight_center_execution"] = json.RawMessage(strings.Replace(string(m["highlight_center_execution"]), `"revision":2`, `"revision":0`, 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			var changed map[string]json.RawMessage
			if err := json.Unmarshal([]byte(params), &changed); err != nil {
				t.Fatal(err)
			}
			mutate(changed)
			bad, _ := json.Marshal(changed)
			if _, err := DecodeCenterTaskLocal(bad); err == nil {
				t.Fatal("invalid center task restored")
			}
		})
	}
}

func TestCenterTaskLocalPersistsHighlightOverrides(t *testing.T) {
	cfg := DefaultLocal()
	cfg.Highlight.Local = HighlightLocalCfg{SubtitleEnabled: true, SceneThreshold: 0.3}
	episodeMin := 0
	fastMode := true
	cfg.HighlightOverride = HighlightLocalOverrideCfg{Quality: HighlightQualityOverrideCfg{MinHighlightsPerEpisode: &episodeMin, ScoringSelectionDisabled: &fastMode}, Window: HighlightWindowOverrideCfg{CandidateTargetSec: 20}}
	export := HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 40, Default: 30}}
	cfg.HighlightExportOverride = &export
	local, err := MarshalTaskSnapshot(cfg, "highlight", 3)
	if err != nil {
		t.Fatal(err)
	}
	var localObject map[string]json.RawMessage
	if err := json.Unmarshal(local, &localObject); err != nil {
		t.Fatal(err)
	}
	delete(localObject, "env") // 与创建流程一致:env 不进中心任务快照
	local, _ = json.Marshal(localObject)
	params, err := WithCenterHighlightExecution(string(local), centerExecutionFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeCenterTaskLocal([]byte(params))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.HighlightOverride, cfg.HighlightOverride) {
		t.Fatalf("本地调参覆盖层丢失: %+v", restored.HighlightOverride)
	}
	if restored.HighlightExportOverride == nil || *restored.HighlightExportOverride != export {
		t.Fatalf("本地成片时长覆盖丢失: %+v", restored.HighlightExportOverride)
	}
	for name, block := range map[string]string{
		"model":         `{"local":{"subtitle_enabled":true,"scene_threshold":0.3},"model":{}}`,
		"unknown":       `{"local":{"subtitle_enabled":true,"scene_threshold":0.3},"scoring":{}}`,
		"local drift":   `{"local":{"subtitle_enabled":false,"scene_threshold":0.3}}`,
		"missing local": `{"window":{"candidate_target_sec":20}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var object map[string]json.RawMessage
			if err := json.Unmarshal([]byte(params), &object); err != nil {
				t.Fatal(err)
			}
			object["highlight"] = json.RawMessage(block)
			bad, _ := json.Marshal(object)
			if _, err := DecodeCenterTaskLocal(bad); err == nil {
				t.Fatal("非法本地投影块被接受")
			}
		})
	}
}

func TestCenterExecutionRejectsIncompleteOrMixedIdentity(t *testing.T) {
	mutations := map[string]func(*FrozenCenterExecution){
		"schema":           func(s *FrozenCenterExecution) { s.Schema = 1 },
		"route":            func(s *FrozenCenterExecution) { s.ScoreRoute = "loopback" },
		"execution":        func(s *FrozenCenterExecution) { s.ModelExecution = "local" },
		"legacy chain":     func(s *FrozenCenterExecution) { s.AnalysisChain = "legacy_contact_sheet_v1" },
		"chain version":    func(s *FrozenCenterExecution) { s.PromptVersion = "" },
		"policy":           func(s *FrozenCenterExecution) { s.Export.Policy = domain.ExportPolicy{} },
		"policy ref":       func(s *FrozenCenterExecution) { s.Export.PolicyRef.Version = 0 },
		"policy hash":      func(s *FrozenCenterExecution) { s.Export.PolicyRef.SHA256 = strings.Repeat("00", 32) },
		"duration":         func(s *FrozenCenterExecution) { s.Export.DurationSec = 0 },
		"required score":   func(s *FrozenCenterExecution) { s.Bindings = s.Bindings[:1] },
		"duplicate":        func(s *FrozenCenterExecution) { s.Bindings = append(s.Bindings, s.Bindings[0]) },
		"binding revision": func(s *FrozenCenterExecution) { s.Bindings[0].Binding.Revision = 0 },
		"binding hash":     func(s *FrozenCenterExecution) { s.Bindings[0].Binding.SHA256 = strings.Repeat("AB", 32) },
		"score protocol":   func(s *FrozenCenterExecution) { s.Bindings[1].Component.Protocol = "http/private/url" },
		"component":        func(s *FrozenCenterExecution) { s.Bindings[0].Component.ID = "whisper-batch" },
		"stream protocol":  func(s *FrozenCenterExecution) { s.Bindings[0].Component.Protocol = "batch/v1" },
		"component path":   func(s *FrozenCenterExecution) { s.Bindings[0].Component.Version = `W:\private\runner.exe` },
		"vision binding":   func(s *FrozenCenterExecution) { s.VisionEnabled = true },
		"analysis":         func(s *FrozenCenterExecution) { s.Analysis.Window.CandidateTargetSec = 0 },
		"stream analysis":  func(s *FrozenCenterExecution) { s.Analysis.Stream.StreamWindowSec = 0 },
		"media":            func(s *FrozenCenterExecution) { s.Media.SceneThreshold = 0 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			s := centerExecutionFixture(t)
			mutate(&s)
			if _, err := MarshalFrozenCenterExecution(s); err == nil {
				t.Fatal("invalid center snapshot accepted")
			}
		})
	}
	s := centerExecutionFixture(t)
	s.VisionEnabled = true
	s.Bindings = append(s.Bindings, CenterExecutionBinding{Binding: integration.ExecutionBindingRef{Scene: "highlight.vision", Revision: 1, SHA256: strings.Repeat("ab", 32)}, Component: s.Bindings[1].Component})
	if err := s.Validate(); err != nil {
		t.Fatalf("enabled optional vision: %v", err)
	}
	s.VisionEnabled = false
	if err := s.Validate(); err == nil {
		t.Fatal("disabled optional binding accepted")
	}
	s = centerExecutionFixture(t)
	s.AnalysisChain = "audio_text_v1"
	s.Bindings[0].Component.ID = "whisper-batch"
	s.Bindings[0].Component.Protocol = "fengshen.whispercpp.batch/v1"
	if err := s.Validate(); err != nil {
		t.Fatalf("batch identity rejected: %v", err)
	}
	s.VADEnabled = true
	if err := s.Validate(); err != nil {
		t.Fatalf("VAD must remain part of transcribe binding: %v", err)
	}
	s.Bindings[0].Component.Protocol = domain.CenterWhisperStreamProtocol
	if err := s.Validate(); err == nil {
		t.Fatal("batch chain accepted stream protocol")
	}
}

func TestCenterExecutionTimbreBindings(t *testing.T) {
	frozen := centerExecutionFixture(t)
	frozen.Timbre = domain.CenterTimbreConfig{Separate: true, Convert: true}
	if frozen.Validate() == nil {
		t.Fatal("enabled AI accepted without bindings")
	}
	for _, pair := range []struct{ scene, component, protocol string }{{"timbre.separate", "demucs-runner", integration.DemucsCLIProtocol}, {"timbre.convert", "seedvc-runner", integration.SeedVCCLIProtocol}} {
		frozen.Bindings = append(frozen.Bindings, CenterExecutionBinding{Binding: integration.ExecutionBindingRef{Scene: pair.scene, Revision: 1, SHA256: strings.Repeat("ab", 32)}, Component: integration.ExecutionComponentRef{ID: pair.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: pair.protocol}})
	}
	if frozen.Validate() != nil {
		t.Fatal("complete timbre bindings rejected")
	}
	frozen.Timbre.Separate = false
	if frozen.Validate() == nil {
		t.Fatal("conversion accepted without separation")
	}
	frozen.Timbre = domain.CenterTimbreConfig{}
	if frozen.Validate() == nil {
		t.Fatal("disabled AI accepted unrelated bindings")
	}
}

func TestCenterDecoderRejectsUnknownPrivateFieldsAndTrailingJSON(t *testing.T) {
	raw, _ := MarshalFrozenCenterExecution(centerExecutionFixture(t))
	for _, field := range []string{"token", "base_url", "whisper_cli_path", "weights_path", "secret_revision", "config_ref"} {
		var object map[string]json.RawMessage
		_ = json.Unmarshal(raw, &object)
		object[field] = json.RawMessage(`"private-value"`)
		bad, _ := json.Marshal(object)
		if _, err := DecodeFrozenCenterExecution(bad); err == nil {
			t.Fatalf("accepted %s", field)
		}
	}
	for _, bad := range []string{strings.Replace(string(raw), `"scene":"highlight.score"`, `"scene":"highlight.score","weights_path":"private"`, 1), strings.Replace(string(raw), `"revision":2`, `"revision":2,"revision":2`, 1), string(raw) + ` {}`, `null`, strings.Replace(string(raw), `"schema":2`, `"schema":null`, 1), strings.Replace(string(raw), `"schema":2`, `"schema":2,"schema":2`, 1), strings.Replace(string(raw), `"duration_sec":60`, `"duration_sec":60.5`, 1)} {
		if _, err := DecodeFrozenCenterExecution([]byte(bad)); err == nil {
			t.Fatalf("invalid JSON accepted: %s", bad)
		}
	}
}
