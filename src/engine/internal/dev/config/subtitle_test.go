package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSubtitleDefaultsStrictSchemaAndExplicitOverlay(t *testing.T) {
	if got := Default().Subtitle; !reflect.DeepEqual(got, DefaultSubtitle()) || got.Processing.Mode != "off" {
		t.Fatalf("完整字幕默认漂移: %+v", got)
	}
	local := DefaultLocal()
	if !local.CoreEmpty() || local.Subtitle.Processing.Mode != "off" || local.Subtitle.Detection != (SubtitleDetectionCfg{}) || local.Subtitle.Output != (SubtitleOutputCfg{}) {
		t.Fatalf("本地出厂应只保留五叶选择且 Core 为空: %+v", local.Subtitle)
	}
	raw, err := MarshalLocal(local)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	var subtitle map[string]json.RawMessage
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	if len(subtitle) != 3 || subtitle["processing"] == nil || subtitle["mode"] != nil || subtitle["text"] == nil || subtitle["style"] == nil {
		t.Fatalf("本地字幕投影键集错误: %s", object["subtitle"])
	}
	for _, forbidden := range []string{"detection", "output"} {
		if _, exists := subtitle[forbidden]; exists {
			t.Fatalf("高级字段 %s 不得进入本地快照", forbidden)
		}
	}

	core := DefaultCoreProfile()
	core.Subtitle.Processing.Mode = "remaster"
	core.Subtitle.Text.Conversion = "s2t"
	core.Subtitle.Text.Rewrite = true
	core.Subtitle.Style.OverrideFont = true
	core.Subtitle.Style.FontFile = "Server.otf"
	core.Subtitle.Detection.BandStart = 0.73
	core.Subtitle.Output.CRF = 23
	merged := MergeCore(local, core)
	if merged.Subtitle.Processing.Mode != "off" || merged.Subtitle.Text.Conversion != "none" || merged.Subtitle.Text.Rewrite || merged.Subtitle.Style.OverrideFont || merged.Subtitle.Style.FontFile != DefaultSubtitle().Style.FontFile {
		t.Fatalf("显式本地值被参数库覆盖: %+v", merged.Subtitle)
	}
	if merged.Subtitle.Detection.BandStart != 0.73 || merged.Subtitle.Output.CRF != 23 {
		t.Fatalf("高级参数应每次从 Core 叠加: %+v", merged.Subtitle)
	}
	merged.ZeroizeCore()
	if !merged.CoreEmpty() || merged.Subtitle.Detection != (SubtitleDetectionCfg{}) || merged.Subtitle.Output != (SubtitleOutputCfg{}) {
		t.Fatal("ZeroizeCore 必须清除字幕高级参数")
	}

	object["subtitle"] = json.RawMessage(`{"text":{"rewrite":false}}`)
	raw, _ = json.Marshal(object)
	sparse, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	merged = MergeCore(sparse, core)
	if merged.Subtitle.Processing.Mode != "remaster" || merged.Subtitle.Text.Conversion != "s2t" || merged.Subtitle.Text.Rewrite || !merged.Subtitle.Style.OverrideFont || merged.Subtitle.Style.FontFile != "Server.otf" {
		t.Fatalf("稀疏 Overlay 合并错误: %+v", merged.Subtitle)
	}
	snapshot, err := MarshalLocal(sparse)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(snapshot, []byte(`"subtitle":{"text":{"rewrite":false}}`)) {
		t.Fatalf("快照应保留稀疏显式 false: %s", snapshot)
	}
}

