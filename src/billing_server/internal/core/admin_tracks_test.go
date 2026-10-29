package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
	redimo "github.com/aura-studio/redimo/v2"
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

func TestV3SystemConfigHasNoUserVersionHistoryOrRollback(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	system := adminCall(t, s, "GET", "/admin/params/system?track=v3", admin, nil)
	if !system.OK || system.ParamVersion != 0 ||
		!strings.Contains(system.Message, `"provider":"minimax-h3"`) ||
		!strings.Contains(system.Message, `"model":"MiniMax-H3"`) {
		t.Fatalf("无用户配置时系统首读应返回默认值: %+v", system)
	}

	resp := adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"user-v1"}}}`), "base_version": 0,
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("用户首版: %+v", resp)
	}
	resp = adminCall(t, s, "PUT", "/admin/params/system?track=v3", admin, map[string]any{
		"base_version": 999,
		"payload": json.RawMessage(`{"server":{
			"deepseek":{"url":"https://deepseek.example/v1/chat/completions","model":"deepseek-v4.1-flash"},
			"minimax":{"url":"https://minimax.example/v2","model":"MiniMax-H3"}
		}}`),
	})
	if !resp.OK || resp.ParamVersion != 0 {
		t.Fatalf("系统保存不得返回用户版本: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)

	user := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !user.OK || user.ParamVersion != 1 {
		t.Fatalf("系统保存不得推进用户版本: %+v", user)
	}
	for _, field := range []string{`"provider"`, `"deepseek"`, `"minimax"`} {
		if strings.Contains(user.Message, field) {
			t.Fatalf("用户 current 不得包含系统字段 %s: %s", field, user.Message)
		}
	}
	history := adminCall(t, s, "GET", "/admin/params/history?track=v3", admin, nil)
	var entries []core.ParamsHistoryEntry
	if err := json.Unmarshal([]byte(history.Message), &entries); err != nil {
		t.Fatal(err)
	}
	if !history.OK || len(entries) != 1 {
		t.Fatalf("系统保存不得写用户历史: %+v", history)
	}

	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"user-v2"}}}`), "base_version": 1,
	})
	if !resp.OK || resp.ParamVersion != 2 {
		t.Fatalf("用户二版: %+v", resp)
	}
	resp = adminCall(t, s, "POST", "/admin/params/rollback?track=v3", admin, map[string]any{"version": 1})
	if !resp.OK || resp.ParamVersion != 3 {
		t.Fatalf("用户回滚: %+v", resp)
	}
	system = adminCall(t, s, "GET", "/admin/params/system?track=v3", admin, nil)
	if !system.OK || system.ParamVersion != 0 ||
		!strings.Contains(system.Message, "https://deepseek.example/v1/chat/completions") ||
		!strings.Contains(system.Message, "https://minimax.example/v2") {
		t.Fatalf("用户保存与回滚不得改变系统配置: %+v", system)
	}

	resp = adminCall(t, s, "PUT", "/admin/params/system?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{"server":{"deepseek":{"url":"https://deepseek-new.example/v1/chat/completions"}}}`),
	})
	if !resp.OK {
		t.Fatalf("系统二存: %+v", resp)
	}
	user = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	system = adminCall(t, s, "GET", "/admin/params/system?track=v3", admin, nil)
	if user.ParamVersion != 3 || !strings.Contains(system.Message, "https://deepseek-new.example/v1/chat/completions") ||
		!strings.Contains(system.Message, "https://minimax.example/v2") {
		t.Fatalf("系统独立覆盖或用户版本异常: user=%+v system=%+v", user, system)
	}
	resp = adminCall(t, s, "GET", "/admin/params/system?track=v2", admin, nil)
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("V2 不得访问 V3 系统配置: %+v", resp)
	}
}

func TestV3SystemConfigMigratesLegacyUserModelFields(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	legacy := json.RawMessage(`{"contract_version":2,"client":{"ui":{"prompt_placeholder":"legacy","auto_download":true}},"server":{"provider":"minimax-h3","deepseek":{"url":"https://legacy-deepseek.example/v1","model":"deepseek-v4.1-flash"},"minimax":{"url":"https://legacy-minimax.example/v2","model":"MiniMax-H3"}}}`)
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	if _, err := cli.SET("fengshen-slicer:params:v3:current", core.MarshalStoredParams(4, legacy)); err != nil {
		t.Fatal(err)
	}
	system := adminCall(t, s, "GET", "/admin/params/system?track=v3", admin, nil)
	if !system.OK || system.ParamVersion != 0 ||
		!strings.Contains(system.Message, "https://legacy-deepseek.example/v1") ||
		!strings.Contains(system.Message, "https://legacy-minimax.example/v2") {
		t.Fatalf("首次系统读取应迁移旧用户模型字段: %+v", system)
	}
	user := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !user.OK || user.ParamVersion != 4 || strings.Contains(user.Message, "legacy-deepseek") ||
		strings.Contains(user.Message, `"provider"`) {
		t.Fatalf("旧用户 current 对外应剥离系统字段: %+v", user)
	}
}
