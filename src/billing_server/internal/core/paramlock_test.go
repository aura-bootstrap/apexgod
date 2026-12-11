// 配置版本锁定的管理 API 与下发路由集成测试(package core_test,经 HandleRequest 走真路由)。
// 锁定来源 = 指定参数历史版本(版本管理页选中项);规则:被锁版本须大于已锁定版本、阈值不得重复。
package core_test

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	redimo "github.com/aura-studio/redimo/v2"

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
	if _, err := s.PutParams(ctx(), lockPayload(t, 900), "admin", 0); err != nil {
		t.Fatal(err)
	}
	admin := seedAdmin(t, s)
	if r := lockCall(t, s, admin, 1, "2.12.16"); !r.OK {
		t.Fatalf("锁 v1: %+v", r)
	}
	// 当前线连续改两版,再回滚到版本 1
	if _, err := s.PutParams(ctx(), lockPayload(t, 1000), "admin", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutParams(ctx(), lockPayload(t, 1200), "admin", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RollbackParams(ctx(), 1, "admin"); err != nil {
		t.Fatal(err)
	}
	d, err := s.GetParamLock(ctx(), 1)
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
	subtitle, ok := locked["subtitle"].(map[string]any)
	if !ok {
		t.Fatalf("新锁定线应冻结完整 subtitle 域: %v", locked["subtitle"])
	}
	processing, ok := subtitle["processing"].(map[string]any)
	if !ok || processing["mode"] != "off" || subtitle["output"].(map[string]any)["crf"].(float64) != 17 {
		t.Fatalf("新锁定线应冻结 processing.mode 字幕结构: %v", subtitle)
	}
	if _, exists := subtitle["mode"]; exists {
		t.Fatalf("新锁定线不得含 subtitle.mode 根字段: %v", subtitle)
	}
	row, err := s.GetParamsForClient(ctx(), "0.0.0")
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

// legacyModelSchemaPayload 冻结「模型中心唯一入口」断代删除前的在网 schema:
// highlight.scoring 五字段与 dedup.stem_separation.device 都还在。
// 用字面量而不是当前结构体构造——锁定线的价值正是「服务端已不再认识这些键,旧客户端仍须
// 原样拿到」,若跟着 DefaultHighlightConfig 走,删字段后本用例会连同守护对象一起消失。
func legacyModelSchemaPayload(targetDuration float64) map[string]any {
	p := currentParamsPayload(targetDuration)
	p["highlight"] = map[string]any{
		"analysis_chain":       "audio_text_stream_v1",
		"audio_feature_schema": "audio_features_v1",
		"analysis":             map[string]any{"min_highlight_score": 0.6, "min_completeness_score": 0.7},
		"scoring": map[string]any{
			"provider": "deepseek", "base_url": "https://api.deepseek.com/v1",
			"model": "deepseek-chat", "timeout_sec": 120, "vision_enabled": false,
		},
		"export": map[string]any{
			"schema":                  1,
			"export_duration_seconds": map[string]any{"min": 3, "max": 60, "default": 60},
		},
	}
	dedup := p["dedup"].(map[string]any)
	dedup["audio_timbre"] = map[string]any{
		"enabled":  false,
		"fallback": "dsp",
	}
	dedup["dsp_coloring"] = map[string]any{
		"eq_tilt_preset": "off", "chorus_probability": 0, "reverb_probability": 0,
	}
	dedup["stem_separation"] = map[string]any{
		"enabled": false, "model": "htdemucs", "device": "auto", "bgm_eq_tilt": "off",
	}
	dedup["voice_conversion"] = map[string]any{
		"enabled": false, "engine": "seed_vc", "voice_library_dir": "voices", "voice_pick": "random",
	}
	return p
}

// removedModelSchemaPayload 是删字段后的同形 payload:scoring 整子域与 device 均不存在,
// 保留面(域根身份/analysis/export/dsp_coloring/音色业务字段)逐项不变。
func removedModelSchemaPayload(targetDuration float64) map[string]any {
	p := legacyModelSchemaPayload(targetDuration)
	delete(p["highlight"].(map[string]any), "scoring")
	stem := p["dedup"].(map[string]any)["stem_separation"].(map[string]any)
	delete(stem, "device")
	return p
}

// assertModelSchemaShape 断言直连模型字段的存在性,并守护保留面不被删除动作牵连。
func assertModelSchemaShape(t *testing.T, payload map[string]any, wantLegacy bool) {
	t.Helper()
	highlight, ok := payload["highlight"].(map[string]any)
	if !ok {
		t.Fatalf("payload 缺 highlight 域: %v", payload)
	}
	scoring, hasScoring := highlight["scoring"].(map[string]any)
	if hasScoring != wantLegacy {
		t.Fatalf("highlight.scoring 存在性=%v,期望 %v", hasScoring, wantLegacy)
	}
	if wantLegacy {
		for _, field := range []string{"provider", "base_url", "model", "timeout_sec", "vision_enabled"} {
			if _, present := scoring[field]; !present {
				t.Fatalf("旧 schema 缺 scoring.%s: %v", field, scoring)
			}
		}
	}
	for _, field := range []string{"analysis_chain", "audio_feature_schema", "analysis", "export"} {
		if _, present := highlight[field]; !present {
			t.Fatalf("保留面 highlight.%s 被牵连删除", field)
		}
	}
	dedup := payload["dedup"].(map[string]any)
	timbre, ok := dedup["audio_timbre"].(map[string]any)
	if !ok {
		t.Fatalf("payload 缺 dedup.audio_timbre: %v", payload)
	}
	if len(timbre) != 2 || timbre["enabled"] == nil || timbre["fallback"] == nil {
		t.Fatalf("audio_timbre 应只保留 enabled/fallback: %v", timbre)
	}
	stem, ok := dedup["stem_separation"].(map[string]any)
	if !ok {
		t.Fatalf("payload 缺 dedup.stem_separation: %v", dedup)
	}
	if _, hasDevice := stem["device"]; hasDevice != wantLegacy {
		t.Fatalf("dedup.stem_separation.device 存在性=%v,期望 %v", hasDevice, wantLegacy)
	}
	for _, field := range []string{"enabled", "model"} {
		if _, present := stem[field]; !present {
			t.Fatalf("保留面 dedup.stem_separation.%s 被牵连删除", field)
		}
	}
	for _, field := range []string{"dsp_coloring", "voice_conversion"} {
		if _, present := dedup[field]; !present {
			t.Fatalf("保留面 dedup.%s 被牵连删除", field)
		}
	}
}

// TestParamLockFreezesRemovedModelFieldsForOldClients 断代删除的锁定线护栏:
// 同一参数源下,旧客户端版本命中锁定线取得含 scoring/device 的完整旧 schema,
// 新版本取得删字段后的 schema;V3 索引命中但 detail 缺失时 fail-closed,不跨轨回退。
//
// 两侧 payload 都直接落库而不走 PutParams:本用例的被测对象是**锁定路由**,不是补全/校验层。
// 删字段前 completeParamsPayload 会从默认表把 scoring 补回新 payload,删字段后
// completeHighlightDomain 又会拒绝旧 payload 里的 scoring——走 PutParams 会让本用例
// 在删除前后各红一次,而真实锁定线取的正是删字段前已入库的历史字节。
func TestParamLockFreezesRemovedModelFieldsForOldClients(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()

	legacyRaw := mustJSON(t, legacyModelSchemaPayload(900))
	if _, err := cli.SET("fengshen-slicer:params:current", core.MarshalStoredParams(1, legacyRaw)); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET("fengshen-slicer:params:hist:1",
		core.MarshalStoredParamsHist(1, legacyRaw, s.Now().Unix(), "legacy-admin")); err != nil {
		t.Fatal(err)
	}

	// 阈值 2.14.4 = 最后一版仍读直连字段的在网客户端
	if r := lockCall(t, s, admin, 1, "2.14.4"); !r.OK {
		t.Fatalf("建立在网旧版本锁定线: %+v", r)
	}

	removedRaw := mustJSON(t, removedModelSchemaPayload(1200))
	if _, err := cli.SET("fengshen-slicer:params:current", core.MarshalStoredParams(2, removedRaw)); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET("fengshen-slicer:params:hist:2",
		core.MarshalStoredParamsHist(2, removedRaw, s.Now().Unix(), "admin")); err != nil {
		t.Fatal(err)
	}

	route := func(clientVer string) (int64, map[string]any) {
		t.Helper()
		row, err := s.GetParamsForClient(ctx(), clientVer)
		if err != nil {
			t.Fatalf("路由 ver=%s: %v", clientVer, err)
		}
		var got map[string]any
		if err := json.Unmarshal(row.Payload, &got); err != nil {
			t.Fatal(err)
		}
		return row.Version, got
	}

	// 不上报版本的存量老客户端 → 0.0.0 → 命中锁定线,旧字段一个不少
	ver, got := route("0.0.0")
	if ver != 1 {
		t.Fatalf("无 ver 应命中锁定线 v1,实得 v%d", ver)
	}
	assertModelSchemaShape(t, got, true)
	if targetDuration(got) != 900 {
		t.Fatalf("锁定线快照被当前线污染: target_duration_sec=%v", targetDuration(got))
	}

	// 闭区间上界本身命中;越过阈值即取删字段后的当前线
	for _, c := range []struct {
		ver        string
		wantVer    int64
		wantLegacy bool
	}{
		{"2.12.13", 1, true},
		{"2.14.4", 1, true},
		{"2.14.5", 2, false},
		{"3.13.0", 2, false},
	} {
		ver, got := route(c.ver)
		if ver != c.wantVer {
			t.Fatalf("ver=%s 应取 v%d,实得 v%d", c.ver, c.wantVer, ver)
		}
		assertModelSchemaShape(t, got, c.wantLegacy)
	}

	// 锁定线只读:当前线换成新 schema 后,快照仍是旧字节
	detail, err := s.GetParamLock(ctx(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var locked map[string]any
	if err := json.Unmarshal(detail.Payload, &locked); err != nil {
		t.Fatal(err)
	}
	assertModelSchemaShape(t, locked, true)

	// 阈值重复 → CONFLICT;来源版本不得 ≤ 已锁版本 → BAD_REQUEST
	if r := lockCall(t, s, admin, 2, "2.14.4"); r.OK || r.Code != core.CodeConflict {
		t.Fatalf("重复阈值应 CONFLICT: %+v", r)
	}
	if r := lockCall(t, s, admin, 1, "3.13.0"); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("锁已锁过的版本应 BAD_REQUEST: %+v", r)
	}

	// 锁索引命中但 detail 缺失:V2 回退 current,且不影响其他锁定线。
	lock2, err := s.CreateParamLock(ctx(), 2, "3.13.0", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if lock2.ID != 2 {
		t.Fatalf("锁 ID 应续号: %+v", lock2)
	}
	if _, err := cli.DEL("fengshen-slicer:params:lock:2"); err != nil {
		t.Fatal(err)
	}
	row, err := s.GetParamsForClient(ctx(), "3.13.0")
	if err != nil || row.Version != 2 {
		t.Fatalf("V2 锁 detail 缺失应回退 current: row=%+v err=%v", row, err)
	}
	if ver, got := route("2.14.4"); ver != 1 {
		t.Fatalf("锁 2 缺失不得影响锁 1 路由: v%d", ver)
	} else {
		assertModelSchemaShape(t, got, true)
	}
}

func TestHistoricalLayoutReadLockAndEncryptedDelivery(t *testing.T) {
	s := testutil.NewServer(t)
	const payload = `{"master":{"scene_threshold":0.3,"legacy_master_unknown":"kept"},"dedup":{"audio_timbre":{"enabled":true,"fallback":"dsp","dsp_coloring":{"legacy_dsp_unknown":"kept"}},"future_dedup":{"keep":true}},"future_domain":{"nested":[1,"two",true]}}`
	testutil.SeedParamsHist(t, s, 4, payload, "legacy-admin")

	history, err := s.GetParamsHistoryDetail(ctx(), 4)
	if err != nil || string(history.Payload) != payload {
		t.Fatalf("历史详情应保留原始内容: detail=%+v err=%v", history, err)
	}
	if _, err := s.CreateParamLock(ctx(), 4, "2.14.4", "admin"); err != nil {
		t.Fatalf("旧结构历史快照应可锁定: %v", err)
	}
	locked, err := s.GetParamLock(ctx(), 1)
	if err != nil || string(locked.Payload) != payload {
		t.Fatalf("锁定快照应保留原始内容: detail=%+v err=%v", locked, err)
	}
	row, err := s.GetParamsForClient(ctx(), "2.14.4")
	if err != nil || row.Version != 4 || string(row.Payload) != payload {
		t.Fatalf("老客户端应命中原始锁定快照: row=%+v err=%v", row, err)
	}
	generated, err := core.GenerateParams(map[string]any{
		"band": true, "target": 100.0, "ver": "2.14.4",
	}, row, "AAAA")
	if err != nil {
		t.Fatalf("旧结构历史快照应可生成下发参数: %v", err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(payload), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(generated, want) {
		t.Fatalf("下发内容不得按当前 UI 清洗或迁移:\n got=%v\nwant=%v", generated, want)
	}

	if _, exists := generated["subtitle"]; exists {
		t.Fatal("旧锁定 payload 不得被补入新 subtitle 域")
	}

	key := []byte("0123456789abcdef0123456789abcdef")
	aad := core.ParamAAD("AAAA", "nonce", row.Version)
	pack, err := core.PackParams(key, generated, aad)
	if err != nil {
		t.Fatal(err)
	}
	var unpacked map[string]any
	if err := core.UnpackParams(key, pack, aad, &unpacked); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(unpacked, want) {
		t.Fatalf("ParamPack 加密封装前后内容应一致:\n got=%v\nwant=%v", unpacked, want)
	}
}
