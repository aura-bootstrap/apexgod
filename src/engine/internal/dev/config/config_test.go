package config

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestDefaultUsesSevenDomains(t *testing.T) {
	cfg := Default()
	if cfg.Dedup.TemporalProcessing.InterpolationProbability != 0.6 || cfg.Dedup.TemporalProcessing.InterpolationMode != "linear" {
		t.Fatal("FPS 插值默认值错误")
	}
	if !cfg.Encoding.AutomaticEncoding.Enabled || !cfg.Encoding.GPUColorPipeline.Enabled {
		t.Fatal("编码自动选择/GPU chain 默认值错误")
	}
	if cfg.Overlay.TopBand.HeightPX != (RangeF{12, 18}) || cfg.Overlay.BottomBand.HeightPX != (RangeF{12, 18}) {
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

func TestValidateFinalPathsAndBounds(t *testing.T) {
	tests := []struct {
		name  string
		field string
		bad   func(*Config)
	}{
		{"worker", "concurrency.task_scheduling.worker_count", func(c *Config) { c.Concurrency.TaskScheduling.WorkerCount = 0 }},
		{"versions per task", "concurrency.task_scheduling.versions_per_task", func(c *Config) { c.Concurrency.TaskScheduling.VersionsPerTask = 65 }},
		{"decoder", "concurrency.ffmpeg_threads.decoder_threads", func(c *Config) { c.Concurrency.FFmpegThreads.DecoderThreads = 0 }},
		{"filter", "concurrency.ffmpeg_threads.filter_threads", func(c *Config) { c.Concurrency.FFmpegThreads.FilterThreads = 65 }},
		{"complex filter", "concurrency.ffmpeg_threads.complex_filter_threads", func(c *Config) { c.Concurrency.FFmpegThreads.ComplexFilterThreads = 0 }},
		{"encoder", "concurrency.ffmpeg_threads.encoder_threads", func(c *Config) { c.Concurrency.FFmpegThreads.EncoderThreads = 65 }},
		{"window range", "clip.cropping.window_duration_sec", func(c *Config) { c.Clip.Cropping.WindowDurationSec = RangeF{2, 1} }},
		{"shuffle range", "clip.cropping.shuffle_segment_count", func(c *Config) { c.Clip.Cropping.ShuffleSegmentCount = RangeF{2, 1} }},
		{"mode", "clip.cropping.mode", func(c *Config) { c.Clip.Cropping.Mode = "legacy" }},
		{"pixel range", "dedup.geometry_transform.pixel_shift_px", func(c *Config) { c.Dedup.GeometryTransform.PixelShiftPX = RangeF{2, 1} }},
		{"rotation probability", "dedup.geometry_transform.rotation_probability", func(c *Config) { c.Dedup.GeometryTransform.RotationProbability = 1.01 }},
		{"fps", "dedup.temporal_processing.frame_rate_candidates_fps", func(c *Config) { c.Dedup.TemporalProcessing.FrameRateCandidatesFPS = nil }},
		{"interpolation probability", "dedup.temporal_processing.interpolation_probability", func(c *Config) { c.Dedup.TemporalProcessing.InterpolationProbability = -0.01 }},
		{"interpolation mode", "dedup.temporal_processing.interpolation_mode", func(c *Config) { c.Dedup.TemporalProcessing.InterpolationMode = "nearest" }},
		{"hue probability", "dedup.color_adjustment.hue_probability", func(c *Config) { c.Dedup.ColorAdjustment.HueProbability = 1.01 }},
		{"temperature probability", "dedup.color_adjustment.temperature_probability", func(c *Config) { c.Dedup.ColorAdjustment.TemperatureProbability = -0.01 }},
		{"temperature range", "dedup.color_adjustment.temperature_kelvin", func(c *Config) { c.Dedup.ColorAdjustment.TemperatureKelvin = RangeF{2, 1} }},
		{"mix range", "dedup.color_adjustment.temperature_mix_ratio", func(c *Config) { c.Dedup.ColorAdjustment.TemperatureMixRatio = RangeF{2, 1} }},
		{"noise probability", "dedup.noise_disturbance.probability", func(c *Config) { c.Dedup.NoiseDisturbance.Probability = 1.01 }},
		{"noise strength", "dedup.noise_disturbance.strength", func(c *Config) { c.Dedup.NoiseDisturbance.Strength = RangeF{0, 8.01} }},
		{"noise bucket", "dedup.noise_disturbance.temporal_bucket_frames", func(c *Config) { c.Dedup.NoiseDisturbance.TemporalBucketFrames = RangeF{-1, 1} }},
		{"noise low frequency", "dedup.noise_disturbance.low_frequency_share", func(c *Config) { c.Dedup.NoiseDisturbance.LowFrequencyShare = RangeF{0, .51} }},
		{"noise hot pixel", "dedup.noise_disturbance.hot_pixel_density", func(c *Config) { c.Dedup.NoiseDisturbance.HotPixelDensity = RangeF{0, .0011} }},
		{"gain range", "dedup.audio_adjustment.gain_db", func(c *Config) { c.Dedup.AudioAdjustment.GainDB = RangeF{2, 1} }},
		{"timbre fallback", "dedup.audio_timbre.fallback", func(c *Config) { c.Dedup.AudioTimbre.Fallback = "mute" }},
		{"timbre reverb probability", "dedup.audio_timbre.dsp_coloring.reverb_probability", func(c *Config) { c.Dedup.AudioTimbre.DSPColoring.ReverbProbability = 1.01 }},
		{"timbre reverb delay", "dedup.audio_timbre.dsp_coloring.reverb_delay_ms", func(c *Config) { c.Dedup.AudioTimbre.DSPColoring.ReverbDelayMS = RangeF{5, 600} }},
		{"timbre reverb decay", "dedup.audio_timbre.dsp_coloring.reverb_decay", func(c *Config) { c.Dedup.AudioTimbre.DSPColoring.ReverbDecay = RangeF{0.01, 1} }},
		{"timbre chorus probability", "dedup.audio_timbre.dsp_coloring.chorus_probability", func(c *Config) { c.Dedup.AudioTimbre.DSPColoring.ChorusProbability = -0.01 }},
		{"timbre eq preset", "dedup.audio_timbre.dsp_coloring.eq_tilt_preset", func(c *Config) { c.Dedup.AudioTimbre.DSPColoring.EQTiltPreset = "metallic" }},
		{"timbre sep model", "dedup.audio_timbre.stem_separation.model", func(c *Config) { c.Dedup.AudioTimbre.StemSeparation.Model = "mdx" }},
		{"timbre sep device", "dedup.audio_timbre.stem_separation.device", func(c *Config) { c.Dedup.AudioTimbre.StemSeparation.Device = "directml" }},
		{"timbre vocal gain", "dedup.audio_timbre.stem_separation.vocal_gain", func(c *Config) { c.Dedup.AudioTimbre.StemSeparation.VocalGain = RangeF{0.1, 3} }},
		{"timbre bgm gain", "dedup.audio_timbre.stem_separation.bgm_gain", func(c *Config) { c.Dedup.AudioTimbre.StemSeparation.BgmGain = RangeF{2, 1} }},
		{"timbre bgm eq", "dedup.audio_timbre.stem_separation.bgm_eq_tilt", func(c *Config) { c.Dedup.AudioTimbre.StemSeparation.BgmEqTilt = "radio" }},
		{"timbre bgm tempo", "dedup.audio_timbre.stem_separation.bgm_tempo_pct", func(c *Config) { c.Dedup.AudioTimbre.StemSeparation.BgmTempoPct = 15 }},
		{"timbre vc engine", "dedup.audio_timbre.voice_conversion.engine", func(c *Config) { c.Dedup.AudioTimbre.VoiceConversion.Engine = "rvc" }},
		{"timbre vc pick", "dedup.audio_timbre.voice_conversion.voice_pick", func(c *Config) { c.Dedup.AudioTimbre.VoiceConversion.VoicePick = "weighted" }},
		{"timbre vc fixed empty", "dedup.audio_timbre.voice_conversion.fixed_voice", func(c *Config) { c.Dedup.AudioTimbre.VoiceConversion.VoicePick = "fixed" }},
		{"timbre vc semitones", "dedup.audio_timbre.voice_conversion.pitch_shift_semitones", func(c *Config) { c.Dedup.AudioTimbre.VoiceConversion.PitchShiftSemitones = 7 }},
		{"crf", "dedup.encoding_variation.crf_candidates", func(c *Config) { c.Dedup.EncodingVariation.CRFCandidates = nil }},
		{"shadows", "dedup.curves_and_vibrance.shadows_y", func(c *Config) { c.Dedup.CurvesAndVibrance.ShadowsY = RangeF{2, 1} }},
		{"midtones", "dedup.curves_and_vibrance.midtones_y", func(c *Config) { c.Dedup.CurvesAndVibrance.MidtonesY = RangeF{2, 1} }},
		{"highlights", "dedup.curves_and_vibrance.highlights_y", func(c *Config) { c.Dedup.CurvesAndVibrance.HighlightsY = RangeF{2, 1} }},
		{"vibrance", "dedup.curves_and_vibrance.vibrance", func(c *Config) { c.Dedup.CurvesAndVibrance.Vibrance = RangeF{2, 1} }},
		{"color balance", "dedup.color_balance.strength", func(c *Config) { c.Dedup.ColorBalance.Strength = RangeF{0, 1.01} }},
		{"duration range", "dedup.container_duration.declared_duration_sec", func(c *Config) { c.Dedup.ContainerDuration.DeclaredDurationSec = RangeF{2, 1} }},
		{"duration bound", "dedup.container_duration.declared_duration_sec", func(c *Config) { c.Dedup.ContainerDuration.DeclaredDurationSec = RangeF{1, 47001} }},
		{"top opacity", "overlay.top_band.opacity", func(c *Config) { c.Overlay.TopBand.Opacity = RangeF{0, 1.01} }},
		{"bottom height", "overlay.bottom_band.height_px", func(c *Config) {
			c.Overlay.BottomBand.Enabled = true
			c.Overlay.BottomBand.AutomaticHeight = false
			c.Overlay.BottomBand.HeightPX = RangeF{7, 8}
		}},
		{"top colors", "overlay.top_band.colors", func(c *Config) { c.Overlay.TopBand.Enabled = true; c.Overlay.TopBand.Colors = nil }},
		{"bottom colors", "overlay.bottom_band.colors", func(c *Config) { c.Overlay.BottomBand.Enabled = true; c.Overlay.BottomBand.Colors = nil }},
		{"title font size", "overlay.title.font_size_px", func(c *Config) { c.Overlay.Title.FontSizePX = RangeF{2, 1} }},
		{"title stroke", "overlay.title.font_stroke_px", func(c *Config) { c.Overlay.Title.FontStrokePX = RangeF{0, 6.01} }},
		{"title speed", "overlay.title.scroll_speed_px_per_sec", func(c *Config) { c.Overlay.Title.ScrollSpeedPXPerSec = RangeF{2, 1} }},
		{"title font file", "overlay.title.font_file", func(c *Config) { c.Overlay.Title.FontFile = `dir/font.ttf` }},
		{"title colors", "overlay.title.font_colors", func(c *Config) { c.Overlay.Title.TopEnabled = true; c.Overlay.Title.FontColors = nil }},
		{"title texts", "overlay.title.texts", func(c *Config) { c.Overlay.Title.BottomEnabled = true; c.Overlay.Title.Texts = nil }},
		{"scroll font size", "overlay.scrolling_text.font_size_px", func(c *Config) { c.Overlay.ScrollingText.FontSizePX = RangeF{2, 1} }},
		{"scroll stroke", "overlay.scrolling_text.font_stroke_px", func(c *Config) { c.Overlay.ScrollingText.FontStrokePX = RangeF{-0.01, 0} }},
		{"scroll speed", "overlay.scrolling_text.speed_px_per_sec", func(c *Config) { c.Overlay.ScrollingText.SpeedPXPerSec = RangeF{2, 1} }},
		{"scroll font file", "overlay.scrolling_text.font_file", func(c *Config) { c.Overlay.ScrollingText.FontFile = `dir\font.ttf` }},
		{"scroll colors", "overlay.scrolling_text.font_colors", func(c *Config) {
			c.Overlay.ScrollingText.BottomEnabled = true
			c.Overlay.ScrollingText.FontColors = nil
		}},
		{"scroll texts", "overlay.scrolling_text.texts", func(c *Config) { c.Overlay.ScrollingText.TopEnabled = true; c.Overlay.ScrollingText.Texts = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Default()
			tt.bad(cfg)
			if !hasField(cfg.Validate(), tt.field) {
				t.Fatalf("未返回最终字段路径 %q: %+v", tt.field, cfg.Validate())
			}
		})
	}
}

// 与用户版同口径:空裁剪模式是「跟随服务端」移除前的遗留值,Validate 拒绝;
// 本地文件与任务快照解码时由 normalizeLocalCropMode 迁成 full,运行期见不到空值。
func TestValidateRejectsEmptyCropMode(t *testing.T) {
	cfg := Default()
	cfg.Clip.Cropping.Mode = ""
	if !hasField(cfg.Validate(), "clip.cropping.mode") {
		t.Fatalf("空裁剪模式应拒绝: %+v", cfg.Validate())
	}
}

func TestAudioTimbreDefaultsAndSeparationLinkage(t *testing.T) {
	cfg := Default()
	at := cfg.Dedup.AudioTimbre
	// 开发版默认开启推荐配置(2026-10-18 拍板):三层全开、轻混响必中、暖 EQ、
	// htdemucs+auto、近单位增益区间随机、BGM +3% 变速、VC 轮播不变调。
	want := AudioTimbreCfg{
		Enabled: true, Fallback: "dsp",
		DSPColoring: DSPColoringCfg{ReverbProbability: 1.0, ReverbDelayMS: RangeF{40, 65},
			ReverbDecay: RangeF{0.2, 0.35}, ChorusProbability: 0.3, EQTiltPreset: "warm"},
		StemSeparation: StemSeparationCfg{Enabled: true, Model: "htdemucs", Device: "auto",
			VocalGain: RangeF{0.95, 1.05}, BgmGain: RangeF{0.88, 0.98}, BgmEqTilt: "off", BgmTempoPct: 3},
		VoiceConversion: VoiceConversionCfg{Enabled: true, Engine: "seed_vc", VoiceLibraryDir: "voices",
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
}

func TestLoadRejectsLegacyUnknownAndNestedIncompleteSchema(t *testing.T) {
	dir := t.TempDir()
	valid, err := json.Marshal(Default())
	if err != nil {
		t.Fatal(err)
	}
	var nested map[string]any
	if err := json.Unmarshal(valid, &nested); err != nil {
		t.Fatal(err)
	}
	delete(nested["clip"].(map[string]any)["cropping"].(map[string]any), "mode")
	nestedRaw, err := json.Marshal(nested)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"legacy":  []byte(`{"concat":{},"clip":{},"params":{},"colors":{},"texts":{},"encode":{}}`),
		"unknown": []byte(`{"master":{},"clip":{},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{},"params":{}}`),
		"missing": []byte(`{"master":{},"clip":{},"dedup":{},"overlay":{},"encoding":{},"spec":{}}`),
		"nested":  nestedRaw,
	} {
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, body, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Fatalf("%s 应拒绝", name)
		}
	}
}

func TestSaveLoadNewSchema(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	want := Default()
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Master.Assembly.TargetDurationSec != 900 || got.Clip.Cropping.WindowDurationSec != (RangeF{600, 720}) {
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
	got, err := RenderOutName("x-{task}-{seq:03d}.mp4", "", "7", 4)
	if err != nil || got != "x-7-004.mp4" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
