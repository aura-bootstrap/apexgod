package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"math"
)

// params_gen.go 峰神切片器参数生成(原 internal/project/fengshen.go 塌缩为 core 包级函数)。
// 去 project 重构(remove-project-concept):本管理器与数据库为峰神单项目专用,插件注册表
// Strategy 只有一个 entry,故塌缩为直接调用——ValidateTaskInfo/GenerateParams/narrowRanges
// 逻辑一字未改(band=false 置零、concat/clip/params 三段必需、P2 剧名 "project" 原样透传、水印 sha256 收窄)。
// task_info schema(design D 节):{ band: bool(必填), target: int 1..9999(必填,对齐向导门禁),
// ver: string(可选,客户端版本号;缺失按 0.0.0,见 paramlock.go 配置版本锁定路由) }。

// ValidateTaskInfo 校验任务必要信息;不通过即拒绝验证(需求 9.2)。
func ValidateTaskInfo(ti map[string]any) error {
	if ti == nil {
		return fmt.Errorf("task_info 缺失")
	}
	band, ok := ti["band"].(bool)
	if !ok {
		return fmt.Errorf("task_info.band 必填且为 bool")
	}
	_ = band
	tv, ok := ti["target"]
	if !ok {
		return fmt.Errorf("task_info.target 必填")
	}
	f, ok := tv.(float64) // encoding/json 数字一律 float64
	if !ok || f != float64(int64(f)) || f < 1 || f > 9999 {
		return fmt.Errorf("task_info.target 须为 1..9999 的整数")
	}
	// ver 可选:客户端版本号,用于配置版本锁定路由(见 paramlock.go)。
	// 缺失合法——存量老客户端不上报,路由时一律按 0.0.0 命中最早的锁定线。
	if v, present := ti["ver"]; present {
		if _, isStr := v.(string); !isStr {
			return fmt.Errorf("task_info.ver 须为字符串")
		}
	}
	if raw, present := ti["hw"]; present {
		hw, isMap := raw.(map[string]any)
		if !isMap {
			return fmt.Errorf("task_info.hw 须为对象")
		}
		// encoder 只校验类型;非法枚举值由 ParseHardwareMetrics 宽容忽略(回退型号表)
		for _, k := range []string{"cpu_model", "gpu_model", "encoder"} {
			if v, ok := hw[k]; ok {
				if _, isStr := v.(string); !isStr {
					return fmt.Errorf("task_info.hw.%s 须为字符串", k)
				}
			}
		}
		for _, k := range []string{"cpu_usage", "gpu_usage", "cpu_usage_avg"} {
			if v, ok := hw[k]; ok {
				fv, isNum := v.(float64)
				if !isNum || fv < 0 || fv > 100 {
					return fmt.Errorf("task_info.hw.%s 须为 0..100 的数字", k)
				}
			}
		}
		for _, k := range []string{"mem_free_mb", "mem_total_mb"} {
			if v, ok := hw[k]; ok {
				fv, isNum := v.(float64)
				if !isNum || fv < 0 {
					return fmt.Errorf("task_info.hw.%s 须为非负数字", k)
				}
			}
		}
		if v, ok := hw["cpu_threads"]; ok {
			fv, isNum := v.(float64)
			if !isNum || fv < 0 || fv != float64(int64(fv)) {
				return fmt.Errorf("task_info.hw.cpu_threads 须为非负整数")
			}
		}
		if v, ok := hw["nvenc_sessions"]; ok {
			fv, isNum := v.(float64)
			if !isNum || fv < 0 || fv != float64(int64(fv)) {
				return fmt.Errorf("task_info.hw.nvenc_sessions 须为非负整数")
			}
		}
		if v, ok := hw["opencl"]; ok {
			if _, isBool := v.(bool); !isBool {
				return fmt.Errorf("task_info.hw.opencl 须为 bool")
			}
		}
	}
	return nil
}

