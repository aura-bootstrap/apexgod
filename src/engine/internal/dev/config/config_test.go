package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
)

func hasField(errs []config.FieldError, field string) bool {
	for _, err := range errs {
		if err.Field == field {
			return true
		}
	}
	return false
}

// 完整出厂配方只存测试夹具;本测试守护夹具自身未被改值。
func TestFixtureFullRecipe(t *testing.T) {
	cfg := configfixture.FullConfig()
	if cfg.Dedup.TemporalProcessing.InterpolationProbability != 0.6 || cfg.Dedup.TemporalProcessing.InterpolationMode != "linear" {
		t.Fatal("FPS 插值默认值错误")
	}
	if !cfg.Encoding.AutomaticEncoding.Enabled || !cfg.Encoding.GPUColorPipeline.Enabled {
		t.Fatal("编码自动选择/GPU chain 默认值错误")
	}
	if cfg.Overlay.TopBand.HeightPX != (config.RangeF{12, 18}) || cfg.Overlay.BottomBand.HeightPX != (config.RangeF{12, 18}) {
		t.Fatal("色带默认值错误")
	}
	if len(cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS) == 0 || len(cfg.Dedup.EncodingVariation.CRFCandidates) == 0 {
		t.Fatal("候选列表不能为空")
	}
	if len(cfg.Overlay.Title.Texts) != 15 || len(cfg.Overlay.ScrollingText.Texts) != 15 {
		t.Fatalf("默认文案数量错误: title=%d scrolling=%d", len(cfg.Overlay.Title.Texts), len(cfg.Overlay.ScrollingText.Texts))
	}
	if cfg.Overlay.Title.Texts[0] != "[爆] 高能名场面" || cfg.Overlay.Title.Texts[14] != "年度最佳实至名归" || cfg.Overlay.ScrollingText.Texts[14] != "细节控狂喜" {
		t.Fatal("默认文案未恢复 HEAD 原文")
	}
}

// 开发版空参数库直接使用管理版完整默认,六域逐字段以服务端权威表为准。
func TestProductionDefaultMatchesAdmin(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "billing_server", "internal", "core", "params_defaults.json"))
	if err != nil {
		t.Fatal(err)
	}
	var domains map[string]json.RawMessage
	if err := json.Unmarshal(raw, &domains); err != nil {
		t.Fatal(err)
	}
	delete(domains, "highlight")
	raw, err = json.Marshal(domains)
	if err != nil {
		t.Fatal(err)
	}
	var want config.CoreProfile
	if err := config.DecodeStrict(raw, &want); err != nil {
		t.Fatalf("管理版默认表应通过开发版六域 Schema: %v", err)
	}
	if got := config.DefaultCoreProfile(); !reflect.DeepEqual(*got, want) {
		t.Fatalf("DefaultCoreProfile 未逐字段对齐管理版\n got=%+v\nwant=%+v", *got, want)
	}
	encoded, err := json.Marshal(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	var got config.CoreProfile
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("Default 未使用管理版六域默认")
	}
	if got.SecretEmpty() {
		t.Fatal("管理版完整默认不得被空核门禁拒绝")
	}
	cfg := config.Default()
	if cfg.Project == "" || cfg.OutName == "" || cfg.VersionsPerProcess != 30 {
		t.Fatal("任务级标量默认应保持不变")
	}
	if cfg.Env.Font != "" {
		t.Fatalf("管理版默认表不含 env,开发版默认应保持空值: %+v", cfg.Env)
	}
}

