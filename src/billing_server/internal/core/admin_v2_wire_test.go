package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// V2 管理线协议收敛:track 选轨与 highlight-secret 子路由全部移除后,
// 旧管理端携带的 track 参数按未知键忽略,响应不得出现 config_track/contract_version,
// 已删子路由一律 BAD_REQUEST。
func TestAdminParamsV2WireContract(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// body.track 是未知字段,忽略后仍按 V2 首存。
	resp := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"track": "v3", "payload": json.RawMessage(`{}`), "base_version": 0,
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("首存: %+v", resp)
	}
	resp = adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil)
	if !resp.OK || resp.ParamVersion != 1 || !strings.Contains(resp.Message, `"master"`) {
		t.Fatalf("query track 应被忽略: %+v", resp)
	}
	resp = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("未知 query 键不得报错: %+v", resp)
	}

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"config_track", "contract_version"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("V2 响应不得出现 %s: %s", banned, raw)
		}
	}

	for _, tc := range []struct{ method, path string }{
		{"GET", "/admin/params/highlight-secret"},
		{"PUT", "/admin/params/highlight-secret"},
		{"POST", "/admin/params/highlight-secret/clear"},
		{"GET", "/admin/params/system"},
		{"GET", "/admin/params/templates"},
	} {
		resp = adminCall(t, s, tc.method, tc.path, admin, nil)
		if resp.OK || resp.Code != core.CodeBadRequest {
			t.Errorf("已删子路由应 BAD_REQUEST: %s %s resp=%+v", tc.method, tc.path, resp)
		}
	}
	resp = adminCall(t, s, "PUT", "/admin/params/provider-key", admin, map[string]any{"provider": "deepseek", "key": "sk-canary"})
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("已删 provider-key 路由应 BAD_REQUEST: %+v", resp)
	}
}
