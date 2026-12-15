package core

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestSubtitleDefaultsAndCurrentCompletion(t *testing.T) {
	raw, err := completeParamsPayload(json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := defsDecode(t, raw)
	if value, _ := defsAt(got, "subtitle", "processing", "mode"); value != "off" {
		t.Fatalf("subtitle.processing.mode 默认应为 off: %#v", value)
	}
	if _, present := defsAt(got, "subtitle", "mode"); present {
		t.Fatal("当前配置不得再含 subtitle.mode 根字段")
	}
	if value, _ := defsAt(got, "subtitle", "text", "conversion"); value != "none" {
		t.Fatalf("字幕转换默认应为 none: %#v", value)
	}
	if value := mustDefsAt(t, got, "subtitle", "detection", "inpaint_mode"); value != "sttn-auto" {
		t.Fatalf("字幕修复引擎默认应为 sttn-auto: %#v", value)
	}
	if value := mustDefsAt(t, got, "subtitle", "detection", "ocr_model"); value != "PP_OCRv5_SERVER" {
		t.Fatalf("字幕检测模型默认应为 PP_OCRv5_SERVER: %#v", value)
	}
	defsNum(t, mustDefsAt(t, got, "subtitle", "detection", "band_start"), "0.58")
	defsNum(t, mustDefsAt(t, got, "subtitle", "style", "font_size"), "0")
	defsNum(t, mustDefsAt(t, got, "subtitle", "style", "max_lines"), "2")
	defsNum(t, mustDefsAt(t, got, "subtitle", "output", "crf"), "17")
	for _, path := range [][]string{
		{"subtitle", "detection", "motion"}, {"subtitle", "detection", "alpha"}, {"subtitle", "detection", "grain"},
		{"subtitle", "output", "write_srt"}, {"subtitle", "output", "write_ass"}, {"subtitle", "output", "burn_in"}, {"subtitle", "output", "verify"},
		{"highlight", "media", "subtitle_enabled"},
	} {
		if value := mustDefsAt(t, got, path...); value != true {
			t.Fatalf("%v 应保持默认 true: %#v", path, value)
		}
	}

	explicit := json.RawMessage(`{
		"subtitle":{"processing":{"mode":"off"},"text":{"conversion":"none","rewrite":false},
		"style":{"override_font":false,"font_file":"Explicit.otf","font_size":0},
		"output":{"write_srt":false,"write_ass":false,"burn_in":false,"verify":false,"crf":0}},
		"future_extension":{"enabled":false}
	}`)
	raw, err = completeParamsPayload(explicit, nil)
	if err != nil {
		t.Fatal(err)
	}
	got = defsDecode(t, raw)
	for _, path := range [][]string{
		{"subtitle", "text", "rewrite"}, {"subtitle", "style", "override_font"},
		{"subtitle", "output", "write_srt"}, {"subtitle", "output", "write_ass"},
		{"subtitle", "output", "burn_in"}, {"subtitle", "output", "verify"}, {"future_extension", "enabled"},
	} {
		if value := mustDefsAt(t, got, path...); value != false {
			t.Fatalf("显式 false 被覆盖 %v: %#v", path, value)
		}
	}
	defsNum(t, mustDefsAt(t, got, "subtitle", "style", "font_size"), "0")
	defsNum(t, mustDefsAt(t, got, "subtitle", "output", "crf"), "0")
	if value := mustDefsAt(t, got, "subtitle", "style", "font_file"); value != "Explicit.otf" {
		t.Fatalf("显式字体 ID 被覆盖: %#v", value)
	}
}

func TestSubtitleLegacyRootModeRejected(t *testing.T) {
	conflict := `{"subtitle":{"mode":"off","processing":{"mode":"remove"}}}`
	for _, tc := range []struct {
		name     string
		payload  string
		previous string
	}{
		{name: "explicit", payload: `{"subtitle":{"mode":"remove"}}`},
		{name: "previous", payload: `{}`, previous: `{"subtitle":{"mode":"remaster"}}`},
		{name: "conflict", payload: conflict},
		{name: "previous conflict", payload: `{}`, previous: conflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := completeParamsPayload(json.RawMessage(tc.payload), json.RawMessage(tc.previous))
			if err == nil || !strings.Contains(err.Error(), "subtitle") || !strings.Contains(err.Error(), "mode") {
				t.Fatalf("旧根 mode 必须按未知字段拒绝: %v", err)
			}
		})
	}
}