func TestValidateFinalPathsAndBounds(t *testing.T) {
	tests := []struct {
		name  string
		field string
		bad   func(*config.Config)
	}{
		{"worker", "concurrency.task_scheduling.worker_count", func(c *config.Config) { c.Concurrency.TaskScheduling.WorkerCount = 0 }},
		{"versions per task", "concurrency.task_scheduling.versions_per_task", func(c *config.Config) { c.Concurrency.TaskScheduling.VersionsPerTask = 65 }},
		{"decoder", "concurrency.ffmpeg_threads.decoder_threads", func(c *config.Config) { c.Concurrency.FFmpegThreads.DecoderThreads = 0 }},
		{"filter", "concurrency.ffmpeg_threads.filter_threads", func(c *config.Config) { c.Concurrency.FFmpegThreads.FilterThreads = 65 }},
		{"complex filter", "concurrency.ffmpeg_threads.complex_filter_threads", func(c *config.Config) { c.Concurrency.FFmpegThreads.ComplexFilterThreads = 0 }},
		{"encoder", "concurrency.ffmpeg_threads.encoder_threads", func(c *config.Config) { c.Concurrency.FFmpegThreads.EncoderThreads = 65 }},
		{"window range", "master.cropping.window_duration_sec", func(c *config.Config) { c.Master.Cropping.WindowDurationSec = config.RangeF{2, 1} }},
		{"shuffle range", "master.cropping.shuffle_segment_count", func(c *config.Config) { c.Master.Cropping.ShuffleSegmentCount = config.RangeF{2, 1} }},
		{"mode", "master.cropping.mode", func(c *config.Config) { c.Master.Cropping.Mode = "legacy" }},
		{"pixel range", "dedup.geometry_transform.pixel_shift_px", func(c *config.Config) { c.Dedup.GeometryTransform.PixelShiftPX = config.RangeF{2, 1} }},
		{"rotation probability", "dedup.geometry_transform.rotation_probability", func(c *config.Config) { c.Dedup.GeometryTransform.RotationProbability = 1.01 }},
		{"fps", "dedup.temporal_processing.frame_rate_candidates_fps", func(c *config.Config) { c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = nil }},
		{"interpolation probability", "dedup.temporal_processing.interpolation_probability", func(c *config.Config) { c.Dedup.TemporalProcessing.InterpolationProbability = -0.01 }},
		{"interpolation mode", "dedup.temporal_processing.interpolation_mode", func(c *config.Config) { c.Dedup.TemporalProcessing.InterpolationMode = "nearest" }},
		{"hue probability", "dedup.color_adjustment.hue_probability", func(c *config.Config) { c.Dedup.ColorAdjustment.HueProbability = 1.01 }},
		{"temperature probability", "dedup.color_adjustment.temperature_probability", func(c *config.Config) { c.Dedup.ColorAdjustment.TemperatureProbability = -0.01 }},
		{"temperature range", "dedup.color_adjustment.temperature_kelvin", func(c *config.Config) { c.Dedup.ColorAdjustment.TemperatureKelvin = config.RangeF{2, 1} }},
		{"mix range", "dedup.color_adjustment.temperature_mix_ratio", func(c *config.Config) { c.Dedup.ColorAdjustment.TemperatureMixRatio = config.RangeF{2, 1} }},
		{"noise probability", "dedup.noise_disturbance.probability", func(c *config.Config) { c.Dedup.NoiseDisturbance.Probability = 1.01 }},
		{"noise strength", "dedup.noise_disturbance.strength", func(c *config.Config) { c.Dedup.NoiseDisturbance.Strength = config.RangeF{0, 8.01} }},
		{"noise bucket", "dedup.noise_disturbance.temporal_bucket_frames", func(c *config.Config) { c.Dedup.NoiseDisturbance.TemporalBucketFrames = config.RangeF{-1, 1} }},
		{"noise low frequency", "dedup.noise_disturbance.low_frequency_share", func(c *config.Config) { c.Dedup.NoiseDisturbance.LowFrequencyShare = config.RangeF{0, .51} }},
		{"noise hot pixel", "dedup.noise_disturbance.hot_pixel_density", func(c *config.Config) { c.Dedup.NoiseDisturbance.HotPixelDensity = config.RangeF{0, .0011} }},
		{"gain range", "dedup.audio_adjustment.gain_db", func(c *config.Config) { c.Dedup.AudioAdjustment.GainDB = config.RangeF{2, 1} }},
		{"timbre fallback", "dedup.audio_timbre.fallback", func(c *config.Config) { c.Dedup.AudioTimbre.Fallback = "mute" }},
		{"timbre reverb probability", "dedup.audio_timbre.dsp_coloring.reverb_probability", func(c *config.Config) { c.Dedup.AudioTimbre.DSPColoring.ReverbProbability = 1.01 }},
		{"timbre reverb delay", "dedup.audio_timbre.dsp_coloring.reverb_delay_ms", func(c *config.Config) { c.Dedup.AudioTimbre.DSPColoring.ReverbDelayMS = config.RangeF{5, 600} }},
		{"timbre reverb decay", "dedup.audio_timbre.dsp_coloring.reverb_decay", func(c *config.Config) { c.Dedup.AudioTimbre.DSPColoring.ReverbDecay = config.RangeF{0.01, 1} }},
		{"timbre chorus probability", "dedup.audio_timbre.dsp_coloring.chorus_probability", func(c *config.Config) { c.Dedup.AudioTimbre.DSPColoring.ChorusProbability = -0.01 }},
		{"timbre eq preset", "dedup.audio_timbre.dsp_coloring.eq_tilt_preset", func(c *config.Config) { c.Dedup.AudioTimbre.DSPColoring.EQTiltPreset = "metallic" }},
		{"timbre sep model", "dedup.audio_timbre.stem_separation.model", func(c *config.Config) { c.Dedup.AudioTimbre.StemSeparation.Model = "mdx" }},
		{"timbre vocal gain", "dedup.audio_timbre.stem_separation.vocal_gain", func(c *config.Config) { c.Dedup.AudioTimbre.StemSeparation.VocalGain = config.RangeF{0.1, 3} }},
		{"timbre bgm gain", "dedup.audio_timbre.stem_separation.bgm_gain", func(c *config.Config) { c.Dedup.AudioTimbre.StemSeparation.BgmGain = config.RangeF{2, 1} }},
		{"timbre bgm eq", "dedup.audio_timbre.stem_separation.bgm_eq_tilt", func(c *config.Config) { c.Dedup.AudioTimbre.StemSeparation.BgmEqTilt = "radio" }},
		{"timbre bgm tempo", "dedup.audio_timbre.stem_separation.bgm_tempo_pct", func(c *config.Config) { c.Dedup.AudioTimbre.StemSeparation.BgmTempoPct = 15 }},
		{"timbre vc engine", "dedup.audio_timbre.voice_conversion.engine", func(c *config.Config) { c.Dedup.AudioTimbre.VoiceConversion.Engine = "rvc" }},
		{"timbre vc pick", "dedup.audio_timbre.voice_conversion.voice_pick", func(c *config.Config) { c.Dedup.AudioTimbre.VoiceConversion.VoicePick = "weighted" }},
		{"timbre vc fixed empty", "dedup.audio_timbre.voice_conversion.fixed_voice", func(c *config.Config) { c.Dedup.AudioTimbre.VoiceConversion.VoicePick = "fixed" }},
		{"timbre vc semitones", "dedup.audio_timbre.voice_conversion.pitch_shift_semitones", func(c *config.Config) { c.Dedup.AudioTimbre.VoiceConversion.PitchShiftSemitones = 7 }},
		{"crf", "dedup.encoding_variation.crf_candidates", func(c *config.Config) { c.Dedup.EncodingVariation.CRFCandidates = nil }},
		{"shadows", "dedup.curves_and_vibrance.shadows_y", func(c *config.Config) { c.Dedup.CurvesAndVibrance.ShadowsY = config.RangeF{2, 1} }},
		{"midtones", "dedup.curves_and_vibrance.midtones_y", func(c *config.Config) { c.Dedup.CurvesAndVibrance.MidtonesY = config.RangeF{2, 1} }},
		{"highlights", "dedup.curves_and_vibrance.highlights_y", func(c *config.Config) { c.Dedup.CurvesAndVibrance.HighlightsY = config.RangeF{2, 1} }},
		{"vibrance", "dedup.curves_and_vibrance.vibrance", func(c *config.Config) { c.Dedup.CurvesAndVibrance.Vibrance = config.RangeF{2, 1} }},
		{"color balance", "dedup.color_balance.strength", func(c *config.Config) { c.Dedup.ColorBalance.Strength = config.RangeF{0, 1.01} }},
		{"duration range", "dedup.container_duration.declared_duration_sec", func(c *config.Config) { c.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{2, 1} }},
		{"duration bound", "dedup.container_duration.declared_duration_sec", func(c *config.Config) { c.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{1, 47001} }},
		{"top opacity", "overlay.top_band.opacity", func(c *config.Config) { c.Overlay.TopBand.Opacity = config.RangeF{0, 1.01} }},
		{"bottom height", "overlay.bottom_band.height_px", func(c *config.Config) {
			c.Overlay.BottomBand.Enabled = true
			c.Overlay.BottomBand.AutomaticHeight = false
			c.Overlay.BottomBand.HeightPX = config.RangeF{7, 8}
		}},
		{"top colors", "overlay.top_band.colors", func(c *config.Config) { c.Overlay.TopBand.Enabled = true; c.Overlay.TopBand.Colors = nil }},
		{"bottom colors", "overlay.bottom_band.colors", func(c *config.Config) { c.Overlay.BottomBand.Enabled = true; c.Overlay.BottomBand.Colors = nil }},
		{"title font size", "overlay.title.font_size_px", func(c *config.Config) { c.Overlay.Title.FontSizePX = config.RangeF{2, 1} }},
		{"title stroke", "overlay.title.font_stroke_px", func(c *config.Config) { c.Overlay.Title.FontStrokePX = config.RangeF{0, 6.01} }},
		{"title speed", "overlay.title.scroll_speed_px_per_sec", func(c *config.Config) { c.Overlay.Title.ScrollSpeedPXPerSec = config.RangeF{2, 1} }},
		{"title font file", "overlay.title.font_file", func(c *config.Config) { c.Overlay.Title.FontFile = `dir/font.ttf` }},
		{"title colors", "overlay.title.font_colors", func(c *config.Config) { c.Overlay.Title.TopEnabled = true; c.Overlay.Title.FontColors = nil }},
		{"title texts", "overlay.title.texts", func(c *config.Config) { c.Overlay.Title.BottomEnabled = true; c.Overlay.Title.Texts = nil }},
		{"scroll font size", "overlay.scrolling_text.font_size_px", func(c *config.Config) { c.Overlay.ScrollingText.FontSizePX = config.RangeF{2, 1} }},
		{"scroll stroke", "overlay.scrolling_text.font_stroke_px", func(c *config.Config) { c.Overlay.ScrollingText.FontStrokePX = config.RangeF{-0.01, 0} }},
		{"scroll speed", "overlay.scrolling_text.speed_px_per_sec", func(c *config.Config) { c.Overlay.ScrollingText.SpeedPXPerSec = config.RangeF{2, 1} }},
		{"scroll font file", "overlay.scrolling_text.font_file", func(c *config.Config) { c.Overlay.ScrollingText.FontFile = `dir\font.ttf` }},
		{"scroll colors", "overlay.scrolling_text.font_colors", func(c *config.Config) {
			c.Overlay.ScrollingText.BottomEnabled = true
			c.Overlay.ScrollingText.FontColors = nil
		}},
		{"scroll texts", "overlay.scrolling_text.texts", func(c *config.Config) { c.Overlay.ScrollingText.TopEnabled = true; c.Overlay.ScrollingText.Texts = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := configfixture.FullConfig()
			tt.bad(cfg)
			if !hasField(cfg.Validate(), tt.field) {
				t.Fatalf("未返回最终字段路径 %q: %+v", tt.field, cfg.Validate())
			}
		})
	}
}

