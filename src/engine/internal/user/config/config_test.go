package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func hasField(errs []FieldError, field string) bool {
	for _, err := range errs {
		if err.Field == field {
			return true
		}
	}
	return false
}

func TestDefaultAndLocalProjection(t *testing.T) {
	cfg := Default()
	if cfg.Dedup.TemporalProcessing.InterpolationProbability != 0.6 || cfg.Dedup.TemporalProcessing.InterpolationMode != "linear" {
		t.Fatal("完整内存默认值错误")
	}
	if len(cfg.Overlay.Title.Texts) != 15 || len(cfg.Overlay.ScrollingText.Texts) != 15 {
		t.Fatalf("默认文案数量错误: title=%d scrolling=%d", len(cfg.Overlay.Title.Texts), len(cfg.Overlay.ScrollingText.Texts))
	}
	if cfg.Overlay.Title.Texts[0] != "[爆] 高能名场面" || cfg.Overlay.Title.Texts[14] != "年度最佳实至名归" || cfg.Overlay.ScrollingText.Texts[14] != "细节控狂喜" {
		t.Fatal("默认文案未恢复 HEAD 原文")
	}
	cfg.Overlay.Title.FontFile = "title.ttf"
	cfg.Overlay.Title.FontBold = true
	cfg.Overlay.Title.FontStrokePX = RangeF{1, 2}
	cfg.Overlay.Title.ScrollSpeedPXPerSec = RangeF{3, 4}
	cfg.Overlay.ScrollingText.TopEnabled = true
	cfg.Overlay.ScrollingText.FontFile = "scroll.ttf"
	cfg.Overlay.ScrollingText.FontBold = true
	cfg.Overlay.ScrollingText.FontStrokePX = RangeF{2, 3}
	overlay := cfg.Overlay
	raw, err := MarshalLocal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	local, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !local.CoreEmpty() || local.Master.Cropping.WindowDurationSec != (RangeF{600, 720}) {
		t.Fatal("本地投影应保留 master.cropping.window_duration_sec 并清空服务端核心字段")
	}
	if !reflect.DeepEqual(local.Overlay, overlay) {
		t.Fatalf("完整 Overlay 往返丢失字段:\nwant=%+v\ngot=%+v", overlay, local.Overlay)
	}
}

func TestAudioTimbreDefaultsValidationAndLinkage(t *testing.T) {
	cfg := Default()
	dc := cfg.Dedup
	if dc.AudioTimbre.Enabled || dc.AudioTimbre.Fallback != "dsp" || dc.DSPColoring.ReverbProbability != 0 ||
		dc.DSPColoring.EQTiltPreset != "off" || dc.StemSeparation.Enabled ||
		dc.StemSeparation.Model != "htdemucs" ||
		dc.VoiceConversion.Enabled || dc.VoiceConversion.Engine != "seed_vc" ||
		dc.VoiceConversion.VoicePick != "random" {
		t.Fatalf("音色默认值应全层关闭: %+v", dc)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("默认 audio_timbre 不应产生校验错误: %+v", errs)
	}

	cases := []struct {
		field string
		bad   func(*Config)
	}{
		{"dedup.audio_timbre.fallback", func(c *Config) { c.Dedup.AudioTimbre.Fallback = "mute" }},
		{"dedup.dsp_coloring.reverb_probability", func(c *Config) { c.Dedup.DSPColoring.ReverbProbability = 1.01 }},
		{"dedup.dsp_coloring.reverb_delay_ms", func(c *Config) { c.Dedup.DSPColoring.ReverbDelayMS = RangeF{5, 600} }},
		{"dedup.dsp_coloring.reverb_decay", func(c *Config) { c.Dedup.DSPColoring.ReverbDecay = RangeF{0.01, 1} }},
		{"dedup.dsp_coloring.chorus_probability", func(c *Config) { c.Dedup.DSPColoring.ChorusProbability = -0.01 }},
		{"dedup.dsp_coloring.eq_tilt_preset", func(c *Config) { c.Dedup.DSPColoring.EQTiltPreset = "metallic" }},
		{"dedup.stem_separation.model", func(c *Config) { c.Dedup.StemSeparation.Model = "mdx" }},
		{"dedup.stem_separation.vocal_gain", func(c *Config) { c.Dedup.StemSeparation.VocalGain = RangeF{0.1, 3} }},
		{"dedup.stem_separation.bgm_gain", func(c *Config) { c.Dedup.StemSeparation.BgmGain = RangeF{2, 1} }},
		{"dedup.stem_separation.bgm_eq_tilt", func(c *Config) { c.Dedup.StemSeparation.BgmEqTilt = "radio" }},
		{"dedup.stem_separation.bgm_tempo_pct", func(c *Config) { c.Dedup.StemSeparation.BgmTempoPct = 15 }},
		{"dedup.voice_conversion.engine", func(c *Config) { c.Dedup.VoiceConversion.Engine = "rvc" }},
		{"dedup.voice_conversion.voice_pick", func(c *Config) { c.Dedup.VoiceConversion.VoicePick = "weighted" }},
		{"dedup.voice_conversion.fixed_voice", func(c *Config) { c.Dedup.VoiceConversion.VoicePick = "fixed" }},
		{"dedup.voice_conversion.pitch_shift_semitones", func(c *Config) { c.Dedup.VoiceConversion.PitchShiftSemitones = 7 }},
	}
	for _, tt := range cases {
		c := Default()
		tt.bad(c)
		if !hasField(c.Validate(), tt.field) {
			t.Fatalf("未返回最终字段路径 %q: %+v", tt.field, c.Validate())
		}
	}

	dc = Default().Dedup
	if dc.NeedsSeparation() {
		t.Fatal("总开关关闭时不得要求分离")
	}
	dc.AudioTimbre.Enabled = true
	if dc.NeedsSeparation() {
		t.Fatal("仅总开关开启而两层皆关时不得要求分离")
	}
	dc.VoiceConversion.Enabled = true
	if !dc.NeedsSeparation() {
		t.Fatal("VC 开启须联动要求分离(AC4.5)")
	}
	dc.VoiceConversion.Enabled = false
	dc.StemSeparation.Enabled = true
	if !dc.NeedsSeparation() {
		t.Fatal("分离层开启须要求分离")
	}
}

