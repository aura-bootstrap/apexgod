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

func TestAdminParamsUnifiedViewContract(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// body.track=v3 不得成为第二选轨来源；query 完全缺省仍按 V2 视图保存。
	resp := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"track": "v3", "payload": json.RawMessage(`{}`), "base_version": 0,
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("统一库首存: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)
	// 统一后 V3 视图立即可读:generation 域按默认表投影,形状仍是原 V3 协议。
	resp = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !resp.OK || resp.ParamVersion != 1 ||
		!strings.Contains(resp.Message, `"contract_version"`) || strings.Contains(resp.Message, `"master"`) {
		t.Fatalf("V3 视图应呈现原 V3 形状: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)

	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"track": "v2", "base_version": 1,
		"payload": json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"admin-v3"}}}`),
	})
	if !resp.OK || resp.ParamVersion != 2 {
		t.Fatalf("V3 视图保存应推进统一版本: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	v2Current := adminCall(t, s, "GET", "/admin/params", admin, nil)
	v3Current := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !v2Current.OK || !v3Current.OK || v2Current.ParamVersion != 2 || v3Current.ParamVersion != 2 ||
		v2Current.Message == v3Current.Message ||
		!strings.Contains(v2Current.Message, `"master"`) || !strings.Contains(v2Current.Message, `"generation"`) ||
		strings.Contains(v3Current.Message, `"master"`) || !strings.Contains(v3Current.Message, "admin-v3") {
		t.Fatalf("同一 current 的两轨视图: V2=%+v V3=%+v", v2Current, v3Current)
	}
	requireAdminTrack(t, v2Current, core.ConfigTrackV2)
	requireAdminTrack(t, v3Current, core.ConfigTrackV3)

	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 0,
	})
	if resp.OK || resp.Code != core.CodeConflict {
		t.Fatalf("V3 视图陈旧 base_version 应 CONFLICT: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	if again := adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil); again.Message != v2Current.Message || again.ParamVersion != 2 {
		t.Fatalf("CAS 冲突不得修改 current: %+v", again)
	}
	resp = adminCall(t, s, "PUT", "/admin/params?track=v2", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 2,
	})
	if !resp.OK || resp.ParamVersion != 3 {
		t.Fatalf("V2 视图三版: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	// 历史单线:同一版本号两轨都可寻址,detail 按 track 选域视图。
	v2History := adminCall(t, s, "GET", "/admin/params/history/1?track=v2", admin, nil)
	v3History := adminCall(t, s, "GET", "/admin/params/history/1?track=v3", admin, nil)
	if !v2History.OK || !v3History.OK || v2History.Message == v3History.Message ||
		!strings.Contains(v2History.Message, `"master"`) || strings.Contains(v3History.Message, `"master"`) {
		t.Fatalf("同号历史两轨视图应同源不同形: V2=%+v V3=%+v", v2History, v3History)
	}
	requireAdminTrack(t, v2History, core.ConfigTrackV2)
	requireAdminTrack(t, v3History, core.ConfigTrackV3)
	resp = adminCall(t, s, "GET", "/admin/params/history/3?track=v3", admin, nil)
	if !resp.OK || resp.ParamVersion != 3 {
		t.Fatalf("V2 视图保存的版本必须出现在 V3 历史线: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	v2List := adminCall(t, s, "GET", "/admin/params/history?track=v2", admin, nil)
	v3List := adminCall(t, s, "GET", "/admin/params/history?track=v3", admin, nil)
	if !v2List.OK || !v3List.OK || v2List.Message != v3List.Message {
		t.Fatalf("历史列表两轨必须同一条线: V2=%+v V3=%+v", v2List, v3List)
	}

	// 锁定线全局:阈值唯一与来源版本约束跨视图生效。
	v2Lock := adminCall(t, s, "POST", "/admin/params/locks?track=v2", admin, map[string]any{
		"track": "v3", "version": 1, "max_client_version": "2.0.0",
	})
	if !v2Lock.OK || v2Lock.ParamVersion != 1 {
		t.Fatalf("建锁失败: %+v", v2Lock)
	}
	requireAdminTrack(t, v2Lock, core.ConfigTrackV2)
	resp = adminCall(t, s, "POST", "/admin/params/locks?track=v3", admin, map[string]any{
		"version": 2, "max_client_version": "2.0.0",
	})
	if resp.OK || resp.Code != core.CodeConflict {
		t.Fatalf("重复阈值应全局 CONFLICT: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	v3Lock := adminCall(t, s, "POST", "/admin/params/locks?track=v3", admin, map[string]any{
		"track": "v2", "version": 2, "max_client_version": "3.0.0",
	})
	if !v3Lock.OK || v3Lock.ParamVersion != 2 {
		t.Fatalf("第二把锁: %+v", v3Lock)
	}
	requireAdminTrack(t, v3Lock, core.ConfigTrackV3)
	var v2LockEntry, v3LockEntry core.ParamLockEntry
	if err := json.Unmarshal([]byte(v2Lock.Message), &v2LockEntry); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(v3Lock.Message), &v3LockEntry); err != nil {
		t.Fatal(err)
	}
	if v2LockEntry.ID != 1 || v3LockEntry.ID != 2 {
		t.Fatalf("锁 ID 应全局递增: V2=%+v V3=%+v", v2LockEntry, v3LockEntry)
	}

	resp = adminCall(t, s, "GET", "/admin/params/locks/not-a-number?track=v3", admin, nil)
	if resp.OK || resp.Code != core.CodeBadRequest {
		t.Fatalf("非法锁 ID 应拒绝: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	resp = adminCall(t, s, "POST", "/admin/params/locks/2/delete?track=v3", admin, map[string]any{"track": "v2"})
	if !resp.OK {
		t.Fatalf("V3 视图解锁失败: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	for _, track := range []string{"v2", "v3"} {
		resp = adminCall(t, s, "GET", "/admin/params/locks/2?track="+track, admin, nil)
		if resp.OK {
			t.Fatalf("锁删除后 %s 视图不得存在: %+v", track, resp)
		}
	}
	resp = adminCall(t, s, "GET", "/admin/params/locks/1?track=v2", admin, nil)
	if !resp.OK {
		t.Fatalf("解锁 2 不得删除锁 1: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV2)

	resp = adminCall(t, s, "POST", "/admin/params/rollback?track=v3", admin, map[string]any{"track": "v2", "version": 1})
	if !resp.OK || resp.ParamVersion != 4 {
		t.Fatalf("V3 视图回滚应在统一线产生 v4: %+v", resp)
	}
	requireAdminTrack(t, resp, core.ConfigTrackV3)
	afterV2 := adminCall(t, s, "GET", "/admin/params?track=v2", admin, nil)
	afterV3 := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !afterV2.OK || !afterV3.OK || afterV2.ParamVersion != 4 || afterV3.ParamVersion != 4 {
		t.Fatalf("回滚后两轨同版本: V2=%+v V3=%+v", afterV2, afterV3)
	}
	if strings.Contains(afterV3.Message, "admin-v3") {
		t.Fatalf("回滚到 v1 应恢复默认 prompt: %+v", afterV3)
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
	// 线上合并态:统一 current 已存在(V2 时代 v57),旧 V3 current 只读作 generation 域种子。
	if _, err := cli.SET("fengshen-slicer:params:current",
		core.MarshalStoredParams(57, json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`))); err != nil {
		t.Fatal(err)
	}
	system := adminCall(t, s, "GET", "/admin/params/system?track=v3", admin, nil)
	if !system.OK || system.ParamVersion != 0 ||
		!strings.Contains(system.Message, "https://legacy-deepseek.example/v1") ||
		!strings.Contains(system.Message, "https://legacy-minimax.example/v2") {
		t.Fatalf("首次系统读取应迁移旧用户模型字段: %+v", system)
	}
	user := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !user.OK || user.ParamVersion != 57 || strings.Contains(user.Message, "legacy-deepseek") ||
		strings.Contains(user.Message, `"provider"`) ||
		!strings.Contains(user.Message, `"prompt_placeholder":"legacy"`) ||
		!strings.Contains(user.Message, `"auto_download":true`) {
		t.Fatalf("V3 视图应从旧 current 投影 generation 域并剥离系统字段: %+v", user)
	}
	v2User := adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !v2User.OK || v2User.ParamVersion != 57 || !strings.Contains(v2User.Message, `"target_duration_sec":1234`) {
		t.Fatalf("V2 视图不得被旧 V3 迁移改写: %+v", v2User)
	}
	resp := adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 57,
	})
	if !resp.OK || resp.ParamVersion != 58 {
		t.Fatalf("合并后首次 V3 保存应从统一版本续号: %+v", resp)
	}
	user = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !user.OK || user.ParamVersion != 58 || !strings.Contains(user.Message, `"prompt_placeholder":"legacy"`) {
		t.Fatalf("V3 保存应保留旧 current 的用户档位: %+v", user)
	}
	v2User = adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !v2User.OK || v2User.ParamVersion != 58 || !strings.Contains(v2User.Message, `"target_duration_sec":1234`) {
		t.Fatalf("V3 保存不得丢 V2 域: %+v", v2User)
	}
	// 旧键只读:合并保存后不得被改写。
	rv, err := cli.GET("fengshen-slicer:params:v3:current")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rv.String(), `"version":4`) || !strings.Contains(rv.String(), "legacy-deepseek") {
		t.Fatalf("旧 params:v3:current 必须原样保留: %s", rv.String())
	}
}
