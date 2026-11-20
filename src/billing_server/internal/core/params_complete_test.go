// 保存补全集成测试(经真路由):表单保存/粘贴新建/回滚三条写入路径落库的 payload 键完整。
package core_test

import (
	"encoding/json"
	"os"
	"testing"

	"fengshen-slicer/billingserver/internal/testutil"
)

// paramsDoc 解析 GET /admin/params 的响应体(即库内 payload 全文)。
func paramsDoc(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("payload 解析失败: %v (%s)", err, raw)
	}
	return m
}

// paramsAt 取嵌套字段;不存在即测试失败。
func paramsAt(t *testing.T, doc map[string]any, path ...string) any {
	t.Helper()
	var cur any = doc
	for _, k := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("路径 %v 中断于 %s: %#v", path, k, cur)
		}
		cur, ok = obj[k]
		if !ok {
			t.Fatalf("缺键 %v", path)
		}
	}
	return cur
}

func paramsLeaves(m map[string]any, prefix string, out map[string]bool) {
	for k, v := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if child, ok := v.(map[string]any); ok {
			paramsLeaves(child, p, out)
			continue
		}
		out[p] = true
	}
}

// paramsAssertCoversDefaults 断言 doc 的叶键覆盖默认值表全部叶键(完整不留缺项)。
func paramsAssertCoversDefaults(t *testing.T, doc map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("params_defaults.json")
	if err != nil {
		t.Fatalf("读默认值表失败: %v", err)
	}
	var def map[string]any
	if err := json.Unmarshal(raw, &def); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	paramsLeaves(def, "", want)
	got := map[string]bool{}
	paramsLeaves(doc, "", got)
	for p := range want {
		if !got[p] {
			t.Errorf("补全后缺键: %s", p)
		}
	}
}

func TestPutParamsCompletesToFullSchema(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	// 首配:只显式提交一个键 → 其余键以默认值补齐(粘贴残缺 JSON 的场景)
	r := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"payload": map[string]any{
			"master": map[string]any{"assembly": map[string]any{"target_duration_sec": 1200.0}},
		},
	})
	if !r.OK || r.ParamVersion != 1 {
		t.Fatalf("首配应 v1: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !r.OK {
		t.Fatalf("GET params: %+v", r)
	}
	doc := paramsDoc(t, r.Message)
	if v := paramsAt(t, doc, "master", "assembly", "target_duration_sec"); v != 1200.0 {
		t.Errorf("显式值应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "master", "cropping", "mode"); v != "shuffle" {
		t.Errorf("缺项应补默认值,得 %#v", v)
	}
	if v := paramsAt(t, doc, "dedup", "soft_glow", "probability"); v != 0.5 {
		t.Errorf("缺项应补默认值,得 %#v", v)
	}
	if v := paramsAt(t, doc, "master", "avoid_bad_frames"); v != true {
		t.Errorf("缺项应补 R15.13 档默认值,得 %#v", v)
	}
	paramsAssertCoversDefaults(t, doc)

	// 二版:只给 master.cropping 补丁 → 其余键取当前已存值(首配里写入的值不丢),仍完整
	r = adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"base_version": 1,
		"payload": map[string]any{
			"master": map[string]any{"cropping": map[string]any{"mode": "window"}},
		},
	})
	if !r.OK || r.ParamVersion != 2 {
		t.Fatalf("二版应 v2: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	doc = paramsDoc(t, r.Message)
	if v := paramsAt(t, doc, "master", "cropping", "mode"); v != "window" {
		t.Errorf("补丁值应生效,得 %#v", v)
	}
	if v := paramsAt(t, doc, "master", "assembly", "target_duration_sec"); v != 1200.0 {
		t.Errorf("未提交键应保留当前值,得 %#v", v)
	}
	paramsAssertCoversDefaults(t, doc)

	// 历史行同样完整(版本管理页直接查看/对比即是完整配置)
	r = adminCall(t, s, "GET", "/admin/params/history/1", admin, nil)
	if !r.OK {
		t.Fatalf("历史详情: %+v", r)
	}
	var detail struct {
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(r.Message), &detail); err != nil {
		t.Fatal(err)
	}
	paramsAssertCoversDefaults(t, detail.Payload)

	// 回滚到 v1 → 新版本 v3,payload 为补全后的 v1(缺项已补,值不变)
	r = adminCall(t, s, "POST", "/admin/params/rollback", admin, map[string]any{"version": 1})
	if !r.OK || r.ParamVersion != 3 {
		t.Fatalf("回滚应产生 v3: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	doc = paramsDoc(t, r.Message)
	if v := paramsAt(t, doc, "master", "assembly", "target_duration_sec"); v != 1200.0 {
		t.Errorf("回滚后应复原 v1 的值,得 %#v", v)
	}
	if v := paramsAt(t, doc, "master", "cropping", "mode"); v != "shuffle" {
		t.Errorf("回滚后应复原 v1 的值,得 %#v", v)
	}
	paramsAssertCoversDefaults(t, doc)
}

// 动态扩展键(老客户端过渡期的旧结构/未知域)在补全后原样保留。
func TestPutParamsCompletionPreservesLegacyKeys(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	r := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"payload": map[string]any{
			"concat":  map[string]any{"target_length": 900.0},
			"clip":    map[string]any{"mode": "shuffle"},
			"params":  map[string]any{"noise_strength": map[string]any{"min": 1.0, "max": 3.0}},
			"unknown": map[string]any{"enabled": true},
		},
	})
	if !r.OK || r.ParamVersion != 1 {
		t.Fatalf("旧结构 payload 应可保存: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	doc := paramsDoc(t, r.Message)
	// 旧键逐项保留(老客户端读锁定线仍认)
	if v := paramsAt(t, doc, "concat", "target_length"); v != 900.0 {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "clip", "mode"); v != "shuffle" {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "params", "noise_strength", "min"); v != 1.0 {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "unknown", "enabled"); v != true {
		t.Errorf("未知域应透传,得 %#v", v)
	}
	// 旧 Schema 保持旧 master/clip 边界，不补入最新 master 剪辑字段。
	if _, exists := doc["master"].(map[string]any)["cropping"]; exists {
		t.Fatalf("旧 clip 文档不得长出 master.cropping: %v", doc["master"])
	}
	if v := paramsAt(t, doc, "clip", "cropping", "mode"); v != "shuffle" {
		t.Errorf("旧 Schema 缺项应按旧默认值补全,得 %#v", v)
	}
}