func TestMergeCoreUsesCompleteLocalOverlay(t *testing.T) {
	local := Default()
	local.Overlay.Title.FontFile = "local-title.ttf"
	local.Overlay.Title.FontStrokePX = RangeF{2, 4}
	local.Overlay.Title.Texts = []string{"local title"}
	local.Overlay.ScrollingText.TopEnabled = true
	local.Overlay.ScrollingText.FontFile = "local-scroll.ttf"
	local.Overlay.ScrollingText.SpeedPXPerSec = RangeF{33, 44}
	local.Overlay.ScrollingText.Texts = []string{"local scroll"}
	core := DefaultCoreProfile()
	core.Overlay.Title.FontFile = "remote-title.ttf"
	core.Overlay.Title.Texts = []string{"remote"}
	core.Overlay.ScrollingText.FontFile = "remote-scroll.ttf"
	core.Overlay.ScrollingText.Texts = []string{"remote"}

	merged := MergeCore(local, core)
	if !reflect.DeepEqual(merged.Overlay, local.Overlay) {
		t.Fatalf("MergeCore 应由本地完整 Overlay 覆盖远端:\nwant=%+v\ngot=%+v", local.Overlay, merged.Overlay)
	}
}

func TestValidateFinalPathsAndCoreEmpty(t *testing.T) {
	cfg := Default()
	cfg.Concurrency.TaskScheduling.WorkerCount = 65
	if !hasField(cfg.Validate(), "concurrency.task_scheduling.worker_count") {
		t.Fatal("并发错误未使用最终路径")
	}

	cfg = Default()
	cfg.Dedup.TemporalProcessing.InterpolationProbability = 1.01
	cfg.Dedup.TemporalProcessing.InterpolationMode = "nearest"
	cfg.Overlay.Title.FontFile = `dir/title.ttf`
	cfg.Overlay.ScrollingText.FontStrokePX = RangeF{0, 7}
	for _, field := range []string{
		"dedup.temporal_processing.interpolation_probability",
		"dedup.temporal_processing.interpolation_mode",
		"overlay.title.font_file",
		"overlay.scrolling_text.font_stroke_px",
	} {
		if !hasField(cfg.Validate(), field) {
			t.Fatalf("未返回最终字段路径 %q: %+v", field, cfg.Validate())
		}
	}

	localRaw, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	local, err := DecodeLocal(localRaw)
	if err != nil {
		t.Fatal(err)
	}
	if errs := local.Validate(); len(errs) != 0 {
		t.Fatalf("CoreEmpty 本地投影不应误报服务端核心字段: %+v", errs)
	}
	local.Concurrency.TaskScheduling.WorkerCount = 65
	if !hasField(local.Validate(), "concurrency.task_scheduling.worker_count") {
		t.Fatal("本地存在非零并发时仍应沿用旧校验")
	}
}

