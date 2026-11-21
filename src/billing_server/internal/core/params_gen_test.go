package core

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func paramsRow(t *testing.T, payload any) *ParamsRow {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return &ParamsRow{Version: 7, Payload: raw}
}

func testParamsPayload() map[string]any {
	return map[string]any{
		"master": map[string]any{"assembly": map[string]any{"target_duration_sec": 3600.0, "minimum_overlap_sec": 1.0}, "overlap_detection": map[string]any{"window_sec": 120, "sample_fps": 2, "hash_size": 8, "max_hamming_distance": 10}, "cropping": map[string]any{"mode": "full", "window_duration_sec": map[string]any{"min": 600.0, "max": 720.0}, "max_head_trim_sec": 1.5, "shuffle_segment_count": map[string]any{"min": 6.0, "max": 12.0}, "micro_segment_count": map[string]any{"min": 1.0, "max": 1.0}}, "transition": map[string]any{"probability": 0.4, "kind": "random", "frames": map[string]any{"min": 3.0, "max": 9.0}}, "shot_alignment": map[string]any{"shuffle_align_shot": false, "scene_threshold": 0.3}, "bad_frame_avoidance": map[string]any{"avoid_bad_frames": false, "black_min_dur": 0.5, "black_pix_th": 0.1, "freeze_min_dur": 1.0, "seg_black_budget": 0.0}},
		"dedup": map[string]any{
			"geometry_transform":  map[string]any{"pixel_shift_px": map[string]any{"min": 10.0, "max": 18.0}, "scale_jitter_ratio": 0.03, "rotation_max_degrees": 0.3, "rotation_probability": 0.7, "drift_amplitude_px": map[string]any{"min": 0.2, "max": 1.2}, "drift_speed_px_per_sec": map[string]any{"min": 0.3, "max": 2.0}, "drift_path": "lissajous", "zoom_keyframe_ratio": map[string]any{"min": 0.0, "max": 0.03}, "zoom_ease": "sine", "mirror_probability": 0.15, "crop_offset_jitter_px": map[string]any{"min": 0.0, "max": 8.0}, "rotation_overscan_ratio": 1.04},
			"temporal_processing": map[string]any{"frame_rate_candidates_fps": []any{"25"}, "interpolation_probability": 0.6, "interpolation_mode": "linear", "black_frame_ratio": map[string]any{"min": 0.002, "max": 0.005}, "drop_probability": 0.25, "drop_candidates_fps": []any{"16.8", "18.5", "19.8", "21.5"}},
			"color_adjustment":    map[string]any{"eq_jitter_ratio": 0.02, "hue_max_degrees": 3.28, "hue_probability": 0.7, "temperature_probability": 0.4, "temperature_kelvin": map[string]any{"min": 3000.0, "max": 8000.0}, "temperature_mix_ratio": map[string]any{"min": 0.3, "max": 0.7}, "exposure_drift": map[string]any{"min": 0.0, "max": 0.025}, "hue_drift_degrees": map[string]any{"min": 0.0, "max": 0.4}, "drift_period_sec": map[string]any{"min": 5.0, "max": 12.0}},
			"noise_disturbance":   map[string]any{"probability": 0.7, "strength": map[string]any{"min": 1.0, "max": 3.0}, "temporal_bucket_frames": map[string]any{"min": 1., "max": 4.}, "low_frequency_share": map[string]any{"min": .1, "max": .16}, "hot_pixel_density": map[string]any{"min": .0001, "max": .0003}},
			"soft_glow":           map[string]any{"probability": 0.5, "blend_mode": "softlight", "opacity": map[string]any{"min": .15, "max": .3}, "implementation": "tblend", "sigma": map[string]any{"min": 2., "max": 8.}},
			"audio_adjustment":    map[string]any{"tempo_jitter_ratio": .001, "gain_db": map[string]any{"min": -2., "max": 3.}, "pitch_semitone": map[string]any{"min": 0., "max": 0.}, "stereo_width": map[string]any{"min": .9, "max": 1.1}, "eq_bands": []any{80., 250., 800., 2500., 8000.}, "eq_gain": map[string]any{"min": -2., "max": 2.}}, "encoding_variation": map[string]any{"crf_candidates": []any{27., 28.}, "gop_jitter": map[string]any{"min": 0., "max": 0.}}, "curves_and_vibrance": map[string]any{"shadows_y": map[string]any{"min": .001, "max": .1}, "midtones_y": map[string]any{"min": .4, "max": .6}, "highlights_y": map[string]any{"min": .9, "max": .999}, "vibrance": map[string]any{"min": -.5, "max": .5}}, "color_balance": map[string]any{"strength": map[string]any{"min": .3, "max": .8}}, "container_duration": map[string]any{"declared_duration_sec": map[string]any{"min": 10800., "max": 25200.}}, "container_metadata": map[string]any{"metadata_jitter": true}, "block_glitch": map[string]any{"probability": 0.4, "count": map[string]any{"min": 2., "max": 6.}, "frames": map[string]any{"min": 1., "max": 3.}, "size_ratio": map[string]any{"min": .02, "max": .08}, "mode": "mosaic"}, "vignette": map[string]any{"probability": 0.5, "strength": map[string]any{"min": 0., "max": .15}},
		},
		"overlay": map[string]any{
			"top_band":    map[string]any{"enabled": true, "automatic_height": false, "height_px": map[string]any{"min": 12., "max": 18.}, "opacity": map[string]any{"min": 0.05, "max": 0.12}, "colors": []any{"green"}},
			"bottom_band": map[string]any{"enabled": true, "automatic_height": false, "height_px": map[string]any{"min": 12., "max": 18.}, "opacity": map[string]any{"min": 0.05, "max": 0.12}, "colors": []any{"green"}},
			"title":       map[string]any{"top_enabled": true, "bottom_enabled": false, "font_size_px": map[string]any{"min": 12., "max": 16.}, "font_file": "", "font_bold": false, "font_stroke_px": map[string]any{"min": 0., "max": 0.}, "font_colors": []any{"white"}, "scroll_speed_px_per_sec": map[string]any{"min": 0., "max": 0.}, "texts": []any{"title"}}, "scrolling_text": map[string]any{"top_enabled": false, "bottom_enabled": true, "font_size_px": map[string]any{"min": 13., "max": 17.}, "font_file": "", "font_bold": false, "font_stroke_px": map[string]any{"min": 0., "max": 0.}, "font_colors": []any{"white"}, "speed_px_per_sec": map[string]any{"min": 100., "max": 180.}, "texts": []any{"scroll"}},
		},
		"encoding":    map[string]any{"automatic_encoding": map[string]any{"enabled": false}, "encoder": map[string]any{"codec": "libx264", "preset": "medium", "timeout_sec": 900.0}, "gpu_color_pipeline": map[string]any{"enabled": false}},
		"spec":        map[string]any{"output_spec": map[string]any{"video_target_bitrate": "4000k", "video_max_bitrate": "4500k", "video_buffer_size": "8000k", "audio_bitrate": "128k", "audio_sample_rate_hz": 44100, "minimum_file_size_mb": 5}},
		"concurrency": map[string]any{"automatic_concurrency": map[string]any{"enabled": false}, "task_scheduling": map[string]any{"worker_count": 1.0, "versions_per_task": 3.0}, "ffmpeg_threads": map[string]any{"decoder_threads": 4.0, "filter_threads": 5.0, "complex_filter_threads": 5.0, "encoder_threads": 2.0}},
	}
}