func TestValidateForHighlightSkipsMasterEditingDomain(t *testing.T) {
	cfg := configfixture.FullConfig()
	cfg.Master.Bookends.IntroEnabled = true
	cfg.Master.Bookends.IntroPath = ""
	cfg.Master.Cropping.Mode = "invalid"
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 9, Max: 1}
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 4, Max: 2}
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 0, Max: 5}
	cfg.Master.Assembly.TargetDurationSec = 0.5
	cfg.Master.Transition = config.TransitionCfg{Probability: 2, Kind: "invalid", Frames: config.RangeF{Min: 5, Max: 1}}
	cfg.Master.SceneThreshold = 2
	cfg.Master.AvoidBadFrames = true
	cfg.Master.BlackMinDur = 0
	cfg.Master.BlackPixTh = 1
	cfg.Master.FreezeMinDur = 0
	cfg.Master.SegBlackBudget = 31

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

// 与用户版同口径:空裁剪模式是「跟随服务端」移除前的遗留值,Validate 拒绝;
// 本地文件与任务快照解码时由 normalizeLocalCropMode 迁成 full,运行期见不到空值。
func TestValidateRejectsEmptyCropMode(t *testing.T) {
	cfg := config.Default()
	cfg.Master.Cropping.Mode = ""
	if !hasField(cfg.Validate(), "master.cropping.mode") {
		t.Fatalf("空裁剪模式应拒绝: %+v", cfg.Validate())
	}
}

