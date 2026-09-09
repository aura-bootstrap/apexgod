package core

import (
	"strings"
	"testing"
)

// params_gen_test.go 由原 internal/project/fengshen_test.go 迁入(去 project 重构 remove-project-concept)。
// 删去 TestRegistry(GetStrategy/ListProjects/Project() 随插件注册表一并移除);
// ValidateTaskInfo/GenerateParams 由 Fengshen 方法改为 core 包级函数,helper row→paramsRow(避与 params.go 局部名混淆);
// 断言逻辑与 P2 剧名 "project" 透传一字未改。

// TestValidateTaskInfo 校验矩阵(需求 9.2):缺/错 band、target 越界与边界。
func TestValidateTaskInfo(t *testing.T) {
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
		if err := ValidateTaskInfo(c.ti); err == nil {
			t.Errorf("%s 应拒", c.name)
		}
	}
	good := []map[string]any{
		{"band": true, "target": 1.0},
		{"band": false, "target": 9999.0},
		{"band": true, "target": 100.0},
	}
	for i, ti := range good {
		if err := ValidateTaskInfo(ti); err != nil {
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

func paramsRow(t *testing.T, payload string) *ParamsRow {
	t.Helper()
	return &ParamsRow{Version: 7, Payload: []byte(payload)}
}

// TestGenerateParams 三段透传 + band=false 色带置零(需求 10.2) + 按卡收窄水印。
func TestGenerateParams(t *testing.T) {
	ti := map[string]any{"band": true, "target": 100.0}
	const cardA = "AAAA-BBBB-CCCC-DDDD"

	// 缺段报错
	for _, p := range []string{
		`{"clip":{},"params":{}}`,
		`{"concat":{},"params":{}}`,
		`{"concat":{},"clip":{}}`,
	} {
		if _, err := GenerateParams(ti, paramsRow(t, p), cardA); err == nil {
			t.Fatalf("缺段应报错: %s", p)
		}
	}
	// 段不是对象
	if _, err := GenerateParams(ti, paramsRow(t, `{"concat":[],"clip":{},"params":{}}`), cardA); err == nil {
		t.Fatal("concat 段非对象应报错")
	}

	// band=true:concat/clip 原样透传;params 区间按卡收窄(仍在原区间内)
	out, err := GenerateParams(ti, paramsRow(t, testPayload), cardA)
	if err != nil {
		t.Fatal(err)
	}
	ba := out["params"].(map[string]any)["bar_alpha"].(map[string]any)
	lo, hi := ba["min"].(float64), ba["max"].(float64)
	if lo < 30 || hi > 60 || lo >= hi {
		t.Fatalf("收窄后应在 [30,60] 内且 min<max: %v", ba)
	}
	if lo == 30 && hi == 60 {
		t.Fatalf("区间应收窄(水印未生效): %v", ba)
	}
	if out["concat"].(map[string]any)["target_length"].(float64) != 3600 {
		t.Fatalf("concat 段透传错: %v", out["concat"])
	}

	// 水印确定性:同授权码两次下发一致
	out2, _ := GenerateParams(ti, paramsRow(t, testPayload), cardA)
	ba2 := out2["params"].(map[string]any)["bar_alpha"].(map[string]any)
	if ba2["min"] != ba["min"] || ba2["max"] != ba["max"] {
		t.Fatal("同授权码应确定性一致")
	}
	// 异授权码可区分(溯源):换授权码后区间不同的概率极高;遍历几张授权码至少见到一组不同
	differ := false
	for _, ck := range []string{"BBBB-1111-2222-3333", "CCCC-4444-5555-6666", "DDDD-7777-8888-9999"} {
		o, _ := GenerateParams(ti, paramsRow(t, testPayload), ck)
		b := o["params"].(map[string]any)["bar_alpha"].(map[string]any)
		if b["min"] != ba["min"] || b["max"] != ba["max"] {
			differ = true
		}
	}
	if !differ {
		t.Fatal("异授权码下发区间应可区分(水印粒度不足)")
	}

	// band=false:bar_alpha/bar_height 置零(置零后 max<=min,水印跳过不动),其余参数仍收窄
	out, err = GenerateParams(map[string]any{"band": false, "target": 100.0}, paramsRow(t, testPayload), cardA)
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
	nlo, nhi := noise["min"].(float64), noise["max"].(float64)
	if nlo < 1 || nhi > 2 || nlo >= nhi {
		t.Fatalf("noise 应在 [1,2] 内收窄: %v", noise)
	}
	if !strings.Contains(string(paramsRow(t, testPayload).Payload), "bar_alpha") {
		t.Fatal("自检:payload 应含 bar_alpha")
	}
}

// TestGenerateParamsFullPassthrough 全量配置透传:encode/colors/texts/env 及顶层字段
// 原样下发(客户端按本地界面开启机制取舍);核心三段仍必需且须为对象。
// 注意:顶层 "project" 是切片器的剧集/作品名配置字段(P2),与已移除的多租户项目号无关,必须原样透传。
func TestGenerateParamsFullPassthrough(t *testing.T) {
	ti := map[string]any{"band": true, "target": 100.0}
	const full = `{
		"project": "某项目", "src_dir": "D:\\素材",
		"concurrency": {
			"task_workers": 2,
			"version_workers": 3,
			"ffmpeg_decoder_threads": 4,
			"ffmpeg_filter_threads": 5,
			"ffmpeg_filter_complex_threads": 6,
			"ffmpeg_encoder_threads": 7
		},
		"concat": {"target_length": 900},
		"clip":   {"mode": "full"},
		"params": {"bar_alpha": {"min": 30, "max": 60}},
		"encode": {"codec": "h264_nvenc", "bitrate": "4000k"},
		"colors": {"bar": ["0x00FF00"], "top_font": ["white"]},
		"texts":  {"top": ["a"], "scroll": ["b"]},
		"env":    {"font": "C:\\Windows\\Fonts\\msyh.ttc", "proxy": "http://127.0.0.1:7897"}
	}`
	out, err := GenerateParams(ti, paramsRow(t, full), "AAAA-BBBB-CCCC-DDDD")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"project", "src_dir", "concurrency", "encode", "colors", "texts", "env"} {
		if _, ok := out[k]; !ok {
			t.Fatalf("全量配置段 %s 应透传: %v", k, out)
		}
	}
	if out["encode"].(map[string]any)["codec"] != "h264_nvenc" {
		t.Fatalf("encode 透传错: %v", out["encode"])
	}
	if out["colors"].(map[string]any)["bar"].([]any)[0] != "0x00FF00" {
		t.Fatalf("colors 透传错: %v", out["colors"])
	}
	concurrency := out["concurrency"].(map[string]any)
	want := map[string]float64{
		"task_workers": 2, "version_workers": 3,
		"ffmpeg_decoder_threads": 4, "ffmpeg_filter_threads": 5,
		"ffmpeg_filter_complex_threads": 6, "ffmpeg_encoder_threads": 7,
	}
	for key, value := range want {
		if concurrency[key] != value {
			t.Fatalf("并发参数 %s 透传错: %v", key, concurrency)
		}
	}
}