func TestValidateTaskInfo(t *testing.T) {
	bad := []map[string]any{nil, {}, {"band": "yes", "target": 100.0}, {"band": true}, {"band": true, "target": 2.5}, {"band": true, "target": 0.0}, {"band": true, "target": 10000.0}}
	for i, ti := range bad {
		if ValidateTaskInfo(ti) == nil {
			t.Fatalf("bad[%d] 应拒绝", i)
		}
	}
	for _, ti := range []map[string]any{{"band": true, "target": 1.0}, {"band": false, "target": 9999.0}} {
		if err := ValidateTaskInfo(ti); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGenerateParamsAcceptsDynamicJSON(t *testing.T) {
	ti := map[string]any{"band": true, "target": 100.0}
	legacy := map[string]any{
		"concat": map[string]any{"target_length": 900.0},
		"clip": map[string]any{
			"mode":        "shuffle",
			"bookends":    map[string]any{"enabled": true, "head_sec": 2.0},
			"future_clip": "kept",
		},
		"params": map[string]any{"noise_strength": map[string]any{"min": 1.0, "max": 3.0}},
		"future": map[string]any{"flag": true},
	}
	out, err := GenerateParams(ti, paramsRow(t, legacy), "AAAA")
	if err != nil || out["future"].(map[string]any)["flag"] != true {
		t.Fatalf("旧锁定快照及未知字段应正常下发: out=%v err=%v", out, err)
	}
	if !reflect.DeepEqual(out["clip"], legacy["clip"]) {
		t.Fatalf("历史 clip 及其额外键应原样透传: got=%v want=%v", out["clip"], legacy["clip"])
	}
	if _, exists := out["master"]; exists {
		t.Fatal("历史 clip 不得转换成 master")
	}

	current := testParamsPayload()
	current["versions_per_process"] = 30.0
	current["workers"] = 3.0
	current["future_domain"] = map[string]any{"new_field": "kept"}
	current["dedup"].(map[string]any)["future_group"] = map[string]any{
		"future_range": map[string]any{"min": 10.0, "max": 20.0},
	}
	out, err = GenerateParams(ti, paramsRow(t, current), "AAAA")
	futureRange := out["dedup"].(map[string]any)["future_group"].(map[string]any)["future_range"].(map[string]any)
	if err != nil || out["versions_per_process"] != 30.0 || out["workers"] != 3.0 ||
		out["future_domain"].(map[string]any)["new_field"] != "kept" ||
		futureRange["min"] != 10.0 || futureRange["max"] != 20.0 {
		t.Fatalf("多余动态字段应原样保留: out=%v err=%v", out, err)
	}
	if _, exists := out["clip"]; exists {
		t.Fatal("最新 master 不得反向生成 clip")
	}
	if objectAt(objectAt(out, "master"), "cropping")["mode"] != "full" {
		t.Fatalf("最新 master 剪辑字段应原样下发: %v", out["master"])
	}

	for _, missing := range []string{"master", "clip", "dedup", "overlay", "encoding", "spec", "concurrency"} {
		p := testParamsPayload()
		delete(p, missing)
		if _, err := GenerateParams(ti, paramsRow(t, p), "AAAA"); err != nil {
			t.Fatalf("缺少 %s 不应由协议层拒绝: %v", missing, err)
		}
	}
	if _, err := GenerateParams(ti, &ParamsRow{Payload: json.RawMessage(`[]`)}, "AAAA"); err == nil {
		t.Fatal("非对象 JSON 不能作为配置下发")
	}
	if _, err := GenerateParams(ti, &ParamsRow{Payload: json.RawMessage(`{} {}`)}, "AAAA"); err == nil {
		t.Fatal("对象后尾随第二个 JSON 值不能作为配置下发")
	}
}

func TestGenerateParamsPreservesHistoricalLegacyLayout(t *testing.T) {
	for _, tc := range legacyParamsLayoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			tc.payload["future_unknown"] = map[string]any{"keep": []any{1.0, "two", true}}
			out, err := GenerateParams(
				map[string]any{"band": true, "target": 100.0, "ver": "2.13.0"},
				paramsRow(t, tc.payload), "AAAA",
			)
			if err != nil {
				t.Fatalf("历史旧结构 %s 不得被当前 Schema 阻断: %v", tc.oldPath, err)
			}
			if !reflect.DeepEqual(out, tc.payload) {
				t.Fatalf("历史旧结构及未知字段应原样下发:\n got=%v\nwant=%v", out, tc.payload)
			}
		})
	}
}

