package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"strconv"
	"strings"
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
	// task_mode 在传统 V2 task_info 中可选。缺失和空字符串均保持旧客户端的
	// standard 语义；校验放在全部旧字段之后，避免改变既有错误优先级与文案。
	if raw, present := ti["task_mode"]; present {
		mode, isString := raw.(string)
		if !isString {
			return fmt.Errorf("task_info.task_mode 须为 standard、highlight 或空字符串")
		}
		if mode != "" && mode != "standard" && mode != "highlight" {
			return fmt.Errorf("task_info.task_mode 须为 standard、highlight 或空字符串")
		}
	}
	return nil
}

// GenerateParams 基于参数库 payload + task_info 产出下发对象。
// payload 作为动态 JSON 透传；仅在识别到已知新旧结构时做可选增强。
func GenerateParams(ti map[string]any, row *ParamsRow, cardKey string) (map[string]any, error) {
	out, err := decodeDynamicObject(row.Payload)
	if err != nil {
		return nil, fmt.Errorf("参数库 payload 须为 JSON 对象")
	}

	band, _ := ti["band"].(bool)
	if !band {
		disableCurrentOverlay(out)
		disableLegacyOverlay(out)
	}
	if dedup := objectAt(out, "dedup"); dedup != nil {
		narrowCurrentDedupRanges(dedup, cardKey)
	}
	if legacy := objectAt(out, "params"); legacy != nil {
		narrowLegacyRanges(legacy, cardKey)
	}

	currentConc := objectAt(out, "concurrency")
	currentEncoding := objectAt(out, "encoding")
	legacyEncoding := objectAt(out, "encode")
	currentAutoConc := nestedBool(currentConc, "automatic_concurrency", "enabled")
	legacyAutoConc := boolAt(currentConc, "auto_concurrency")
	currentAutoEnc := nestedBool(currentEncoding, "automatic_encoding", "enabled")
	legacyAutoEnc := boolAt(legacyEncoding, "auto_encode")
	autoConc := currentAutoConc || legacyAutoConc
	autoEnc := currentAutoEnc || legacyAutoEnc
	if autoConc || autoEnc {
		if h, hwOK := ParseHardwareMetrics(ti); hwOK {
			assigned, plan := AssignConcurrency(h, band)
			workers := positiveInt(assigned["version_workers"])
			if currentAutoConc {
				applyCurrentConcurrency(currentConc, assigned)
			}
			if legacyAutoConc {
				applyLegacyConcurrency(currentConc, assigned)
			}
			if !autoConc {
				if taskScheduling := objectAt(currentConc, "task_scheduling"); taskScheduling != nil {
					workers = firstPositiveInt(taskScheduling["versions_per_task"], workers)
				} else {
					workers = firstPositiveInt(currentConc["version_workers"], workers)
				}
			}
			if workers < 1 {
				workers = 1
			}
			plan.Timeout = baseTimeoutSec * workers

			if currentAutoEnc {
				applyCurrentEncodePlan(currentEncoding, plan)
			}
			if legacyAutoEnc {
				applyLegacyEncodePlan(legacyEncoding, plan)
			}
			if !autoEnc {
				if currentEncoding != nil {
					setCurrentTimeout(currentEncoding, plan.Timeout)
				}
				if legacyEncoding != nil {
					legacyEncoding["timeout"] = plan.Timeout
				}
			}
			logAssignment(cardKey, h, band, out, autoConc, autoEnc)
		}
	}
	adaptParamsForClient(out, clientVersionFrom(ti))
	return out, nil
}

func decodeDynamicObject(payload json.RawMessage) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("包含多个 JSON 值")
		}
		return nil, err
	}
	out, ok := normalizeDynamicNumbers(value).(map[string]any)
	if !ok || out == nil {
		return nil, fmt.Errorf("顶层不是对象")
	}
	return out, nil
}

func normalizeDynamicNumbers(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			v[key] = normalizeDynamicNumbers(item)
		}
	case []any:
		for i, item := range v {
			v[i] = normalizeDynamicNumbers(item)
		}
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return v
		}
		original, ok := new(big.Rat).SetString(v.String())
		if !ok {
			return v
		}
		rounded, ok := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))
		if !ok || original.Cmp(rounded) != 0 {
			return v
		}
		return f
	}
	return value
}

