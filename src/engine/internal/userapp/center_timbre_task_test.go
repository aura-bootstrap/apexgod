package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/store"
	integration "fengshen-slicer/engine/modelclient"
)

const standardCenterBody = `{"model_execution":"center","src_dir":"episodes","episode_regex":"^(.*)$","target":3}`

func timbreCapabilities() integration.RuntimeCapabilities {
	caps := integration.RuntimeCapabilities{Schema: 1}
	for _, p := range []struct{ scene, id, protocol string }{{"timbre.separate", "demucs-runner", integration.DemucsCLIProtocol}, {"timbre.convert", "seedvc-runner", integration.SeedVCCLIProtocol}} {
		caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{Scene: p.scene, State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: p.scene, Revision: 7, SHA256: strings.Repeat("ab", 32)}, Component: &integration.ExecutionComponentRef{ID: p.id, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: p.protocol}})
	}
	return caps
}

func TestStandardCenterCreateProductionEntry(t *testing.T) {
	for _, mode := range []string{"", "standard"} {
		for _, selection := range []domain.CenterTimbreConfig{{}, {Separate: true}, {Separate: true, Convert: true}} {
			s := newHighlightTaskTestServer(t)
			cfg := config.DefaultLocal()
			cfg.Overlay.Title.TopEnabled = true
			raw, err := config.MarshalLocal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.cfgPath, raw, 0600); err != nil {
				t.Fatal(err)
			}
			reads, capsReads := 0, 0
			s.centerTimbreReader = func(_ context.Context, info json.RawMessage) (domain.CenterTimbreConfig, error) {
				reads++
				var m map[string]any
				if json.Unmarshal(info, &m) != nil || m["band"] != true || m["target"] != float64(3) || m["hw"] == nil || m["task_mode"] != nil || m["model_execution"] != nil || m["task_id"] != nil {
					t.Errorf("ordinary authorization info: %s", info)
				}
				return selection, nil
			}
			caps := timbreCapabilities()
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { capsReads++; return caps, nil }
			body := strings.Replace(standardCenterBody, `{`, `{"task_mode":"`+mode+`",`, 1)
			w := centerAPIRequest(s.routes(), "POST", "/api/tasks", body)
			if w.Code != 201 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			tasks, _ := s.taskDB.ListTasks(0)
			frozen, err := config.CenterTimbreFromTask(tasks[0].ParamsJSON)
			if err != nil || frozen == nil || frozen.Separate != selection.Separate || frozen.Convert != selection.Convert || reads != 1 {
				t.Fatalf("frozen=%+v reads=%d err=%v", frozen, reads, err)
			}
			wantCaps := 0
			if selection.Separate {
				wantCaps = 1
			}
			if capsReads != wantCaps {
				t.Fatal("DSP-only connected to center")
			}
			if _, err := cfgFromTask(&tasks[0]); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(tasks[0].ParamsJSON, "highlight_center_execution") || strings.Contains(tasks[0].ParamsJSON, "highlight_execution") {
				t.Fatal("mixed execution domains")
			}
			if len(frozen.Bindings) > 0 {
				before := frozen.Bindings[0].Binding
				caps.Capabilities[0].Binding.Revision++
				again, _ := config.CenterTimbreFromTask(tasks[0].ParamsJSON)
				if again.Bindings[0].Binding != before {
					t.Fatal("binding was not frozen")
				}
			}
		}
	}
}

func TestStandardCenterRejectBeforeWrites(t *testing.T) {
	for _, kind := range []string{"unauthorized", "fetch", "missing", "duplicate", "state", "binding", "component", "protocol", "schema", "convert_without_separate"} {
		t.Run(kind, func(t *testing.T) {
			s := newHighlightTaskTestServer(t)
			selection := domain.CenterTimbreConfig{Separate: true, Convert: true}
			caps := timbreCapabilities()
			s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
				if kind == "fetch" {
					return selection, errors.New("denied")
				}
				return selection, nil
			}
			switch kind {
			case "unauthorized":
				s.centerTimbreReader = nil
			case "missing":
				caps.Capabilities = caps.Capabilities[:1]
			case "duplicate":
				caps.Capabilities = append(caps.Capabilities, caps.Capabilities[0])
			case "state":
				caps.Capabilities[0].State = integration.CapabilityFailed
			case "binding":
				caps.Capabilities[0].Binding.Scene = "timbre.convert"
			case "component":
				caps.Capabilities[0].Component.ID = "seedvc-runner"
			case "protocol":
				caps.Capabilities[0].Component.Protocol = "wrong/v1"
			case "schema":
				caps.Schema = 2
			case "convert_without_separate":
				selection.Separate = false
			}
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
			w := centerAPIRequest(s.routes(), "POST", "/api/tasks", standardCenterBody)
			if w.Code < 400 {
				t.Fatalf("admitted %s", kind)
			}
			assertCenterNoWrites(t, s)
		})
	}
}