func TestGenerateParamsV21217ResponseContract(t *testing.T) {
	payload := map[string]any{
		"versions_per_process": 30.0,
		"workers":              3.0,
		"params": map[string]any{
			"band_enable": true,
			"bar_alpha":   map[string]any{"min": 0.05, "max": 0.12, "future": "kept"},
			"bar_height":  map[string]any{"min": 12.0, "max": 18.0},
			"bar_width":   map[string]any{"min": 100.0, "max": 100.0},
			"future":      "kept",
		},
		"colors": map[string]any{
			"bar":      []any{"green"},
			"top_font": []any{"white"},
			"future":   "kept",
		},
		"encode": map[string]any{
			"auto_encode":       true,
			"codec":             "h264_nvenc",
			"preset":            "p6",
			"timeout":           1800.0,
			"bitrate":           "4000k",
			"maxrate":           "4500k",
			"bufsize":           "8000k",
			"audio_bitrate":     "128k",
			"audio_sample_rate": 44100.0,
			"min_size_mb":       5.0,
			"future":            "kept",
		},
		"spec": map[string]any{
			"bitrate": "4100k",
		},
		"future_domain": map[string]any{"counter": json.Number("9007199254740993")},
	}
	out, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "ver": "2.12.17"}, paramsRow(t, payload), "AAAA")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := out["versions_per_process"]; exists {
		t.Fatal("v2.12.17 响应不应包含未消费的 versions_per_process")
	}
	if _, exists := out["workers"]; exists {
		t.Fatal("v2.12.17 响应不应包含未消费的 workers")
	}
	params := objectAt(out, "params")
	for _, key := range []string{"band_enable", "bar_alpha", "bar_height", "bar_width"} {
		if _, exists := params[key]; exists {
			t.Fatalf("v2.12.17 响应不应保留旧别名 %s: %v", key, params)
		}
	}
	for _, key := range []string{"band_top_enable", "band_bottom_enable", "bar_top_alpha", "bar_bottom_alpha", "bar_top_height", "bar_bottom_height", "bar_top_width", "bar_bottom_width"} {
		if _, exists := params[key]; !exists {
			t.Fatalf("v2.12.17 响应缺少可消费字段 %s: %v", key, params)
		}
	}
	if objectAt(params, "bar_top_alpha")["future"] != "kept" || params["future"] != "kept" {
		t.Fatalf("参数扩展字段应保留: %v", params)
	}
	colors := objectAt(out, "colors")
	if _, exists := colors["bar"]; exists || colors["bar_top"] == nil || colors["bar_bottom"] == nil || colors["scroll_font"] == nil || colors["future"] != "kept" {
		t.Fatalf("颜色旧字段应迁移且扩展字段保留: %v", colors)
	}
	encoding := objectAt(out, "encode")
	for _, key := range []string{"auto_encode", "bitrate", "maxrate", "bufsize", "audio_bitrate", "audio_sample_rate", "min_size_mb"} {
		if _, exists := encoding[key]; exists {
			t.Fatalf("v2.12.17 encode 不应包含未消费字段 %s: %v", key, encoding)
		}
	}
	if encoding["future"] != "kept" || objectAt(out, "spec")["bitrate"] != "4100k" || objectAt(out, "spec")["maxrate"] != "4500k" {
		t.Fatalf("encode/spec 迁移优先级或扩展字段错误: out=%v", out)
	}
	raw, err := json.Marshal(out)
	if err != nil || !json.Valid(raw) || !reflect.DeepEqual(objectAt(out, "future_domain")["counter"], json.Number("9007199254740993")) {
		t.Fatalf("未知大整数应精确保留: raw=%s out=%v err=%v", raw, out, err)
	}

	unchanged := paramsRow(t, payload)
	newer, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "ver": "2.12.18"}, unchanged, "AAAA")
	if err != nil || newer["versions_per_process"] != 30.0 || objectAt(newer, "params")["band_enable"] != true {
		t.Fatalf("非目标版本不得套用 v2.12.17 适配: out=%v err=%v", newer, err)
	}
}

