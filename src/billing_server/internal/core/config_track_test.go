package core

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestConfigTrackParsingStrict(t *testing.T) {
	track, err := configTrackFromTaskInfo(map[string]any{"ver": "3.0.0"})
	if err != nil || track != ConfigTrackV2 {
		t.Fatalf("只有缺省 config_track 才兼容 V2，ver 不得选轨: track=%q err=%v", track, err)
	}
	track, err = configTrackFromTaskInfo(map[string]any{"config_track": "v3", "ver": "2.12.16"})
	if err != nil || track != ConfigTrackV3 {
		t.Fatalf("显式 V3 应选 V3: track=%q err=%v", track, err)
	}
	for _, raw := range []any{"", "V3", "v4", 3.0, true, nil} {
		if _, err := configTrackFromTaskInfo(map[string]any{"config_track": raw}); err == nil {
			t.Fatalf("非法显式 track 应拒绝: %#v", raw)
		}
	}

	cases := []struct {
		path string
		want ConfigTrack
		bad  bool
	}{
		{path: "/admin/params", want: ConfigTrackV2},
		{path: "/admin/params?track=v2", want: ConfigTrackV2},
		{path: "/admin/params?track=v3", want: ConfigTrackV3},
		{path: "/admin/params?track=", bad: true},
		{path: "/admin/params?track", bad: true},
		{path: "/admin/params?track=V3", bad: true},
		{path: "/admin/params?track=v2&track=v3", bad: true},
		{path: "/admin/params?track=%GG", bad: true},
	}
	for _, tc := range cases {
		got, err := configTrackFromAdminRequest(Request{Path: tc.path, Body: []byte(`{"track":"v3"}`)})
		if tc.bad {
			if err == nil {
				t.Errorf("%s 应拒绝", tc.path)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got=%q err=%v want=%q", tc.path, got, err, tc.want)
		}
	}
}

func TestV3MiniMaxDefaultAllowsOnlyVideoArtifacts(t *testing.T) {
	var payload struct {
		ContractVersion int `json:"contract_version"`
		Server          struct {
			AllowedArtifactKinds []string `json:"allowed_artifact_kinds"`
			DeepSeek             struct {
				URL   string `json:"url"`
				Model string `json:"model"`
			} `json:"deepseek"`
			MiniMax struct {
				URL   string `json:"url"`
				Model string `json:"model"`
			} `json:"minimax"`
			Templates []json.RawMessage `json:"templates"`
		} `json:"server"`
	}
	if err := json.Unmarshal(paramsDefaultsV3JSON, &payload); err != nil {
		t.Fatal(err)
	}
	// The current MiniMax-H3 adapter Descriptor exposes ArtifactVideo only.
	// slice_plan remains a generic/fake capability, not a MiniMax default.
	if !reflect.DeepEqual(payload.Server.AllowedArtifactKinds, []string{"video"}) {
		t.Fatalf("MiniMax 默认产物能力应仅为 video: %v", payload.Server.AllowedArtifactKinds)
	}
	if got, want := payload.ContractVersion, 2; got != want || V3ContractVersion != want {
		t.Fatalf("V3 默认契约版本错误: got=%d want=%d", got, want)
	}
	if len(payload.Server.Templates) != 0 {
		t.Fatal("默认用户配置不得伪造模板")
	}
	if err := json.Unmarshal(paramsDefaultsV3SystemJSON, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Server.DeepSeek.URL != "" || payload.Server.MiniMax.URL != "" {
		t.Fatal("默认系统配置不得伪造生产 URL")
	}
	if payload.Server.DeepSeek.Model != "deepseek-v4.1-flash" || payload.Server.MiniMax.Model != "MiniMax-H3" {
		t.Fatalf("默认固定模型错误: %+v", payload.Server)
	}
}

func TestV3SchemaDefaultsAndSameTrackCompletion(t *testing.T) {
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := json.Unmarshal(completed, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(paramsDefaultsV3JSON, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("空 V3 配置应只补 V3 默认值:\n got=%s\nwant=%s", completed, paramsDefaultsV3JSON)
	}
	for _, legacy := range []string{"master", "clip", "dedup", "overlay", "encoding", "spec", "concurrency"} {
		if _, present := got[legacy]; present {
			t.Fatalf("V3 不得注入 V2 七域字段 %s", legacy)
		}
	}

	previous := got
	previous["client"].(map[string]any)["ui"].(map[string]any)["auto_download"] = false
	previous["server"].(map[string]any)["max_jobs_per_principal"] = float64(9)
	prevRaw, _ := json.Marshal(previous)
	completed, err = completeParamsPayloadForTrack(ConfigTrackV3,
		json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"同轨覆盖"}}}`), prevRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(completed, &got); err != nil {
		t.Fatal(err)
	}
	ui := got["client"].(map[string]any)["ui"].(map[string]any)
	if ui["prompt_placeholder"] != "同轨覆盖" || ui["auto_download"] != false {
		t.Fatalf("局部补全应保留同轨 previous 值: %v", ui)
	}
	if got["server"].(map[string]any)["max_jobs_per_principal"] != float64(9) {
		t.Fatalf("同轨 server previous 值丢失: %v", got["server"])
	}

	row := &ParamsRow{Version: 1, Payload: completed}
	client, err := V3ClientParams(row)
	if err != nil {
		t.Fatal(err)
	}
	clientRaw, _ := json.Marshal(client)
	if strings.Contains(string(clientRaw), `"server"`) || strings.Contains(string(clientRaw), "minimax-h3") {
		t.Fatalf("client 投影不得包含 server 策略: %s", clientRaw)
	}
	runtimePayload, err := overlayV3SystemConfig(completed, paramsDefaultsV3SystemJSON)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := V3ServerPolicyForRow(&ParamsRow{Version: 1, Payload: runtimePayload})
	if err != nil {
		t.Fatal(err)
	}
	policyRaw, _ := json.Marshal(policy)
	if strings.Contains(string(policyRaw), "同轨覆盖") || strings.Contains(string(policyRaw), `"client"`) {
		t.Fatalf("server 投影不得包含 client 配置: %s", policyRaw)
	}
}

func TestV3ClientParamsProjectsGenerationConfigWithoutServerSecrets(t *testing.T) {
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{
		"client":{"ui":{"prompt_placeholder":"模板提示"}},
		"server":{
			"deepseek":{"url":"https://deepseek.example/v1/chat/completions","model":"deepseek-v4.1-flash"},
			"minimax":{"url":"https://minimax.example/v2","model":"MiniMax-H3"},
			"templates":[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]
		}
	}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := V3ClientParams(&ParamsRow{Version: 1, Payload: completed})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(client)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	if len(root) != 9 || root["contract_version"] == nil || root["client"] == nil || root["templates"] == nil || root["resolutions"] == nil ||
		root["resolution_credits"] == nil || root["duration_seconds"] == nil || root["allowed_ratios"] == nil ||
		root["allowed_output_resolutions"] == nil || root["default_output_resolution"] == nil {
		t.Fatalf("client 投影根字段不完整或泄露了额外字段: %s", raw)
	}
	var resolutions []string
	if err := json.Unmarshal(root["resolutions"], &resolutions); err != nil || !reflect.DeepEqual(resolutions, []string{"480p", "768P", "1080p", "2K"}) {
		t.Fatalf("分辨率投影错误: %s %v", root["resolutions"], err)
	}
	var credits map[string]int64
	if err := json.Unmarshal(root["resolution_credits"], &credits); err != nil || !reflect.DeepEqual(credits, map[string]int64{"480p": 1, "768P": 1, "1080p": 2, "2K": 2}) {
		t.Fatalf("credit 投影错误: %s %v", root["resolution_credits"], err)
	}
	var duration map[string]int
	if err := json.Unmarshal(root["duration_seconds"], &duration); err != nil || duration["min"] != 4 || duration["max"] != 30 || duration["default"] != 8 {
		t.Fatalf("时长投影错误: %s %v", root["duration_seconds"], err)
	}
	var outputs []string
	if err := json.Unmarshal(root["allowed_output_resolutions"], &outputs); err != nil || !reflect.DeepEqual(outputs, []string{"original", "720P", "1080P", "2K", "4K"}) {
		t.Fatalf("成品分辨率投影错误: %s %v", root["allowed_output_resolutions"], err)
	}
	var templates []string
	if err := json.Unmarshal(root["templates"], &templates); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(templates, []string{"portrait-1"}) || strings.Contains(string(root["templates"]), "原始运镜") {
		t.Fatalf("模板投影应仅包含索引 ID: %s", root["templates"])
	}
	for _, leaked := range []string{"deepseek", "minimax", "secret_arn", "secret_version", "api_key", "https://"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("client 投影泄露 %s: %s", leaked, raw)
		}
	}
}

func TestV3ServerPolicyUnitsAndIndependentQuotaSources(t *testing.T) {
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(completed, &payload); err != nil {
		t.Fatal(err)
	}
	server := payload["server"].(map[string]any)
	server["max_jobs_per_principal"] = float64(99)
	server["quota_units"] = float64(3)
	server["max_active_quota_units"] = float64(17)
	server["artifact_retention_days"] = float64(2)
	server["poll_interval_seconds"] = float64(3)
	server["poll_timeout_seconds"] = float64(30)
	server["poll_lease_ms"] = float64(7000)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	runtimePayload, err := overlayV3SystemConfig(raw, paramsDefaultsV3SystemJSON)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := V3ServerPolicyForRow(&ParamsRow{Version: 1, Payload: runtimePayload})
	if err != nil {
		t.Fatal(err)
	}
	if policy.MaxJobsPerPrincipal != 99 || !reflect.DeepEqual(policy.AllowedArtifactKinds, []string{"video"}) {
		t.Fatalf("任务数与产物类型必须读取独立配置字段: %+v", policy)
	}
	if policy.QuotaUnits != 3 || policy.MaxActiveQuotaUnits != 17 {
		t.Fatalf("quota 必须读取独立配置字段，不得从 max_jobs_per_principal 猜测: %+v", policy)
	}
	if policy.ArtifactRetentionSeconds != 2*86400 {
		t.Fatalf("保留天数应显式换算为秒: %+v", policy)
	}
	if policy.PollInitialMS != 3000 || policy.PollMaxMS != 3000 || policy.MaxPolls != 10 || policy.PollLeaseMS != 7000 {
		t.Fatalf("固定轮询的秒/毫秒/次数换算错误: %+v", policy)
	}
}

func TestV3GenerationPolicySeparatesResolutionCreditsFromQuotaAndValidatesSelection(t *testing.T) {
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(completed, &payload); err != nil {
		t.Fatal(err)
	}
	server := payload["server"].(map[string]any)
	server["allowed_resolutions"] = []any{"768P", "2K"}
	server["resolution_credits"] = map[string]any{"768P": float64(2), "2K": float64(4)}
	server["quota_units"] = float64(1)
	server["max_active_quota_units"] = float64(1)
	server["duration_seconds"] = map[string]any{"min": float64(6), "max": float64(10), "default": float64(8)}
	server["allowed_ratios"] = []any{"9:16"}
	raw, _ := json.Marshal(payload)
	runtimePayload, err := overlayV3SystemConfig(raw, paramsDefaultsV3SystemJSON)
	if err != nil {
		t.Fatal(err)
	}
	row := &ParamsRow{Version: 1, Payload: runtimePayload}
	policy, err := V3ServerPolicyForGeneration(row, "2K", 10, "9:16")
	if err != nil {
		t.Fatal(err)
	}
	if policy.QuotaUnits != 1 || policy.MaxActiveQuotaUnits != 1 {
		t.Fatalf("分辨率价格不得改写独立并发 quota: %+v", policy)
	}
	for _, selection := range []struct {
		resolution string
		duration   int
		ratio      string
	}{{"768P", 5, "9:16"}, {"768P", 8, "16:9"}, {"1K", 8, "9:16"}} {
		if _, err := V3ServerPolicyForGeneration(row, selection.resolution, selection.duration, selection.ratio); err == nil {
			t.Fatalf("配置外生成选择应拒绝: %+v", selection)
		}
	}
}

func TestV3LegacySnapshotReceivesOnlyNewGenerationDefaults(t *testing.T) {
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(completed, &payload); err != nil {
		t.Fatal(err)
	}
	server := payload["server"].(map[string]any)
	for _, key := range v3GenerationConfigKeys {
		delete(server, key)
	}
	legacy, _ := json.Marshal(payload)
	client, err := V3ClientParams(&ParamsRow{Version: 1, Payload: legacy})
	if err != nil {
		t.Fatal(err)
	}
	if client["default_output_resolution"] != "original" || !reflect.DeepEqual(client["resolution_credits"], map[string]int64{"480p": 1, "768P": 1, "1080p": 1, "2K": 1}) {
		t.Fatalf("旧快照应按原 quota_units 补全分辨率价格: %+v", client)
	}
	runtimePayload, err := overlayV3SystemConfig(legacy, paramsDefaultsV3SystemJSON)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := V3ServerPolicyForGeneration(&ParamsRow{Version: 1, Payload: runtimePayload}, "2K", 8, "16:9")
	if err != nil || policy.QuotaUnits != 1 {
		t.Fatalf("旧快照执行授权未保留原分辨率价格: policy=%+v err=%v", policy, err)
	}
}

func TestV3LegacySingleResolutionQuotaRemainsValid(t *testing.T) {
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(completed, &payload); err != nil {
		t.Fatal(err)
	}
	server := payload["server"].(map[string]any)
	for _, key := range v3GenerationConfigKeys {
		delete(server, key)
	}
	server["allowed_resolutions"] = []any{"2K"}
	server["quota_units"] = float64(1)
	server["max_active_quota_units"] = float64(1)
	legacy, _ := json.Marshal(payload)
	client, err := V3ClientParams(&ParamsRow{Version: 1, Payload: legacy})
	if err != nil || !reflect.DeepEqual(client["resolution_credits"], map[string]int64{"2K": 1}) {
		t.Fatalf("旧 2K 单分辨率快照迁移失败: client=%+v err=%v", client, err)
	}
	runtimePayload, err := overlayV3SystemConfig(legacy, paramsDefaultsV3SystemJSON)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := V3ServerPolicyForGeneration(&ParamsRow{Version: 1, Payload: runtimePayload}, "2K", 8, "16:9")
	if err != nil || policy.QuotaUnits != 1 || policy.MaxActiveQuotaUnits != 1 {
		t.Fatalf("旧合法配额边界在迁移后失效: policy=%+v err=%v", policy, err)
	}
}

func TestGenerationAuthWireGolden(t *testing.T) {
	runtimePayload, err := overlayV3SystemConfig(paramsDefaultsV3JSON, paramsDefaultsV3SystemJSON)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := V3ServerPolicyForRow(&ParamsRow{Version: 7, Payload: runtimePayload})
	if err != nil {
		t.Fatal(err)
	}
	ref := ConfigRef{Track: ConfigTrackV3, ParamVersion: 7, ContractVersion: V3ContractVersion}
	execution := &V3ExecutionSnapshot{
		Template: V3TextTemplate{
			ID: "template-1", Version: 3, Name: "正脸模板",
			VisualRequirement: "原始画面", CameraRequirement: "原始运镜", DialogueText: "原始台词",
		},
		DeepSeek: V3ProviderExecution{
			URL: "https://deepseek.example/v1/chat/completions", Model: "deepseek-v4.1-flash",
			SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek",
		},
		MiniMax: V3ProviderExecution{
			URL: "https://minimax.example/v2", Model: "MiniMax-H3",
			SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax",
		},
	}
	response := GenerationAuthResponse{
		OK: true, Principal: "principal", ConfigRef: &ref, ServerPolicy: &policy, Execution: execution, ExpiresAt: 1767229200,
	}
	actualJSON, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	expectedJSON, err := os.ReadFile("testdata/generation_auth_success.json")
	if err != nil {
		t.Fatal(err)
	}
	var actual, expected any
	if err := json.Unmarshal(actualJSON, &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("generation_auth wire 与共享金色响应不一致:\nactual=%s\nexpected=%s", actualJSON, expectedJSON)
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal(actualJSON, &root); err != nil {
		t.Fatal(err)
	}
	if string(root["ok"]) != "true" {
		t.Fatalf("成功响应必须显式携带 ok=true: %s", actualJSON)
	}
	var expiresAt int64
	if err := json.Unmarshal(root["expires_at"], &expiresAt); err != nil || expiresAt != 1767229200 {
		t.Fatalf("expires_at 必须是 Unix 秒整数: raw=%s value=%d err=%v", root["expires_at"], expiresAt, err)
	}
	var policyFields map[string]json.RawMessage
	if err := json.Unmarshal(root["server_policy_snapshot"], &policyFields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		"provider", "allowed_artifact_kinds", "max_jobs_per_principal", "quota_units",
		"max_active_quota_units", "max_input_bytes", "max_output_duration_ms", "max_width",
		"max_height", "max_fps", "max_artifacts", "max_artifact_bytes", "max_refinement_attempts",
		"refine_lease_ms", "max_submit_attempts", "submit_lease_ms", "poll_initial_ms", "poll_max_ms", "poll_lease_ms", "max_polls",
		"artifact_retention_seconds",
	} {
		if _, present := policyFields[field]; !present {
			t.Errorf("server_policy_snapshot 缺少 %s", field)
		}
	}
	for _, legacy := range []string{"artifact_retention_days", "poll_interval_seconds", "poll_timeout_seconds", "max_materials", "max_source_duration_ms", "max_plan_segments"} {
		if _, present := policyFields[legacy]; present {
			t.Errorf("管理端字段 %s 不得混入 generation PolicySnapshot wire", legacy)
		}
	}
}

func TestV3ProviderAndTemplateSchema(t *testing.T) {
	validSystem := `{"server":{"deepseek":{"url":"https://deepseek.example/v1/chat/completions","model":"deepseek-v4.1-flash"},"minimax":{"url":"https://minimax.example/v2","model":"MiniMax-H3"}}}`
	systemPayload, err := completeV3SystemPayload(json.RawMessage(validSystem), nil)
	if err != nil {
		t.Fatalf("合法系统 Provider 配置应通过: %v", err)
	}
	var systemRoot map[string]any
	if err := json.Unmarshal(systemPayload, &systemRoot); err != nil {
		t.Fatal(err)
	}
	systemServer := systemRoot["server"].(map[string]any)
	if systemServer["deepseek"].(map[string]any)["model"] != "deepseek-v4.1-flash" ||
		systemServer["minimax"].(map[string]any)["model"] != "MiniMax-H3" {
		t.Fatalf("固定模型配置漂移: %v", systemServer)
	}

	validUser := `{"server":{"deepseek":{"url":"https://legacy.example/v1","model":"deepseek-v4.1-flash"},"templates":[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]}}`
	completed, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(validUser), nil)
	if err != nil {
		t.Fatalf("合法用户模板配置应通过: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(completed, &root); err != nil {
		t.Fatal(err)
	}
	server := root["server"].(map[string]any)
	if _, exists := server["deepseek"]; exists {
		t.Fatalf("用户配置不得再保存系统模型字段: %v", server)
	}

	template := `{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}`
	invalidTemplates := []string{
		`[1]`,
		`[{"version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]`,
		`[{"id":"portrait-1","name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]`,
		`[{"id":"portrait-1","version":2,"visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]`,
		`[{"id":"portrait-1","version":2,"name":"正脸模板","camera_requirement":"原始运镜","dialogue_text":"台词"}]`,
		`[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","dialogue_text":"台词"}]`,
		`[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜"}]`,
		`[{"id":"portrait-1","version":0,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]`,
		`[{"id":"portrait-1","version":2,"name":" ","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词"}]`,
		`[` + template + `,` + template + `]`,
		`[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词","url":"https://unexpected.example"}]`,
		`[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"画面","camera_requirement":"原始运镜","dialogue_text":"台词","api_key":"canary"}]`,
	}
	for _, templates := range invalidTemplates {
		payload := `{"server":{"templates":` + templates + `}}`
		if _, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(payload), nil); err == nil {
			t.Errorf("非法模板应拒绝: %s", payload)
		}
	}
	for _, payload := range []string{
		`{"server":{"provider":"other"}}`,
		`{"server":{"deepseek":{"url":"http://deepseek.example"}}}`,
		`{"server":{"deepseek":{"url":"https://user:pass@deepseek.example"}}}`,
		`{"server":{"deepseek":{"url":"https://deepseek.example?key=canary"}}}`,
		`{"server":{"minimax":{"url":"https://minimax.example#fragment"}}}`,
		`{"server":{"deepseek":{"model":"other-model"}}}`,
		`{"server":{"minimax":{"model":"deepseek-v4.1-flash"}}}`,
		`{"server":{"deepseek":{"headers":{"authorization":"Bearer canary"}}}}`,
	} {
		if _, err := completeV3SystemPayload(json.RawMessage(payload), nil); err == nil {
			t.Errorf("非法 Provider 配置应拒绝: %s", payload)
		}
	}
}

func TestV3SchemaRejectsInvalidFieldsRangesAndSecrets(t *testing.T) {
	badPayloads := []string{
		`[]`,
		`{"contract_version":1}`,
		`{"contract_version":3}`,
		`{"contract_version":"2"}`,
		`{"client":{"ui":{"auto_download":"true"}}}`,
		`{"client":{"ui":{"prompt_placeholder":"` + strings.Repeat("x", 4097) + `"}}}`,
		`{"server":{"allowed_artifact_kinds":[]}}`,
		`{"server":{"allowed_artifact_kinds":["video","video"]}}`,
		`{"server":{"allowed_artifact_kinds":["slice_plan"]}}`,
		`{"server":{"allowed_artifact_kinds":["video","slice_plan"]}}`,
		`{"server":{"allowed_artifact_kinds":["image"]}}`,
		`{"server":{"max_jobs_per_principal":0}}`,
		`{"server":{"quota_units":3,"max_active_quota_units":2}}`,
		`{"server":{"resolution_credits":{"4K":1}}}`,
		`{"server":{"resolution_credits":{"480p":0}}}`,
		`{"server":{"resolution_credits":{"480p":1.5}}}`,
		`{"server":{"duration_seconds":{"min":3,"max":15,"default":8}}}`,
		`{"server":{"duration_seconds":{"min":4,"max":31,"default":8}}}`,
		`{"server":{"duration_seconds":{"min":4,"max":15,"default":16}}}`,
		`{"server":{"allowed_ratios":[]}}`,
		`{"server":{"allowed_ratios":["2:1"]}}`,
		`{"server":{"allowed_output_resolutions":["original","original"]}}`,
		`{"server":{"allowed_output_resolutions":["720P"],"default_output_resolution":"original"}}`,
		`{"server":{"max_input_bytes":1073741825}}`,
		`{"server":{"max_materials":10001}}`,
		`{"server":{"max_source_duration_ms":604800001}}`,
		`{"server":{"max_artifacts":1.5}}`,
		`{"server":{"max_artifacts":1001}}`,
		`{"server":{"artifact_retention_days":-1}}`,
		`{"server":{"artifact_retention_days":367}}`,
		`{"server":{"poll_interval_seconds":10,"poll_timeout_seconds":9}}`,
		`{"server":{"poll_interval_seconds":6,"poll_timeout_seconds":10}}`,
		`{"server":{"poll_interval_seconds":86401,"poll_timeout_seconds":86401}}`,
		`{"server":{"aspect_ratio":"16:9"}}`,
		`{"server":{"duration":10}}`,
		`{"server":{"headers":{"authorization":"Bearer secret"}}}`,
		`{"master":{}}`,
	}
	for _, payload := range badPayloads {
		if _, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(payload), nil); err == nil {
			t.Errorf("非法 V3 payload 应拒绝: %s", payload)
		}
	}
	for _, key := range []string{"key", "token", "upstream_secret", "password", "authorization", "api_key", "credential", "headers"} {
		raw := map[string]any{"client": map[string]any{"nested": map[string]any{key: "do-not-store"}}}
		if err := rejectSecretKeys(raw); err == nil {
			t.Errorf("嵌套秘密字段 %s 应拒绝", key)
		}
	}
}

