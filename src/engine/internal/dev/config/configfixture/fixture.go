// Package configfixture 承载开发版旧推荐配方,只供测试引用。
// 生产默认逐字段对齐管理版 params_defaults.json;本夹具保留另一组历史推荐值,
// 不被任何非 _test.go 文件引用,故不进引擎二进制。
package configfixture

import "fengshen-slicer/engine/internal/dev/config"

func FullConcurrency() config.ConcurrencyCfg {
	return config.ConcurrencyCfg{AutomaticConcurrency: config.AutomaticConcurrencyCfg{Enabled: true}, TaskScheduling: config.TaskSchedulingCfg{WorkerCount: 1, VersionsPerTask: 1}, FFmpegThreads: config.FFmpegThreadsCfg{DecoderThreads: 1, FilterThreads: 1, ComplexFilterThreads: 1, EncoderThreads: 1}}
}

func FullCoreProfile() *config.CoreProfile {
	return &config.CoreProfile{
		Master: config.MasterCfg{Assembly: config.MasterAssemblyCfg{TargetDurationSec: 900, MinimumOverlapSec: 1}, OverlapDetection: config.OverlapDetectionCfg{WindowSec: 120, SampleFPS: 2, HashSize: 8, MaxHammingDistance: 10},
			Cropping:      config.CroppingCfg{Mode: "shuffle", WindowDurationSec: config.RangeF{600, 720}, MaxHeadTrimSec: 1.5, ShuffleSegmentCount: config.RangeF{6, 12}, MicroSegmentCount: config.RangeF{1, 1}},
			Transition:    config.TransitionCfg{Probability: 0.017452006980802817, Kind: "random", Frames: config.RangeF{3, 9}},
			ShotAlignment: config.ShotAlignmentCfg{ShuffleAlignShot: true, SceneThreshold: 0.3},
			BadFrameAvoidance: config.BadFrameAvoidanceCfg{AvoidBadFrames: true, BlackMinDur: 0.5,
				BlackPixTh: 0.10, FreezeMinDur: 1.0}},
		Dedup:       fullDedup(),
		Overlay:     FullOverlay(),
		Encoding:    config.EncodingCfg{AutomaticEncoding: config.AutomaticEncodingCfg{Enabled: true}, Encoder: config.EncoderCfg{"h264_nvenc", "p6", 1800}, GPUColorPipeline: config.GPUColorPipelineCfg{Enabled: true}},
		Spec:        config.SpecCfg{OutputSpec: config.OutputSpecCfg{"4000k", "4500k", "8000k", "128k", 44100, 5}},
		Concurrency: FullConcurrency(),
	}
}

func fullDedup() config.DedupCfg {
	return config.DedupCfg{GeometryTransform: config.GeometryTransformCfg{config.RangeF{10, 18}, .05, 0.3, .7, config.RangeF{.2, 1.2}, config.RangeF{.3, 2}, "lissajous", config.RangeF{0, .03}, "sine", .15, config.RangeF{0, 8}, 1.04}, TemporalProcessing: config.TemporalProcessingCfg{[]string{"23.8", "24.5", "25.5", "26.3", "27.5", "28.7", "29.2", "29.8"}, .6, "linear", config.RangeF{.002, .005}, .25, []string{"16.8", "18.5", "19.8", "21.5"}}, ColorAdjustment: config.ColorAdjustmentCfg{.02, 1.5, .7, .4, config.RangeF{3000, 8000}, config.RangeF{.3, .7}, config.RangeF{0, .025}, config.RangeF{0, .4}, config.RangeF{5, 12}}, NoiseDisturbance: config.NoiseDisturbanceCfg{.7, config.RangeF{1, 3}, config.RangeF{1, 4}, config.RangeF{.1, .16}, config.RangeF{.0001, .0003}}, SoftGlow: config.SoftGlowCfg{.5, "softlight", config.RangeF{.15, .3}, "tblend", config.RangeF{2, 8}}, AudioAdjustment: config.AudioAdjustmentCfg{.001, config.RangeF{-2, 3}, config.RangeF{-.3, .3}, config.RangeF{0.9, 1.1}, []int{80, 250, 800, 2500, 8000}, config.RangeF{-2, 2}}, AudioTimbre: config.AudioTimbreCfg{Enabled: true, Fallback: "dsp"}, DSPColoring: config.DSPColoringCfg{ReverbProbability: 1.0, ReverbDelayMS: config.RangeF{40, 65}, ReverbDecay: config.RangeF{0.2, 0.35}, ChorusProbability: 0.3, EQTiltPreset: "warm"}, StemSeparation: config.StemSeparationCfg{Enabled: true, Model: "htdemucs", VocalGain: config.RangeF{0.95, 1.05}, BgmGain: config.RangeF{0.88, 0.98}, BgmEqTilt: "off", BgmTempoPct: 3}, VoiceConversion: config.VoiceConversionCfg{Enabled: true, Engine: "seed_vc", VoiceLibraryDir: "voices", VoicePick: "round_robin", FixedVoice: "", PitchShiftSemitones: 0}, EncodingVariation: config.EncodingVariationCfg{[]int{27, 28}, config.RangeF{48, 96}}, CurvesAndVibrance: config.CurvesAndVibranceCfg{config.RangeF{.001, .1}, config.RangeF{.4, .6}, config.RangeF{.9, .999}, config.RangeF{-.5, .5}}, ColorBalance: config.ColorBalanceCfg{config.RangeF{.3, .8}}, ContainerDuration: config.ContainerDurationCfg{config.RangeF{10800, 25200}}, ContainerMetadata: config.ContainerMetadataCfg{true}, DisplayMatrix: config.DisplayMatrixCfg{ZeroKeyValues: true}, BlockGlitch: config.BlockGlitchCfg{.4, config.RangeF{2, 6}, config.RangeF{1, 3}, config.RangeF{.02, .08}, "mosaic"}, Vignette: config.VignetteCfg{.5, config.RangeF{0, .15}}}
}