func TestGenerateParamsV21217RealV22LeafContract(t *testing.T) {
	row := &ParamsRow{Payload: json.RawMessage(`{
		"clip":{"head_trim_max":1.5,"mode":"shuffle","shuffle_segments":{"max":12,"min":6},"target_max":720,"target_min":600},
		"colors":{"bar":["0x00FF00"],"top_font":["white"]},
		"concat":{"detect_window":120,"hamming_max":10,"hash_size":8,"min_overlap":1,"sample_fps":2,"target_length":900},
		"concurrency":{"auto_concurrency":true,"ffmpeg_decoder_threads":1,"ffmpeg_encoder_threads":1,"ffmpeg_filter_complex_threads":1,"ffmpeg_filter_threads":1,"task_workers":1,"version_workers":1},
		"encode":{"audio_bitrate":"128k","audio_sample_rate":44100,"auto_encode":true,"bitrate":"4000k","bufsize":"8000k","codec":"h264_nvenc","maxrate":"4500k","min_size_mb":5,"preset":"p6","timeout":1800},
		"params":{"atempo_jitter":0.001,"audio_gain":{"max":3,"min":-2},"band_enable":true,"bar_alpha":{"max":0.12,"min":0.05},"bar_height":{"max":18,"min":12},"bar_width":{"max":100,"min":100},"color_temp_prob":0.4,"colorbalance_strength":{"max":0.8,"min":0.3},"crf_choices":[27,28],"ct_mix":{"max":0.7,"min":0.3},"ct_temperature":{"max":8000,"min":3000},"curves_mid":{"max":0.6,"min":0.4},"curves_y0":{"max":0.1,"min":0.001},"curves_y1":{"max":0.999,"min":0.9},"declared_duration":{"max":25200,"min":10800},"eq_jitter":0.02,"fps_choices":["23.8","29.8"],"hue_max":1.5,"hue_prob":0.7,"noise_prob":0.7,"pixel_shift":{"max":18,"min":10},"rotate_max":0.3,"rotate_prob":0.7,"scale_jitter":0.05,"scroll_font_size":{"max":17,"min":13},"scroll_speed":{"max":180,"min":100},"top_font_size":{"max":16,"min":12},"vibrance":{"max":0.5,"min":-0.5},"future_feature":{"mode":"adaptive"}},
		"spec":{"audio_bitrate":"128k","audio_sample_rate":44100,"bitrate":"4000k","bufsize":"8000k","maxrate":"4500k","min_size_mb":5},
		"texts":{"scroll":["scroll"],"top":["top"]},
		"versions_per_process":30,"workers":3,
		"future_domain":{"counter":9007199254740993}
	}`)}
	hw := map[string]any{
		"cpu_model": "i9", "gpu_model": "NVIDIA GeForce RTX 4060 Ti",
		"cpu_usage": 10.0, "gpu_usage": 5.0, "cpu_usage_avg": 10.0,
		"mem_free_mb": 30000.0, "mem_total_mb": 32768.0,
		"cpu_threads": 24.0, "encoder": "nvenc", "opencl": true,
	}
	out, err := GenerateParams(map[string]any{"band": true, "target": 1.0, "ver": "2.12.17", "hw": hw}, row, "AAAA")
	if err != nil {
		t.Fatal(err)
	}
	if objectAt(objectAt(out, "params"), "future_feature")["mode"] != "adaptive" ||
		!reflect.DeepEqual(objectAt(out, "future_domain")["counter"], json.Number("9007199254740993")) {
		t.Fatalf("未来未知字段应由动态协议完整保留: %v", out)
	}
	delete(objectAt(out, "params"), "future_feature")
	delete(out, "future_domain")

	classified := map[string]string{}
	addClass := func(class string, paths ...string) {
		for _, path := range paths {
			if previous, exists := classified[path]; exists {
				t.Fatalf("字段 %s 重复分类为 %s 和 %s", path, previous, class)
			}
			classified[path] = class
		}
	}
	addClass("remote-effective",
		"clip.head_trim_max", "clip.mode", "clip.shuffle_segments.max", "clip.shuffle_segments.min",
		"concat.detect_window", "concat.hamming_max", "concat.hash_size", "concat.min_overlap", "concat.sample_fps", "concat.target_length",
		"concurrency.ffmpeg_decoder_threads", "concurrency.ffmpeg_encoder_threads", "concurrency.ffmpeg_filter_complex_threads", "concurrency.ffmpeg_filter_threads", "concurrency.task_workers", "concurrency.version_workers",
		"encode.codec", "encode.gpu_chain", "encode.preset", "encode.timeout",
		"params.atempo_jitter", "params.audio_gain.max", "params.audio_gain.min",
		"params.bar_bottom_alpha.max", "params.bar_bottom_alpha.min", "params.bar_bottom_height.max", "params.bar_bottom_height.min", "params.bar_bottom_width.max", "params.bar_bottom_width.min",
		"params.bar_top_alpha.max", "params.bar_top_alpha.min", "params.bar_top_height.max", "params.bar_top_height.min", "params.bar_top_width.max", "params.bar_top_width.min",
		"params.color_temp_prob", "params.colorbalance_strength.max", "params.colorbalance_strength.min", "params.crf_choices",
		"params.ct_mix.max", "params.ct_mix.min", "params.ct_temperature.max", "params.ct_temperature.min",
		"params.curves_mid.max", "params.curves_mid.min", "params.curves_y0.max", "params.curves_y0.min", "params.curves_y1.max", "params.curves_y1.min",
		"params.declared_duration.max", "params.declared_duration.min", "params.eq_jitter", "params.fps_choices", "params.hue_max", "params.hue_prob", "params.noise_prob",
		"params.pixel_shift.max", "params.pixel_shift.min", "params.rotate_max", "params.rotate_prob", "params.scale_jitter",
		"params.scroll_font_size.max", "params.scroll_font_size.min", "params.scroll_speed.max", "params.scroll_speed.min", "params.top_font_size.max", "params.top_font_size.min", "params.vibrance.max", "params.vibrance.min",
		"spec.audio_bitrate", "spec.audio_sample_rate", "spec.bitrate", "spec.bufsize", "spec.maxrate", "spec.min_size_mb",
	)
	addClass("local-override",
		"clip.target_max", "clip.target_min", "params.band_bottom_enable", "params.band_top_enable",
		"colors.bar_bottom", "colors.bar_top", "colors.scroll_font", "colors.top_font", "texts.scroll", "texts.top",
	)
	addClass("server-side-control", "concurrency.auto_concurrency")

	leaves := map[string]bool{}
	var collect func(string, any)
	collect = func(prefix string, value any) {
		if object, ok := value.(map[string]any); ok {
			for key, child := range object {
				path := key
				if prefix != "" {
					path = prefix + "." + key
				}
				collect(path, child)
			}
			return
		}
		leaves[prefix] = true
	}
	collect("", out)
	for path := range leaves {
		if _, ok := classified[path]; !ok {
			t.Errorf("v2.12.17 响应存在未分类已知字段: %s", path)
		}
	}
	for path, class := range classified {
		if !leaves[path] {
			t.Errorf("%s 字段在 v2.12.17 响应中消失: %s", class, path)
		}
	}
	if len(leaves) != len(classified) {
		t.Fatalf("响应叶字段数与分类数不一致: leaves=%d classified=%d", len(leaves), len(classified))
	}
}