func TestValidateForHighlightSkipsMasterEditingDomain(t *testing.T) {
	cfg := Default()
	cfg.Master.Bookends.IntroEnabled = true
	cfg.Master.Bookends.IntroPath = ""
	cfg.Master.Cropping.Mode = "invalid"
	cfg.Master.Cropping.WindowDurationSec = RangeF{Min: 9, Max: 1}
	cfg.Master.Cropping.ShuffleSegmentCount = RangeF{Min: 4, Max: 2}
	cfg.Master.Cropping.MicroSegmentCount = RangeF{Min: 0, Max: 5}
	cfg.Master.Assembly.TargetDurationSec = 0.5
	cfg.Master.Transition = TransitionCfg{Probability: 2, Kind: "invalid", Frames: RangeF{Min: 5, Max: 1}}
	cfg.Master.ShotAlignment.SceneThreshold = 2
	cfg.Master.BadFrameAvoidance.AvoidBadFrames = true
	cfg.Master.BadFrameAvoidance.BlackMinDur = 0
	cfg.Master.BadFrameAvoidance.BlackPixTh = 1
	cfg.Master.BadFrameAvoidance.FreezeMinDur = 0
	cfg.Master.BadFrameAvoidance.SegBlackBudget = 31

	if errs := cfg.ValidateForHighlight(); len(errs) != 0 {
		t.Fatalf("高光不应校验已跳过的剪辑域: %+v", errs)
	}
	if !hasField(cfg.Validate(), "master.cropping.mode") || !hasField(cfg.Validate(), "master.assembly.target_duration_sec") {
		t.Fatal("普通运行仍须执行剪辑及 assembly/cropping 跨字段校验")
	}

	cfg.Dedup.TemporalProcessing.InterpolationProbability = 2
	errs := cfg.ValidateForHighlight()
	if len(errs) != 1 || errs[0].Field != "dedup.temporal_processing.interpolation_probability" {
		t.Fatalf("高光必须保留非剪辑域校验: %+v", errs)
	}
}

func TestDecodeLocalRejectsIncompleteAndExtraShape(t *testing.T) {
	valid, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(fn func(map[string]any)) []byte {
		var value map[string]any
		if err := json.Unmarshal(valid, &value); err != nil {
			t.Fatal(err)
		}
		fn(value)
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	cases := map[string][]byte{
		"empty domains": []byte(`{"project":"","src_dir":"","out_dir":"","episode_regex":"","episode_files":[],"master_file":"","out_name":"","versions_per_process":0,"master":{},"overlay":{},"env":{"font":"","proxy":"","ffmpeg_url":""}}`),
		"missing top": mutate(func(v map[string]any) {
			delete(v, "project")
		}),
		"extra top": mutate(func(v map[string]any) {
			v["extra"] = true
		}),
		"missing master nested": mutate(func(v map[string]any) {
			delete(v["master"].(map[string]any)["cropping"].(map[string]any)["window_duration_sec"].(map[string]any), "max")
		}),
		"extra master nested": mutate(func(v map[string]any) {
			v["master"].(map[string]any)["cropping"].(map[string]any)["max_head_trim_sec"] = 1
		}),
		"missing overlay nested": mutate(func(v map[string]any) {
			delete(v["overlay"].(map[string]any)["title"].(map[string]any), "font_file")
		}),
		"extra overlay nested": mutate(func(v map[string]any) {
			v["overlay"].(map[string]any)["top_band"].(map[string]any)["width"] = 100
		}),
		"extra env nested": mutate(func(v map[string]any) {
			v["env"].(map[string]any)["extra"] = true
		}),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeLocal(raw); err == nil {
				t.Fatal("应拒绝不精确的本地投影 shape")
			}
		})
	}
}