func TestStandardCenterStrictRequest(t *testing.T) {
	for _, extra := range []string{`,"export_duration_sec":37`, `,"export_policy_ref":null`, `,"export_duration_sec":null`, `,"unknown":1`, `,"name":null`, `,"target":3`, `,"model_execution":"cloud"`} {
		s := newHighlightTaskTestServer(t)
		s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
			t.Error("invalid request fetched authorization")
			return domain.CenterTimbreConfig{}, nil
		}
		body := strings.TrimSuffix(standardCenterBody, "}") + extra + "}"
		w := centerAPIRequest(s.routes(), "POST", "/api/tasks", body)
		if w.Code < 400 {
			t.Fatalf("accepted %s", body)
		}
		assertCenterNoWrites(t, s)
	}
	s := newHighlightTaskTestServer(t)
	w := centerAPIRequest(s.routes(), "POST", "/api/tasks", standardCenterBody+" {}")
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	assertCenterNoWrites(t, s)
}

func TestStandardCenterRestoreDomainsAndLegacy(t *testing.T) {
	cfg := config.DefaultLocal()
	raw, err := config.MarshalTaskSnapshot(cfg, store.TaskModeStandard, 1)
	if err != nil {
		t.Fatal(err)
	}
	tk := &store.Task{Mode: store.TaskModeStandard, ParamsJSON: string(raw)}
	before, err := cfgFromTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	frozen := config.FrozenCenterTimbre{Schema: 1, Bindings: []config.CenterExecutionBinding{}}
	encoded, err := config.WithCenterTimbre(string(raw), &frozen)
	if err != nil {
		t.Fatal(err)
	}
	tk.ParamsJSON = encoded
	after, err := cfgFromTask(tk)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("local config changed: %v", err)
	}
	for _, domainRaw := range []string{`null`, `{}`, `{"schema":1,"separate":false,"convert":true,"bindings":[]}`} {
		tk.ParamsJSON = strings.TrimSuffix(string(raw), "}") + `,"center_timbre":` + domainRaw + `}`
		if _, err := cfgFromTask(tk); err == nil {
			t.Fatal("invalid domain fell back to legacy")
		}
	}
	for _, extra := range []string{`,"highlight_execution":{}`, `,"highlight_center_execution":{}`, `,"task_mode":"highlight"`} {
		tk.ParamsJSON = strings.TrimSuffix(encoded, "}") + extra + `}`
		if _, err := cfgFromTask(tk); err == nil {
			t.Fatal("mixed domain admitted")
		}
	}
	tk.ParamsJSON = encoded
	tk.Mode = store.TaskModeHighlight
	if _, err := cfgFromTask(tk); err == nil {
		t.Fatal("mode column ignored")
	}
	tk.Mode = store.TaskModeStandard
	tk.ParamsJSON = string(raw)
	if _, err := cfgFromTask(tk); err != nil || tk.ParamsJSON != string(raw) {
		t.Fatal("legacy changed")
	}
}

func TestStandardCenterRunConfigurationGateAndZeroize(t *testing.T) {
	snapshot := config.FrozenCenterTimbre{Schema: 1, Bindings: []config.CenterExecutionBinding{}}
	core := config.DefaultCoreProfile()
	core.Dedup.AudioTimbre.Enabled = true
	core.Dedup.AudioTimbre.StemSeparation.Enabled = true
	cfg := config.DefaultLocal()
	verifier := &prefetchedVerifier{delegate: &centerTimbreVerifier{core: core}, core: core, version: 1}
	s := &server{}
	err := s.runCenterTimbreTask(context.Background(), &store.Task{ID: 1, WorkDir: filepath.Join(t.TempDir(), "absent")}, cfg, verifier, nil, nil, snapshot)
	if err == nil || err.Error() != "center_timbre_configuration_changed" || !reflect.DeepEqual(*core, config.CoreProfile{}) || verifier.core != nil {
		t.Fatalf("err=%v zeroized=%v", err, reflect.DeepEqual(*core, config.CoreProfile{}))
	}
	if err := s.runCenterTimbreTask(context.Background(), &store.Task{}, cfg, nil, nil, nil, snapshot); err == nil {
		t.Fatal("unauthorized run")
	}
}