func TestGenerateParamsV21217CurrentV23LeafContract(t *testing.T) {
	payload := testParamsPayload()
	payload["versions_per_process"] = 30.0
	payload["workers"] = 3.0
	objectAt(objectAt(payload, "concurrency"), "automatic_concurrency")["enabled"] = true
	objectAt(objectAt(payload, "encoding"), "automatic_encoding")["enabled"] = true
	hw := map[string]any{
		"cpu_model": "i9", "gpu_model": "NVIDIA GeForce RTX 4060 Ti",
		"cpu_usage": 10.0, "gpu_usage": 5.0, "cpu_usage_avg": 10.0,
		"mem_free_mb": 30000.0, "mem_total_mb": 32768.0,
		"cpu_threads": 24.0, "encoder": "nvenc", "opencl": true,
	}
	out, err := GenerateParams(map[string]any{
		"band": true, "target": 1.0, "ver": "2.12.17", "hw": hw,
	}, paramsRow(t, payload), "AAAA")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"versions_per_process", "workers"} {
		if _, exists := out[key]; exists {
			t.Fatalf("v2.12.17 current v23 响应不应包含未消费字段 %s", key)
		}
	}

	classified := map[string]string{}
	addClass := func(class string, paths ...string) {
		for _, path := range paths {
			if previous, exists := classified[path]; exists {
				t.Fatalf("字段 %s 重复分类为 %s 和 %s", path, previous, class)
			}
			classified[path] = class
		}
	}
	addClass("remote-effective",
		"master.bad_frame_avoidance.avoid_bad_frames",
		"master.bad_frame_avoidance.black_min_dur",
		"master.bad_frame_avoidance.black_pix_th",
		"master.bad_frame_avoidance.freeze_min_dur",
		"master.bad_frame_avoidance.seg_black_budget",
		"master.cropping.max_head_trim_sec",
		"master.cropping.micro_segment_count.max",
		"master.cropping.micro_segment_count.min",
		"master.cropping.mode",
		"master.cropping.shuffle_segment_count.max",
		"master.cropping.shuffle_segment_count.min",
		"master.shot_alignment.scene_threshold",
		"master.shot_alignment.shuffle_align_shot",
		"master.transition.frames.max",
		"master.transition.frames.min",
		"master.transition.kind",
		"master.transition.probability",
		"concurrency.ffmpeg_threads.complex_filter_threads",
		"concurrency.ffmpeg_threads.decoder_threads",
		"concurrency.ffmpeg_threads.encoder_threads",
		"concurrency.ffmpeg_threads.filter_threads",
		"concurrency.task_scheduling.versions_per_task",
		"concurrency.task_scheduling.worker_count",
		"dedup.audio_adjustment.gain_db.max",
		"dedup.audio_adjustment.gain_db.min",
		"dedup.audio_adjustment.eq_bands",
		"dedup.audio_adjustment.eq_gain.max",
		"dedup.audio_adjustment.eq_gain.min",
		"dedup.audio_adjustment.pitch_semitone.max",
		"dedup.audio_adjustment.pitch_semitone.min",
		"dedup.audio_adjustment.stereo_width.max",
		"dedup.audio_adjustment.stereo_width.min",
		"dedup.audio_adjustment.tempo_jitter_ratio",
		"dedup.block_glitch.count.max",
		"dedup.block_glitch.count.min",
		"dedup.block_glitch.frames.max",
		"dedup.block_glitch.frames.min",
		"dedup.block_glitch.mode",
		"dedup.block_glitch.probability",
		"dedup.block_glitch.size_ratio.max",
		"dedup.block_glitch.size_ratio.min",
		"dedup.color_adjustment.drift_period_sec.max",
		"dedup.color_adjustment.drift_period_sec.min",
		"dedup.color_adjustment.eq_jitter_ratio",
		"dedup.color_adjustment.exposure_drift.max",
		"dedup.color_adjustment.exposure_drift.min",
		"dedup.color_adjustment.hue_drift_degrees.max",
		"dedup.color_adjustment.hue_drift_degrees.min",
		"dedup.color_adjustment.hue_max_degrees",
		"dedup.color_adjustment.hue_probability",
		"dedup.color_adjustment.temperature_kelvin.max",
		"dedup.color_adjustment.temperature_kelvin.min",
		"dedup.color_adjustment.temperature_mix_ratio.max",
		"dedup.color_adjustment.temperature_mix_ratio.min",
		"dedup.color_adjustment.temperature_probability",
		"dedup.color_balance.strength.max",
		"dedup.color_balance.strength.min",
		"dedup.container_duration.declared_duration_sec.max",
		"dedup.container_duration.declared_duration_sec.min",
		"dedup.container_metadata.metadata_jitter",
		"dedup.curves_and_vibrance.highlights_y.max",
		"dedup.curves_and_vibrance.highlights_y.min",
		"dedup.curves_and_vibrance.midtones_y.max",
		"dedup.curves_and_vibrance.midtones_y.min",
		"dedup.curves_and_vibrance.shadows_y.max",
		"dedup.curves_and_vibrance.shadows_y.min",
		"dedup.curves_and_vibrance.vibrance.max",
		"dedup.curves_and_vibrance.vibrance.min",
		"dedup.encoding_variation.crf_candidates",
		"dedup.encoding_variation.gop_jitter.max",
		"dedup.encoding_variation.gop_jitter.min",
		"dedup.geometry_transform.crop_offset_jitter_px.max",
		"dedup.geometry_transform.crop_offset_jitter_px.min",
		"dedup.geometry_transform.drift_amplitude_px.max",
		"dedup.geometry_transform.drift_amplitude_px.min",
		"dedup.geometry_transform.drift_path",
		"dedup.geometry_transform.drift_speed_px_per_sec.max",
		"dedup.geometry_transform.drift_speed_px_per_sec.min",
		"dedup.geometry_transform.mirror_probability",
		"dedup.geometry_transform.pixel_shift_px.max",
		"dedup.geometry_transform.pixel_shift_px.min",
		"dedup.geometry_transform.rotation_max_degrees",
		"dedup.geometry_transform.rotation_overscan_ratio",
		"dedup.geometry_transform.rotation_probability",
		"dedup.geometry_transform.scale_jitter_ratio",
		"dedup.geometry_transform.zoom_ease",
		"dedup.geometry_transform.zoom_keyframe_ratio.max",
		"dedup.geometry_transform.zoom_keyframe_ratio.min",
		"dedup.noise_disturbance.hot_pixel_density.max",
		"dedup.noise_disturbance.hot_pixel_density.min",
		"dedup.noise_disturbance.low_frequency_share.max",
		"dedup.noise_disturbance.low_frequency_share.min",
		"dedup.noise_disturbance.probability",
		"dedup.noise_disturbance.strength.max",
		"dedup.noise_disturbance.strength.min",
		"dedup.noise_disturbance.temporal_bucket_frames.max",
		"dedup.noise_disturbance.temporal_bucket_frames.min",
		"dedup.soft_glow.blend_mode",
		"dedup.soft_glow.implementation",
		"dedup.soft_glow.opacity.max",
		"dedup.soft_glow.opacity.min",
		"dedup.soft_glow.probability",
		"dedup.soft_glow.sigma.max",
		"dedup.soft_glow.sigma.min",
		"dedup.temporal_processing.black_frame_ratio.max",
		"dedup.temporal_processing.black_frame_ratio.min",
		"dedup.temporal_processing.drop_candidates_fps",
		"dedup.temporal_processing.drop_probability",
		"dedup.temporal_processing.frame_rate_candidates_fps",
		"dedup.temporal_processing.interpolation_mode",
		"dedup.temporal_processing.interpolation_probability",
		"dedup.vignette.probability",
		"dedup.vignette.strength.max",
		"dedup.vignette.strength.min",
		"encoding.encoder.codec",
		"encoding.encoder.preset",
		"encoding.encoder.timeout_sec",
		"encoding.gpu_color_pipeline.enabled",
		"master.assembly.minimum_overlap_sec",
		"master.assembly.target_duration_sec",
		"master.overlap_detection.hash_size",
		"master.overlap_detection.max_hamming_distance",
		"master.overlap_detection.sample_fps",
		"master.overlap_detection.window_sec",
		"spec.output_spec.audio_bitrate",
		"spec.output_spec.audio_sample_rate_hz",
		"spec.output_spec.minimum_file_size_mb",
		"spec.output_spec.video_buffer_size",
		"spec.output_spec.video_max_bitrate",
		"spec.output_spec.video_target_bitrate",
	)
	addClass("local-override",
		"master.cropping.window_duration_sec.max",
		"master.cropping.window_duration_sec.min",
		"overlay.bottom_band.automatic_height",
		"overlay.bottom_band.colors",
		"overlay.bottom_band.enabled",
		"overlay.bottom_band.height_px.max",
		"overlay.bottom_band.height_px.min",
		"overlay.bottom_band.opacity.max",
		"overlay.bottom_band.opacity.min",
		"overlay.scrolling_text.bottom_enabled",
		"overlay.scrolling_text.font_bold",
		"overlay.scrolling_text.font_colors",
		"overlay.scrolling_text.font_file",
		"overlay.scrolling_text.font_size_px.max",
		"overlay.scrolling_text.font_size_px.min",
		"overlay.scrolling_text.font_stroke_px.max",
		"overlay.scrolling_text.font_stroke_px.min",
		"overlay.scrolling_text.speed_px_per_sec.max",
		"overlay.scrolling_text.speed_px_per_sec.min",
		"overlay.scrolling_text.texts",
		"overlay.scrolling_text.top_enabled",
		"overlay.title.bottom_enabled",
		"overlay.title.font_bold",
		"overlay.title.font_colors",
		"overlay.title.font_file",
		"overlay.title.font_size_px.max",
		"overlay.title.font_size_px.min",
		"overlay.title.font_stroke_px.max",
		"overlay.title.font_stroke_px.min",
		"overlay.title.scroll_speed_px_per_sec.max",
		"overlay.title.scroll_speed_px_per_sec.min",
		"overlay.title.texts",
		"overlay.title.top_enabled",
		"overlay.top_band.automatic_height",
		"overlay.top_band.colors",
		"overlay.top_band.enabled",
		"overlay.top_band.height_px.max",
		"overlay.top_band.height_px.min",
		"overlay.top_band.opacity.max",
		"overlay.top_band.opacity.min",
	)
	addClass("server-side-control",
		"concurrency.automatic_concurrency.enabled",
		"encoding.automatic_encoding.enabled",
	)

	leaves := map[string]bool{}
	var collect func(string, any)
	collect = func(prefix string, value any) {
		if object, ok := value.(map[string]any); ok {
			for key, child := range object {
				path := key
				if prefix != "" {
					path = prefix + "." + key
				}
				collect(path, child)
			}
			return
		}
		leaves[prefix] = true
	}
	collect("", out)
	for path := range leaves {
		if _, ok := classified[path]; !ok {
			t.Errorf("current v23 响应存在未分类已知字段: %s", path)
		}
	}
	for path, class := range classified {
		if !leaves[path] {
			t.Errorf("%s 字段在 current v23 响应中消失: %s", class, path)
		}
	}
	if len(leaves) != 172 || len(leaves) != len(classified) {
		t.Fatalf("current v23 响应叶字段契约不完整: leaves=%d classified=%d", len(leaves), len(classified))
	}
}

