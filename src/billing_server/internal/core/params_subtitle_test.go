package core

import (
	"encoding/json"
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
	if value, _ := defsAt(got, "subtitle", "mode"); value != "off" {
		t.Fatalf("subtitle.mode 默认应为 off: %#v", value)
	}
	if value, _ := defsAt(got, "subtitle", "text", "conversion"); value != "none" {
		t.Fatalf("字幕转换默认应为 none: %#v", value)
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
		"subtitle":{"mode":"off","text":{"conversion":"none","rewrite":false},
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
		{"mode", `{"subtitle":{"mode":"unknown"}}`, "subtitle.mode"},
		{"conversion", `{"subtitle":{"text":{"conversion":"unknown"}}}`, "subtitle.text.conversion"},
		{"band low", `{"subtitle":{"detection":{"band_start":0.49}}}`, "band_start"},
		{"band high", `{"subtitle":{"detection":{"band_start":1}}}`, "band_start"},
		{"negative gap", `{"subtitle":{"detection":{"close_gap":-1}}}`, "close_gap"},
		{"font path", `{"subtitle":{"style":{"font_file":"C:/Fonts/a.otf"}}}`, "font_file"},
		{"lines", `{"subtitle":{"style":{"max_lines":3}}}`, "max_lines"},
		{"crf", `{"subtitle":{"output":{"crf":52}}}`, "crf"},
		{"remaster output", `{"subtitle":{"mode":"remaster","output":{"write_srt":false}}}`, "write_srt"},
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
