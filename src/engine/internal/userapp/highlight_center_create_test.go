package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/user/config"
	integration "fengshen-slicer/engine/modelclient"
)

func (f *projectionClient) RuntimeCapabilities(context.Context) (integration.RuntimeCapabilities, error) {
	return integration.RuntimeCapabilities{}, errors.New("unexpected runtime capabilities read")
}

func centerCreateFixture(t *testing.T) (*server, highlightapi.ExportPolicyResolveResponse, integration.RuntimeCapabilities) {
	t.Helper()
	s := newHighlightTaskTestServer(t)
	public := engineHighlightConfig()
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.AudioFeatureSchema = domain.AudioFeatureSchemaV1
	public.PromptVersion = domain.AudioTextPromptV1
	public.HighlightAnalysisCfg = config.DefaultHighlightCore().HighlightAnalysisCfg
	seedHighlightModel(t, s.highlightManager(), public)
	policy := domain.DraftExportPolicy()
	_, hash, _ := domain.CanonicalExportPolicy(policy)
	resolved := highlightapi.ExportPolicyResolveResponse{Policy: policy, PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: 1, SHA256: hash}}
	caps := integration.RuntimeCapabilities{Schema: 1}
	for _, v := range []struct{ scene, component, protocol string }{
		{"highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol},
		{"highlight.score", "llama-runtime", domain.CenterLlamaProtocol},
	} {
		caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{Scene: v.scene, State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: v.scene, Revision: 1, SHA256: strings.Repeat("ab", 32)}, Component: &integration.ExecutionComponentRef{ID: v.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: v.protocol}})
	}
	vadEnabled := false
	caps.Capabilities[0].VADEnabled = &vadEnabled
	s.highlightExportPolicyResolver = func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
		return resolved, nil
	}
	s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
	s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
		return domain.CenterTimbreConfig{}, nil
	}
	return s, resolved, caps
}

func centerCreateRequest(s *server, ref domain.ExportPolicyRef, extra string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(ref)
	body := `{"task_mode":"highlight","model_execution":"center","src_dir":"episodes","target":1,"export_policy_ref":` + string(raw) + extra + `}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
	return w
}

func assertCenterNoWrites(t *testing.T, s *server) {
	t.Helper()
	tasks, err := s.taskDB.ListTasks(0)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	if _, err := os.Stat(filepath.Join(s.exeDir, "workspace")); !os.IsNotExist(err) {
		t.Fatalf("workspace written: %v", err)
	}
}

// 能力读取失败按错误性质细分:不可达=unavailable,协议/版本错配=identity_mismatch,
// 中心显式错误保留原码;不再一律报 center_identity_unconfirmed。
func TestCenterCreateCapabilitiesErrorDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"transport", errors.New("center_transport_failed"), "center_unavailable"},
		{"protocol", integration.ErrCenterProtocol, "center_identity_mismatch"},
		{"http_status", errors.New("center_http_status_404"), "center_identity_mismatch"},
		{"store", &integration.BindingHTTPError{Status: 503, Code: "center_binding_store_unavailable"}, "center_binding_store_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, _ := centerCreateFixture(t)
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) {
				return integration.RuntimeCapabilities{}, tc.err
			}
			w := centerCreateRequest(s, p.PolicyRef, "")
			if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"`+tc.want+`"`) {
				t.Fatalf("%d %s; want %s", w.Code, w.Body.String(), tc.want)
			}
			assertCenterNoWrites(t, s)
		})
	}
}