func TestGenerateParamsPreservesUnknownLargeInteger(t *testing.T) {
	for _, literal := range []string{"9007199254740993", "9007199254740993.0", "9007199254740993e0"} {
		row := &ParamsRow{Payload: json.RawMessage(`{"future":{"counter":` + literal + `},"params":{}}`)}
		out, err := GenerateParams(map[string]any{"band": true, "target": 100.0}, row, "AAAA")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(out)
		if err != nil || !strings.Contains(string(raw), `"counter":`+literal) {
			t.Errorf("未知大整数 %s 被改写: raw=%s err=%v", literal, raw, err)
		}
	}
}

func TestGenerateParamsKeepsExtremeRangesWhenWatermarkWouldOverflow(t *testing.T) {
	for _, tc := range []struct {
		name, min, max string
	}{
		{"span overflow", "-1e308", "1e308"},
		{"rounding overflow", "1e307", "1.1e307"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := &ParamsRow{Payload: json.RawMessage(`{"dedup":{"noise_disturbance":{"strength":{"min":` + tc.min + `,"max":` + tc.max + `}}}}`)}
			out, err := GenerateParams(map[string]any{"band": true, "target": 100.0}, row, "AAAA")
			if err != nil {
				t.Fatal(err)
			}
			strength := objectAt(objectAt(objectAt(out, "dedup"), "noise_disturbance"), "strength")
			min, minErr := strconv.ParseFloat(tc.min, 64)
			max, maxErr := strconv.ParseFloat(tc.max, 64)
			if minErr != nil || maxErr != nil || strength["min"] != min || strength["max"] != max {
				t.Fatalf("溢出时应保留原区间: got=%v want=[%s,%s]", strength, tc.min, tc.max)
			}
			if _, err := json.Marshal(out); err != nil {
				t.Fatalf("合法极值区间应仍可编码: %v", err)
			}
		})
	}
}

