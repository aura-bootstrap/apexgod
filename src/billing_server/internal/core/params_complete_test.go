// 保存补全集成测试(经真路由):表单保存/粘贴新建/回滚三条写入路径落库的 payload 键完整。
package core_test

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"

	"fengshen-slicer/billingserver/internal/core"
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
	if v := paramsAt(t, doc, "master", "bad_frame_avoidance", "avoid_bad_frames"); v != true {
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

// 动态扩展键(老客户端过渡期的旧结构/未知域)在通用补全后原样保留。
func TestPutParamsCompletionPreservesExtraKeys(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	r := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"payload": map[string]any{
			"concat": map[string]any{"target_length": 900.0},
			"clip": map[string]any{
				"mode":        "window",
				"bookends":    map[string]any{"enabled": true, "head_sec": 2.0},
				"future_clip": "kept",
			},
			"params":  map[string]any{"noise_strength": map[string]any{"min": 1.0, "max": 3.0}},
			"unknown": map[string]any{"enabled": true},
		},
	})
	if !r.OK || r.ParamVersion != 1 {
		t.Fatalf("带扩展键的 payload 应可保存: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	doc := paramsDoc(t, r.Message)
	// 旧键与 clip 扩展键逐项保留,通用补全不得删除额外配置。
	if v := paramsAt(t, doc, "concat", "target_length"); v != 900.0 {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "clip", "mode"); v != "window" {
		t.Errorf("clip 自有值应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "clip", "bookends", "enabled"); v != true {
		t.Errorf("clip.bookends 应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "clip", "bookends", "head_sec"); v != 2.0 {
		t.Errorf("clip.bookends 额外字段应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "clip", "future_clip"); v != "kept" {
		t.Errorf("clip 未知字段应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "params", "noise_strength", "min"); v != 1.0 {
		t.Errorf("旧结构键应保留,得 %#v", v)
	}
	if v := paramsAt(t, doc, "unknown", "enabled"); v != true {
		t.Errorf("未知域应透传,得 %#v", v)
	}
	// master 始终由通用默认表补齐,既不把 clip 转成 master,也不反向补 clip 专用默认值。
	if v := paramsAt(t, doc, "master", "cropping", "mode"); v != "shuffle" {
		t.Errorf("master 缺项应按通用默认值补全,得 %#v", v)
	}
	if _, exists := doc["clip"].(map[string]any)["cropping"]; exists {
		t.Fatalf("clip 不得使用已删除的专用默认值补全: %v", doc["clip"])
	}
}

// 全量新增与回滚共用同一条覆盖链:旧 current 只参与乐观锁,不参与内容补全。
func TestFullParamsReplaceAndRollbackIgnoreCurrent(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)

	legacyCurrent := currentParamsPayload(900)
	legacyCurrent["clip"] = map[string]any{"mode": "window", "bookends": map[string]any{"enabled": true}}
	legacyCurrent["stale_domain"] = map[string]any{"old": true}
	legacyCurrent["dedup"].(map[string]any)["audio_timbre"] = map[string]any{
		"dsp_coloring": map[string]any{"reverb_probability": 0.4},
	}
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	if _, err := cli.SET("fengshen-slicer:params:current", core.MarshalStoredParams(65, mustJSON(t, legacyCurrent))); err != nil {
		t.Fatal(err)
	}

	desired := currentParamsPayload(1500)
	desired["versions_per_process"] = 2.0
	r := adminCall(t, s, "PUT", "/admin/params/full", admin, map[string]any{
		"base_version": 65, "payload": desired,
	})
	if !r.OK || r.ParamVersion != 66 {
		t.Fatalf("全量新增应由 v65 生成 v66: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !r.OK || r.ParamVersion != 66 {
		t.Fatalf("读取全量新版本: %+v", r)
	}
	current66 := paramsDoc(t, r.Message)
	if v := paramsAt(t, current66, "master", "assembly", "target_duration_sec"); v != 1500.0 {
		t.Errorf("显式全量值应保留,得 %#v", v)
	}
	if v := paramsAt(t, current66, "versions_per_process"); v != 2.0 {
		t.Errorf("全量额外字段应保留,得 %#v", v)
	}
	for _, key := range []string{"clip", "stale_domain"} {
		if _, exists := current66[key]; exists {
			t.Errorf("旧 current 的 %s 不得回灌", key)
		}
	}
	timbre := current66["dedup"].(map[string]any)["audio_timbre"].(map[string]any)
	for _, key := range []string{"dsp_coloring", "stem_separation", "voice_conversion"} {
		if _, exists := timbre[key]; exists {
			t.Errorf("旧 current 的音色嵌套 %s 不得回灌", key)
		}
	}
	paramsAssertCoversDefaults(t, current66)

	r = adminCall(t, s, "GET", "/admin/params/history/66", admin, nil)
	var detail66 struct {
		Payload map[string]any `json:"payload"`
	}
	if !r.OK || json.Unmarshal([]byte(r.Message), &detail66) != nil || !reflect.DeepEqual(detail66.Payload, current66) {
		t.Fatalf("v66 历史应与当前全量内容一致: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/audit?card_key=__params__", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "params_update") || !strings.Contains(r.Message, `"version=66"`) {
		t.Fatalf("全量新增应落版本审计: %+v", r)
	}

	stale := currentParamsPayload(1700)
	r = adminCall(t, s, "PUT", "/admin/params/full", admin, map[string]any{
		"base_version": 65, "payload": stale,
	})
	if r.OK || r.Code != core.CodeConflict {
		t.Fatalf("全量接口陈旧 base_version 应 CONFLICT: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	if r.ParamVersion != 66 || !strings.Contains(r.Message, `"target_duration_sec":1500`) {
		t.Fatalf("冲突不得改写 v66: %+v", r)
	}

	next := currentParamsPayload(1600)
	next["future_domain"] = map[string]any{"from_current": true}
	r = adminCall(t, s, "PUT", "/admin/params/full", admin, map[string]any{
		"base_version": 66, "payload": next,
	})
	if !r.OK || r.ParamVersion != 67 {
		t.Fatalf("第二次全量新增应生成 v67: %+v", r)
	}
	r = adminCall(t, s, "POST", "/admin/params/rollback", admin, map[string]any{"version": 66})
	if !r.OK || r.ParamVersion != 68 {
		t.Fatalf("回滚 v66 应生成 v68: %+v", r)
	}
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	rolledBack := paramsDoc(t, r.Message)
	if !reflect.DeepEqual(rolledBack, current66) {
		t.Errorf("回滚应只恢复 v66,不得混入 v67:\n got=%v\nwant=%v", rolledBack, current66)
	}
	if _, exists := rolledBack["future_domain"]; exists {
		t.Error("回滚不得保留当前 v67 的额外域")
	}
	r = adminCall(t, s, "GET", "/admin/audit?card_key=__params__", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "params_rollback") || !strings.Contains(r.Message, "from_version=66") {
		t.Fatalf("全量回滚应落来源版本审计: %+v", r)
	}
}
