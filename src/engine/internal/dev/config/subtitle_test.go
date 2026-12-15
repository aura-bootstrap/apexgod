package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestSubtitleDefaultsStrictSchemaAndExplicitOverlay(t *testing.T) {
	if got := Default().Subtitle; !reflect.DeepEqual(got, DefaultSubtitle()) || got.Processing.Mode != "off" {
		t.Fatalf("完整字幕默认漂移: %+v", got)
	}
	local := DefaultLocal()
	localDetection := SubtitleDetectionCfg{InpaintMode: "sttn-auto", OCRModel: "PP_OCRv5_SERVER"}
	if !local.CoreEmpty() || local.Subtitle.Processing.Mode != "off" || local.Subtitle.Detection != localDetection || local.Subtitle.Output != (SubtitleOutputCfg{}) {
		t.Fatalf("本地出厂应只保留七叶选择且 Core 为空: %+v", local.Subtitle)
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
	if len(subtitle) != 4 || subtitle["processing"] == nil || subtitle["detection"] == nil || subtitle["mode"] != nil || subtitle["text"] == nil || subtitle["style"] == nil {
		t.Fatalf("本地字幕投影键集错误: %s", object["subtitle"])
	}
	var detection map[string]json.RawMessage
	if err := json.Unmarshal(subtitle["detection"], &detection); err != nil {
		t.Fatal(err)
	}
	if len(detection) != 2 || detection["inpaint_mode"] == nil || detection["ocr_model"] == nil {
		t.Fatalf("本地检测投影应只有模型两叶: %s", subtitle["detection"])
	}
	if _, exists := subtitle["output"]; exists {
		t.Fatal("高级字段 output 不得进入本地快照")
	}

	core := DefaultCoreProfile()
	core.Subtitle.Processing.Mode = "remaster"
	core.Subtitle.Text.Conversion = "s2t"
	core.Subtitle.Text.Rewrite = true
	core.Subtitle.Style.OverrideFont = true
	core.Subtitle.Style.FontFile = "Server.otf"
	core.Subtitle.Detection.BandStart = 0.73
	core.Subtitle.Detection.InpaintMode = "lama"
	core.Subtitle.Detection.OCRModel = "PP_OCRv5_MOBILE"
	core.Subtitle.Output.CRF = 23
	merged := MergeCore(local, core)
	if merged.Subtitle.Processing.Mode != "off" || merged.Subtitle.Detection.InpaintMode != "sttn-auto" || merged.Subtitle.Detection.OCRModel != "PP_OCRv5_SERVER" || merged.Subtitle.Text.Conversion != "none" || merged.Subtitle.Text.Rewrite || merged.Subtitle.Style.OverrideFont || merged.Subtitle.Style.FontFile != DefaultSubtitle().Style.FontFile {
		t.Fatalf("显式本地值被参数库覆盖: %+v", merged.Subtitle)
	}
	if merged.Subtitle.Detection.BandStart != 0.73 || merged.Subtitle.Output.CRF != 23 {
		t.Fatalf("高级参数应每次从 Core 叠加: %+v", merged.Subtitle)
	}
	merged.ZeroizeCore()
	if !merged.CoreEmpty() || merged.Subtitle.Detection != localDetection || merged.Subtitle.Output != (SubtitleOutputCfg{}) {
		t.Fatal("ZeroizeCore 必须清除字幕高级参数")
	}

	object["subtitle"] = json.RawMessage(`{"text":{"rewrite":false}}`)
	raw, _ = json.Marshal(object)
	sparse, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	merged = MergeCore(sparse, core)
	if merged.Subtitle.Processing.Mode != "remaster" || merged.Subtitle.Detection.InpaintMode != "lama" || merged.Subtitle.Detection.OCRModel != "PP_OCRv5_MOBILE" || merged.Subtitle.Text.Conversion != "s2t" || merged.Subtitle.Text.Rewrite || !merged.Subtitle.Style.OverrideFont || merged.Subtitle.Style.FontFile != "Server.otf" {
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

func TestSubtitleFontSizeOverlayRoundTrip(t *testing.T) {
	core := DefaultCoreProfile()
	core.Subtitle.Processing.Mode = "remaster"
	core.Subtitle.Style.AutoFitFontSize = true
	core.Subtitle.Style.FontSize = 0

	// 手动字号:显式 auto_fit=false + font_size=52 必须胜过 Core 的自动默认。
	base, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	withSubtitle := func(subtitle string) []byte {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(base, &object); err != nil {
			t.Fatal(err)
		}
		object["subtitle"] = json.RawMessage(subtitle)
		raw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	manual, err := DecodeLocal(withSubtitle(`{"style":{"auto_fit_font_size":false,"font_size":52}}`))
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeCore(manual, core)
	if merged.Subtitle.Style.AutoFitFontSize || merged.Subtitle.Style.FontSize != 52 {
		t.Fatalf("手动字号被 Core 覆盖: %+v", merged.Subtitle.Style)
	}
	snapshot, err := MarshalLocal(manual)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(snapshot, []byte(`"auto_fit_font_size":false`)) || !bytes.Contains(snapshot, []byte(`"font_size":52`)) {
		t.Fatalf("快照丢字号两叶: %s", snapshot)
	}

	// 自动适配:显式 font_size=0 必须覆盖 Core 的非零字号,不被零值省略吃掉。
	auto, err := DecodeLocal(withSubtitle(`{"style":{"auto_fit_font_size":true,"font_size":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	core.Subtitle.Style.FontSize = 64
	merged = MergeCore(auto, core)
	if !merged.Subtitle.Style.AutoFitFontSize || merged.Subtitle.Style.FontSize != 0 {
		t.Fatalf("显式 font_size=0 未覆盖 Core: %+v", merged.Subtitle.Style)
	}
	localOnly := subtitleLocalOnly(merged.Subtitle)
	if !localOnly.Style.AutoFitFontSize || localOnly.Style.FontSize != 0 {
		t.Fatalf("本地投影丢字号两叶: %+v", localOnly.Style)
	}

	// PUT 合并语义:磁盘底已记旧七叶 mask,新提交的字号两叶必须补记进投影。
	putBase, err := DecodeLocal(withSubtitle(`{"processing":{"mode":"remaster"}}`))
	if err != nil {
		t.Fatal(err)
	}
	putBase.ApplySubtitleOverlayFromRequest([]byte(`{"subtitle":{"style":{"auto_fit_font_size":false,"font_size":48}}}`))
	saved, err := MarshalLocal(putBase)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(saved, []byte(`"auto_fit_font_size":false`)) || !bytes.Contains(saved, []byte(`"font_size":48`)) {
		t.Fatalf("PUT 合并保存丢字号两叶: %s", saved)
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

	for _, test := range []struct {
		fontSize int
		autoFit  bool
	}{{fontSize: 0, autoFit: true}, {fontSize: 52, autoFit: false}} {
		object = make(map[string]json.RawMessage)
		_ = json.Unmarshal(full, &object)
		var subtitle map[string]json.RawMessage
		_ = json.Unmarshal(object["subtitle"], &subtitle)
		var style map[string]json.RawMessage
		_ = json.Unmarshal(subtitle["style"], &style)
		style["font_size"] = mustJSON(test.fontSize)
		delete(style, "auto_fit_font_size")
		subtitle["style"] = mustJSON(style)
		object["subtitle"] = mustJSON(subtitle)
		restored = CoreProfile{}
		if err := DecodeStrict(mustJSON(object), &restored); err != nil {
			t.Fatalf("旧配置缺少 auto_fit_font_size(font_size=%d)应兼容: %v", test.fontSize, err)
		}
		if restored.Subtitle.Style.AutoFitFontSize != test.autoFit || restored.Subtitle.Style.FontSize != test.fontSize {
			t.Fatalf("旧配置字号语义错误: %+v", restored.Subtitle.Style)
		}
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
	object["subtitle"] = json.RawMessage(`{"processing":{"mode":"off"},"detection":{"inpaint_mode":"sttn-auto","ocr_model":"PP_OCRv5_SERVER","band_start":0.58,"scene_threshold":0.35,"close_gap":24,"edge_pad":2,"motion":true,"alpha":true,"grain":true,"unknown":true},"text":{"conversion":"none","rewrite":false},"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf","font_size":0,"max_lines":2,"bottom_margin":48,"outline":2,"shadow":1},"output":{"write_srt":true,"write_ass":true,"burn_in":true,"verify":true,"crf":17}}`)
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

func TestSubtitleLegacyRootModeRejected(t *testing.T) {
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
	subtitle["mode"] = json.RawMessage(`"remove"`)
	object["subtitle"] = mustJSON(subtitle)
	legacyFull := mustJSON(object)
	if err := RequireFullSchema(legacyFull); err == nil {
		t.Fatal("完整配置中的旧根 mode 必须拒绝")
	}
	var restored CoreProfile
	if err := DecodeStrict(legacyFull, &restored); err == nil {
		t.Fatal("完整配置解码不得迁移旧根 mode")
	}

	local, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(local, &object); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(object["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	delete(subtitle, "processing")
	subtitle["mode"] = json.RawMessage(`"remove"`)
	object["subtitle"] = mustJSON(subtitle)
	if _, err := DecodeLocal(mustJSON(object)); err == nil {
		t.Fatal("本地投影中的旧根 mode 必须拒绝")
	}
	subtitle["processing"] = json.RawMessage(`{"mode":"remaster"}`)
	object["subtitle"] = mustJSON(subtitle)
	if _, err := DecodeLocal(mustJSON(object)); err == nil {
		t.Fatal("旧根与当前 mode 同时出现必须拒绝")
	}
	var overlay SubtitleOverlay
	if err := DecodeStrict([]byte(`{"mode":"remove"}`), &overlay); err == nil {
		t.Fatal("任务请求不得接受旧根 mode Overlay")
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
		{"inpaint mode", func(s *SubtitleCfg) { s.Detection.InpaintMode = "temporal" }, "subtitle.detection.inpaint_mode"},
		{"ocr model", func(s *SubtitleCfg) { s.Detection.OCRModel = "bad" }, "subtitle.detection.ocr_model"},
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
