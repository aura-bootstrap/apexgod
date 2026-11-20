package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/quick"
)

func TestMigrateLegacyClipJSONMovesAllFieldsWithoutChangingInput(t *testing.T) {
	input := []byte(`{
		"master":{"assembly":{"target_duration_sec":900}},
		"clip":{
			"cropping":{"mode":"shuffle","window_duration_sec":{"min":0,"max":37.5},"max_head_trim_sec":0,"max_tail_trim_sec":12,"lead_random_sec":{"min":1,"max":2}},
			"bookends":{"intro_enabled":false,"intro_path":"","outro_enabled":false,"outro_path":""},
			"transition":{"probability":0,"kind":"","frames":{"min":0,"max":0}},
			"shuffle_align_shot":false,"scene_threshold":0,
			"avoid_bad_frames":false,"black_min_dur":0,"black_pix_th":0,"freeze_min_dur":0,"seg_black_budget":0,
			"future_extension":[1,false,null]
		},
		"tail":true
	}`)
	original := append([]byte(nil), input...)
	got, changed, err := MigrateLegacyClipJSON(input)
	if err != nil || !changed {
		t.Fatalf("迁移失败: changed=%v err=%v", changed, err)
	}
	if !bytes.Equal(input, original) {
		t.Fatal("迁移不得改写输入原始字节")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(got, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["clip"]; ok {
		t.Fatalf("最新对象仍含 clip: %s", got)
	}
	if string(top["tail"]) != "true" {
		t.Fatalf("其他顶层字段被改动: %s", got)
	}
	master := decodeMigrationObject(t, top["master"])
	if !reflect.DeepEqual(master["assembly"], map[string]any{"target_duration_sec": json.Number("900")}) {
		t.Fatalf("已有 master 域被改动: %#v", master["assembly"])
	}
	want := map[string]any{
		"cropping": map[string]any{
			"mode": "shuffle", "window_duration_sec": map[string]any{"min": json.Number("0"), "max": json.Number("37.5")},
			"max_head_trim_sec": json.Number("0"), "max_tail_trim_sec": json.Number("12"),
			"lead_random_sec": map[string]any{"min": json.Number("1"), "max": json.Number("2")},
		},
		"bookends": map[string]any{
			"intro_enabled": false, "intro_path": "", "outro_enabled": false, "outro_path": "",
		},
		"transition": map[string]any{
			"probability": json.Number("0"), "kind": "", "frames": map[string]any{"min": json.Number("0"), "max": json.Number("0")},
		},
		"shuffle_align_shot": false, "scene_threshold": json.Number("0"),
		"avoid_bad_frames": false, "black_min_dur": json.Number("0"), "black_pix_th": json.Number("0"),
		"freeze_min_dur": json.Number("0"), "seg_black_budget": json.Number("0"),
		"future_extension": []any{json.Number("1"), false, nil},
	}
	for key, value := range want {
		if !reflect.DeepEqual(master[key], value) {
			t.Errorf("master.%s = %#v; want %#v", key, master[key], value)
		}
	}
	again, changedAgain, err := MigrateLegacyClipJSON(got)
	if err != nil || changedAgain || !bytes.Equal(again, got) {
		t.Fatalf("迁移应幂等: changed=%v err=%v equal=%v", changedAgain, err, bytes.Equal(again, got))
	}
}

func TestMigrateLegacyClipJSONRejectsAmbiguousOrMalformedObjects(t *testing.T) {
	for _, tc := range []struct {
		name, input, contains string
	}{
		{"clip 非对象", `{"clip":[]}`, "clip 须为对象"},
		{"master 非对象", `{"master":false,"clip":{}}`, "master 须为对象"},
		{"新旧叶冲突", `{"master":{"cropping":{"mode":"full"}},"clip":{"cropping":{"mode":"shuffle"}}}`, "master.cropping.mode"},
		{"多余 JSON", `{"clip":{}} {}`, "JSON 含多余内容"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := MigrateLegacyClipJSON([]byte(tc.input)); err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("err=%v; want 包含 %q", err, tc.contains)
			}
		})
	}
	var latest Config
	if err := DecodeStrict([]byte(`{"clip":{}}`), &latest); err == nil {
		t.Fatal("最新严格入口不得接受 clip")
	}
}

func TestMigrateLegacyClipJSONProperties(t *testing.T) {
	property := func(enabled bool, min, max uint16) bool {
		legacy := map[string]any{
			"clip": map[string]any{
				"cropping": map[string]any{"mode": "shuffle", "window_duration_sec": map[string]any{"min": min, "max": max}},
				"bookends": map[string]any{"intro_enabled": enabled},
			},
		}
		raw, err := json.Marshal(legacy)
		if err != nil {
			return false
		}
		migrated, changed, err := MigrateLegacyClipJSON(raw)
		if err != nil || !changed {
			return false
		}
		var top map[string]json.RawMessage
		if json.Unmarshal(migrated, &top) != nil {
			return false
		}
		if _, exists := top["clip"]; exists {
			return false
		}
		master := decodeMigrationObject(t, top["master"])
		cropping := master["cropping"].(map[string]any)
		window := cropping["window_duration_sec"].(map[string]any)
		bookends := master["bookends"].(map[string]any)
		if cropping["mode"] != "shuffle" || bookends["intro_enabled"] != enabled ||
			window["min"] != json.Number(strconv.FormatUint(uint64(min), 10)) ||
			window["max"] != json.Number(strconv.FormatUint(uint64(max), 10)) {
			return false
		}
		again, changedAgain, err := MigrateLegacyClipJSON(migrated)
		return err == nil && !changedAgain && bytes.Equal(again, migrated)
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

func decodeMigrationObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		t.Fatal(err)
	}
	return object
}