// FullOverlay 与生产 DefaultCoreProfile 的 overlay 一致(整组属用户版 UI 可见域,
// 生产保留);此处独立副本供夹具自洽,不依赖生产默认。
func FullOverlay() config.OverlayCfg {
	return config.OverlayCfg{TemplateFusion: config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: 5, Opacity: 0.5}, TopBand: config.BandCfg{true, false, config.RangeF{12, 18}, config.RangeF{.05, .12}, BandColors()}, BottomBand: config.BandCfg{true, false, config.RangeF{12, 18}, config.RangeF{.05, .12}, BandColors()}, Title: config.TitleCfg{true, false, config.RangeF{12, 16}, "", false, config.RangeF{}, FontColors(), config.RangeF{}, TitleTexts()}, ScrollingText: config.ScrollingTextCfg{false, true, config.RangeF{13, 17}, "", false, config.RangeF{}, FontColors(), config.RangeF{100, 180}, ScrollTexts()}}
}

func BandColors() []string {
	return []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"}
}

func FontColors() []string {
	return []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"}
}

func TitleTexts() []string {
	return []string{
		"[爆] 高能名场面", "[对] 经典台词", "[荐] 年度最佳",
		"[笑] 笑到肚子疼", "[泪] 眼泪止不住", "[必] 千万别错过",
		"[刷] 值得N刷", "[神] 神级反转", "[满] 满分推荐",
		"[演] 全员在线", "[赞] 太好看了", "[藏] 建议收藏",
		"高能名场面即将来袭", "神仙阵容！全员演技在线", "年度最佳实至名归",
	}
}

func ScrollTexts() []string {
	return []string{
		"谁懂啊！这段看的我眼泪止不住地流",
		"高能名场面即将来袭", "神仙阵容！全员演技在线",
		"这才是真正的神剧", "每一集都在破防", "编剧你是懂观众的",
		"经典台词句句扎心", "看完彻底睡不着了", "这部剧值得N刷",
		"演技炸裂全场", "神仙选角太绝了", "全员下线预警",
		"这个反转我看懵了", "年度最佳实至名归", "细节控狂喜",
	}
}

// FullConfig 旧完整出厂配置(含任务级标量与 env),供需要可跑基线的测试使用。
func FullConfig() *config.Config {
	p := FullCoreProfile()
	return &config.Config{Project: "传奇捕蟹王：从被岳父赶下船开始", SrcDir: `W:\localhost\video_workflow\传奇捕蟹王：从被岳父赶下船开始`, EpisodeRegex: `^第(\d+)集\.mp4$`, OutName: "捕蟹王-{task}-{seq:03d}.mp4", VersionsPerProcess: 30, Master: p.Master, Dedup: p.Dedup, Overlay: p.Overlay, Encoding: p.Encoding, Spec: p.Spec, Concurrency: p.Concurrency, Env: config.EnvCfg{`C:\Windows\Fonts\msyh.ttc`, ""}}
}