func TestCenterCreateFreeze(t *testing.T) {
	for _, c := range []struct {
		extra   string
		seconds int
	}{{"", 60}, {`,"export_duration_sec":37`, 37}} {
		t.Run(c.extra, func(t *testing.T) {
			s, resolved, _ := centerCreateFixture(t)
			w := centerCreateRequest(s, resolved.PolicyRef, c.extra)
			if w.Code != 201 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			tasks, _ := s.taskDB.ListTasks(0)
			frozen, err := config.CenterHighlightExecutionFromTask(tasks[0].ParamsJSON)
			if err != nil || frozen == nil || frozen.Export.DurationSec != c.seconds || frozen.Export.PolicyRef != resolved.PolicyRef || frozen.VADEnabled {
				t.Fatalf("frozen=%+v err=%v", frozen, err)
			}
			cfg, err := cfgFromTask(&tasks[0])
			if err != nil {
				t.Fatalf("created center task cannot restore runtime config: %v", err)
			}
			if cfg.SrcDir != tasks[0].SrcDir || cfg.OutDir != tasks[0].OutDir || cfg.Highlight.Media.SubtitleEnabled != frozen.Media.SubtitleEnabled || cfg.Highlight.Media.SceneThreshold != frozen.Media.SceneThreshold {
				t.Fatal("restored center task lost frozen media or task fields")
			}
			if cfg.Env != (config.EnvCfg{}) {
				t.Fatal("restored center task introduced legacy execution locations")
			}
			for _, secret := range []string{"api_key", "http://", "https://", "whisper_cli_path", "whisper_model_path", "vad_model_path"} {
				if strings.Contains(tasks[0].ParamsJSON, secret) {
					t.Fatalf("snapshot contains %s", secret)
				}
			}
			s.highlightExportPolicyResolver = func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
				return highlightapi.ExportPolicyResolveResponse{}, errors.New("changed")
			}
			again, err := config.CenterHighlightExecutionFromTask(tasks[0].ParamsJSON)
			if err != nil || again.Export != frozen.Export {
				t.Fatal("frozen policy rewritten")
			}
		})
	}
}

func TestCenterCreateAcceptsNineHundredSeconds(t *testing.T) {
	s, resolved, _ := centerCreateFixture(t)
	resolved.Policy.ExportDurationSeconds = domain.ExportDurationSeconds{Min: 3, Max: 900, Default: 900}
	_, hash, err := domain.CanonicalExportPolicy(resolved.Policy)
	if err != nil {
		t.Fatal(err)
	}
	resolved.PolicyRef.SHA256 = hash
	s.highlightExportPolicyResolver = func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
		return resolved, nil
	}
	w := centerCreateRequest(s, resolved.PolicyRef, `,"export_duration_sec":900`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	tasks, _ := s.taskDB.ListTasks(0)
	frozen, err := config.CenterHighlightExecutionFromTask(tasks[0].ParamsJSON)
	if err != nil || frozen == nil || frozen.Export.DurationSec != 900 || frozen.Export.Policy.ExportDurationSeconds.Max != 900 {
		t.Fatalf("frozen=%+v err=%v", frozen, err)
	}
}

func TestCenterCreatedTaskStartReachesRuntimeGates(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	tasks, err := s.taskDB.ListTasks(0)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	s.ffMu.Lock()
	s.ffPhase = ffChecking
	s.ffMu.Unlock()
	before := tasks[0].ParamsJSON
	if err := s.startTaskRun(&tasks[0]); !errors.Is(err, errFFmpegNotReady) {
		t.Fatalf("created center task failed before runtime gate: %v", err)
	}
	tk, err := s.taskDB.GetTask(tasks[0].ID)
	if err != nil || tk.ParamsJSON != before || tk.Status != tasks[0].Status {
		t.Fatal("rejected start rewrote frozen task")
	}
	tasks[0].Mode = "standard"
	if _, err := cfgFromTask(&tasks[0]); err == nil {
		t.Fatal("center snapshot restored under another task mode")
	}
}

func TestCenterCreateTimbreFromAuthorizedConfig(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		s, policy, caps := centerCreateFixture(t)
		s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
			return domain.CenterTimbreConfig{Separate: true, Convert: conversion}, nil
		}
		if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 503 {
			t.Fatalf("missing timbre admitted: %d %s", w.Code, w.Body.String())
		}
		assertCenterNoWrites(t, s)
		for _, pair := range []struct{ scene, component, protocol string }{{"timbre.separate", "demucs-runner", integration.DemucsCLIProtocol}, {"timbre.convert", "seedvc-runner", integration.SeedVCCLIProtocol}} {
			caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{Scene: pair.scene, State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: pair.scene, Revision: 7, SHA256: strings.Repeat("ab", 32)}, Component: &integration.ExecutionComponentRef{ID: pair.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: pair.protocol}})
		}
		s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
		if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
			t.Fatalf("complete timbre rejected: %d %s", w.Code, w.Body.String())
		}
		tasks, _ := s.taskDB.ListTasks(0)
		frozen, err := config.CenterHighlightExecutionFromTask(tasks[0].ParamsJSON)
		if err != nil || frozen == nil || !frozen.Timbre.Separate || frozen.Timbre.Convert != conversion || len(frozen.Bindings) != 3+map[bool]int{false: 0, true: 1}[conversion] {
			t.Fatalf("frozen=%+v err=%v", frozen, err)
		}
	}
}

