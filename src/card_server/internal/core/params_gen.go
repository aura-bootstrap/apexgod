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
// Strategy 只有一个 entry,故塌缩为直接调用——ValidateTaskInfo/GenerateParams/narrowRanges。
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
// payload 必须完整包含 master/clip/dedup/overlay/encoding/spec/concurrency 七域。
// cardKey 用于泄露溯源水印:dedup 域的 {min,max} 区间按授权码确定性收窄。
func GenerateParams(ti map[string]any, row *ParamsRow, cardKey string) (map[string]any, error) {
	if err := validateParamsSchema(row.Payload); err != nil {
		return nil, fmt.Errorf("参数库 payload 不符合当前配置 Schema: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(row.Payload, &out); err != nil {
		return nil, fmt.Errorf("参数库 payload 非法: %v", err)
	}
	if band, _ := ti["band"].(bool); !band {
		if overlay, ok := out["overlay"].(map[string]any); ok {
			for _, group := range []string{"top_band", "bottom_band"} {
				if b, ok := overlay[group].(map[string]any); ok {
					b["enabled"] = false
				}
			}
			for _, layer := range []string{"title", "scrolling_text"} {
				if m, ok := overlay[layer].(map[string]any); ok {
					m["top_enabled"] = false
					m["bottom_enabled"] = false
				}
			}
		}
	}
	narrowRanges(out["dedup"].(map[string]any), cardKey)
	autoConc, autoEnc := false, false
	if cm, ok := out["concurrency"].(map[string]any); ok {
		if a, ok := cm["automatic_concurrency"].(map[string]any); ok {
			autoConc, _ = a["enabled"].(bool)
		}
	}
	if em, ok := out["encoding"].(map[string]any); ok {
		if a, ok := em["automatic_encoding"].(map[string]any); ok {
			autoEnc, _ = a["enabled"].(bool)
		}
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
		out["concurrency"] = map[string]any{"automatic_concurrency": map[string]any{"enabled": true}, "task_scheduling": map[string]any{"worker_count": assigned["task_workers"], "versions_per_task": assigned["version_workers"]}, "ffmpeg_threads": map[string]any{"decoder_threads": assigned["ffmpeg_decoder_threads"], "filter_threads": assigned["ffmpeg_filter_threads"], "complex_filter_threads": assigned["ffmpeg_filter_complex_threads"], "encoder_threads": assigned["ffmpeg_encoder_threads"]}}
	} else if cm, ok := out["concurrency"].(map[string]any); ok {
		if taskScheduling, ok := cm["task_scheduling"].(map[string]any); ok {
			if vw, ok := taskScheduling["versions_per_task"].(float64); ok && vw >= 1 {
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
	} else if em, ok := out["encoding"].(map[string]any); ok {
		em["encoder"].(map[string]any)["timeout_sec"] = plan.Timeout
	}
	return out, nil
}

// applyEncodePlan 把服务端按硬件决定的编码参数覆盖进下发的 encoding 域。
// 只动性能相关项;码率/体积等产出规格仍用参数库固化值,保证全网产出一致。
func applyEncodePlan(out map[string]any, plan EncodePlan) {
	em := out["encoding"].(map[string]any)
	if plan.Timeout > 0 {
		em["encoder"].(map[string]any)["timeout_sec"] = plan.Timeout
	}
	if plan.Codec == "" {
		return
	}
	encoder := em["encoder"].(map[string]any)
	encoder["codec"] = plan.Codec
	encoder["preset"] = plan.Preset
}
func applyGPUChain(out map[string]any, plan EncodePlan) {
	em := out["encoding"].(map[string]any)
	gpuColorPipeline := em["gpu_color_pipeline"].(map[string]any)
	gpuColorPipeline["enabled"] = plan.GPUChain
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
		if taskScheduling, ok := cm["task_scheduling"].(map[string]any); ok {
			vw = taskScheduling["versions_per_task"]
		}
		if ff, ok := cm["ffmpeg_threads"].(map[string]any); ok {
			dec = ff["decoder_threads"]
			flt = ff["filter_threads"]
			cplx = ff["complex_filter_threads"]
			enc = ff["encoder_threads"]
		}
	}
	em, _ := out["encoding"].(map[string]any)
	codec, preset, timeout, gpuColorPipelineEnabled := any("-"), any("-"), any("-"), any("-")
	if em != nil {
		if encoder, ok := em["encoder"].(map[string]any); ok {
			if v, ok := encoder["codec"]; ok {
				codec = v
			}
			if v, ok := encoder["preset"]; ok {
				preset = v
			}
			if v, ok := encoder["timeout_sec"]; ok {
				timeout = v
			}
		}
		if gpuColorPipeline, ok := em["gpu_color_pipeline"].(map[string]any); ok {
			if v, ok := gpuColorPipeline["enabled"]; ok {
				gpuColorPipelineEnabled = v
			}
		}
	}
	log.Printf("autoconc card=%s* auto_conc=%v auto_enc=%v encoder=%s opencl=%v gpu=%q threads=%d cpu=%.0f/%.0f gpu_load=%.0f mem=%d/%dMB band=%v → version=%v dec=%v flt=%v cplx=%v enc=%v codec=%v/%v timeout=%vs gpu_color_pipeline=%v",
		prefix, autoConc, autoEnc, encoder, h.OpenCL, h.GPUModel, h.CPUThreads, h.loadBaseline(), h.CPUUsage, h.GPUUsage,
		h.MemFreeMB, h.MemTotalMB, band, vw, dec, flt, cplx, enc, codec, preset, timeout, gpuColorPipelineEnabled)
}

// narrowRanges 泄露溯源水印:dedup 域每个 {min,max} 区间按授权码收窄为原区间内的
// 确定性子区间(保 70% 宽度,起点由 sha256(cardKey|参数名) 决定)。
// 同授权码每次下发一致、异授权码可区分:流出的参数包可反查来源授权码。仍在配置区间内,产出语义不变。
// max<=min 不动。
func narrowRanges(m map[string]any, cardKey string) { narrowRangesAt(m, cardKey, "dedup") }
func narrowRangesAt(m map[string]any, cardKey, path string) {
	for name, v := range m {
		r, ok := v.(map[string]any)
		if !ok {
			continue
		}
		lo, ok1 := r["min"].(float64)
		hi, ok2 := r["max"].(float64)
		if ok1 && ok2 {
			if hi > lo {
				h := sha256.Sum256([]byte("wm|" + cardKey + "|" + path + "." + name))
				span := hi - lo
				sub := span * .7
				nlo := lo + float64(h[0])/255*(span-sub)
				r["min"] = math.Round(nlo*10000) / 10000
				r["max"] = math.Round((nlo+sub)*10000) / 10000
			}
			continue
		}
		narrowRangesAt(r, cardKey, path+"."+name)
	}
}