func TestLoadRejectsIncompatibleSchema(t *testing.T) {
	dir := t.TempDir()
	// 含 overlay 的损坏/不完整新 schema:不按旧配置迁移,应硬失败(备份+回退默认)
	for name, body := range map[string]string{
		"unknown": `{"master":{},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{},"params":{}}`,
		"missing": `{"master":{},"dedup":{},"overlay":{},"encoding":{},"spec":{}}`,
	} {
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Fatalf("%s 应拒绝", name)
		}
	}
}

func TestStrictConfigRejectsNullTopLevel(t *testing.T) {
	if err := RequireFullSchema([]byte("null")); err == nil {
		t.Fatal("完整 Schema 应拒绝 null 顶层")
	}
	var cfg Config
	if err := DecodeStrict([]byte("null"), &cfg); err == nil {
		t.Fatal("严格配置解码应拒绝 null 顶层")
	}
	var core CoreProfile
	if err := DecodeStrict([]byte("null"), &core); err == nil {
		t.Fatal("严格参数包解码应拒绝 null 顶层")
	}
}

func TestDefaultLocalMatchesAdminDefaults(t *testing.T) {
	c := DefaultLocal()
	if !c.CoreEmpty() {
		t.Fatal("本地出厂态应为空核(秘方域留空,运行时由服务器下发)")
	}
	// 可见域初始值对齐管理版当前默认值(2026-10-22 拍板)
	if c.Master.Cropping.Mode != "shuffle" {
		t.Fatalf("裁剪模式出厂默认应对齐管理版(shuffle), got=%q", c.Master.Cropping.Mode)
	}
	if c.Master.Cropping.WindowDurationSec != (RangeF{600, 720}) {
		t.Fatalf("裁剪窗口出厂默认应对齐管理版{600,720}, got=%+v", c.Master.Cropping.WindowDurationSec)
	}
	if c.Master.Bookends != (BookendsCfg{}) {
		t.Fatalf("bookends 出厂应全关空路径(管理版默认即全关): %+v", c.Master.Bookends)
	}
	// overlay 出厂态与服务端参数库默认同源(色带/上标题/下滚动开,素材库一致)
	if !reflect.DeepEqual(c.Overlay, DefaultCoreProfile().Overlay) {
		t.Fatal("overlay 出厂默认应与服务端参数库默认一致")
	}
	o := c.Overlay
	if !o.TopBand.Enabled || !o.BottomBand.Enabled || !o.Title.TopEnabled || !o.ScrollingText.BottomEnabled {
		t.Fatalf("overlay 出厂应开启色带/上标题/下滚动: %+v", o)
	}
	if o.TemplateFusion.Enabled || o.Title.BottomEnabled || o.ScrollingText.TopEnabled {
		t.Fatalf("模板融合/下标题/上滚动出厂应关闭: %+v", o)
	}
	if len(o.Title.Texts) == 0 || len(o.TopBand.Colors) == 0 {
		t.Fatal("overlay 默认应保留颜色/文案库")
	}
	if c.VersionsPerProcess < 1 {
		t.Fatalf("生成目标数默认应 >=1, got=%d", c.VersionsPerProcess)
	}
	if errs := c.ValidateForSave(); len(errs) != 0 {
		t.Fatalf("本地出厂态应通过配置页保存校验: %+v", errs)
	}
}

// 真实 2026-09-14 旧 schema 配置(拆分前):验证保真迁移而非回退默认。
const legacyRealFile = `{"clip":{"target_max":720,"target_min":600},"colors":{"bar":["0x00FF00","0x33FF33"],"top_font":["white","0xFFFFAA"]},"encode":{"codec":"h264_nvenc","preset":"p6","bitrate":"4000k"},"env":{"ffmpeg_url":"https://example/ffmpeg.zip","font":"C:\\Windows\\Fonts\\msyh.ttc","proxy":"http://127.0.0.1:7897","temp_root":"workspace"},"episode_files":null,"episode_regex":"^第(\\d+)集\\.mp4$","master_file":"","out_dir":"","out_name":"捕蟹王-{task}-{seq:03d}.mp4","params":{"band_enable":true},"project":"传奇捕蟹王","src_dir":"W:\\localhost\\video","texts":{"scroll":["滚动一","滚动二"],"top":["标题一","标题二"]},"versions_per_process":30}`

