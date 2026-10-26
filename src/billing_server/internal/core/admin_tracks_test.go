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
	wantContract := 0
	if track == core.ConfigTrackV3 {
		wantContract = core.V3ContractVersion
	}
	if resp.ContractVersion != wantContract {
		t.Fatalf("contract_version 错误: got=%d want=%d resp=%+v", resp.ContractVersion, wantContract, resp)
	}
}

func TestAdminParamsDualTrackQueryOnlyContract(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// body.track=v3 不得成为第二选轨来源；query 完全缺省仍保存 V2。
	resp := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"track": "v3", "payload": json.RawMessage(`{}`), "base_version": 0,
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("缺省 V2 首存: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)
	resp = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if resp.OK || resp.Code != core.CodeNoParams || resp.ParamVersion != 0 {
		t.Fatalf("V3 未配置应为 NO_PARAMS/version=0: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)

	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"track": "v2", "base_version": 0,
		"payload": json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"admin-v3"}}}`),
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("V3 首存: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	v2Current := adminCall(t, s, "GET", "/admin/params", admin, nil)
	v3Current := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !v2Current.OK || !v3Current.OK || v2Current.ParamVersion != 1 || v3Current.ParamVersion != 1 ||
		v2Current.Message == v3Current.Message || strings.Contains(v3Current.Message, `"master"`) {
		t.Fatalf("双轨 current 应同号不同 payload: V2=%+v V3=%+v", v2Current, v3Current)
	}
	requireAdminTrack(t, v2Current, core.ConfigTrackV2)
	requireAdminTrack(t, v3Current, core.ConfigTrackV3)

	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 0,
	})
	if resp.OK || resp.Code != core.CodeConflict {
		t.Fatalf("V3 陈旧 base_version 应 CONFLICT: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	if again := adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil); again.Message != v2Current.Message || again.ParamVersion != 1 {
		t.Fatalf("V3 CAS 冲突不得修改 V2: %+v", again)
	}
	resp = adminCall(t, s, "PUT", "/admin/params?track=v2", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 1,
	})
	if !resp.OK || resp.ParamVersion != 2 {
		t.Fatalf("V2 二版: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	v2History := adminCall(t, s, "GET", "/admin/params/history/1?track=v2", admin, nil)
	v3History := adminCall(t, s, "GET", "/admin/params/history/1?track=v3", admin, nil)
	if !v2History.OK || !v3History.OK || v2History.Message == v3History.Message {
		t.Fatalf("同号历史必须按轨寻址: V2=%+v V3=%+v", v2History, v3History)
	}
	requireAdminTrack(t, v2History, core.ConfigTrackV2)
	requireAdminTrack(t, v3History, core.ConfigTrackV3)
	resp = adminCall(t, s, "GET", "/admin/params/history/2?track=v3", admin, nil)
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("V2 有 v2 时 V3 v2 仍应不存在: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)

	v2Lock := adminCall(t, s, "POST", "/admin/params/locks?track=v2", admin, map[string]any{
		"track": "v3", "version": 1, "max_client_version": "2.0.0",
	})
	v3Lock := adminCall(t, s, "POST", "/admin/params/locks?track=v3", admin, map[string]any{
		"track": "v2", "version": 1, "max_client_version": "2.0.0",
	})
	if !v2Lock.OK || !v3Lock.OK || v2Lock.ParamVersion != 1 || v3Lock.ParamVersion != 1 {
		t.Fatalf("双轨建锁失败: V2=%+v V3=%+v", v2Lock, v3Lock)
	}
	requireAdminTrack(t, v2Lock, core.ConfigTrackV2)
	requireAdminTrack(t, v3Lock, core.ConfigTrackV3)
	var v2LockEntry, v3LockEntry core.ParamLockEntry
	if err := json.Unmarshal([]byte(v2Lock.Message), &v2LockEntry); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(v3Lock.Message), &v3LockEntry); err != nil {
		t.Fatal(err)
	}
	if v2LockEntry.ID != 1 || v3LockEntry.ID != 1 {
		t.Fatalf("两轨锁 ID 应独立: V2=%+v V3=%+v", v2LockEntry, v3LockEntry)
	}

	resp = adminCall(t, s, "GET", "/admin/params/locks/not-a-number?track=v3", admin, nil)
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("非法锁 ID 应拒绝: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	resp = adminCall(t, s, "POST", "/admin/params/locks/1/delete?track=v3", admin, map[string]any{"track": "v2"})
	if !resp.OK {
		t.Fatalf("V3 解锁失败: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	resp = adminCall(t, s, "GET", "/admin/params/locks/1?track=v3", admin, nil)
	if resp.OK {
		t.Fatalf("V3 锁应已删除: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	resp = adminCall(t, s, "GET", "/admin/params/locks/1?track=v2", admin, nil)
	if !resp.OK {
		t.Fatalf("V3 解锁不得删除 V2 同号锁: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	beforeV2Rollback := adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil)
	resp = adminCall(t, s, "POST", "/admin/params/rollback?track=v3", admin, map[string]any{"track": "v2", "version": 1})
	if !resp.OK || resp.ParamVersion != 2 {
		t.Fatalf("V3 回滚应在本轨产生 v2: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	afterV2Rollback := adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil)
	if afterV2Rollback.ParamVersion != beforeV2Rollback.ParamVersion || afterV2Rollback.Message != beforeV2Rollback.Message {
		t.Fatalf("V3 回滚不得修改 V2: before=%+v after=%+v", beforeV2Rollback, afterV2Rollback)
	}

	for _, path := range []string{
		"/admin/params?track=", "/admin/params?track=V3", "/admin/params?track=v4",
		"/admin/params?track=v2&track=v3", "/admin/params?track=%GG",
	} {
		resp = adminCall(t, s, "GET", path, admin, nil)
		if resp.OK || resp.Code != core.CodeBadRequest {
			t.Errorf("非法 track 应 BAD_REQUEST: %s resp=%+v", path, resp)
		}
	}
}