func TestAudioTimbreDefaultsAndSeparationLinkage(t *testing.T) {
	cfg := configfixture.FullConfig()
	at := cfg.Dedup.AudioTimbre
	// 旧完整配方的推荐态(2026-10-18 拍板):三层全开、轻混响必中、暖 EQ、
	// htdemucs+auto、近单位增益区间随机、BGM +3% 变速、VC 轮播不变调。
	// 该推荐态只存夹具,生产默认使用管理版的全关音色配置。
	want := config.AudioTimbreCfg{
		Enabled: true, Fallback: "dsp",
		DSPColoring: config.DSPColoringCfg{ReverbProbability: 1.0, ReverbDelayMS: config.RangeF{40, 65},
			ReverbDecay: config.RangeF{0.2, 0.35}, ChorusProbability: 0.3, EQTiltPreset: "warm"},
		StemSeparation: config.StemSeparationCfg{Enabled: true, Model: "htdemucs",
			VocalGain: config.RangeF{0.95, 1.05}, BgmGain: config.RangeF{0.88, 0.98}, BgmEqTilt: "off", BgmTempoPct: 3},
		VoiceConversion: config.VoiceConversionCfg{Enabled: true, Engine: "seed_vc", VoiceLibraryDir: "voices",
			VoicePick: "round_robin", FixedVoice: "", PitchShiftSemitones: 0},
	}
	if at != want {
		t.Fatalf("audio_timbre 默认值应为推荐配置: got %+v", at)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("默认 audio_timbre 不应产生校验错误: %+v", errs)
	}
	if !at.NeedsSeparation() {
		t.Fatal("默认推荐配置两层皆开,必须要求分离")
	}
	at.VoiceConversion.Enabled = false
	at.StemSeparation.Enabled = true
	if !at.NeedsSeparation() {
		t.Fatal("分离层开启须要求分离")
	}
	if config.Default().Dedup.AudioTimbre.Enabled {
		t.Fatal("生产默认音色必须与管理版一致保持关闭")
	}
}

