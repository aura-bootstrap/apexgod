package core

import (
	"encoding/json"
	"reflect"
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
		"master": map[string]any{"assembly": map[string]any{"target_duration_sec": 3600.0, "minimum_overlap_sec": 1.0}, "overlap_detection": map[string]any{"window_sec": 120, "sample_fps": 2, "hash_size": 8, "max_hamming_distance": 10}},
		"clip":   map[string]any{"cropping": map[string]any{"mode": "full", "window_duration_sec": map[string]any{"min": 600.0, "max": 720.0}, "max_head_trim_sec": 1.5, "shuffle_segment_count": map[string]any{"min": 6.0, "max": 12.0}}},
		"dedup": map[string]any{
			"geometry_transform":  map[string]any{"pixel_shift_px": map[string]any{"min": 10.0, "max": 18.0}, "scale_jitter_ratio": 0.03, "rotation_max_degrees": 0.3, "rotation_probability": 0.7},
			"temporal_processing": map[string]any{"frame_rate_candidates_fps": []any{"25"}, "interpolation_probability": 0.6, "interpolation_mode": "linear"},
			"color_adjustment":    map[string]any{"eq_jitter_ratio": 0.02, "hue_max_degrees": 3.28, "hue_probability": 0.7, "temperature_probability": 0.4, "temperature_kelvin": map[string]any{"min": 3000.0, "max": 8000.0}, "temperature_mix_ratio": map[string]any{"min": 0.3, "max": 0.7}},
			"noise_disturbance":   map[string]any{"probability": 0.7, "strength": map[string]any{"min": 1.0, "max": 3.0}, "temporal_bucket_frames": map[string]any{"min": 1., "max": 4.}, "low_frequency_share": map[string]any{"min": .1, "max": .16}, "hot_pixel_density": map[string]any{"min": .0001, "max": .0003}},
			"audio_adjustment":    map[string]any{"tempo_jitter_ratio": .001, "gain_db": map[string]any{"min": -2., "max": 3.}}, "encoding_variation": map[string]any{"crf_candidates": []any{27., 28.}}, "curves_and_vibrance": map[string]any{"shadows_y": map[string]any{"min": .001, "max": .1}, "midtones_y": map[string]any{"min": .4, "max": .6}, "highlights_y": map[string]any{"min": .9, "max": .999}, "vibrance": map[string]any{"min": -.5, "max": .5}}, "color_balance": map[string]any{"strength": map[string]any{"min": .3, "max": .8}}, "container_duration": map[string]any{"declared_duration_sec": map[string]any{"min": 10800., "max": 25200.}},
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

func TestGenerateParamsRequiresCurrentSevenDomains(t *testing.T) {
	ti := map[string]any{"band": true, "target": 100.0}
	legacy := map[string]any{"concat": map[string]any{}, "clip": map[string]any{}, "params": map[string]any{}}
	if _, err := GenerateParams(ti, paramsRow(t, legacy), "AAAA"); err == nil {
		t.Fatal("旧 Schema 应拒绝")
	}
	for _, missing := range []string{"master", "clip", "dedup", "overlay", "encoding", "spec", "concurrency"} {
		p := testParamsPayload()
		delete(p, missing)
		if _, err := GenerateParams(ti, paramsRow(t, p), "AAAA"); err == nil {
			t.Fatalf("缺少 %s 应拒绝", missing)
		}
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
	p["concurrency"].(map[string]any)["automatic_concurrency"].(map[string]any)["enabled"] = true
	p["encoding"].(map[string]any)["automatic_encoding"].(map[string]any)["enabled"] = true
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
}