func objectAt(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func boolAt(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func nestedBool(m map[string]any, objectKey, boolKey string) bool {
	return boolAt(objectAt(m, objectKey), boolKey)
}

func adaptParamsForClient(out map[string]any, clientVersion string) {
	if compareVersion(clientVersion, "2.13.0") < 0 {
		delete(objectAt(out, "dedup"), "audio_timbre")
	}
	if compareVersion(clientVersion, "2.12.24") < 0 {
		delete(objectAt(out, "clip"), "bookends")
		delete(objectAt(out, "overlay"), "template_fusion")
		delete(objectAt(out, "dedup"), "display_matrix")
	}
	if compareVersion(clientVersion, "2.12.17") != 0 {
		return
	}
	delete(out, "versions_per_process")
	delete(out, "workers")

	params := objectAt(out, "params")
	if params != nil {
		if band, ok := params["band_enable"].(bool); ok {
			if _, exists := params["band_top_enable"]; !exists {
				params["band_top_enable"] = band
			}
			if _, exists := params["band_bottom_enable"]; !exists {
				params["band_bottom_enable"] = band
			}
		}
		delete(params, "band_enable")
		for oldKey, newKeys := range map[string][2]string{
			"bar_alpha":  {"bar_top_alpha", "bar_bottom_alpha"},
			"bar_height": {"bar_top_height", "bar_bottom_height"},
			"bar_width":  {"bar_top_width", "bar_bottom_width"},
		} {
			if value, exists := params[oldKey]; exists {
				for _, newKey := range newKeys {
					if _, present := params[newKey]; !present {
						params[newKey] = value
					}
				}
			}
			delete(params, oldKey)
		}
	}

	colors := objectAt(out, "colors")
	if colors != nil {
		if bar, exists := colors["bar"]; exists {
			if _, present := colors["bar_top"]; !present {
				colors["bar_top"] = bar
			}
			if _, present := colors["bar_bottom"]; !present {
				colors["bar_bottom"] = bar
			}
		}
		delete(colors, "bar")
		if topFont, exists := colors["top_font"]; exists {
			if _, present := colors["scroll_font"]; !present {
				colors["scroll_font"] = topFont
			}
		}
	}

	encoding := objectAt(out, "encode")
	if encoding == nil {
		return
	}
	delete(encoding, "auto_encode")
	spec := objectAt(out, "spec")
	if spec == nil {
		spec = map[string]any{}
		out["spec"] = spec
	}
	for _, key := range []string{"bitrate", "maxrate", "bufsize", "audio_bitrate", "audio_sample_rate", "min_size_mb"} {
		if value, exists := encoding[key]; exists {
			if _, present := spec[key]; !present {
				spec[key] = value
			}
		}
		delete(encoding, key)
	}
}

func positiveInt(v any) int {
	switch n := v.(type) {
	case int:
		if n > 0 {
			return n
		}
	case float64:
		if n >= 1 && n == float64(int(n)) {
			return int(n)
		}
	}
	return 0
}

func firstPositiveInt(v any, fallback int) int {
	if n := positiveInt(v); n > 0 {
		return n
	}
	return fallback
}

func applyCurrentConcurrency(concurrency, assigned map[string]any) {
	if concurrency == nil {
		return
	}
	automatic := objectAt(concurrency, "automatic_concurrency")
	if automatic == nil {
		automatic = map[string]any{}
		concurrency["automatic_concurrency"] = automatic
	}
	automatic["enabled"] = true
	tasks := objectAt(concurrency, "task_scheduling")
	if tasks == nil {
		tasks = map[string]any{}
		concurrency["task_scheduling"] = tasks
	}
	tasks["worker_count"] = assigned["task_workers"]
	tasks["versions_per_task"] = assigned["version_workers"]
	threads := objectAt(concurrency, "ffmpeg_threads")
	if threads == nil {
		threads = map[string]any{}
		concurrency["ffmpeg_threads"] = threads
	}
	threads["decoder_threads"] = assigned["ffmpeg_decoder_threads"]
	threads["filter_threads"] = assigned["ffmpeg_filter_threads"]
	threads["complex_filter_threads"] = assigned["ffmpeg_filter_complex_threads"]
	threads["encoder_threads"] = assigned["ffmpeg_encoder_threads"]
}

func applyLegacyConcurrency(concurrency, assigned map[string]any) {
	if concurrency == nil {
		return
	}
	concurrency["auto_concurrency"] = true
	for _, key := range []string{"task_workers", "version_workers", "ffmpeg_decoder_threads", "ffmpeg_filter_threads", "ffmpeg_filter_complex_threads", "ffmpeg_encoder_threads"} {
		concurrency[key] = assigned[key]
	}
}

func disableCurrentOverlay(out map[string]any) {
	overlay := objectAt(out, "overlay")
	for _, group := range []string{"top_band", "bottom_band"} {
		if b := objectAt(overlay, group); b != nil {
			b["enabled"] = false
		}
	}
	for _, layer := range []string{"title", "scrolling_text"} {
		if m := objectAt(overlay, layer); m != nil {
			m["top_enabled"] = false
			m["bottom_enabled"] = false
		}
	}
}

func disableLegacyOverlay(out map[string]any) {
	params := objectAt(out, "params")
	if params == nil {
		return
	}
	for _, key := range []string{"band_enable", "band_top_enable", "band_bottom_enable", "top_title_enable", "top_scroll_enable", "bottom_scroll_enable", "bottom_title_enable"} {
		if _, exists := params[key]; exists {
			params[key] = false
		}
	}
	for _, key := range []string{"bar_alpha", "bar_height", "bar_top_alpha", "bar_top_height", "bar_bottom_alpha", "bar_bottom_height", "bar_top_width", "bar_bottom_width", "top_font_size", "scroll_font_size", "top_scroll_speed", "scroll_speed", "top_font_stroke", "scroll_font_stroke"} {
		if value, exists := params[key]; exists {
			if interval, ok := value.(map[string]any); ok {
				interval["min"] = 0
				interval["max"] = 0
			} else {
				params[key] = map[string]any{"min": 0, "max": 0}
			}
		}
	}
}

func setCurrentTimeout(encoding map[string]any, timeout int) {
	if encoder := objectAt(encoding, "encoder"); encoder != nil {
		encoder["timeout_sec"] = timeout
	}
}

func applyCurrentEncodePlan(encoding map[string]any, plan EncodePlan) {
	encoder := objectAt(encoding, "encoder")
	if encoder == nil {
		encoder = map[string]any{}
		encoding["encoder"] = encoder
	}
	if plan.Timeout > 0 {
		encoder["timeout_sec"] = plan.Timeout
	}
	if plan.Codec != "" {
		encoder["codec"] = plan.Codec
		encoder["preset"] = plan.Preset
	}
	gpu := objectAt(encoding, "gpu_color_pipeline")
	if gpu == nil {
		gpu = map[string]any{}
		encoding["gpu_color_pipeline"] = gpu
	}
	gpu["enabled"] = plan.GPUChain
}

func applyLegacyEncodePlan(encoding map[string]any, plan EncodePlan) {
	if plan.Timeout > 0 {
		encoding["timeout"] = plan.Timeout
	}
	if plan.Codec != "" {
		encoding["codec"] = plan.Codec
		if plan.Preset == "" {
			delete(encoding, "preset")
		} else {
			encoding["preset"] = plan.Preset
		}
	}
	encoding["gpu_chain"] = plan.GPUChain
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

// narrowRange 泄露溯源水印:已知 {min,max} 区间按授权码收窄为原区间内的
// 确定性子区间(保 70% 宽度,起点由 sha256(cardKey|参数名) 决定)。
// 同授权码每次下发一致、异授权码可区分;未知动态字段不参与改写。
func narrowRange(root map[string]any, cardKey, namespace string, path ...string) {
	current := root
	for _, name := range path {
		current = objectAt(current, name)
		if current == nil {
			return
		}
	}
	lo, ok1 := current["min"].(float64)
	hi, ok2 := current["max"].(float64)
	if !ok1 || !ok2 || math.IsNaN(lo) || math.IsNaN(hi) || math.IsInf(lo, 0) || math.IsInf(hi, 0) || hi <= lo {
		return
	}
	fullPath := namespace + "." + strings.Join(path, ".")
	h := sha256.Sum256([]byte("wm|" + cardKey + "|" + fullPath))
	span := hi - lo
	sub := span * .7
	nlo := lo + float64(h[0])/255*(span-sub)
	nhi := nlo + sub
	if math.IsInf(span, 0) || math.IsInf(sub, 0) || math.IsNaN(nlo) || math.IsInf(nlo, 0) || math.IsNaN(nhi) || math.IsInf(nhi, 0) {
		return
	}
	scaledLo := nlo * 10000
	scaledHi := nhi * 10000
	if math.IsInf(scaledLo, 0) || math.IsInf(scaledHi, 0) {
		return
	}
	narrowedLo := math.Round(scaledLo) / 10000
	narrowedHi := math.Round(scaledHi) / 10000
	if math.IsNaN(narrowedLo) || math.IsInf(narrowedLo, 0) || math.IsNaN(narrowedHi) || math.IsInf(narrowedHi, 0) || narrowedLo < lo || narrowedHi > hi || narrowedHi <= narrowedLo {
		return
	}
	current["min"] = narrowedLo
	current["max"] = narrowedHi
}

func narrowCurrentDedupRanges(dedup map[string]any, cardKey string) {
	for _, path := range [][]string{
		{"geometry_transform", "pixel_shift_px"},
		{"geometry_transform", "drift_amplitude_px"},
		{"geometry_transform", "drift_speed_px_per_sec"},
		{"geometry_transform", "zoom_keyframe_ratio"},
		{"temporal_processing", "black_frame_ratio"},
		{"color_adjustment", "temperature_kelvin"},
		{"color_adjustment", "temperature_mix_ratio"},
		{"color_adjustment", "exposure_drift"},
		{"color_adjustment", "hue_drift_degrees"},
		{"color_adjustment", "drift_period_sec"},
		{"noise_disturbance", "strength"},
		{"noise_disturbance", "temporal_bucket_frames"},
		{"noise_disturbance", "low_frequency_share"},
		{"noise_disturbance", "hot_pixel_density"},
		{"soft_glow", "opacity"},
		{"soft_glow", "sigma"},
		{"audio_adjustment", "gain_db"},
		{"audio_adjustment", "pitch_semitone"},
		{"audio_adjustment", "stereo_width"},
		{"audio_adjustment", "eq_gain"},
		{"audio_timbre", "dsp_coloring", "reverb_delay_ms"},
		{"audio_timbre", "dsp_coloring", "reverb_decay"},
		{"audio_timbre", "stem_separation", "vocal_gain"},
		{"audio_timbre", "stem_separation", "bgm_gain"},
		{"encoding_variation", "gop_jitter"},
		{"curves_and_vibrance", "shadows_y"},
		{"curves_and_vibrance", "midtones_y"},
		{"curves_and_vibrance", "highlights_y"},
		{"curves_and_vibrance", "vibrance"},
		{"color_balance", "strength"},
		{"container_duration", "declared_duration_sec"},
		{"block_glitch", "count"},
		{"block_glitch", "frames"},
		{"block_glitch", "size_ratio"},
		{"geometry_transform", "crop_offset_jitter_px"},
		{"vignette", "strength"},
	} {
		narrowRange(dedup, cardKey, "dedup", path...)
	}
}

func narrowLegacyRanges(params map[string]any, cardKey string) {
	for _, key := range []string{
		"pixel_shift", "ct_temperature", "ct_mix", "noise_strength",
		"noise_temporal_bucket", "noise_lowfreq_share", "noise_hot_density",
		"audio_gain", "declared_duration", "curves_y0", "curves_mid",
		"curves_y1", "vibrance", "colorbalance_strength",
	} {
		narrowRange(params, cardKey, "params", key)
	}
}
