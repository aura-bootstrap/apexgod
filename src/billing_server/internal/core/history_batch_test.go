// 批次自动累加 + 参数历史/回滚 + 机器码大小写互通(DDB 集成测试)。
package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// ---- 批次自动累加 ----

func TestBatchAutoAssign(t *testing.T) {
	s := testutil.NewServer(t)
	if n, err := s.BatchNext(ctx()); err != nil || n != 1 {
		t.Fatalf("初始 next 应为 1,得 %d (%v)", n, err)
	}
	// 缺省 batch → 服务端分配 1
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, ValidDays: 1, Actor: "t"})
	if err != nil {
		t.Fatalf("缺省 batch 应自动分配: %v", err)
	}
	c, err := s.GetCard(ctx(), keys[0])
	if err != nil || c.Batch != "1" {
		t.Fatalf("自动批次应为 1,得 %q (%v)", c.Batch, err)
	}
	if n, _ := s.BatchNext(ctx()); n != 2 {
		t.Fatalf("分配后 next 应为 2,得 %d", n)
	}
	// 显式纯数字大于计数器 → 跟进
	if _, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "5", ValidDays: 1, Actor: "t"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.BatchNext(ctx()); n != 6 {
		t.Fatalf("数字批次 5 后 next 应为 6,得 %d", n)
	}
	// 显式非数字 → 计数器不动
	if _, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "online-smoke", ValidDays: 1, Actor: "t"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.BatchNext(ctx()); n != 6 {
		t.Fatalf("非数字批次不应动计数器,得 next=%d", n)
	}
	// 显式数字 ≤ 计数器 → 原样使用、计数器不动
	keys, _ = s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "3", ValidDays: 1, Actor: "t"})
	c, _ = s.GetCard(ctx(), keys[0])
	if c.Batch != "3" {
		t.Fatalf("显式 3 应原样,得 %q", c.Batch)
	}
	if n, _ := s.BatchNext(ctx()); n != 6 {
		t.Fatalf("显式小数字不应回退计数器,得 next=%d", n)
	}
}

// ---- 机器码大小写互通 ----

func TestMachineCaseInterop(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	lower := strings.Repeat("ab", 32)
	upper := strings.ToUpper(lower)

	// 归一化 canonical=大写
	got, err := core.NormalizeMachineHash(lower)
	if err != nil || got != upper {
		t.Fatalf("归一化应大写: %q (%v)", got, err)
	}
	// 小写激活 → 大写 verify 通(库内旧小写行同理兼容)
	if _, err := s.Activate(ctx(), auth(key, lower), "user"); err != nil {
		t.Fatalf("小写激活应通过: %v", err)
	}
	if _, err := s.Verify(ctx(), auth(key, upper)); err != nil {
		t.Fatalf("大写 verify 应通过: %v", err)
	}
	// 列表过滤大小写不敏感
	for _, m := range []string{upper, lower} {
		list, err := s.ListCards(ctx(), core.CardFilter{Machine: m})
		if err != nil || len(list.Cards) != 1 {
			t.Fatalf("machine=%s 过滤应命中 1 张,得 %d (%v)", m, len(list.Cards), err)
		}
	}
}

// ---- 参数历史与回滚 ----

