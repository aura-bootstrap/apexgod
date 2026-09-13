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
		"noise_strength": {"min": 1, "max": 3}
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

	// band=false:六开关置否 + 色带/文字区间置零(置零后 max<=min,水印跳过不动),其余参数仍收窄
	out, err = GenerateParams(map[string]any{"band": false, "target": 100.0}, paramsRow(t, testPayload), cardA)
	if err != nil {
		t.Fatal(err)
	}
	pm := out["params"].(map[string]any)
	for _, k := range []string{"bar_alpha", "bar_height",
		"bar_top_alpha", "bar_top_height", "bar_bottom_alpha", "bar_bottom_height",
		"bar_top_width", "bar_bottom_width",
		"top_font_size", "scroll_font_size", "top_scroll_speed", "scroll_speed",
		"top_font_stroke", "scroll_font_stroke"} {
		m := pm[k].(map[string]any)
		// 置零值是服务端构造的 Go int(非 JSON 反序列化的 float64)
		if m["min"] != 0 || m["max"] != 0 {
			t.Fatalf("band=false %s 应置零: %v", k, m)
		}
	}
	for _, k := range []string{"band_top_enable", "band_bottom_enable",
		"top_title_enable", "top_scroll_enable", "bottom_scroll_enable", "bottom_title_enable"} {
		if v, ok := pm[k].(bool); !ok || v {
			t.Fatalf("band=false %s 应为 false: %v", k, pm[k])
		}
	}
	ns := pm["noise_strength"].(map[string]any)
	nlo, nhi := ns["min"].(float64), ns["max"].(float64)
	if nlo < 1 || nhi > 3 || nlo >= nhi {
		t.Fatalf("noise_strength 应在 [1,3] 内收窄: %v", ns)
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

// TestGenerateParamsAutoSwitches 自动开关两枚独立:concurrency.auto_concurrency 只控并发六项,
// encode.auto_encode 只控 codec/preset/gpu_chain;timeout 始终跟随实际生效的版本并发数。
// 未上报 hw 快照时两开关都失效,全部走参数库固定值。
func TestGenerateParamsAutoSwitches(t *testing.T) {
	// 强机快照:NVENC 实测 + OpenCL 可用 + 24 线程 + 内存充足 + 低负载 → 指派并发应高于固定值 3
	hw := map[string]any{
		"cpu_model": "i9-14900T", "gpu_model": "NVIDIA GeForce RTX 4060 Ti",
		"cpu_usage": 10.0, "gpu_usage": 5.0, "cpu_usage_avg": 10.0,
		"mem_free_mb": 30000.0, "mem_total_mb": 32768.0, "cpu_threads": 24.0,
		"encoder": "nvenc", "opencl": true,
	}
	payload := func(autoConc, autoEnc bool) string {
		return `{
			"concurrency": {
				"auto_concurrency": ` + boolStr(autoConc) + `,
				"task_workers": 1, "version_workers": 3,
				"ffmpeg_decoder_threads": 4, "ffmpeg_filter_threads": 5,
				"ffmpeg_filter_complex_threads": 6, "ffmpeg_encoder_threads": 7
			},
			"encode": {"auto_encode": ` + boolStr(autoEnc) + `,
				"codec": "libx264", "preset": "medium", "timeout": 900, "gpu_chain": false},
			"concat": {"target_length": 900},
			"clip":   {"mode": "full"},
			"params": {"bar_alpha": {"min": 30, "max": 60}}
		}`
	}
	ti := map[string]any{"band": true, "target": 100.0, "hw": hw}
	const card = "AAAA-BBBB-CCCC-DDDD"

	enc := func(out map[string]any) map[string]any { return out["encode"].(map[string]any) }
	conc := func(out map[string]any) map[string]any { return out["concurrency"].(map[string]any) }

	// ① 双开:并发六项被指派覆盖,编码方案被覆盖,timeout = 1800×指派 version_workers
	out, err := GenerateParams(ti, paramsRow(t, payload(true, true)), card)
	if err != nil {
		t.Fatal(err)
	}
	vw, ok := conc(out)["version_workers"].(int)
	if !ok || vw <= 3 {
		t.Fatalf("双开应指派高于固定值的并发: %v", conc(out))
	}
	if conc(out)["auto_concurrency"] != true {
		t.Fatalf("双开应标记 auto_concurrency: %v", conc(out))
	}
	if enc(out)["codec"] != "h264_nvenc" || enc(out)["gpu_chain"] != true {
		t.Fatalf("双开应下发硬编+GPU链: %v", enc(out))
	}
	if enc(out)["timeout"] != baseTimeoutSec*vw {
		t.Fatalf("timeout 应随指派并发放大: got %v want %d", enc(out)["timeout"], baseTimeoutSec*vw)
	}

	// ② 仅自动并发:并发被指派;codec/preset/gpu_chain 保持参数库固定值;timeout 仍随指派放大
	out, err = GenerateParams(ti, paramsRow(t, payload(true, false)), card)
	if err != nil {
		t.Fatal(err)
	}
	vw2, ok := conc(out)["version_workers"].(int)
	if !ok || vw2 <= 3 {
		t.Fatalf("仅自动并发应指派并发: %v", conc(out))
	}
	if enc(out)["codec"] != "libx264" || enc(out)["preset"] != "medium" || enc(out)["gpu_chain"] != false {
		t.Fatalf("仅自动并发时编码应走固定值: %v", enc(out))
	}
	if enc(out)["timeout"] != baseTimeoutSec*vw2 {
		t.Fatalf("仅自动并发时 timeout 仍应随指派并发放大: got %v want %d", enc(out)["timeout"], baseTimeoutSec*vw2)
	}

	// ③ 仅自动编码:并发六项保持固定 3;编码方案被指派;timeout = 1800×固定 version_workers
	out, err = GenerateParams(ti, paramsRow(t, payload(false, true)), card)
	if err != nil {
		t.Fatal(err)
	}
	if conc(out)["version_workers"] != 3.0 {
		t.Fatalf("仅自动编码时并发应保持固定值: %v", conc(out))
	}
	if conc(out)["auto_concurrency"] != false {
		t.Fatalf("仅自动编码不应翻转 auto_concurrency: %v", conc(out))
	}
	if enc(out)["codec"] != "h264_nvenc" || enc(out)["gpu_chain"] != true {
		t.Fatalf("仅自动编码应下发硬编+GPU链: %v", enc(out))
	}
	if enc(out)["timeout"] != baseTimeoutSec*3 {
		t.Fatalf("仅自动编码时 timeout 应按固定并发 3 折算: got %v want %d", enc(out)["timeout"], baseTimeoutSec*3)
	}

	// ④ 双关:全部透传,timeout 不动
	out, err = GenerateParams(ti, paramsRow(t, payload(false, false)), card)
	if err != nil {
		t.Fatal(err)
	}
	if conc(out)["version_workers"] != 3.0 || enc(out)["codec"] != "libx264" ||
		enc(out)["timeout"] != 900.0 || enc(out)["gpu_chain"] != false {
		t.Fatalf("双关应原样透传: conc=%v enc=%v", conc(out), enc(out))
	}

	// ⑤ 双开但未上报 hw(旧客户端):回退固定值,timeout 不动
	out, err = GenerateParams(map[string]any{"band": true, "target": 100.0},
		paramsRow(t, payload(true, true)), card)
	if err != nil {
		t.Fatal(err)
	}
	if conc(out)["version_workers"] != 3.0 || enc(out)["codec"] != "libx264" || enc(out)["timeout"] != 900.0 {
		t.Fatalf("未上报 hw 应回退固定值: conc=%v enc=%v", conc(out), enc(out))
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// TestGenerateParamsLayerToggles 四文字层开关:透传 / 旧 payload 派生 / 显式 false 不覆盖。
func TestGenerateParamsLayerToggles(t *testing.T) {
	ti := map[string]any{"band": true, "target": 100.0}

	// 新 payload 带四开关:原样透传(含显式 false)
	const newPayload = `{
		"concat": {"target_length": 3600}, "clip": {"min_sec": 1},
		"params": {
			"band_top_enable": true, "band_bottom_enable": false,
			"top_title_enable": true, "top_scroll_enable": true,
			"bottom_scroll_enable": false, "bottom_title_enable": true,
			"noise_strength": {"min": 1, "max": 3}
		}
	}`
	out, err := GenerateParams(ti, paramsRow(t, newPayload), "AAAA-0000-0000-0000")
	if err != nil {
		t.Fatal(err)
	}
	pm := out["params"].(map[string]any)
	want := map[string]bool{
		"band_top_enable": true, "band_bottom_enable": false,
		"top_title_enable": true, "top_scroll_enable": true,
		"bottom_scroll_enable": false, "bottom_title_enable": true,
	}
	for k, w := range want {
		if v, ok := pm[k].(bool); !ok || v != w {
			t.Fatalf("%s 透传错: got %v want %v", k, pm[k], w)
		}
	}

	// 旧 payload(锁定快照口径,无四开关):按色带开关派生——上标题=上色带、下滚动=下色带
	const legacy = `{
		"concat": {"target_length": 3600}, "clip": {"min_sec": 1},
		"params": {"band_top_enable": true, "band_bottom_enable": false,
			"noise_strength": {"min": 1, "max": 3}}
	}`
	out, err = GenerateParams(ti, paramsRow(t, legacy), "AAAA-0000-0000-0000")
	if err != nil {
		t.Fatal(err)
	}
	pm = out["params"].(map[string]any)
	derived := map[string]bool{
		"top_title_enable": true, "top_scroll_enable": false,
		"bottom_scroll_enable": false, "bottom_title_enable": false,
	}
	for k, w := range derived {
		if v, ok := pm[k].(bool); !ok || v != w {
			t.Fatalf("旧 payload %s 派生错: got %v want %v", k, pm[k], w)
		}
	}

	// 任一新键存在即不派生:显式全 false 不被迁移改写
	const explicitFalse = `{
		"concat": {"target_length": 3600}, "clip": {"min_sec": 1},
		"params": {"band_top_enable": true, "band_bottom_enable": true,
			"top_scroll_enable": false, "noise_strength": {"min": 1, "max": 3}}
	}`
	out, err = GenerateParams(ti, paramsRow(t, explicitFalse), "AAAA-0000-0000-0000")
	if err != nil {
		t.Fatal(err)
	}
	pm = out["params"].(map[string]any)
	if _, ok := pm["top_title_enable"]; ok {
		t.Fatalf("已有新键的 payload 不应派生补键: %v", pm)
	}
}
