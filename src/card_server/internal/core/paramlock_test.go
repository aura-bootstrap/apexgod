// 配置版本锁定的管理 API 与下发路由集成测试(package core_test,经 HandleRequest 走真路由)。
package core_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/testutil"
)

// 三份互相可区分的 payload:旧 schema(拆双侧前单套 bar_alpha)、中间标记、新 schema(拆双侧后
// bar_top_alpha)。靠 params 段独有键判定命中了哪条配置线。三份都带 concat/clip/params——
// GenerateParams 的硬性要求。
const (
	lockOldPayload = `{"concat":{"target_length":900},"clip":{},"params":{"bar_alpha":{"min":10,"max":20}}}`
	lockMidPayload = `{"concat":{"target_length":1000},"clip":{},"params":{"bar_mid_alpha":{"min":20,"max":30}}}`
	lockNewPayload = `{"concat":{"target_length":1200},"clip":{},"params":{"bar_top_alpha":{"min":30,"max":60}}}`
)

func TestParamLockAdminAPI(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// 参数库未配置时无从快照 → NO_PARAMS
	r := adminCall(t, s, "POST", "/admin/params/locks", admin,
		map[string]any{"max_client_version": "2.12.16"})
	if r.OK || r.Code != core.CodeNoParams {
		t.Fatalf("未配参数库应 NO_PARAMS: %+v", r)
	}

	if r = adminCall(t, s, "PUT", "/admin/params", admin,
		json.RawMessage(`{"payload":`+lockOldPayload+`}`)); !r.OK || r.ParamVersion != 1 {
		t.Fatalf("首配旧 schema: %+v", r)
	}

	// 阈值非法 → BAD_REQUEST(不写)
	for _, bad := range []string{"", "abc", "2.12.x", "1.2.3.4.5", "v2.12.16"} {
		if r = adminCall(t, s, "POST", "/admin/params/locks", admin,
			map[string]any{"max_client_version": bad}); r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("阈值 %q 应 BAD_REQUEST: %+v", bad, r)
		}
	}

	// 锁定当前(旧 schema)服务 <= 2.12.16 的客户端
	r = adminCall(t, s, "POST", "/admin/params/locks", admin,
		map[string]any{"max_client_version": "2.12.16"})
	if !r.OK {
		t.Fatalf("建锁定线: %+v", r)
	}
	var entry core.ParamLockEntry
	if err := json.Unmarshal([]byte(r.Message), &entry); err != nil {
		t.Fatalf("锁定线条目反序列化: %v (%s)", err, r.Message)
	}
	if entry.ID != 1 || entry.MaxClientVersion != "2.12.16" || entry.Version != 1 || entry.Actor != seedAdminUser {
		t.Fatalf("锁定线条目: %+v", entry)
	}
	if entry.CreatedAt == 0 {
		t.Fatalf("锁定线应带创建时间: %+v", entry)
	}

	// 同阈值再锁 → CONFLICT(否则路由歧义);写法不同但规范化后同阈值同样要拦
	if r = adminCall(t, s, "POST", "/admin/params/locks", admin,
		map[string]any{"max_client_version": "2.12.16"}); r.OK || r.Code != core.CodeConflict {
		t.Fatalf("重复阈值应 CONFLICT: %+v", r)
	}
	if r = adminCall(t, s, "POST", "/admin/params/locks", admin,
		map[string]any{"max_client_version": " 2.012.16 "}); r.OK || r.Code != core.CodeConflict {
		t.Fatalf("规范化后重复阈值应 CONFLICT: %+v", r)
	}

	// 列表(按阈值升序;不含 payload)
	r = adminCall(t, s, "GET", "/admin/params/locks", admin, nil)
	var list []core.ParamLockEntry
	if err := json.Unmarshal([]byte(r.Message), &list); err != nil || len(list) != 1 {
		t.Fatalf("列表应为 1 条: %v (%s)", err, r.Message)
	}
	if list[0].ID != 1 || list[0].MaxClientVersion != "2.12.16" || list[0].CreatedAt == 0 {
		t.Fatalf("列表条目: %+v", list[0])
	}

	// 详情带 payload(只读查看/拷贝用)
	r = adminCall(t, s, "GET", "/admin/params/locks/1", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "bar_alpha") {
		t.Fatalf("锁定线详情应含旧 schema payload: %+v", r)
	}
	var detail core.ParamLockDetail
	if err := json.Unmarshal([]byte(r.Message), &detail); err != nil {
		t.Fatalf("详情反序列化: %v (%s)", err, r.Message)
	}
	if detail.Version != 1 || detail.MaxClientVersion != "2.12.16" || len(detail.Payload) == 0 {
		t.Fatalf("详情: %+v", detail)
	}
	// ID 非法 / 不存在
	if r = adminCall(t, s, "GET", "/admin/params/locks/abc", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("ID 非整数应 BAD_REQUEST: %+v", r)
	}
	if r = adminCall(t, s, "GET", "/admin/params/locks/99", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("不存在的锁定线应 BAD_REQUEST: %+v", r)
	}

	// 当前线换成新 schema(版本 2)后,锁定线快照必须纹丝不动
	if r = adminCall(t, s, "PUT", "/admin/params", admin,
		json.RawMessage(`{"base_version":1,"payload":`+lockNewPayload+`}`)); !r.OK || r.ParamVersion != 2 {
		t.Fatalf("换新 schema: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params/locks/1", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "bar_alpha") || strings.Contains(r.Message, "bar_top_alpha") {
		t.Fatalf("锁定线应仍是旧 schema 快照: %+v", r)
	}

	// 审计留痕到人
	r = adminCall(t, s, "GET", "/admin/audit?card_key=__params__", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "params_lock") || !strings.Contains(r.Message, seedAdminUser) {
		t.Fatalf("审计应含 params_lock 与 actor: %+v", r)
	}

	// 删除:列表清空、详情不可读、重复删被拒、审计留 params_unlock
	if r = adminCall(t, s, "POST", "/admin/params/locks/1/delete", admin, nil); !r.OK {
		t.Fatalf("删锁定线: %+v", r)
	}
	if r = adminCall(t, s, "GET", "/admin/params/locks/1", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("删后详情应 BAD_REQUEST: %+v", r)
	}
	if r = adminCall(t, s, "GET", "/admin/params/locks", admin, nil); !r.OK || r.Message != "[]" {
		t.Fatalf("删后列表应为空表: %+v", r)
	}
	if r = adminCall(t, s, "POST", "/admin/params/locks/1/delete", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("重复删应 BAD_REQUEST: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/audit?card_key=__params__", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "params_unlock") {
		t.Fatalf("审计应含 params_unlock: %+v", r)
	}

	// 删空后仍可再锁:索引行存在但值为空表,CAS 基线语义与首建不同,这条路径必须能走通
	if r = adminCall(t, s, "POST", "/admin/params/locks", admin,
		map[string]any{"max_client_version": "2.12.16"}); !r.OK {
		t.Fatalf("删空后重建锁定线: %+v", r)
	}
}

// TestVerifyTaskRoutesByClientVersion 端到端:同一张卡按 task_info.ver 拿到不同配置线。
// 老客户端不上报版本 → 按 0.0.0 → 命中最早的锁定线(旧 schema),这是本机制要保住的那批人。
func TestVerifyTaskRoutesByClientVersion(t *testing.T) {
	s := testutil.NewServer(t)
	// v1 旧 schema 锁给 <= 2.12.16;v2 中间态锁给 <= 3.0.0;v3 新 schema 留作当前线
	for _, step := range []struct {
		payload   string
		base      int64
		lockBelow string // 空 = 不锁,留作当前线
	}{
		{lockOldPayload, 0, "2.12.16"},
		{lockMidPayload, 1, "3.0.0"},
		{lockNewPayload, 2, ""},
	} {
		if _, err := s.PutParams(ctx(), []byte(step.payload), "admin", step.base); err != nil {
			t.Fatal(err)
		}
		if step.lockBelow != "" {
			if _, err := s.CreateParamLock(ctx(), step.lockBelow, "admin"); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 路由表:阈值为闭区间上界;命中「阈值 >= 客户端版本」中最小者;越过全部锁定线回落当前线
	routes := []struct {
		clientVer   string
		wantVersion int64
		wantKey     string
	}{
		{"0.0.0", 1, "bar_alpha"},       // 不上报版本的老客户端
		{"", 1, "bar_alpha"},            // 空串同样按 0.0.0
		{"2.12.15", 1, "bar_alpha"},     //
		{"2.12.16", 1, "bar_alpha"},     // 闭区间:阈值本身命中该线
		{"2.12.17", 2, "bar_mid_alpha"}, // 越过第一条阈值 → 取阈值最小的下一条,不是当前线
		{"2.9.0", 1, "bar_alpha"},       // 段内按数值比:9 < 12,故 2.9.0 < 2.12.16,仍命中第一条锁定线
		{"3.0.0", 2, "bar_mid_alpha"},   //
		{"3.0.1", 3, "bar_top_alpha"},   // 越过全部锁定线 → 当前线
		{"99.0.0", 3, "bar_top_alpha"},  //
	}
	for _, rt := range routes {
		row, err := s.GetParamsForClient(ctx(), rt.clientVer)
		if err != nil {
			t.Fatalf("GetParamsForClient(%q): %v", rt.clientVer, err)
		}
		if row.Version != rt.wantVersion {
			t.Errorf("GetParamsForClient(%q) version = %d, want %d", rt.clientVer, row.Version, rt.wantVersion)
		}
		if !strings.Contains(string(row.Payload), rt.wantKey) {
			t.Errorf("GetParamsForClient(%q) payload 应含 %s: %s", rt.clientVer, rt.wantKey, row.Payload)
		}
	}

	// 走真信封的 verify-task:band=true 保留 params 原值(band=false 会置零色带,干扰断言)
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
		r := call(t, s, core.Envelope{
			Action: "verify-task", TaskInfo: raw,
			Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: nonce},
		}, "10.1.0.7")
		if !r.OK || r.ParamPack == nil {
			t.Fatalf("verify-task(%v): %+v", ti, r)
		}
		var got map[string]any
		if err := core.UnpackParams(paramKey, r.ParamPack, core.ParamAAD(key, nonce, r.ParamVersion), &got); err != nil {
			t.Fatalf("解包失败(param_version=%d): %v", r.ParamVersion, err)
		}
		return r.ParamVersion, got
	}

	// 老客户端不带 ver → 旧 schema 锁定线
	ver, got := verify("pl-t1", map[string]any{"band": true, "target": 100})
	if pm := got["params"].(map[string]any); ver != 1 || pm["bar_alpha"] == nil || pm["bar_top_alpha"] != nil {
		t.Fatalf("无 ver 应拿旧 schema 锁定线: ver=%d params=%v", ver, pm)
	}
	// ver=2.12.16(闭区间边界)→ 仍是旧 schema
	ver, got = verify("pl-t2", map[string]any{"band": true, "target": 100, "ver": "2.12.16"})
	if pm := got["params"].(map[string]any); ver != 1 || pm["bar_alpha"] == nil {
		t.Fatalf("ver=2.12.16 应命中锁定线: ver=%d params=%v", ver, pm)
	}
	// ver=2.13.15 → 越过第一条锁定线,命中 3.0.0 那条中间态锁定线
	ver, got = verify("pl-t3", map[string]any{"band": true, "target": 100, "ver": "2.13.15"})
	if pm := got["params"].(map[string]any); ver != 2 || pm["bar_mid_alpha"] == nil {
		t.Fatalf("ver=2.13.15 应命中 3.0.0 锁定线: ver=%d params=%v", ver, pm)
	}
	// ver=99.0.0 → 越过全部锁定线,回落当前线(新 schema)
	ver, got = verify("pl-t4", map[string]any{"band": true, "target": 100, "ver": "99.0.0"})
	if pm := got["params"].(map[string]any); ver != 3 || pm["bar_top_alpha"] == nil || pm["bar_alpha"] != nil {
		t.Fatalf("ver=99.0.0 应拿新 schema 当前线: ver=%d params=%v", ver, pm)
	}
	// ver 类型不对 → TASK_INFO_INVALID(不静默当 0.0.0,免得靠畸形字段探测路由)
	raw, _ := json.Marshal(map[string]any{"band": true, "target": 100, "ver": 212})
	if r := call(t, s, core.Envelope{
		Action: "verify-task", TaskInfo: raw,
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "pl-t5"},
	}, "10.1.0.7"); r.OK || r.Code != core.CodeTaskInfoInvalid {
		t.Fatalf("ver 非字符串应 TASK_INFO_INVALID: %+v", r)
	}
}

// TestParamLockSurvivesCurrentEdits 锁定线不随当前线编辑漂移,也不被当前线回滚影响。
func TestParamLockSurvivesCurrentEdits(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), []byte(lockOldPayload), "admin", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateParamLock(ctx(), "2.12.16", "admin"); err != nil {
		t.Fatal(err)
	}
	// 当前线连续改两版,再回滚到版本 1(与锁定线同源,但走的是当前线路径)
	if _, err := s.PutParams(ctx(), []byte(lockMidPayload), "admin", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutParams(ctx(), []byte(lockNewPayload), "admin", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollbackParams(ctx(), 1, "admin"); err != nil {
		t.Fatal(err)
	}
	d, err := s.GetParamLock(ctx(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d.Payload), "bar_alpha") ||
		strings.Contains(string(d.Payload), "bar_mid_alpha") ||
		strings.Contains(string(d.Payload), "bar_top_alpha") {
		t.Fatalf("锁定线快照被污染: %s", d.Payload)
	}
	if row, err := s.GetParamsForClient(ctx(), "0.0.0"); err != nil || !strings.Contains(string(row.Payload), "bar_alpha") {
		t.Fatalf("老客户端仍应拿旧 schema: %v %s", err, row.Payload)
	}
}