func TestStandardCenterJournalIndependentAndUnresolvedBarrier(t *testing.T) {
	snapshot, freezeErr := freezeCenterTimbre(domain.CenterTimbreConfig{Separate: true}, timbreCapabilities())
	if freezeErr != nil {
		t.Fatal(freezeErr)
	}
	work := t.TempDir()
	j, err := openCenterTimbreJournal(work, "1", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(j.path) != "center_timbre_jobs.json" {
		t.Fatal(j.path)
	}
	if err := j.begin(); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err != nil {
		t.Fatal("empty active media journal cannot resume", err)
	}
	receipt := mediaJournalFixture("timbre.separate")
	receipt.Binding.Binding = snapshot.Bindings[0].Binding
	receipt.Binding.Component = snapshot.Bindings[0].Component
	receipt.Body.Component = receipt.Binding.Component
	if err := j.recordMedia(receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err == nil {
		t.Fatal("lost submit blindly retried")
	}
	if err := j.beforeSourceCleanup(); err == nil {
		t.Fatal("unresolved source cleanup")
	}
	if err := j.finish(); err == nil {
		t.Fatal("unresolved success")
	}
	receipt = mediaJournalSnapshot(receipt, "failed", 1)
	if err := j.recordMedia(receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err != nil {
		t.Fatal("terminal failure cannot retry", err)
	}
	if _, err := os.Stat(filepath.Join(work, "highlight_center_jobs.json")); !os.IsNotExist(err) {
		t.Fatal("highlight journal written")
	}
	if _, err := openCenterTimbreJournal(work, "2", snapshot); err == nil {
		t.Fatal("task identity ignored")
	}
}

func TestStandardCenterJournalAcknowledgedResume(t *testing.T) {
	caps := timbreCapabilities()
	snapshot, err := freezeCenterTimbre(domain.CenterTimbreConfig{Separate: true}, caps)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	j, err := openCenterTimbreJournal(work, "1", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.begin(); err != nil {
		t.Fatal(err)
	}
	// Exercise the shared completion/Ack persistence without running inference.
	r := mediaJournalFixture("timbre.separate")
	r.Binding.Binding = snapshot.Bindings[0].Binding
	r.Binding.Component = snapshot.Bindings[0].Component
	r.Body.Component = r.Binding.Component
	r = mediaJournalSnapshot(r, "succeeded", 1)
	media := []integration.RuntimeMediaResult{}
	for _, id := range []string{"vocals", "background"} {
		media = append(media, integration.RuntimeMediaResult{ID: id, Bytes: "100", SHA256: strings.Repeat("a", 64), SampleRate: 48000, Channels: 2, DurationMS: 1000})
	}
	r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: r.Binding.Component, Media: media}}
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err == nil {
		t.Fatal("unacked success resumed")
	}
	r.Snapshot.Acknowledged = true
	r.Snapshot.Cursor++
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err != nil {
		t.Fatal("acked terminal cannot rerun", err)
	}
	snapshot.Bindings[0].Binding.Revision++
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err == nil {
		t.Fatal("snapshot hash was not bound")
	}
}

func TestStandardCenterDSPRunUsesProductionEngineWithoutSession(t *testing.T) {
	work := t.TempDir()
	core := config.DefaultCoreProfile()
	core.Dedup.AudioTimbre.Enabled = false
	cfg := config.DefaultLocal()
	cfg.SrcDir = filepath.Join(work, "missing-source")
	cfg.OutDir = filepath.Join(work, "output")
	cfg.Project = "offline-boundary"
	cfg.EpisodeRegex = `^(.*)$`
	vf := &centerTimbreVerifier{core: core}
	events := make(chan engine.Event, 256)
	s := &server{}
	err := runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
		return s.runCenterTimbreTask(context.Background(), &store.Task{ID: 1, WorkDir: work}, cfg, vf, nil, inner, config.FrozenCenterTimbre{Schema: 1, Bindings: []config.CenterExecutionBinding{}})
	})
	if err == nil || !strings.Contains(err.Error(), "missing-source") {
		t.Fatalf("did not reach production source scan without center: %v", err)
	}
	close(events)
	for event := range events {
		if event.Type == engine.EvAllDone {
			t.Fatal("failed source scan reported success")
		}
	}
	if _, err := os.Stat(filepath.Join(work, "center_timbre_jobs.json")); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*core, config.CoreProfile{}) {
		t.Fatal("core not zeroized")
	}
}

func TestStandardCenterTerminalWaitsForFinalization(t *testing.T) {
	events := make(chan engine.Event, 4)
	err := runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
		inner <- engine.Event{Type: engine.EvAllDone}
		return errors.New("session close failed")
	})
	if err == nil || len(events) != 0 {
		t.Fatal("premature terminal event")
	}
}