func TestCenterCreateRejectsUnsupportedTimbreProtocols(t *testing.T) {
	for _, scene := range []string{"timbre.separate", "timbre.convert"} {
		valid, cross := integration.DemucsCLIProtocol, integration.SeedVCCLIProtocol
		if scene == "timbre.convert" {
			valid, cross = cross, valid
		}
		for _, protocol := range []string{"", "unknown/v1", "frozen/v1", strings.ToUpper(valid), " " + valid, valid + " ", "\t" + valid + "\n", cross, domain.CenterWhisperBatchProtocol, domain.CenterLlamaProtocol} {
			t.Run(scene+"/"+protocol, func(t *testing.T) {
				s, policy, caps := centerCreateFixture(t)
				s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
					return domain.CenterTimbreConfig{Separate: true, Convert: scene == "timbre.convert"}, nil
				}
				for _, pair := range []struct{ scene, component, protocol string }{
					{"timbre.separate", "demucs-runner", integration.DemucsCLIProtocol},
					{"timbre.convert", "seedvc-runner", integration.SeedVCCLIProtocol},
				} {
					if pair.scene == scene {
						pair.protocol = protocol
					}
					caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{Scene: pair.scene, State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: pair.scene, Revision: 7, SHA256: strings.Repeat("ab", 32)}, Component: &integration.ExecutionComponentRef{ID: pair.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: pair.protocol}})
				}
				public, err := s.highlightManager().LoadPublic()
				if err != nil {
					t.Fatal(err)
				}
				wantCode := "center_protocol_unsupported"
				for _, capability := range caps.Capabilities {
					if capability.Scene == scene && capability.Component.Validate(scene) != nil {
						wantCode = "center_component_missing"
					}
				}
				if _, code := freezeCenterHighlight(public, policy, 60, caps, domain.CenterTimbreConfig{Separate: true, Convert: scene == "timbre.convert"}); code != wantCode {
					t.Errorf("freeze protocol %q: code=%q want=%q", protocol, code, wantCode)
				}
				s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
				w := centerCreateRequest(s, policy.PolicyRef, "")
				assertCenterNoWrites(t, s)
				if w.Code != 503 {
					t.Fatalf("protocol %q: %d %s", protocol, w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestCenterCreateTimbreAuthorizationFailsClosed(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)
	s.centerTimbreReader = nil
	if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code < 400 {
		t.Fatal("missing authorization admitted")
	}
	assertCenterNoWrites(t, s)
	cfg := config.DefaultCoreProfile().Dedup
	cfg.AudioTimbre.Enabled = false
	cfg.VoiceConversion.Enabled = true
	if centerTimbreSelection(cfg) != (domain.CenterTimbreConfig{}) {
		t.Fatal("disabled AI required bindings")
	}
	cfg.AudioTimbre.Enabled = true
	if centerTimbreSelection(cfg) != (domain.CenterTimbreConfig{Separate: true, Convert: true}) {
		t.Fatal("conversion did not require separation")
	}
}

func TestCenterCreateInvalidDurationAndStrictJSON(t *testing.T) {
	for _, extra := range []string{`,"export_duration_sec":null`, `,"export_duration_sec":0`, `,"export_duration_sec":37.0`, `,"export_duration_sec":"37"`, `,"export_duration_sec":121`, `,"export_duration_sec":901`, `,"export_duration_sec":-1`, `,"export_duration_sec":true`, `,"target":1`, `,"unknown":1`, `,"name":null`} {
		t.Run(extra, func(t *testing.T) {
			s, p, _ := centerCreateFixture(t)
			w := centerCreateRequest(s, p.PolicyRef, extra)
			if w.Code != 422 && w.Code != 400 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if strings.Contains(extra, "export_duration_sec") && w.Code != 422 {
				t.Fatalf("duration status %d", w.Code)
			}
			assertCenterNoWrites(t, s)
		})
	}
}

func TestCenterCreatePolicyConflictAndLocalFallback(t *testing.T) {
	s, p, _ := centerCreateFixture(t)
	old := p.PolicyRef
	old.Version++
	w := centerCreateRequest(s, old, `,"export_duration_sec":37`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "policy_ref") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	assertCenterNoWrites(t, s)
	s.highlightExportPolicyResolver = nil
	w = centerCreateRequest(s, p.PolicyRef, "")
	if w.Code != 201 {
		t.Fatalf("local policy rejected: %d %s", w.Code, w.Body.String())
	}
}

func TestCenterCreateCapabilityGates(t *testing.T) {
	for _, kind := range []string{"missing", "component", "protocol", "binding", "failed", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			s, p, caps := centerCreateFixture(t)
			switch kind {
			case "missing":
				caps.Capabilities = caps.Capabilities[:1]
			case "component":
				caps.Capabilities[0].Component.ID = "whisper-stream"
			case "protocol":
				caps.Capabilities[0].Component.Protocol = "wrong/v1"
			case "binding":
				caps.Capabilities[0].Binding.Scene = "highlight.score"
			case "failed":
				caps.Capabilities[0].State = integration.CapabilityFailed
			case "duplicate":
				caps.Capabilities = append(caps.Capabilities, caps.Capabilities[0])
			}
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
			w := centerCreateRequest(s, p.PolicyRef, "")
			if w.Code != 503 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			assertCenterNoWrites(t, s)
		})
	}
}

func TestCenterCreateMalformedAndUnrelatedRequests(t *testing.T) {
	for _, body := range []string{
		`{"task_mode":"highlight","model_execution":"center","src_dir":"episodes","target":1} {}`,
		`{"task_mode":"highlight","model_execution":"center","model_execution":"cloud","src_dir":"episodes","target":1}`,
		`{"task_mode":"highlight","model_execution":"unknown","src_dir":"episodes","target":1}`,
		`{"model_execution":"center","src_dir":"episodes","target":1}`,
		`{"src_dir":"episodes","export_policy_ref":null}`,
		`{"src_dir":"episodes","export_duration_sec":37}`,
	} {
		s, _, _ := centerCreateFixture(t)
		w := centerAPIRequest(s.routes(), "POST", "/api/tasks", body)
		if w.Code < 400 {
			t.Fatalf("accepted %s: %d", body, w.Code)
		}
		assertCenterNoWrites(t, s)
	}
}

func TestCenterFreezeStreamMediaAndLegacy(t *testing.T) {
	s, p, caps := centerCreateFixture(t)
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	public.Media.SceneThreshold = 0.42
	frozen, code := freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{})
	if code != "" || frozen.VADEnabled || len(frozen.Bindings) != 2 {
		t.Fatalf("%s %+v", code, frozen)
	}
	if frozen.Media.SceneThreshold != 0.42 || frozen.Media.SubtitleEnabled != public.Media.SubtitleEnabled {
		t.Fatalf("冻结媒体设置与公开档不一致: %+v", frozen.Media)
	}
	if frozen.VisionEnabled {
		t.Fatal("视觉开关必须恒为代码常量 false")
	}
	caps.Capabilities[0].State = integration.CapabilityBusy
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "" {
		t.Fatal(code)
	}
	public.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
	public.HighlightAnalysisCfg = config.DefaultHighlightStreamAnalysis(config.DefaultHighlightCore().HighlightAnalysisCfg)
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "center_component_missing" {
		t.Fatal(code)
	}
	caps.Capabilities[0].Component.ID = "whisper-stream"
	caps.Capabilities[0].Component.Protocol = domain.CenterWhisperStreamProtocol
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "" {
		t.Fatal(code)
	}
	public.AnalysisChain = "legacy_contact_sheet_v1"
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "center_protocol_unsupported" {
		t.Fatal(code)
	}
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.PromptVersion = ""
	if _, code = freezeCenterHighlight(public, p, 37, caps, domain.CenterTimbreConfig{}); code != "center_protocol_unsupported" {
		t.Fatal(code)
	}
}