// GenerateParams 基于参数库 payload + task_info 产出下发对象。
// payload 为全量配置(远端保留全配置):concat/clip/params 三段必需(核心秘方,旧客户端依赖);
// encode/colors/texts/env 及顶层任务字段原样透传(客户端按本地界面开启机制取舍:
// 界面开启的节本地覆盖下发值;env/顶层字段为机器/任务范畴,客户端忽略)。
// cardKey 用于泄露溯源水印:params 段里 {min,max} 区间按授权码确定性收窄(见 narrowRanges)。
func GenerateParams(ti map[string]any, row *ParamsRow, cardKey string) (map[string]any, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(row.Payload, &doc); err != nil {
		return nil, fmt.Errorf("参数库 payload 非法: %v", err)
	}
	out := map[string]any{}
	for k, raw := range doc {
		var m any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("参数库 %s 段非法: %v", k, err)
		}
		out[k] = m
	}
	pm := map[string]any(nil)
	for _, k := range []string{"concat", "clip", "params"} {
		v, ok := out[k]
		if !ok {
			return nil, fmt.Errorf("参数库缺 %s 段", k)
		}
		m, isMap := v.(map[string]any)
		if !isMap {
			return nil, fmt.Errorf("参数库 %s 段须为对象", k)
		}
		if k == "params" {
			pm = m
		}
	}
	// 旧 payload/锁定快照无四个文字层开关:按色带开关派生(与引擎 MigrateLayerToggles 同口径),
	// 保证历史锁定线复现一致;已有任一新键的 payload 不动(显式 false 不被覆盖)。
	migrateLayerToggles(pm)
	if band, _ := ti["band"].(bool); !band {
		// 无任何叠加层:六开关置否 + 色带/文字区间置零(需求 10.2)。
		// 客户端上报口径:六开关(双色带+四文字层)任一开启即 band=true,故这里可以安全全零。
		// 旧共享字段 bar_alpha/bar_height 同步置零:老客户端只读旧键
		for _, k := range []string{"band_top_enable", "band_bottom_enable",
			"top_title_enable", "top_scroll_enable", "bottom_scroll_enable", "bottom_title_enable"} {
			pm[k] = false
		}
		for _, k := range []string{"bar_alpha", "bar_height",
			"bar_top_alpha", "bar_top_height", "bar_bottom_alpha", "bar_bottom_height",
			"bar_top_width", "bar_bottom_width",
			"top_font_size", "scroll_font_size", "top_scroll_speed", "scroll_speed",
			"top_font_stroke", "scroll_font_stroke"} {
			pm[k] = map[string]any{"min": 0, "max": 0}
		}
	}
	narrowRanges(pm, cardKey)
	// 自动开关两枚独立:concurrency.auto_concurrency 控并发六项;encode.auto_encode 控
	// codec/preset/gpu_chain。任一开启且客户端上报 hw 快照时按硬件指派;都关闭(或旧客户端
	// 未上报)时所有人共用参数库固化值。timeout 始终跟随实际生效的版本并发数:自动并发开→
	// 按指派值放大;仅自动编码开→按参数库固定 version_workers 折算(否则高固定并发会被
	// 按单路算的 timeout 误杀)。
	autoConc, autoEnc := false, false
	if cm, ok := out["concurrency"].(map[string]any); ok {
		autoConc, _ = cm["auto_concurrency"].(bool)
	}
	if em, ok := out["encode"].(map[string]any); ok {
		autoEnc, _ = em["auto_encode"].(bool)
	}
	if !autoConc && !autoEnc {
		return out, nil
	}
	h, hwOK := ParseHardwareMetrics(ti)
	if !hwOK {
		return out, nil
	}
	band, _ := ti["band"].(bool)
	assigned, plan := AssignConcurrency(h, band)
	workers := assigned["version_workers"]
	if autoConc {
		assigned["auto_concurrency"] = true
		out["concurrency"] = assigned
	} else {
		// 并发走固定值:timeout 按参数库 version_workers 折算
		if cm, ok := out["concurrency"].(map[string]any); ok {
			if vw, ok := cm["version_workers"].(float64); ok && vw >= 1 {
				workers = int(vw)
			}
		}
	}
	if n, ok := workers.(int); !ok || n < 1 {
		workers = 1
	}
	plan.Timeout = baseTimeoutSec * workers.(int)
	if autoEnc {
		applyEncodePlan(out, plan)
		applyGPUChain(out, plan)
	} else {
		// 编码走固定值:codec/preset/gpu_chain 不动,只同步 timeout
		em, ok := out["encode"].(map[string]any)
		if !ok {
			em = map[string]any{}
			out["encode"] = em
		}
		em["timeout"] = plan.Timeout
	}
	logAssignment(cardKey, h, band, out, autoConc, autoEnc)
	return out, nil
}

// migrateLayerToggles 旧 payload 迁移:四个文字层开关全部缺失时按色带开关派生
// (上标题=上色带、下滚动=下色带,其余 false);已有任一新键则不派生(显式 false 保留)。
// 与引擎 config.MigrateLayerToggles 同口径,锁定的历史快照经此派生后参数生成等价。
func migrateLayerToggles(pm map[string]any) {
	keys := []string{"top_title_enable", "top_scroll_enable", "bottom_scroll_enable", "bottom_title_enable"}
	for _, k := range keys {
		if _, ok := pm[k]; ok {
			return
		}
	}
	top, _ := pm["band_top_enable"].(bool)
	bottom, _ := pm["band_bottom_enable"].(bool)
	pm["top_title_enable"] = top
	pm["top_scroll_enable"] = false
	pm["bottom_scroll_enable"] = bottom
	pm["bottom_title_enable"] = false
}

