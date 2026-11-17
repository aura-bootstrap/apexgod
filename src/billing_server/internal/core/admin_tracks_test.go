package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

func requireAdminTrack(t *testing.T, resp core.Resp, track core.ConfigTrack) {
	t.Helper()
	if resp.ConfigTrack != track {
		t.Fatalf("响应缺少正确 config_track: got=%q want=%q resp=%+v", resp.ConfigTrack, track, resp)
	}
	if resp.ContractVersion != 0 {
		t.Fatalf("V2 contract_version 必须省略为零值: got=%d resp=%+v", resp.ContractVersion, resp)
	}
}

func TestAdminParamsTrackContract(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// body.track 不得成为第二选轨来源；query 完全缺省仍按 V2 保存。
	resp := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"track": "v3", "payload": json.RawMessage(`{}`), "base_version": 0,
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("首存: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)
	resp = adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil)
	if !resp.OK || resp.ParamVersion != 1 || !strings.Contains(resp.Message, `"master"`) {
		t.Fatalf("V2 视图应呈现传统形状: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	resp = adminCall(t, s, "PUT", "/admin/params?track=v2", admin, map[string]any{
		"payload": json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`), "base_version": 0,
	})
	if resp.OK || resp.Code != core.CodeConflict {
		t.Fatalf("陈旧 base_version 应 CONFLICT: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)
	current := adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !current.OK || current.ParamVersion != 1 {
		t.Fatalf("CAS 冲突不得修改 current: %+v", current)
	}
	resp = adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"payload": json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`), "base_version": 1,
	})
	if !resp.OK || resp.ParamVersion != 2 {
		t.Fatalf("二版: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	history := adminCall(t, s, "GET", "/admin/params/history/1?track=v2", admin, nil)
	if !history.OK || history.ParamVersion != 1 || !strings.Contains(history.Message, `"master"`) {
		t.Fatalf("历史详情: %+v", history)
	}
	requireAdminTrack(t, history, core.ConfigTrackV2)
	list := adminCall(t, s, "GET", "/admin/params/history", admin, nil)
	if !list.OK {
		t.Fatalf("历史列表: %+v", list)
	}
	requireAdminTrack(t, list, core.ConfigTrackV2)

	lock1 := adminCall(t, s, "POST", "/admin/params/locks?track=v2", admin, map[string]any{
		"track": "v3", "version": 1, "max_client_version": "2.0.0",
	})
	if !lock1.OK || lock1.ParamVersion != 1 {
		t.Fatalf("建锁失败: %+v", lock1)
	}
	requireAdminTrack(t, lock1, core.ConfigTrackV2)
	resp = adminCall(t, s, "POST", "/admin/params/locks", admin, map[string]any{
		"version": 2, "max_client_version": "2.0.0",
	})
	if resp.OK || resp.Code != core.CodeConflict {
		t.Fatalf("重复阈值应 CONFLICT: %+v", resp)
	}
	lock2 := adminCall(t, s, "POST", "/admin/params/locks", admin, map[string]any{
		"version": 2, "max_client_version": "3.0.0",
	})
	if !lock2.OK || lock2.ParamVersion != 2 {
		t.Fatalf("第二把锁: %+v", lock2)
	}
	var entry1, entry2 core.ParamLockEntry
	if err := json.Unmarshal([]byte(lock1.Message), &entry1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lock2.Message), &entry2); err != nil {
		t.Fatal(err)
	}
	if entry1.ID != 1 || entry2.ID != 2 {
		t.Fatalf("锁 ID 应递增: %+v %+v", entry1, entry2)
	}

	resp = adminCall(t, s, "GET", "/admin/params/locks/not-a-number", admin, nil)
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("非法锁 ID 应拒绝: %+v", resp)
	}
	resp = adminCall(t, s, "POST", "/admin/params/locks/2/delete", admin, nil)
	if !resp.OK {
		t.Fatalf("解锁失败: %+v", resp)
	}
	if resp = adminCall(t, s, "GET", "/admin/params/locks/2", admin, nil); resp.OK {
		t.Fatalf("锁删除后不得存在: %+v", resp)
	}
	resp = adminCall(t, s, "GET", "/admin/params/locks/1?track=v2", admin, nil)
	if !resp.OK {
		t.Fatalf("解锁 2 不得删除锁 1: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	resp = adminCall(t, s, "POST", "/admin/params/rollback", admin, map[string]any{"version": 1})
	if !resp.OK || resp.ParamVersion != 3 {
		t.Fatalf("回滚应产生 v3: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)
	after := adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !after.OK || after.ParamVersion != 3 || strings.Contains(after.Message, `"target_duration_sec":1234`) {
		t.Fatalf("回滚后应恢复 v1 快照: %+v", after)
	}

	// generation/V3 下线:track=v3 与已删子路由一律 BAD_REQUEST。
	for _, path := range []string{
		"/admin/params?track=v3", "/admin/params?track=", "/admin/params?track=V3", "/admin/params?track=v4",
		"/admin/params?track=v2&track=v3", "/admin/params?track=%GG",
	} {
		resp = adminCall(t, s, "GET", path, admin, nil)
		if resp.OK || resp.Code != core.CodeBadRequest {
			t.Errorf("非法 track 应 BAD_REQUEST: %s resp=%+v", path, resp)
		}
	}
	for _, path := range []string{
		"/admin/params/system", "/admin/params/system?track=v3",
		"/admin/params/templates", "/admin/params/templates?track=v3",
	} {
		resp = adminCall(t, s, "GET", path, admin, nil)
		if resp.OK || resp.Code != core.CodeBadRequest {
			t.Errorf("已删 V3 子路由应 BAD_REQUEST: %s resp=%+v", path, resp)
		}
	}
	resp = adminCall(t, s, "PUT", "/admin/params/provider-key", admin, map[string]any{"provider": "deepseek", "key": "sk-canary"})
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("已删 provider-key 路由应 BAD_REQUEST: %+v", resp)
	}
}