func TestCenterCreatePolicyUnavailableAndPassiveReads(t *testing.T) {
	s, p, _ := centerCreateFixture(t)
	s.highlightExportPolicyResolver = func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
		return highlightapi.ExportPolicyResolveResponse{}, errors.New("missing")
	}
	if w := centerCreateRequest(s, p.PolicyRef, ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	assertCenterNoWrites(t, s)
	s, p, _ = centerCreateFixture(t)
	f := &centerAPIFake{}
	s.modelCenterClient = f
	s.centerCapabilitiesReader = nil
	if w := centerCreateRequest(s, p.PolicyRef, ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if f.open.Load() != 0 || f.inspect.Load() != 0 || f.snapshots.Load() != 0 {
		t.Fatal("creation started or probed center")
	}
	assertCenterNoWrites(t, s)
}

func TestCenterFreezeVADProjection(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, projection := range []string{"unknown", "false", "true"} {
			t.Run(projection+map[bool]string{false: "/batch", true: "/stream"}[stream], func(t *testing.T) {
				s, policy, caps := centerCreateFixture(t)
				public, err := s.highlightManager().LoadPublic()
				if err != nil {
					t.Fatal(err)
				}
				transcribe := &caps.Capabilities[0]
				transcribe.Binding.Revision = 17
				transcribe.Binding.SHA256 = strings.Repeat("ef", 32)
				transcribe.VADEnabled = nil
				if projection != "unknown" {
					enabled := projection == "true"
					transcribe.VADEnabled = &enabled
				}
				if stream {
					public.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
					public.HighlightAnalysisCfg = config.DefaultHighlightStreamAnalysis(config.DefaultHighlightCore().HighlightAnalysisCfg)
					transcribe.Component.ID = "whisper-stream"
					transcribe.Component.Protocol = domain.CenterWhisperStreamProtocol
				}
				wantCode := ""
				if projection == "unknown" {
					wantCode = "center_protocol_unsupported"
				} else if projection == "true" && !stream {
					wantCode = "center_whisper_vad_unsupported"
				}
				frozen, code := freezeCenterHighlight(public, policy, 37, caps, domain.CenterTimbreConfig{})
				if code != wantCode {
					t.Fatalf("code=%q want=%q", code, wantCode)
				}
				if code != "" {
					return
				}
				if frozen.Schema != 2 || frozen.VADEnabled != (projection == "true") || frozen.Bindings[0].Binding != *transcribe.Binding {
					t.Fatalf("projection or binding changed: %+v", frozen)
				}
				raw, err := json.Marshal(frozen)
				if err != nil {
					t.Fatal(err)
				}
				// 本机模型路径与密钥字段已从快照类型删除:冻结字节不得再出现任何
				// 本机执行位置或直连地址。组件 ID(whisper-batch/whisper-stream)是
				// 中心合法身份,不在禁词内。
				for _, forbidden := range []string{"whisper_cli_path", "whisper_model_path", "vad_model_path", `W:\private`, "api_key", "http://", "https://", "base_url"} {
					if strings.Contains(string(raw), forbidden) {
						t.Fatalf("frozen snapshot contains %s: %s", forbidden, raw)
					}
				}
				var restored config.FrozenCenterExecution
				if json.Unmarshal(raw, &restored) != nil || restored.Validate() != nil || restored.Bindings[0].Binding != *transcribe.Binding || restored.VADEnabled != frozen.VADEnabled {
					t.Fatal("snapshot round trip lost frozen VAD or binding")
				}
				*transcribe.VADEnabled = !*transcribe.VADEnabled
				if frozen.VADEnabled != (projection == "true") {
					t.Fatal("capability mutation changed frozen VAD")
				}
				*transcribe.VADEnabled = !*transcribe.VADEnabled
			})
		}
	}
}