func TestMigrateLegacyMapsFields(t *testing.T) {
	out, ok, err := MigrateLegacy([]byte(legacyRealFile))
	if err != nil || !ok {
		t.Fatalf("应识别为旧 schema 并迁移: ok=%v err=%v", ok, err)
	}
	c, err := DecodeLocal(out)
	if err != nil {
		t.Fatalf("迁移产物应能被 DecodeLocal 接受: %v", err)
	}
	if !c.CoreEmpty() {
		t.Fatal("迁移产物应为空核(不含秘方域)")
	}
	if c.Master.Cropping.WindowDurationSec != (RangeF{600, 720}) {
		t.Fatalf("旧 clip 不参与本地迁移，window_duration_sec 应取当前出厂默认: %+v", c.Master.Cropping.WindowDurationSec)
	}
	if c.Master.Cropping.Mode != "shuffle" {
		t.Fatalf("迁移后裁剪模式应随出厂默认(shuffle,对齐管理版当前默认), got=%q", c.Master.Cropping.Mode)
	}
	if !c.Overlay.TopBand.Enabled || !c.Overlay.BottomBand.Enabled {
		t.Fatal("band_enable=true 应迁移为两色带启用")
	}
	if !reflect.DeepEqual(c.Overlay.TopBand.Colors, []string{"0x00FF00", "0x33FF33"}) {
		t.Fatalf("colors.bar 应迁移到色带颜色库: %+v", c.Overlay.TopBand.Colors)
	}
	if !reflect.DeepEqual(c.Overlay.Title.Texts, []string{"标题一", "标题二"}) {
		t.Fatalf("texts.top 应迁移到标题文案库: %+v", c.Overlay.Title.Texts)
	}
	if !reflect.DeepEqual(c.Overlay.ScrollingText.Texts, []string{"滚动一", "滚动二"}) {
		t.Fatalf("texts.scroll 应迁移到滚动文案库: %+v", c.Overlay.ScrollingText.Texts)
	}
	if !reflect.DeepEqual(c.Overlay.Title.FontColors, []string{"white", "0xFFFFAA"}) {
		t.Fatalf("colors.top_font 应迁移到字体颜色库: %+v", c.Overlay.Title.FontColors)
	}
	if c.Env.Proxy != "http://127.0.0.1:7897" || c.Env.Font == "" {
		t.Fatalf("env 应保留 font/proxy: %+v", c.Env)
	}
	// 秘方域(encode.*)必须丢弃:迁移产物顶层不得出现 encode/master/dedup 等键
	var top map[string]json.RawMessage
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"encode", "clip", "dedup", "encoding", "spec", "concurrency", "colors", "texts", "params"} {
		if _, exists := top[forbidden]; exists {
			t.Fatalf("迁移产物出现禁止顶层键 %s", forbidden)
		}
	}
}

func TestMigrateLegacyIdempotent(t *testing.T) {
	out, ok, err := MigrateLegacy([]byte(legacyRealFile))
	if err != nil || !ok {
		t.Fatal("首次迁移应成功")
	}
	// 迁移产物含 overlay,再次 MigrateLegacy 应判定为非旧 schema(ok=false)
	if _, ok2, err2 := MigrateLegacy(out); err2 != nil || ok2 {
		t.Fatalf("迁移应幂等:第二次不应再识别为旧 schema ok=%v err=%v", ok2, err2)
	}
}

func TestLoadMigratesLegacyAndPersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(legacyRealFile), 0644); err != nil {
		t.Fatal(err)
	}
	c, rep, err := LoadWithReport(p)
	if err != nil {
		t.Fatalf("旧 schema 应迁移成功而非报错: %v", err)
	}
	if !rep.Migrated {
		t.Fatal("应报告 Migrated=true")
	}
	if !c.Overlay.TopBand.Enabled || c.Master.Cropping.WindowDurationSec != (RangeF{600, 720}) {
		t.Fatalf("迁移后配置应保留旧值: %+v", c)
	}
	// 迁移已落盘:磁盘文件现在是新 schema(含 overlay,无 encode)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["overlay"]; !ok {
		t.Fatal("落盘文件应为新 schema(含 overlay)")
	}
	if _, ok := top["encode"]; ok {
		t.Fatal("落盘文件不应含秘方 encode 键")
	}
	// 再次加载应直接成功(无需迁移)
	if _, rep2, err2 := LoadWithReport(p); err2 != nil || rep2.Migrated {
		t.Fatalf("迁移后再次加载不应再迁移: err=%v migrated=%v", err2, rep2.Migrated)
	}
}