func TestGenerateParamsLegacySnapshotTransformations(t *testing.T) {
	payload := map[string]any{
		"concat": map[string]any{"target_length": 900.0},
		"clip":   map[string]any{"mode": "shuffle"},
		"params": map[string]any{
			"band_top_enable":    true,
			"band_bottom_enable": true,
			"bar_alpha":          map[string]any{"min": 0.05, "max": 0.12, "future": "kept"},
			"noise_strength":     map[string]any{"min": 1.0, "max": 3.0},
			"future_range":       map[string]any{"min": 10.0, "max": 20.0},
			"future_param":       "kept",
		},
		"concurrency": map[string]any{
			"auto_concurrency": true,
			"version_workers":  1.0,
			"future_concurrency": map[string]any{
				"mode": "kept",
			},
		},
		"encode": map[string]any{
			"auto_encode":     true,
			"codec":           "libx264",
			"preset":          "medium",
			"future_encoding": "kept",
		},
	}
	hw := map[string]any{"cpu_model": "i9", "gpu_model": "NVIDIA GeForce RTX 4060 Ti", "cpu_usage": 10.0, "gpu_usage": 5.0, "mem_free_mb": 30000.0, "mem_total_mb": 32768.0, "cpu_threads": 24.0, "encoder": "nvenc", "opencl": true}
	out, err := GenerateParams(map[string]any{"band": false, "target": 100.0, "hw": hw}, paramsRow(t, payload), "AAAA-BBBB-CCCC-DDDD")
	if err != nil {
		t.Fatal(err)
	}
	params := out["params"].(map[string]any)
	if params["band_top_enable"] != false || params["band_bottom_enable"] != false {
		t.Fatalf("旧版 band=false 应关闭双色带: %v", params)
	}
	barAlpha := params["bar_alpha"].(map[string]any)
	futureRange := params["future_range"].(map[string]any)
	if barAlpha["min"] != 0 || barAlpha["max"] != 0 || barAlpha["future"] != "kept" ||
		futureRange["min"] != 10.0 || futureRange["max"] != 20.0 || params["future_param"] != "kept" {
		t.Fatalf("旧版已知字段应置零且未知字段完整保留: %v", params)
	}
	strength := params["noise_strength"].(map[string]any)
	if strength["min"] == 1.0 && strength["max"] == 3.0 {
		t.Fatalf("旧版参数区间应按卡收窄: %v", strength)
	}
	concurrency := out["concurrency"].(map[string]any)
	if positiveInt(concurrency["version_workers"]) <= 1 || objectAt(concurrency, "future_concurrency")["mode"] != "kept" {
		t.Fatalf("旧版自动并发应生效且保留未知字段: %v", concurrency)
	}
	encoding := out["encode"].(map[string]any)
	if encoding["codec"] != "h264_nvenc" || encoding["gpu_chain"] != true || encoding["future_encoding"] != "kept" {
		t.Fatalf("旧版自动编码应生效且保留未知字段: %v", encoding)
	}
}

func TestGenerateParamsWatermarkAndBandSwitch(t *testing.T) {
	const card = "AAAA-BBBB-CCCC-DDDD"
	out, err := GenerateParams(map[string]any{"band": true, "target": 100.0}, paramsRow(t, testParamsPayload()), card)
	if err != nil {
		t.Fatal(err)
	}
	strength := out["dedup"].(map[string]any)["noise_disturbance"].(map[string]any)["strength"].(map[string]any)
	if strength["min"].(float64) < 1 || strength["max"].(float64) > 3 || strength["min"] == 1.0 && strength["max"] == 3.0 {
		t.Fatalf("dedup 区间应按卡收窄: %v", strength)
	}
	out2, _ := GenerateParams(map[string]any{"band": true, "target": 100.0}, paramsRow(t, testParamsPayload()), card)
	if !reflect.DeepEqual(out, out2) {
		t.Fatal("同授权码下发应确定一致")
	}
	out, err = GenerateParams(map[string]any{"band": false, "target": 100.0}, paramsRow(t, testParamsPayload()), card)
	if err != nil {
		t.Fatal(err)
	}
	overlay := out["overlay"].(map[string]any)
	if overlay["top_band"].(map[string]any)["enabled"] != false || overlay["bottom_band"].(map[string]any)["enabled"] != false {
		t.Fatalf("band=false 应关闭色带: %v", overlay)
	}
	for _, layer := range []string{"title", "scrolling_text"} {
		m := overlay[layer].(map[string]any)
		if m["top_enabled"] != false || m["bottom_enabled"] != false {
			t.Fatalf("band=false 应关闭 %s: %v", layer, m)
		}
	}
}