func TestCenterFreezeBatchVADVersion(t *testing.T) {
	for _, version := range []string{"4979e04-batch-v1", "4979e04-batch-v2", "4979e04-batch-v3", "4979e04-batch-v3-vulkan", "4979e04-batch-v4-vulkan", "unknown", "4979e04-batch-v2-extra"} {
		for _, projection := range []string{"nil", "false", "true"} {
			s, policy, caps := centerCreateFixture(t)
			public, err := s.highlightManager().LoadPublic()
			if err != nil {
				t.Fatal(err)
			}
			caps.Capabilities[0].Component.Version = version
			caps.Capabilities[0].VADEnabled = nil
			if projection != "nil" {
				enabled := projection == "true"
				caps.Capabilities[0].VADEnabled = &enabled
			}
			want := ""
			if projection == "nil" {
				want = "center_protocol_unsupported"
			} else if projection == "true" && !integration.WhisperVADSupported(integration.ExecutionComponentRef{ID: "whisper-batch", Version: version}) {
				want = "center_whisper_vad_unsupported"
			}
			frozen, code := freezeCenterHighlight(public, policy, 37, caps, domain.CenterTimbreConfig{})
			if code != want {
				t.Errorf("%s %s: %s want %s", version, projection, code, want)
			}
			if code == "" && (frozen.VADEnabled != (projection == "true") || frozen.Bindings[0].Component.Version != version) {
				t.Fatal("selection/version lost")
			}
		}
	}
}