func TestSubtitleLegacyDefaultsAndStrictValidation(t *testing.T) {
	full, err := json.Marshal(DefaultCoreProfile())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	object = make(map[string]json.RawMessage)
	_ = json.Unmarshal(full, &object)
	delete(object, "subtitle")
	legacy, _ := json.Marshal(object)
	var restored CoreProfile
	if err := DecodeStrict(legacy, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.Subtitle, DefaultSubtitle()) {
		t.Fatalf("旧完整 Core 应只在内存补 off 默认: %+v", restored.Subtitle)
	}
	if err := RequireFullSchema(legacy); err != nil {
		t.Fatalf("旧完整 Schema 应允许缺省字幕域: %v", err)
	}

	local, _ := MarshalLocal(DefaultLocal())
	object = make(map[string]json.RawMessage)
	_ = json.Unmarshal(local, &object)
	delete(object, "subtitle")
	oldLocal, err := DecodeLocal(mustJSON(object))
	if err != nil {
		t.Fatal(err)
	}
	if oldLocal.Subtitle.Processing.Mode != "off" || oldLocal.Subtitle.Text.Conversion != "none" {
		t.Fatalf("旧本地配置应恢复 off/none: %+v", oldLocal.Subtitle)
	}

	object = make(map[string]json.RawMessage)
	_ = json.Unmarshal(full, &object)
	object["subtitle"] = json.RawMessage(`{"mode":"off"}`)
	if err := RequireFullSchema(mustJSON(object)); err == nil {
		t.Fatal("完整 Core 的部分 subtitle 域必须拒绝")
	}
	object["subtitle"] = json.RawMessage(`{"processing":{"mode":"off"},"detection":{"band_start":0.58,"scene_threshold":0.35,"close_gap":24,"edge_pad":2,"motion":true,"alpha":true,"grain":true,"unknown":true},"text":{"conversion":"none","rewrite":false},"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf","font_size":0,"max_lines":2,"bottom_margin":48,"outline":2,"shadow":1},"output":{"write_srt":true,"write_ass":true,"burn_in":true,"verify":true,"crf":17}}`)
	if err := RequireFullSchema(mustJSON(object)); err == nil {
		t.Fatal("subtitle 未知嵌套字段必须拒绝")
	}

	object = make(map[string]json.RawMessage)
	_ = json.Unmarshal(local, &object)
	object["subtitle"] = json.RawMessage(`{"output":{"crf":0}}`)
	if _, err := DecodeLocal(mustJSON(object)); err == nil {
		t.Fatal("本地 Overlay 不得接收高级 output 字段")
	}
}

func TestSubtitleLegacyFullSixDomainsRemainReadable(t *testing.T) {
	raw, err := json.Marshal(Default())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	delete(object, "subtitle")
	raw = mustJSON(object)
	before := append([]byte(nil), raw...)
	if !LooksLikeLegacyFull(raw) {
		t.Fatal("subtitle 引入前的六域全量快照仍须识别")
	}
	local, params, err := SplitLegacyFull(raw)
	if err != nil {
		t.Fatal(err)
	}
	localCfg, err := DecodeLocal(local)
	if err != nil {
		t.Fatal(err)
	}
	var fullCfg Config
	if err := DecodeStrict(params, &fullCfg); err != nil {
		t.Fatal(err)
	}
	if localCfg.Subtitle.Processing.Mode != "off" || fullCfg.Subtitle.Processing.Mode != "off" {
		t.Fatal("旧六域配置应恢复 off")
	}
	if !bytes.Equal(before, raw) {
		t.Fatal("旧全量输入字节不得被迁移入口改写")
	}
}

func TestSubtitleLegacyModeNormalizationAndProjection(t *testing.T) {
	full, err := json.Marshal(DefaultCoreProfile())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(full, &object); err != nil {
		t.Fatal(err)
	}
	var subtitle map[string]json.RawMessage
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	delete(subtitle, "processing")
	subtitle["mode"] = json.RawMessage(`"remove"`)
	object["subtitle"] = mustJSON(subtitle)
	legacyFull := mustJSON(object)
	before := append([]byte(nil), legacyFull...)
	if err := RequireFullSchema(legacyFull); err != nil {
		t.Fatalf("旧根 mode 完整配置应可读: %v", err)
	}
	var restored CoreProfile
	if err := DecodeStrict(legacyFull, &restored); err != nil {
		t.Fatalf("旧根 mode 完整配置应可解码: %v", err)
	}
	if restored.Subtitle.Processing.Mode != "remove" || !bytes.Equal(before, legacyFull) {
		t.Fatalf("旧完整配置内存规范化错误或输入被改写: %+v", restored.Subtitle)
	}
	encoded, err := json.Marshal(restored)
	if err != nil {
		t.Fatal(err)
	}
	object = nil
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatal(err)
	}
	subtitle = nil
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	if _, exists := subtitle["mode"]; exists {
		t.Fatalf("新序列化不得写根 mode: %s", object["subtitle"])
	}
	var processing struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(subtitle["processing"], &processing); err != nil || processing.Mode != "remove" {
		t.Fatalf("新序列化缺少 processing.mode: %s", object["subtitle"])
	}

	local, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	object = nil
	if err := json.Unmarshal(local, &object); err != nil {
		t.Fatal(err)
	}
	subtitle = nil
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	delete(subtitle, "processing")
	subtitle["mode"] = json.RawMessage(`"remove"`)
	object["subtitle"] = mustJSON(subtitle)
	legacyLocal := mustJSON(object)
	before = append(before[:0], legacyLocal...)
	localCfg, err := DecodeLocal(legacyLocal)
	if err != nil {
		t.Fatalf("旧根 mode 本地投影应可解码: %v", err)
	}
	if localCfg.Subtitle.Processing.Mode != "remove" || !bytes.Equal(before, legacyLocal) {
		t.Fatalf("旧本地投影内存规范化错误或输入被改写: %+v", localCfg.Subtitle)
	}
	projection, err := MarshalLocal(localCfg)
	if err != nil {
		t.Fatal(err)
	}
	object = nil
	if err := json.Unmarshal(projection, &object); err != nil {
		t.Fatal(err)
	}
	subtitle = nil
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	if _, exists := subtitle["mode"]; exists {
		t.Fatalf("新投影不得写根 mode: %s", object["subtitle"])
	}
	if err := json.Unmarshal(subtitle["processing"], &processing); err != nil || processing.Mode != "remove" {
		t.Fatalf("新投影缺少 processing.mode: %s", object["subtitle"])
	}

	legacyMode, preferredMode := "remaster", "remove"
	cfg := Default()
	cfg.ApplySubtitleOverlay(&SubtitleOverlay{Mode: &legacyMode})
	if cfg.Subtitle.Processing.Mode != legacyMode {
		t.Fatalf("旧请求根 mode 应可应用: %+v", cfg.Subtitle)
	}
	cfg.ApplySubtitleOverlay(&SubtitleOverlay{
		Mode:       &legacyMode,
		Processing: &SubtitleProcessingOverlay{Mode: &preferredMode},
	})
	if cfg.Subtitle.Processing.Mode != preferredMode {
		t.Fatalf("processing.mode 应优先于旧根 mode: %+v", cfg.Subtitle)
	}

	subtitle["mode"] = json.RawMessage(`"remaster"`)
	object["subtitle"] = mustJSON(subtitle)
	if _, err := DecodeLocal(mustJSON(object)); err == nil || !strings.Contains(err.Error(), "配置冲突") {
		t.Fatalf("本地投影双写必须报明确冲突: %v", err)
	}
	object = nil
	if err := json.Unmarshal(full, &object); err != nil {
		t.Fatal(err)
	}
	subtitle = nil
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	subtitle["mode"] = json.RawMessage(`"remove"`)
	object["subtitle"] = mustJSON(subtitle)
	conflictFull := mustJSON(object)
	if err := RequireFullSchema(conflictFull); err == nil || !strings.Contains(err.Error(), "配置冲突") {
		t.Fatalf("完整配置双写必须报明确冲突: %v", err)
	}
	if err := DecodeStrict(conflictFull, &restored); err == nil || !strings.Contains(err.Error(), "配置冲突") {
		t.Fatalf("完整配置双写解码必须报明确冲突: %v", err)
	}
}