func TestSubtitleMultiBlockConfigurationSmoke(t *testing.T) {
	for _, tc := range []struct {
		name     string
		subtitle string
	}{
		{
			name:     "off preserves explicit false and zero",
			subtitle: `{"processing":{"mode":"off"},"detection":{"inpaint_mode":"opencv","ocr_model":"PP_OCRv5_MOBILE","band_start":0.5,"scene_threshold":0,"close_gap":0,"edge_pad":0,"motion":false,"alpha":false,"grain":false},"text":{"conversion":"none","rewrite":false},"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf","auto_fit_font_size":true,"font_size":0,"max_lines":1,"bottom_margin":0,"outline":0,"shadow":0},"output":{"write_srt":false,"write_ass":false,"burn_in":false,"verify":false,"crf":0}}`,
		},
		{
			name:     "remove detection and verification",
			subtitle: `{"processing":{"mode":"remove"},"detection":{"inpaint_mode":"sttn-auto","ocr_model":"PP_OCRv5_SERVER","band_start":0.73,"scene_threshold":0.42,"close_gap":36,"edge_pad":5,"motion":true,"alpha":false,"grain":true},"text":{"conversion":"none","rewrite":false},"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf","auto_fit_font_size":true,"font_size":0,"max_lines":2,"bottom_margin":48,"outline":2,"shadow":1},"output":{"write_srt":true,"write_ass":false,"burn_in":false,"verify":true,"crf":19}}`,
		},
		{
			name:     "remaster s2t rewrite and font",
			subtitle: `{"processing":{"mode":"remaster"},"detection":{"inpaint_mode":"lama","ocr_model":"PP_OCRv5_MOBILE","band_start":0.61,"scene_threshold":0.3,"close_gap":18,"edge_pad":3,"motion":false,"alpha":true,"grain":true},"text":{"conversion":"s2t","rewrite":true},"style":{"override_font":true,"font_file":"SourceHanSerifCN-Bold.otf","auto_fit_font_size":false,"font_size":52,"max_lines":1,"bottom_margin":64,"outline":3,"shadow":0},"output":{"write_srt":true,"write_ass":true,"burn_in":true,"verify":true,"crf":16}}`,
		},
		{
			name:     "remaster t2s custom style and output",
			subtitle: `{"processing":{"mode":"remaster"},"detection":{"inpaint_mode":"propainter","ocr_model":"PP_OCRv5_SERVER","band_start":0.66,"scene_threshold":0.8,"close_gap":12,"edge_pad":1,"motion":true,"alpha":true,"grain":false},"text":{"conversion":"t2s","rewrite":false},"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf","auto_fit_font_size":false,"font_size":44,"max_lines":2,"bottom_margin":32,"outline":1,"shadow":2},"output":{"write_srt":true,"write_ass":true,"burn_in":true,"verify":false,"crf":23}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := completeParamsPayload(json.RawMessage(`{"subtitle":`+tc.subtitle+`}`), nil)
			if err != nil {
				t.Fatal(err)
			}
			want := defsDecode(t, json.RawMessage(tc.subtitle))
			if got := mustDefsAt(t, defsDecode(t, raw), "subtitle"); !reflect.DeepEqual(got, want) {
				t.Fatalf("多子块配置保存后漂移\ngot=%#v\nwant=%#v", got, want)
			}
		})
	}
}

func TestSubtitleModelChoices(t *testing.T) {
	for _, mode := range []string{"sttn-auto", "sttn-det", "lama", "propainter", "opencv"} {
		for _, ocr := range []string{"PP_OCRv5_MOBILE", "PP_OCRv5_SERVER"} {
			payload := `{"subtitle":{"detection":{"inpaint_mode":"` + mode + `","ocr_model":"` + ocr + `"}}}`
			raw, err := completeParamsPayload(json.RawMessage(payload), nil)
			if err != nil {
				t.Fatalf("模型组合 %s/%s 应合法: %v", mode, ocr, err)
			}
			got := defsDecode(t, raw)
			if value := mustDefsAt(t, got, "subtitle", "detection", "inpaint_mode"); value != mode {
				t.Fatalf("修复模式保存漂移: %#v", value)
			}
			if value := mustDefsAt(t, got, "subtitle", "detection", "ocr_model"); value != ocr {
				t.Fatalf("检测模型保存漂移: %#v", value)
			}
		}
	}
}

func TestSubtitleMaxLinesAllowsOneOrTwo(t *testing.T) {
	for _, lines := range []int{1, 2} {
		raw, err := completeParamsPayload(json.RawMessage(`{"subtitle":{"style":{"max_lines":`+strconv.Itoa(lines)+`}}}`), nil)
		if err != nil {
			t.Fatalf("max_lines=%d 应合法: %v", lines, err)
		}
		defsNum(t, mustDefsAt(t, defsDecode(t, raw), "subtitle", "style", "max_lines"), strconv.Itoa(lines))
	}
}

func TestSubtitleCurrentSchemaRejectsInvalidValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		want    string
	}{
		{"unknown root", `{"subtitle":{"unknown":true}}`, "subtitle"},
		{"unknown nested", `{"subtitle":{"detection":{"unknown":true}}}`, "unknown"},
		{"wrong type", `{"subtitle":{"detection":{"close_gap":"24"}}}`, "close_gap"},
		{"mode", `{"subtitle":{"processing":{"mode":"unknown"}}}`, "subtitle.processing.mode"},
		{"inpaint mode", `{"subtitle":{"detection":{"inpaint_mode":"temporal"}}}`, "subtitle.detection.inpaint_mode"},
		{"ocr model", `{"subtitle":{"detection":{"ocr_model":"PP_OCRv4_SERVER"}}}`, "subtitle.detection.ocr_model"},
		{"conversion", `{"subtitle":{"text":{"conversion":"unknown"}}}`, "subtitle.text.conversion"},
		{"band low", `{"subtitle":{"detection":{"band_start":0.49}}}`, "band_start"},
		{"band high", `{"subtitle":{"detection":{"band_start":1}}}`, "band_start"},
		{"negative gap", `{"subtitle":{"detection":{"close_gap":-1}}}`, "close_gap"},
		{"font path", `{"subtitle":{"style":{"font_file":"C:/Fonts/a.otf"}}}`, "font_file"},
		{"lines", `{"subtitle":{"style":{"max_lines":3}}}`, "max_lines"},
		{"crf", `{"subtitle":{"output":{"crf":52}}}`, "crf"},
		{"remaster srt output", `{"subtitle":{"processing":{"mode":"remaster"},"output":{"write_srt":false}}}`, "write_srt"},
		{"remaster ass output", `{"subtitle":{"processing":{"mode":"remaster"},"output":{"write_ass":false}}}`, "write_ass"},
		{"remaster burn output", `{"subtitle":{"processing":{"mode":"remaster"},"output":{"burn_in":false}}}`, "burn_in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := completeParamsPayload(json.RawMessage(tc.payload), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应拒绝非法字幕配置并包含 %q: %v", tc.want, err)
			}
		})
	}
}

func mustDefsAt(t *testing.T, value map[string]any, path ...string) any {
	t.Helper()
	got, ok := defsAt(value, path...)
	if !ok {
		t.Fatalf("缺少默认路径 %v", path)
	}
	return got
}
