// 配置版本锁定的管理 API 与下发路由集成测试(package core_test,经 HandleRequest 走真路由)。
// 锁定来源 = 指定参数历史版本(版本管理页选中项);规则:被锁版本须大于已锁定版本、阈值不得重复。
package core_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// 三份合法七域 payload 以 target_duration_sec 区分，用来证明锁定路由命中历史快照，
// 而不是依赖已断代的旧 schema 字段。
func lockPayload(t *testing.T, targetDuration float64) json.RawMessage {
	t.Helper()
	return currentParamsJSON(t, targetDuration)
}

func targetDuration(payload map[string]any) float64 {
	return payload["master"].(map[string]any)["assembly"].(map[string]any)["target_duration_sec"].(float64)
}

// lockCall 走管理端建锁路由:<version> 取历史版本快照,<max> 为客户端版本阈值。
func lockCall(t *testing.T, s *core.Server, token string, version int64, max string) core.Resp {
	t.Helper()
	return adminCall(t, s, "POST", "/admin/params/locks", token,
		map[string]any{"version": version, "max_client_version": max})
}

func TestParamLockAdminAPI(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// 参数库未配置时历史为空 → 任何来源版本都不存在
	if r := lockCall(t, s, admin, 1, "2.12.16"); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("无参数历史应 BAD_REQUEST: %+v", r)
	}

	if r := adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"payload": currentParamsPayload(900)}); !r.OK || r.ParamVersion != 1 {
		t.Fatalf("首配七域 v1: %+v", r)
	}

	// 锁定历史 v1(旧 schema)服务 <= 2.12.9
	r := lockCall(t, s, admin, 1, "2.12.9")
	if !r.OK {
		t.Fatalf("建锁定线: %+v", r)
	}
	var entry core.ParamLockEntry
	if err := json.Unmarshal([]byte(r.Message), &entry); err != nil {
		t.Fatalf("锁定线条目反序列化: %v (%s)", err, r.Message)
	}
	if entry.ID != 1 || entry.MaxClientVersion != "2.12.9" || entry.Version != 1 || entry.Actor != seedAdminUser {
		t.Fatalf("锁定线条目: %+v", entry)
	}
	if entry.CreatedAt == 0 {
		t.Fatalf("锁定线应带创建时间: %+v", entry)
	}

	// 规则 1:被锁版本不得小于等于已锁定的版本(v1 已锁)
	if r = lockCall(t, s, admin, 1, "2.12.16"); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("锁已锁过的版本应 BAD_REQUEST: %+v", r)
	}
	// 来源版本缺失/不存在 → BAD_REQUEST
	if r = lockCall(t, s, admin, 0, "2.12.16"); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("缺来源版本应 BAD_REQUEST: %+v", r)
	}
	if r = lockCall(t, s, admin, 99, "2.12.16"); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("来源版本不存在应 BAD_REQUEST: %+v", r)
	}
	// 阈值非法 → BAD_REQUEST
	if r = lockCall(t, s, admin, 1, "abc"); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("阈值非法应 BAD_REQUEST: %+v", r)
	}

	// 第二版(中间标记)→ 锁 v2 服务 <= 2.12.16
	if r = adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"base_version": 1, "payload": currentParamsPayload(1000)}); !r.OK || r.ParamVersion != 2 {
		t.Fatalf("写七域 v2: %+v", r)
	}
	if r = lockCall(t, s, admin, 2, "2.12.16"); !r.OK {
		t.Fatalf("锁 v2: %+v", r)
	}

	// 列表:两条,阈值升序,Version 即快照来源
	r = adminCall(t, s, "GET", "/admin/params/locks", admin, nil)
	var list []core.ParamLockEntry
	if err := json.Unmarshal([]byte(r.Message), &list); err != nil || len(list) != 2 {
		t.Fatalf("列表应为 2 条: %v (%s)", err, r.Message)
	}
	if list[0].Version != 1 || list[0].MaxClientVersion != "2.12.9" ||
		list[1].Version != 2 || list[1].MaxClientVersion != "2.12.16" {
		t.Fatalf("列表内容: %+v", list)
	}

	// 详情:payload 为锁定来源版本的原文(v1 target_duration_sec=900)
	r = adminCall(t, s, "GET", "/admin/params/locks/1", admin, nil)
	if !r.OK || !strings.Contains(r.Message, `"target_duration_sec":900`) {
		t.Fatalf("锁定线详情应含 v1 payload: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params/locks/999", admin, nil)
	assertBadRequest(t, r)

	// 当前线换成新 schema(v3);锁定线快照必须不受影响
	if r = adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"base_version": 2, "payload": currentParamsPayload(1200)}); !r.OK || r.ParamVersion != 3 {
		t.Fatalf("写七域 v3: %+v", r)
	}
	// 规则 2:阈值重复 → CONFLICT(v3 未被锁定,故先过版本规则再撞阈值)
	if r = lockCall(t, s, admin, 3, "2.12.16"); r.OK || r.Code != core.CodeConflict {
		t.Fatalf("重复阈值应 CONFLICT: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params/locks/1", admin, nil)
	if !r.OK || !strings.Contains(r.Message, `"target_duration_sec":900`) || strings.Contains(r.Message, `"target_duration_sec":1200`) {
		t.Fatalf("锁定线应仍是 v1 快照: %+v", r)
	}

	// ---- 路由:按客户端版本取「阈值 >= 客户端版本」中最小者 ----
	key := newCard(t, s)
	ts := time.Now().Unix()
	act := call(t, s, core.Envelope{
		Action: "activate",
		Auth:   core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "pl-a1"},
	}, "10.1.0.7")
	if !act.OK || act.ParamKey == "" {
		t.Fatalf("activate: %+v", act)
	}
	paramKey, err := base64.StdEncoding.DecodeString(act.ParamKey)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(nonce string, ti map[string]any) (int64, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(ti)
		rv := call(t, s, core.Envelope{
			Action: "verify-task", TaskInfo: raw,
			Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: nonce},
		}, "10.1.0.7")
		if !rv.OK || rv.ParamPack == nil {
			t.Fatalf("verify-task(%v): %+v", ti, rv)
		}
		var got map[string]any
		if err := core.UnpackParams(paramKey, rv.ParamPack, core.ParamAAD(key, nonce, rv.ParamVersion), &got); err != nil {
			t.Fatalf("解包失败(param_version=%d): %v", rv.ParamVersion, err)
		}
		return rv.ParamVersion, got
	}
	// 无 ver(存量老客户端)→ 0.0.0 → 阈值最小的锁定线(v1 快照)
	ver, got := verify("pl-t1", map[string]any{"band": true, "target": 100})
	if duration := targetDuration(got); ver != 1 || duration != 900 {
		t.Fatalf("无 ver 应拿 v1 快照: ver=%d target_duration_sec=%v", ver, duration)
	}
	// ver=2.12.9(闭区间边界)→ 仍是 v1
	ver, got = verify("pl-t2", map[string]any{"band": true, "target": 100, "ver": "2.12.9"})
	if duration := targetDuration(got); ver != 1 || duration != 900 {
		t.Fatalf("ver=2.12.9 应命中第一条锁定线: ver=%d target_duration_sec=%v", ver, duration)
	}
	// ver=2.12.16 → 第二条锁定线(v2 快照)
	ver, got = verify("pl-t3", map[string]any{"band": true, "target": 100, "ver": "2.12.16"})
	if duration := targetDuration(got); ver != 2 || duration != 1000 {
		t.Fatalf("ver=2.12.16 应拿 v2 快照: ver=%d target_duration_sec=%v", ver, duration)
	}
	// ver 越过全部阈值 → 当前线(v3)
	ver, got = verify("pl-t4", map[string]any{"band": true, "target": 100, "ver": "2.13.16"})
	if duration := targetDuration(got); ver != 3 || duration != 1200 {
		t.Fatalf("ver=2.13.16 应拿当前线: ver=%d target_duration_sec=%v", ver, duration)
	}
	// ver 类型不对 → TASK_INFO_INVALID(不静默当 0.0.0)
	raw, _ := json.Marshal(map[string]any{"band": true, "target": 100, "ver": 212})
	if rv := call(t, s, core.Envelope{
		Action: "verify-task", TaskInfo: raw,
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "pl-t5"},
	}, "10.1.0.7"); rv.OK || rv.Code != core.CodeTaskInfoInvalid {
		t.Fatalf("ver 非字符串应 TASK_INFO_INVALID: %+v", rv)
	}

	// ---- 解锁:任意位置可删(规则检查=管理端二次确认,服务端不额外限制) ----
	if r = adminCall(t, s, "POST", "/admin/params/locks/1/delete", admin, nil); !r.OK {
		t.Fatalf("删中间锁定线: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params/locks", admin, nil)
	if r.OK && strings.Contains(r.Message, "2.12.9") {
		t.Fatalf("删后列表不应再含 2.12.9: %s", r.Message)
	}
	// 删掉的区间回落:无 ver 现在命中剩下一条(v2 快照)
	ver, got = verify("pl-t6", map[string]any{"band": true, "target": 100})
	if duration := targetDuration(got); ver != 2 || duration != 1000 {
		t.Fatalf("删锁后无 ver 应回落剩下一条: ver=%d target_duration_sec=%v", ver, duration)
	}
	if r = adminCall(t, s, "GET", "/admin/params/locks/1", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("删后详情应 BAD_REQUEST: %+v", r)
	}
	if r = adminCall(t, s, "POST", "/admin/params/locks/1/delete", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("重复删应 BAD_REQUEST: %+v", r)
	}

	// 审计留痕
	r = adminCall(t, s, "GET", "/admin/audit?card_key=__params__", admin, nil)
	for _, a := range []string{"params_lock", "params_unlock"} {
		if !strings.Contains(r.Message, a) {
			t.Fatalf("审计缺 %s: %+v", a, r)
		}
	}
	if strings.Contains(r.Message, "track=v2") {
		t.Fatalf("V2 审计 detail 不得新增轨道前缀: %+v", r)
	}
}