// applyEncodePlan 把服务端按硬件决定的编码参数覆盖进下发的 encode 段。
// encode 段界面关闭、由服务端托管(见客户端 config.MergeCore),故直接改这段即可。
// 只动性能相关项;码率/体积等产出规格仍用参数库固化值,保证全网产出一致。
func applyEncodePlan(out map[string]any, plan EncodePlan) {
	em, ok := out["encode"].(map[string]any)
	if !ok {
		em = map[string]any{}
		out["encode"] = em
	}
	if plan.Timeout > 0 {
		em["timeout"] = plan.Timeout
	}
	if plan.Codec == "" {
		return // 未上报实测编码器:不猜,保留参数库固化的 codec/preset
	}
	em["codec"] = plan.Codec
	if plan.Preset == "" {
		delete(em, "preset") // h264_mf 不吃 preset;删键避免残留上一档的 pN
		return
	}
	em["preset"] = plan.Preset
}

// applyGPUChain 下发 GPU 色彩流水线开关(与 codec 无关,单独写入)。
func applyGPUChain(out map[string]any, plan EncodePlan) {
	em, ok := out["encode"].(map[string]any)
	if !ok {
		em = map[string]any{}
		out["encode"] = em
	}
	em["gpu_chain"] = plan.GPUChain
}

// logAssignment 自动决策留痕(Lambda → CloudWatch)。成功路径此前完全不记录,用户报
// "并发不对"时无从排查。授权码只留前 4 位前缀。记录的是最终实际下发的值:自动并发开→
// 指派六项;关→参数库固定值。
func logAssignment(cardKey string, h HardwareMetrics, band bool, out map[string]any, autoConc, autoEnc bool) {
	prefix := cardKey
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	encoder := h.Encoder
	if encoder == "" {
		encoder = "-" // 未上报:走 GPU 型号表回退
	}
	var vw, dec, flt, cplx, enc any = "-", "-", "-", "-", "-"
	if cm, ok := out["concurrency"].(map[string]any); ok {
		vw = cm["version_workers"]
		dec = cm["ffmpeg_decoder_threads"]
		flt = cm["ffmpeg_filter_threads"]
		cplx = cm["ffmpeg_filter_complex_threads"]
		enc = cm["ffmpeg_encoder_threads"]
	}
	em, _ := out["encode"].(map[string]any)
	codec, preset, timeout, gpuChain := any("-"), any("-"), any("-"), any("-")
	if em != nil {
		if v, ok := em["codec"]; ok {
			codec = v
		}
		if v, ok := em["preset"]; ok {
			preset = v
		}
		if v, ok := em["timeout"]; ok {
			timeout = v
		}
		if v, ok := em["gpu_chain"]; ok {
			gpuChain = v
		}
	}
	log.Printf("autoconc card=%s* auto_conc=%v auto_enc=%v encoder=%s opencl=%v gpu=%q threads=%d cpu=%.0f/%.0f gpu_load=%.0f mem=%d/%dMB band=%v → version=%v dec=%v flt=%v cplx=%v enc=%v codec=%v/%v timeout=%vs gpu_chain=%v",
		prefix, autoConc, autoEnc, encoder, h.OpenCL, h.GPUModel, h.CPUThreads, h.loadBaseline(), h.CPUUsage, h.GPUUsage,
		h.MemFreeMB, h.MemTotalMB, band, vw, dec, flt, cplx, enc, codec, preset, timeout, gpuChain)
}

// narrowRanges 泄露溯源水印:params 段每个 {min,max} 区间按授权码收窄为原区间内的
// 确定性子区间(保 70% 宽度,起点由 sha256(cardKey|参数名) 决定)。
// 同授权码每次下发一致、异授权码可区分:流出的参数包可反查来源授权码。仍在配置区间内,产出语义不变。
// max<=min(含 band=false 置零)不动。
func narrowRanges(m map[string]any, cardKey string) {
	for name, v := range m {
		r, ok := v.(map[string]any)
		if !ok {
			continue
		}
		lo, ok1 := r["min"].(float64)
		hi, ok2 := r["max"].(float64)
		if !ok1 || !ok2 || hi <= lo {
			continue
		}
		h := sha256.Sum256([]byte("wm|" + cardKey + "|" + name))
		span := hi - lo
		sub := span * 0.7
		nlo := lo + float64(h[0])/255.0*(span-sub)
		r["min"] = math.Round(nlo*10000) / 10000
		r["max"] = math.Round((nlo+sub)*10000) / 10000
	}
}