func TestSubtitleValueValidation(t *testing.T) {
	for _, lines := range []int{1, 2} {
		cfg := DefaultSubtitle()
		cfg.Style.MaxLines = lines
		if errs := validateSubtitleConfig(cfg, true); len(errs) != 0 {
			t.Fatalf("max_lines=%d 应合法: %v", lines, errs)
		}
	}
	if errs := validateSubtitleConfig(DefaultSubtitle(), true); len(errs) != 0 {
		t.Fatalf("权威默认域应合法: %v", errs)
	}
	if errs := validateSubtitleConfig(subtitleLocalOnly(DefaultSubtitle()), false); len(errs) != 0 {
		t.Fatalf("稀疏本地默认不应按零值高级组误判: %v", errs)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*SubtitleCfg)
		field  string
	}{
		{"mode", func(s *SubtitleCfg) { s.Processing.Mode = "bad" }, "subtitle.processing.mode"},
		{"conversion", func(s *SubtitleCfg) { s.Text.Conversion = "bad" }, "subtitle.text.conversion"},
		{"band", func(s *SubtitleCfg) { s.Detection.BandStart = 1 }, "subtitle.detection.band_start"},
		{"font path", func(s *SubtitleCfg) { s.Style.FontFile = `C:\\Fonts\\a.otf` }, "subtitle.style.font_file"},
		{"font auto", func(s *SubtitleCfg) { s.Style.FontSize = 0 }, ""},
		{"lines", func(s *SubtitleCfg) { s.Style.MaxLines = 3 }, "subtitle.style.max_lines"},
		{"crf", func(s *SubtitleCfg) { s.Output.CRF = 52 }, "subtitle.output.crf"},
		{"remaster output", func(s *SubtitleCfg) { s.Processing.Mode = "remaster"; s.Output.WriteSRT = false }, "subtitle.output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultSubtitle()
			tc.mutate(&cfg)
			errs := validateSubtitleConfig(cfg, true)
			found := false
			for _, fieldErr := range errs {
				if fieldErr.Field == tc.field {
					found = true
				}
			}
			if tc.field == "" && len(errs) != 0 {
				t.Fatalf("合法 font_size=0 被拒绝: %v", errs)
			}
			if tc.field != "" && !found {
				t.Fatalf("缺少字段 %s 的错误: %v", tc.field, errs)
			}
		})
	}
}

func mustJSON(value any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}