func assertBadRequest(t *testing.T, r core.Resp) {
	t.Helper()
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("应 BAD_REQUEST: %+v", r)
	}
}

// TestParamLockSurvivesCurrentEdits 锁定线取历史版本快照,不随当前线后续编辑/回滚漂移。
func TestParamLockSurvivesCurrentEdits(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), lockPayload(t, 900), "admin", 0, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	admin := seedAdmin(t, s)
	if r := lockCall(t, s, admin, 1, "2.12.16"); !r.OK {
		t.Fatalf("锁 v1: %+v", r)
	}
	// 当前线连续改两版,再回滚到版本 1
	if _, err := s.PutParams(ctx(), lockPayload(t, 1000), "admin", 1, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutParams(ctx(), lockPayload(t, 1200), "admin", 2, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollbackParams(ctx(), 1, "admin", core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	d, err := s.GetParamLock(ctx(), 1, core.ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	var locked map[string]any
	if err := json.Unmarshal(d.Payload, &locked); err != nil {
		t.Fatal(err)
	}
	if duration := targetDuration(locked); duration != 900 {
		t.Fatalf("锁定线快照被污染: target_duration_sec=%v payload=%s", duration, d.Payload)
	}
	row, err := s.GetParamsForClient(ctx(), "0.0.0", core.ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	var routed map[string]any
	if err := json.Unmarshal(row.Payload, &routed); err != nil {
		t.Fatal(err)
	}
	if row.Version != 1 || targetDuration(routed) != 900 {
		t.Fatalf("老客户端仍应拿 v1 锁定快照: version=%d payload=%s", row.Version, row.Payload)
	}
}