func TestLoadBackupUnrecoverable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	// 含 overlay 但结构损坏:非旧 schema,不可迁移 → 备份 + 回退默认 + 非致命 error
	if err := os.WriteFile(p, []byte(`{"overlay":{"top_band":{"enabled":"不是布尔"}},"project":"x"}`), 0644); err != nil {
		t.Fatal(err)
	}
	c, rep, err := LoadWithReport(p)
	if err == nil {
		t.Fatal("不可恢复配置应返回非致命 error")
	}
	if c == nil || !c.CoreEmpty() {
		t.Fatal("应回退到本地出厂默认态")
	}
	if rep.BackupPath == "" {
		t.Fatal("应备份原文件")
	}
	if _, serr := os.Stat(rep.BackupPath); serr != nil {
		t.Fatalf("备份文件应存在: %v", serr)
	}
}

func TestSaveLoadNewSchema(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	want := Default()
	want.Overlay.Title.FontFile = "title.ttf"
	want.Overlay.Title.FontStrokePX = RangeF{1, 2}
	want.Overlay.ScrollingText.TopEnabled = true
	want.Overlay.ScrollingText.FontFile = "scroll.ttf"
	want.Overlay.ScrollingText.Texts = []string{"完整本地页面"}
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CoreEmpty() || got.Master.Cropping.WindowDurationSec != (RangeF{600, 720}) || !reflect.DeepEqual(got.Overlay, want.Overlay) {
		t.Fatalf("本地投影往返错误: %+v", got)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"clip", "dedup", "encoding", "spec", "concurrency", "concat", "params", "colors", "texts", "encode"} {
		if _, ok := top[forbidden]; ok {
			t.Fatalf("本地投影出现禁止顶层键 %s", forbidden)
		}
	}
}

func TestRenderOutName(t *testing.T) {
	got, err := RenderOutName("x-{task}-{seq:03d}.mp4", "", "7", 4)
	if err != nil || got != "x-7-004.mp4" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

// 合并优先级固化:本地可见域恒胜 > 服务器;秘方域恒取服务器且只在内存,
// Save 后落盘文件绝不含秘方顶层键。
func TestMergeCorePrecedence(t *testing.T) {
	server := DefaultCoreProfile()

	// 态① 出厂 DefaultLocal(可见域初始值对齐管理版当前默认):overlay/cropping 恒取本地不被
	// 服务器改,秘方域取服务器(内存态)
	local := DefaultLocal()
	merged := MergeCore(local, server)
	if !reflect.DeepEqual(merged.Overlay, local.Overlay) {
		t.Fatalf("本地 overlay 不应被服务器改: %+v", merged.Overlay)
	}
	if merged.Master.Cropping.Mode != "shuffle" || merged.Master.Cropping.WindowDurationSec != (RangeF{600, 720}) {
		t.Fatalf("出厂 cropping 应取本地(对齐管理版当前默认): mode=%q window=%+v", merged.Master.Cropping.Mode, merged.Master.Cropping.WindowDurationSec)
	}
	if !reflect.DeepEqual(merged.Dedup, server.Dedup) || !reflect.DeepEqual(merged.Encoding, server.Encoding) ||
		!reflect.DeepEqual(merged.Spec, server.Spec) || !reflect.DeepEqual(merged.Concurrency, server.Concurrency) {
		t.Fatal("秘方域应取服务器")
	}
	if !reflect.DeepEqual(merged.Master.Bookends, local.Master.Bookends) {
		t.Fatal("master.bookends 属纯本地域,应取本地")
	}
	// MergeCore 产新对象,不污染入参
	if !local.CoreEmpty() {
		t.Fatal("MergeCore 不应改动调用方 local")
	}

	// 旧配置遗留形态:本地窗口 min<=0(无覆盖)仍跟随服务器
	serverAlt := DefaultCoreProfile()
	serverAlt.Master.Cropping.WindowDurationSec = RangeF{500, 800}
	legacy := DefaultLocal()
	legacy.Master.Cropping.WindowDurationSec = RangeF{}
	if w := MergeCore(legacy, serverAlt).Master.Cropping.WindowDurationSec; w != (RangeF{500, 800}) {
		t.Fatalf("本地窗口为空应跟随服务器: %+v", w)
	}

	// 态② 本地非默认:cropping/window/overlay 本地胜,压过服务器
	local2 := DefaultLocal()
	local2.Master.Cropping.Mode = "shuffle"
	local2.Master.Cropping.WindowDurationSec = RangeF{100, 200}
	local2.Overlay.TopBand.Enabled = true
	merged2 := MergeCore(local2, server)
	if merged2.Master.Cropping.Mode != "shuffle" || merged2.Master.Cropping.WindowDurationSec != (RangeF{100, 200}) {
		t.Fatalf("本地非默认 cropping 应压过服务器: mode=%q window=%+v", merged2.Master.Cropping.Mode, merged2.Master.Cropping.WindowDurationSec)
	}
	if !merged2.Overlay.TopBand.Enabled {
		t.Fatal("本地非默认 overlay 开关应保留")
	}

	// 秘方不落盘:合并后 Save,磁盘文件不得出现任何秘方顶层键
	p := filepath.Join(t.TempDir(), "config.json")
	if err := merged2.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"clip", "dedup", "encoding", "spec", "concurrency", "concat", "params", "colors", "texts", "encode"} {
		if _, ok := top[forbidden]; ok {
			t.Fatalf("合并后落盘不得含秘方顶层键 %s", forbidden)
		}
	}
}