func TestParamsHistoryAndRollback(t *testing.T) {
	s := testutil.NewServer(t)
	p1 := currentParamsJSON(t, 900)
	v1, err := s.PutParams(ctx(), p1, "admin", 0, core.ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("首配应 v1,得 %d (%v)", v1, err)
	}
	p2 := currentParamsJSON(t, 1000)
	v2, err := s.PutParams(ctx(), p2, "root", v1, core.ConfigTrackV2)
	if err != nil || v2 != 2 {
		t.Fatalf("二版应 v2,得 %d (%v)", v2, err)
	}
	hist, err := s.ParamsHistory(ctx(), core.ConfigTrackV2)
	if err != nil || len(hist) != 2 {
		t.Fatalf("历史应 2 条,得 %d (%v)", len(hist), err)
	}
	if hist[0].Version != 2 || hist[0].Actor != "root" || hist[1].Version != 1 {
		t.Fatalf("历史应新→旧且带 actor,得 %+v", hist)
	}
	// 历史详情:补全后的完整 payload(显式值保留 + 缺项补齐) + 元数据
	d, err := s.GetParamsHistoryDetail(ctx(), 2, core.ConfigTrackV2)
	if err != nil || d.Version != 2 || d.Actor != "root" {
		t.Fatalf("详情应带 payload 与 actor,得 %+v (%v)", d, err)
	}
	if d.SavedAt <= 0 {
		t.Fatalf("详情应带 saved_at,得 %+v", d)
	}
	hdoc := paramsDoc(t, string(d.Payload))
	if v := paramsAt(t, hdoc, "master", "assembly", "target_duration_sec"); v != 1000.0 {
		t.Errorf("历史 payload 应保留显式值,得 %#v", v)
	}
	paramsAssertCoversDefaults(t, hdoc)
	// 不存在/非法版本即拒
	if _, err := s.GetParamsHistoryDetail(ctx(), 99, core.ConfigTrackV2); err == nil {
		t.Fatal("读取不存在历史详情应报错")
	}
	if _, err := s.GetParamsHistoryDetail(ctx(), 0, core.ConfigTrackV2); err == nil {
		t.Fatal("version<1 应报错")
	}
	// 回滚到 v1 → 新版本 v3,payload 复原为补全后的 v1(缺项已补,值不变)
	v3, err := s.RollbackParams(ctx(), 1, "root", core.ConfigTrackV2)
	if err != nil || v3 != 3 {
		t.Fatalf("回滚应产生 v3,得 %d (%v)", v3, err)
	}
	d1, err := s.GetParamsHistoryDetail(ctx(), 1, core.ConfigTrackV2)
	if err != nil {
		t.Fatalf("读 v1 详情: %v", err)
	}
	row, err := s.GetParams(ctx(), core.ConfigTrackV2)
	if err != nil || string(row.Payload) != string(d1.Payload) {
		t.Fatalf("回滚后 payload 应复原为 v1,得 %s (%v)", row.Payload, err)
	}
	rdoc := paramsDoc(t, string(row.Payload))
	if v := paramsAt(t, rdoc, "master", "assembly", "target_duration_sec"); v != 900.0 {
		t.Errorf("回滚后应复原 v1 的显式值,得 %#v", v)
	}
	paramsAssertCoversDefaults(t, rdoc)
	hist, _ = s.ParamsHistory(ctx(), core.ConfigTrackV2)
	if len(hist) != 3 || hist[0].Version != 3 {
		t.Fatalf("回滚应留新历史行,得 %+v", hist)
	}
	// 不存在的历史版本即拒
	if _, err := s.RollbackParams(ctx(), 99, "root", core.ConfigTrackV2); err == nil {
		t.Fatal("回滚不存在版本应报错")
	}
}

// ---- 保存补全保留动态/旧结构扩展键 ----

func TestParamsCompleteKeepsDynamicAndLegacyKeys(t *testing.T) {
	s := testutil.NewServer(t)
	payload := currentParamsPayload(900)
	payload["dedup"].(map[string]any)["curves_enable"] = true
	payload["future_domain"] = map[string]any{"arbitrary": []any{1.0, "two", true}}
	raw := mustJSON(t, payload)
	v1, err := s.PutParams(ctx(), raw, "admin", 0, core.ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("动态配置首配失败: version=%d err=%v", v1, err)
	}
	// 补全不吞扩展键:动态域/未知域原样保留,同时七域完整
	d, err := s.GetParamsHistoryDetail(ctx(), v1, core.ConfigTrackV2)
	if err != nil {
		t.Fatalf("历史详情: %v", err)
	}
	doc := paramsDoc(t, string(d.Payload))
	if v := paramsAt(t, doc, "dedup", "curves_enable"); v != true {
		t.Errorf("动态键应保留,得 %#v", v)
	}
	fd := paramsAt(t, doc, "future_domain", "arbitrary")
	if arr, ok := fd.([]any); !ok || len(arr) != 3 {
		t.Errorf("未知域应透传,得 %#v", fd)
	}
	paramsAssertCoversDefaults(t, doc)

	// 旧结构历史回滚:旧键保留 + 缺项按「当前值 → 默认值」补齐
	legacy := `{"concat":{"target_length":900},"clip":{"mode":"shuffle"},"params":{"noise_strength":{"min":1,"max":3}},"unknown":{"enabled":true}}`
	testutil.SeedParamsHist(t, s, 9, legacy, "admin")
	v2, err := s.RollbackParams(ctx(), 9, "root", core.ConfigTrackV2)
	if err != nil || v2 != 2 {
		t.Fatalf("旧结构历史应可回滚: version=%d err=%v", v2, err)
	}
	row, err := s.GetParams(ctx(), core.ConfigTrackV2)
	if err != nil || row.Version != 2 {
		t.Fatalf("旧结构回滚后应为当前配置: row=%+v err=%v", row, err)
	}
	rdoc := paramsDoc(t, string(row.Payload))
	if v := paramsAt(t, rdoc, "concat", "target_length"); v != 900.0 {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, rdoc, "clip", "mode"); v != "shuffle" {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, rdoc, "params", "noise_strength", "min"); v != 1.0 {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, rdoc, "unknown", "enabled"); v != true {
		t.Errorf("未知域应透传,得 %#v", v)
	}
	// 七域补齐:未在旧结构出现的键取回滚前当前值(v1 显式 900 / full)
	if v := paramsAt(t, rdoc, "master", "assembly", "target_duration_sec"); v != 900.0 {
		t.Errorf("缺项应取当前值,得 %#v", v)
	}
	if v := paramsAt(t, rdoc, "clip", "cropping", "mode"); v != "full" {
		t.Errorf("缺项应取当前值,得 %#v", v)
	}
	paramsAssertCoversDefaults(t, rdoc)
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