func TestCenterCreateVADRejectsBeforeWrites(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		s, policy, caps := centerCreateFixture(t)
		enabled := true
		caps.Capabilities[0].VADEnabled = &enabled
		want := "center_whisper_vad_unsupported"
		if unknown {
			caps.Capabilities[0].VADEnabled = nil
			want = "center_protocol_unsupported"
		}
		s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
		w := centerCreateRequest(s, policy.PolicyRef, "")
		if w.Code != 503 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		assertCenterNoWrites(t, s)
	}
}

func TestHighlightExportPolicyPreview(t *testing.T) {
	s, _, _ := centerCreateFixture(t)
	for _, c := range []struct {
		method, path string
		status       int
	}{{"GET", "/api/highlight-export-policy", 200}, {"HEAD", "/api/highlight-export-policy", 405}, {"POST", "/api/highlight-export-policy", 405}, {"GET", "/api/highlight-export-policy?x=1", 400}, {"GET", "/api/highlight-export-policy?", 400}} {
		w := centerAPIRequest(s.routes(), c.method, c.path, "")
		if w.Code != c.status {
			t.Fatalf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	assertCenterNoWrites(t, s)
	s.setMode(modeAI)
	if w := centerAPIRequest(s.routes(), "GET", "/api/highlight-export-policy", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestHighlightExportPolicyPreviewUsesLocalPolicy(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	s.guard = nil
	w := centerAPIRequest(s.routes(), "GET", "/api/highlight-export-policy", "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var got highlightapi.ExportPolicyResolveResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Policy != domain.DraftExportPolicy() || got.PolicyRef.Kind != "highlight_export" || got.PolicyRef.Version != 1 || got.Validate() != nil {
		t.Fatalf("unexpected local policy: %+v", got)
	}
	assertCenterNoWrites(t, s)
}

func TestHighlightExportPolicyPreviewUsesServerBaseThenLocalOverride(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	s.highlightServerReader = func(context.Context, json.RawMessage) (*config.CoreProfile, error) {
		core := config.DefaultCoreProfile()
		core.Highlight.Export = &config.HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 20, Default: 20}}
		return core, nil
	}
	get := func() highlightapi.ExportPolicyResolveResponse {
		t.Helper()
		w := centerAPIRequest(s.routes(), "GET", "/api/highlight-export-policy", "")
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var got highlightapi.ExportPolicyResolveResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	serverPolicy := get()
	if got := serverPolicy.Policy.ExportDurationSeconds; got.Min != 3 || got.Max != 20 || got.Default != 20 {
		t.Fatalf("服务器导出时长未进入创建策略: %+v", got)
	}

	put := httptest.NewRecorder()
	s.routes().ServeHTTP(put, httptest.NewRequest("PUT", "/api/config", strings.NewReader(
		`{"highlight":{"export":{"export_duration_seconds":{"min":4,"max":15,"default":15}}}}`)))
	if put.Code != 200 {
		t.Fatalf("写入本地时长覆盖失败: %d %s", put.Code, put.Body.String())
	}
	localPolicy := get()
	if got := localPolicy.Policy.ExportDurationSeconds; got.Min != 4 || got.Max != 15 || got.Default != 15 {
		t.Fatalf("本地覆盖未胜过服务器导出时长: %+v", got)
	}
	if localPolicy.PolicyRef == serverPolicy.PolicyRef {
		t.Fatal("服务器与本地策略引用不应相同")
	}
}

// 中心创建链的调参 base 必须来自服务器 resolve 下发,既不是代码默认档也不是本地档案。
// 守护 highlight_center_create.go:316 对 highlightAnalysisBase 的依赖:该调用一旦被换回
// LoadPublic().AnalysisConfig 或默认档,下面的区分值立即失配。离线/未配置端点时回落代码默认。
func TestCenterCreateAnalysisBaseComesFromServerResolve(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream bool
		online bool
	}{
		{"stream chain takes resolve verbatim", true, true},
		{"batch chain keeps shared tuning", false, true},
		{"offline falls back to code defaults", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newGatedServer(t, map[string]any{"ok": true})
			public := engineHighlightConfig()
			served := highlightapi.DefaultPublicConfig()
			component, protocol := "whisper-batch", domain.CenterWhisperBatchProtocol
			if tc.stream {
				public.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
				served = highlightapi.DefaultStreamPublicConfig()
				component, protocol = "whisper-stream", domain.CenterWhisperStreamProtocol
				// 直裁开关只走流式 wire:批处理档的 audioTextPublicConfigWire 是历史
				// 字节契约,不携带该字段,旧配置 Ref() 哈希因此不变。
				served.Quality.ScoringSelectionDisabled = true
			}
			seedHighlightModel(t, s.highlightManager(), public)
			policy := domain.DraftExportPolicy()
			_, hash, _ := domain.CanonicalExportPolicy(policy)
			ref := domain.ExportPolicyRef{Kind: "highlight_export", Version: 1, SHA256: hash}
			s.highlightExportPolicyResolver = func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
				return highlightapi.ExportPolicyResolveResponse{Policy: policy, PolicyRef: ref}, nil
			}
			caps := integration.RuntimeCapabilities{Schema: 1}
			for _, v := range []struct{ scene, component, protocol string }{
				{"highlight.transcribe", component, protocol},
				{"highlight.score", "llama-runtime", domain.CenterLlamaProtocol},
			} {
				caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{Scene: v.scene, State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: v.scene, Revision: 1, SHA256: strings.Repeat("ab", 32)}, Component: &integration.ExecutionComponentRef{ID: v.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: v.protocol}})
			}
			vadEnabled := false
			caps.Capabilities[0].VADEnabled = &vadEnabled
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
			s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
				return domain.CenterTimbreConfig{}, nil
			}

			// 区分值:每一项都同时不同于流式默认档与批处理默认档。
			served.Quality.MinHighlightScore = 0.42
			served.Quality.MinCompletenessScore = 0.43
			served.Window.StatementPauseSec = 1.25
			served.Window.MaxLeadSec = 0.31
			served.Window.MaxTrailSec = 0.37
			served.Window.DuplicateOverlapRatio = 0.61
			served.Quality.MinHighlightsPerEpisode = 2
			served.Quality.MaxHighlightsPerEpisode = 7
			served.Quality.CandidateWorkers = 3
			calls := 0
			var seen highlightapi.ResolveRequest
			resolve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/highlight-config/resolve" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				calls++
				if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				writeJSON(w, http.StatusOK, highlightapi.ResolveResponse{
					ConfigRef: highlightapi.ConfigRef{Track: "traditional", Version: 9, SHA256: strings.Repeat("ef", 32), SecretRevision: "rev-9"},
					Config:    served,
				})
			}))
			t.Cleanup(resolve.Close)
			t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
			if tc.online {
				t.Setenv("FENGSHEN_HIGHLIGHT_API_URL", resolve.URL)
			} else {
				t.Setenv("FENGSHEN_HIGHLIGHT_API_URL", "")
			}

			if w := centerCreateRequest(s, ref, ""); w.Code != 201 {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			tasks, err := s.taskDB.ListTasks(0)
			if err != nil || len(tasks) != 1 {
				t.Fatalf("tasks=%v err=%v", tasks, err)
			}
			frozen, err := config.CenterHighlightExecutionFromTask(tasks[0].ParamsJSON)
			if err != nil || frozen == nil {
				t.Fatalf("frozen=%+v err=%v", frozen, err)
			}
			if !tc.online {
				if calls != 0 {
					t.Fatalf("offline chain still called resolve %d times", calls)
				}
				if !reflect.DeepEqual(frozen.Analysis, config.DefaultHighlightConfig().HighlightAnalysisCfg) {
					t.Fatalf("offline base is not the code default: %+v", frozen.Analysis)
				}
				return
			}
			if calls != 1 {
				t.Fatalf("resolve calls = %d, want 1", calls)
			}
			if seen.TaskID != "highlight-center-create" || seen.ConfigRef != nil {
				t.Fatalf("resolve request identity: %+v", seen)
			}
			var envelope struct {
				Action   string          `json:"action"`
				TaskInfo json.RawMessage `json:"task_info"`
			}
			if err := json.Unmarshal(seen.SignedEnvelope, &envelope); err != nil || envelope.Action != "verify-task" || len(envelope.TaskInfo) == 0 {
				t.Fatalf("resolve did not carry the device envelope: %s err=%v", seen.SignedEnvelope, err)
			}
			var info map[string]any
			if err := json.Unmarshal(envelope.TaskInfo, &info); err != nil || info["task_mode"] != "highlight" || info["model_execution"] != "center" {
				t.Fatalf("resolve task_info: %s err=%v", envelope.TaskInfo, err)
			}
			for _, field := range []struct {
				name string
				got  float64
				want float64
			}{
				{"min_highlight_score", frozen.Analysis.Quality.MinHighlightScore, 0.42},
				{"min_completeness_score", frozen.Analysis.Quality.MinCompletenessScore, 0.43},
				{"statement_pause_sec", frozen.Analysis.Window.StatementPauseSec, 1.25},
				{"max_lead_sec", frozen.Analysis.Window.MaxLeadSec, 0.31},
				{"max_trail_sec", frozen.Analysis.Window.MaxTrailSec, 0.37},
				{"duplicate_overlap_ratio", frozen.Analysis.Window.DuplicateOverlapRatio, 0.61},
			} {
				if field.got != field.want {
					t.Fatalf("%s = %v, want server-delivered %v", field.name, field.got, field.want)
				}
			}
			if frozen.Analysis.Quality.MinHighlightsPerEpisode != 2 || frozen.Analysis.Quality.MaxHighlightsPerEpisode != 7 || frozen.Analysis.Quality.CandidateWorkers != 3 || frozen.Analysis.Quality.ScoringSelectionDisabled {
				t.Fatalf("服务器调参或本地默认关闭语义丢失: %+v", frozen.Analysis)
			}
			if tc.stream {
				expected := mustAnalysis(t, served)
				expected.Quality.ScoringSelectionDisabled = false // 用户版未手动开启时,服务器 true 不再覆盖本地默认关闭。
				if !reflect.DeepEqual(frozen.Analysis, expected) {
					t.Fatalf("stream chain must take non-mode resolve fields verbatim: %+v", frozen.Analysis)
				}
			} else if frozen.Analysis.Window.CandidateMaxSec != 15 || frozen.Analysis.Stream.StreamWindowSec != 30 {
				t.Fatalf("batch chain did not fill stream metrics: %+v", frozen.Analysis)
			}
		})
	}
}

func mustAnalysis(t *testing.T, public highlightapi.PublicConfig) config.HighlightAnalysisCfg {
	t.Helper()
	return publicHighlightAnalysis(public)
}
