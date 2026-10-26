package core

import (
	"encoding/json"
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
	policy, err := V3ServerPolicyForRow(row)
	if err != nil {
		t.Fatal(err)
	}
	policyRaw, _ := json.Marshal(policy)
	if strings.Contains(string(policyRaw), "同轨覆盖") || strings.Contains(string(policyRaw), `"client"`) {
		t.Fatalf("server 投影不得包含 client 配置: %s", policyRaw)
	}
}

func TestV3SchemaRejectsInvalidFieldsRangesAndSecrets(t *testing.T) {
	badPayloads := []string{
		`[]`,
		`{"contract_version":2}`,
		`{"contract_version":"1"}`,
		`{"client":{"ui":{"auto_download":"true"}}}`,
		`{"client":{"ui":{"prompt_placeholder":"` + strings.Repeat("x", 4097) + `"}}}`,
		`{"server":{"provider":"other"}}`,
		`{"server":{"allowed_artifact_kinds":["video","video"]}}`,
		`{"server":{"allowed_artifact_kinds":["image"]}}`,
		`{"server":{"max_jobs_per_principal":0}}`,
		`{"server":{"max_artifacts":1.5}}`,
		`{"server":{"artifact_retention_days":-1}}`,
		`{"server":{"poll_interval_seconds":10,"poll_timeout_seconds":9}}`,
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
	for _, key := range []string{"token", "upstream_secret", "password", "authorization", "api_key", "credential", "headers"} {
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
