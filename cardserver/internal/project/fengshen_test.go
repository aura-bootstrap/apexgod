package project

import (
	"strings"
	"testing"

	"fengshen-slicer/cardserver/internal/core"
)

func TestRegistry(t *testing.T) {
	st, err := GetStrategy("fengshen")
	if err != nil || st.Project() != "fengshen" {
		t.Fatalf("fengshen 应已注册: %v", err)
	}
	if _, err := GetStrategy("ghost"); err == nil {
		t.Fatal("未注册项目应报错(映射 PROJECT_UNKNOWN)")
	}
	ps := ListProjects()
	if len(ps) != 1 || ps[0] != "fengshen" {
		t.Fatalf("ListProjects: %v", ps)
	}
}

// TestValidateTaskInfo 校验矩阵(需求 9.2):缺/错 band、target 越界与边界。
func TestValidateTaskInfo(t *testing.T) {
	st := Fengshen{}
	bad := []struct {
		name string
		ti   map[string]any
	}{
		{"nil", nil},
		{"空对象", map[string]any{}},
		{"band 非 bool", map[string]any{"band": "yes", "target": 100.0}},
		{"缺 target", map[string]any{"band": true}},
		{"target 字符串", map[string]any{"band": true, "target": "100"}},
		{"target 非整数", map[string]any{"band": true, "target": 2.5}},
		{"target 0", map[string]any{"band": true, "target": 0.0}},
		{"target 负", map[string]any{"band": true, "target": -3.0}},
		{"target 10000", map[string]any{"band": true, "target": 10000.0}},
	}
	for _, c := range bad {
		if err := st.ValidateTaskInfo(c.ti); err == nil {
			t.Errorf("%s 应拒", c.name)
		}
	}
	good := []map[string]any{
		{"band": true, "target": 1.0},
		{"band": false, "target": 9999.0},
		{"band": true, "target": 100.0},
	}
	for i, ti := range good {
		if err := st.ValidateTaskInfo(ti); err != nil {
			t.Errorf("good[%d] 应过: %v", i, err)
		}
	}
}

const testPayload = `{
	"concat": {"target_length": 3600},
	"clip":   {"min_sec": 1, "max_sec": 5},
	"params": {
		"bar_alpha":  {"min": 30, "max": 60},
		"bar_height": {"min": 2, "max": 5},
		"noise":      {"min": 1, "max": 2}
	}
}`

func row(t *testing.T, payload string) *core.ParamsRow {
	t.Helper()
	return &core.ParamsRow{Version: 7, Payload: []byte(payload)}
}

// TestGenerateParams 三段透传 + band=false 色带置零(需求 10.2)。
func TestGenerateParams(t *testing.T) {
	st := Fengshen{}
	ti := map[string]any{"band": true, "target": 100.0}

	// 缺段报错
	for _, p := range []string{
		`{"clip":{},"params":{}}`,
		`{"concat":{},"params":{}}`,
		`{"concat":{},"clip":{}}`,
	} {
		if _, err := st.GenerateParams(ti, row(t, p)); err == nil {
			t.Fatalf("缺段应报错: %s", p)
		}
	}
	// 段不是对象
	if _, err := st.GenerateParams(ti, row(t, `{"concat":[],"clip":{},"params":{}}`)); err == nil {
		t.Fatal("concat 段非对象应报错")
	}

	// band=true:三段原样透传
	out, err := st.GenerateParams(ti, row(t, testPayload))
	if err != nil {
		t.Fatal(err)
	}
	ba := out["params"].(map[string]any)["bar_alpha"].(map[string]any)
	if ba["min"].(float64) != 30 || ba["max"].(float64) != 60 {
		t.Fatalf("band=true 色带参数不应被改: %v", ba)
	}
	if out["concat"].(map[string]any)["target_length"].(float64) != 3600 {
		t.Fatalf("concat 段透传错: %v", out["concat"])
	}

	// band=false:bar_alpha/bar_height 置零,其余参数不动
	out, err = st.GenerateParams(map[string]any{"band": false, "target": 100.0}, row(t, testPayload))
	if err != nil {
		t.Fatal(err)
	}
	pm := out["params"].(map[string]any)
	for _, k := range []string{"bar_alpha", "bar_height"} {
		m := pm[k].(map[string]any)
		// 置零值是服务端构造的 Go int(非 JSON 反序列化的 float64)
		if m["min"] != 0 || m["max"] != 0 {
			t.Fatalf("band=false %s 应置零: %v", k, m)
		}
	}
	noise := pm["noise"].(map[string]any)
	if noise["min"].(float64) != 1 {
		t.Fatalf("非色带参数不应被改: %v", noise)
	}
	if !strings.Contains(string(row(t, testPayload).Payload), "bar_alpha") {
		t.Fatal("自检:payload 应含 bar_alpha")
	}
}