// 界面可见可编辑的 master 六字段与 overlay 必须完整落在本地投影里。
func TestDefaultLocalMatchesConfigUISchema(t *testing.T) {
	raw, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"project", "src_dir", "out_dir", "episode_regex", "episode_files", "master_file", "versions_per_process", "master", "overlay", "subtitle", "highlight"}
	if len(top) != len(wantKeys) {
		t.Fatalf("出厂顶层字段数量=%d，期望 %d: %s", len(top), len(wantKeys), raw)
	}
	for _, key := range wantKeys {
		if _, ok := top[key]; !ok {
			t.Fatalf("出厂缺少 UI 对应字段 %q: %s", key, raw)
		}
	}
	for _, removed := range []string{"env", "out_name"} {
		if _, exists := top[removed]; exists {
			t.Fatalf("无配置 UI 的字段 %q 不应进入出厂: %s", removed, raw)
		}
	}
	var scalar struct {
		Project, SrcDir, EpisodeRegex string
	}
	if err := json.Unmarshal(raw, &scalar); err != nil {
		t.Fatal(err)
	}
	if scalar.Project != "" || scalar.SrcDir != "" || scalar.EpisodeRegex != "" {
		t.Fatalf("出厂不应包含示例项目: %+v", scalar)
	}
	var highlight map[string]json.RawMessage
	if err := json.Unmarshal(top["highlight"], &highlight); err != nil {
		t.Fatal(err)
	}
	if _, exists := highlight["local"]; exists {
		t.Fatalf("高光内部环境不应进入出厂: %s", top["highlight"])
	}
	var quality map[string]json.RawMessage
	if err := json.Unmarshal(highlight["quality"], &quality); err != nil {
		t.Fatal(err)
	}
	if string(quality["scoring_selection_disabled"]) != "false" {
		t.Fatalf("快速模式出厂须显式关闭: %s", highlight["quality"])
	}
	if errs := DefaultLocal().ValidateForSave(); len(errs) != 0 {
		t.Fatalf("配置页首次保存不应依赖任务向导字段: %+v", errs)
	}
	decoded, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Highlight.Local != DefaultHighlightLocal() {
		t.Fatalf("legacy runtime default must survive omitted local: %+v", decoded.Highlight.Local)
	}
	again, err := MarshalLocal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(raw) {
		t.Fatalf("出厂序列化往返复活了内部字段:\nfirst=%s\nagain=%s", raw, again)
	}
}

func TestLocalProjectionContainsVisibleDomains(t *testing.T) {
	raw, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"master", "overlay"} {
		if _, ok := top[domain]; !ok {
			t.Fatalf("本地投影缺少可见配置域 %q: %s", domain, raw)
		}
	}
	var overlay map[string]json.RawMessage
	if err = json.Unmarshal(top["overlay"], &overlay); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"template_fusion", "top_band", "bottom_band", "title", "scrolling_text"} {
		if _, ok := overlay[sub]; !ok {
			t.Fatalf("overlay 缺少可见子域 %q: %s", sub, raw)
		}
	}
	var master map[string]json.RawMessage
	if err = json.Unmarshal(top["master"], &master); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"bookends", "cropping"} {
		if _, ok := master[sub]; !ok {
			t.Fatalf("master 缺少可见子域 %q: %s", sub, raw)
		}
	}
}