func TestV2ParamPackGoldenVectorAndTrackAAD(t *testing.T) {
	const (
		card    = "AAAA-BBBB-CCCC-DDDD"
		nonce   = "nonce-golden"
		version = int64(7)
	)
	legacyAAD := "AAAA-BBBB-CCCC-DDDD|nonce-golden|7"
	if got := ParamAAD(card, nonce, version); got != legacyAAD {
		t.Fatalf("V2 legacy AAD 漂移: %q", got)
	}
	trackAAD, err := ParamAADForTrack(ConfigTrackV2, card, nonce, version)
	if err != nil || trackAAD != legacyAAD {
		t.Fatalf("V2 track AAD 必须逐字节保持 legacy: %q err=%v", trackAAD, err)
	}
	v3AAD, err := ParamAADForTrack(ConfigTrackV3, card, nonce, version)
	if err != nil || v3AAD != V3ParamAADPrefix+legacyAAD {
		t.Fatalf("V3 AAD 域分离错误: %q err=%v", v3AAD, err)
	}
	if _, err := ParamAADForTrack(ConfigTrack("v4"), card, nonce, version); err == nil {
		t.Fatal("非法轨道不得生成 AAD")
	}

	key := []byte("0123456789abcdef0123456789abcdef")
	pack := &ParamPack{
		V:   3,
		IV:  "AAECAwQFBgcICQoL",
		CT:  "VsfNTvsipt7duV2cBa6jY4N8Ib0NjET2",
		Tag: "8PFjnTIYlWz381CEE48z7A==",
	}
	var got map[string]any
	if err := UnpackParams(key, pack, legacyAAD, &got); err != nil {
		t.Fatalf("V2 黄金向量解包失败: %v", err)
	}
	if got["v2"] != true || got["target"] != float64(100) {
		t.Fatalf("V2 黄金向量明文错误: %v", got)
	}
	if err := UnpackParams(key, pack, v3AAD, &got); err == nil {
		t.Fatal("V2 密文不得用 V3 AAD 解包")
	}
	newPack, err := PackParams(key, map[string]any{"v2": true}, legacyAAD)
	if err != nil || newPack.V != 3 {
		t.Fatalf("ParamPack.V 必须保持 3: pack=%+v err=%v", newPack, err)
	}
}