func TestGenerateParamsAutoSwitches(t *testing.T) {
	hw := map[string]any{"cpu_model": "i9", "gpu_model": "NVIDIA GeForce RTX 4060 Ti", "cpu_usage": 10.0, "gpu_usage": 5.0, "cpu_usage_avg": 10.0, "mem_free_mb": 30000.0, "mem_total_mb": 32768.0, "cpu_threads": 24.0, "encoder": "nvenc", "opencl": true}
	p := testParamsPayload()
	concurrency := p["concurrency"].(map[string]any)
	concurrency["automatic_concurrency"].(map[string]any)["enabled"] = true
	concurrency["future_concurrency"] = "kept"
	concurrency["task_scheduling"].(map[string]any)["future_task_field"] = 17.0
	encoding := p["encoding"].(map[string]any)
	encoding["automatic_encoding"].(map[string]any)["enabled"] = true
	encoding["future_encoding"] = "kept"
	encoding["encoder"].(map[string]any)["future_encoder_field"] = true
	encoding["gpu_color_pipeline"].(map[string]any)["future_gpu_field"] = true
	out, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "hw": hw}, paramsRow(t, p), "AAAA-BBBB-CCCC-DDDD")
	if err != nil {
		t.Fatal(err)
	}
	conc := out["concurrency"].(map[string]any)
	tasks := conc["task_scheduling"].(map[string]any)
	ff := conc["ffmpeg_threads"].(map[string]any)
	if tasks["worker_count"] != 1 || tasks["versions_per_task"].(int) <= 3 || ff["decoder_threads"] == nil {
		t.Fatalf("自动并发未写入新嵌套结构: %v", conc)
	}
	enc := out["encoding"].(map[string]any)
	if enc["encoder"].(map[string]any)["codec"] != "h264_nvenc" || enc["gpu_color_pipeline"].(map[string]any)["enabled"] != true {
		t.Fatalf("自动编码/GPU chain 未写入新嵌套结构: %v", enc)
	}
	if enc["encoder"].(map[string]any)["timeout_sec"] != baseTimeoutSec*tasks["versions_per_task"].(int) {
		t.Fatalf("timeout 未随并发缩放: %v", enc)
	}
	if conc["future_concurrency"] != "kept" || tasks["future_task_field"] != 17.0 {
		t.Fatalf("自动并发不得删除动态字段: %v", conc)
	}
	if enc["future_encoding"] != "kept" || enc["encoder"].(map[string]any)["future_encoder_field"] != true || enc["gpu_color_pipeline"].(map[string]any)["future_gpu_field"] != true {
		t.Fatalf("自动编码不得删除动态字段: %v", enc)
	}
}

// 音色配置版本门控:<2.13.0 客户端不下发(旧端不认识这些节),>=2.13.0 原样透传。
func TestGenerateParamsAudioTimbreVersionGate(t *testing.T) {
	payload := map[string]any{
		"dedup": map[string]any{
			"audio_timbre": map[string]any{
				"enabled":  true,
				"fallback": "dsp",
			},
			"voice_conversion": map[string]any{
				"enabled":    true,
				"voice_pick": "round_robin",
			},
		},
	}
	for _, ver := range []string{"", "2.12.31", "1.9.0"} {
		out, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "ver": ver}, paramsRow(t, payload), "AAAA")
		if err != nil {
			t.Fatal(err)
		}
		dedup := objectAt(out, "dedup")
		for _, key := range []string{"audio_timbre", "dsp_coloring", "stem_separation", "voice_conversion"} {
			if section := objectAt(dedup, key); section != nil {
				t.Fatalf("ver=%q 不应下发 dedup.%s: %v", ver, key, section)
			}
		}
	}
	out, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "ver": "2.13.0"}, paramsRow(t, payload), "AAAA")
	if err != nil {
		t.Fatal(err)
	}
	at := objectAt(objectAt(out, "dedup"), "audio_timbre")
	if at == nil || at["enabled"] != true {
		t.Fatalf("ver=2.13.0 应透传 audio_timbre: %v", at)
	}
	vc := objectAt(objectAt(out, "dedup"), "voice_conversion")
	if vc == nil || vc["voice_pick"] != "round_robin" {
		t.Fatalf("dedup.voice_conversion 子节应原样透传: %v", vc)
	}
}

// 音色处理四个区间字段进入卡级缩窄白名单:缩窄后仍在原区间内且同卡可复现。
func TestNarrowAudioTimbreRanges(t *testing.T) {
	payload := func() map[string]any {
		return map[string]any{"dedup": map[string]any{
			"dsp_coloring": map[string]any{
				"reverb_delay_ms": map[string]any{"min": 40.0, "max": 90.0},
				"reverb_decay":    map[string]any{"min": 0.2, "max": 0.5},
			},
			"stem_separation": map[string]any{
				"vocal_gain": map[string]any{"min": 0.9, "max": 1.1},
				"bgm_gain":   map[string]any{"min": 0.85, "max": 1.0},
			},
		}}
	}
	out1, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "ver": "2.13.0"}, paramsRow(t, payload()), "CARD1")
	if err != nil {
		t.Fatal(err)
	}
	out2, err := GenerateParams(map[string]any{"band": true, "target": 100.0, "ver": "2.13.0"}, paramsRow(t, payload()), "CARD1")
	if err != nil {
		t.Fatal(err)
	}
	check := func(out map[string]any, path ...string) map[string]any {
		m := out
		for _, p := range path {
			m = objectAt(m, p)
			if m == nil {
				t.Fatalf("路径 %v 缺失", path)
			}
		}
		return m
	}
	bounds := []struct {
		rng  map[string]any
		lo   float64
		hi   float64
		path []string
	}{
		{nil, 40, 90, []string{"dedup", "dsp_coloring", "reverb_delay_ms"}},
		{nil, 0.2, 0.5, []string{"dedup", "dsp_coloring", "reverb_decay"}},
		{nil, 0.9, 1.1, []string{"dedup", "stem_separation", "vocal_gain"}},
		{nil, 0.85, 1.0, []string{"dedup", "stem_separation", "bgm_gain"}},
	}
	for i := range bounds {
		r1 := check(out1, bounds[i].path...)
		r2 := check(out2, bounds[i].path...)
		lo, _ := r1["min"].(float64)
		hi, _ := r1["max"].(float64)
		if lo < bounds[i].lo || hi > bounds[i].hi || hi <= lo {
			t.Fatalf("%v 缩窄越界: [%v,%v] ⊄ [%v,%v]", bounds[i].path, lo, hi, bounds[i].lo, bounds[i].hi)
		}
		if !reflect.DeepEqual(r1, r2) {
			t.Fatalf("%v 同卡两次缩窄不一致: %v vs %v", bounds[i].path, r1, r2)
		}
	}
}