func TestLoadRejectsLegacyUnknownAndNestedIncompleteSchema(t *testing.T) {
	dir := t.TempDir()
	valid, err := json.Marshal(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	var nested map[string]any
	if err := json.Unmarshal(valid, &nested); err != nil {
		t.Fatal(err)
	}
	delete(nested["master"].(map[string]any)["cropping"].(map[string]any), "mode")
	nestedRaw, err := json.Marshal(nested)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"legacy":  []byte(`{"concat":{},"clip":{},"params":{},"colors":{},"texts":{},"encode":{}}`),
		"unknown": []byte(`{"master":{},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{},"params":{}}`),
		"missing": []byte(`{"master":{},"dedup":{},"overlay":{},"encoding":{},"spec":{}}`),
		"nested":  nestedRaw,
	} {
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, body, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(p); err == nil {
			t.Fatalf("%s 应拒绝", name)
		}
	}
}

func TestStrictConfigRejectsNullTopLevel(t *testing.T) {
	if err := config.RequireFullSchema([]byte("null")); err == nil {
		t.Fatal("完整 Schema 应拒绝 null 顶层")
	}
	var cfg config.Config
	if err := config.DecodeStrict([]byte("null"), &cfg); err == nil {
		t.Fatal("严格配置解码应拒绝 null 顶层")
	}
	var core config.CoreProfile
	if err := config.DecodeStrict([]byte("null"), &core); err == nil {
		t.Fatal("严格参数包解码应拒绝 null 顶层")
	}
}

func TestSaveLoadNewSchema(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	want := configfixture.FullConfig()
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Master.Assembly.TargetDurationSec != 900 || got.Master.Cropping.WindowDurationSec != (config.RangeF{600, 720}) {
		t.Fatalf("往返错误: %+v", got)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"concat", "params", "colors", "texts", "encode"} {
		if _, ok := top[old]; ok {
			t.Fatalf("出现旧顶层键 %s", old)
		}
	}
}

func TestRenderOutName(t *testing.T) {
	got, err := config.RenderOutName("x-{task}-{seq:03d}.mp4", "", "7", 4)
	if err != nil || got != "x-7-004.mp4" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
