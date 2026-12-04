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
			Cropping:      config.CroppingCfg{Mode: "shuffle", WindowDurationSec: config.RangeF{Min: 600, Max: 720}, MaxHeadTrimSec: 1.5, ShuffleSegmentCount: config.RangeF{Min: 6, Max: 12}, MicroSegmentCount: config.RangeF{Min: 1, Max: 1}},
			Transition:    config.TransitionCfg{Probability: 0.017452006980802817, Kind: "random", Frames: config.RangeF{Min: 3, Max: 9}},
			ShotAlignment: config.ShotAlignmentCfg{ShuffleAlignShot: true, SceneThreshold: 0.3},
			BadFrameAvoidance: config.BadFrameAvoidanceCfg{AvoidBadFrames: true, BlackMinDur: 0.5,
				BlackPixTh: 0.10, FreezeMinDur: 1.0}},
		Dedup:    fullDedup(),
		Overlay:  FullOverlay(),
		Encoding: config.EncodingCfg{AutomaticEncoding: config.AutomaticEncodingCfg{Enabled: true}, Encoder: config.EncoderCfg{Codec: "h264_nvenc", Preset: "p6", TimeoutSec: 1800}, GPUColorPipeline: config.GPUColorPipelineCfg{Enabled: true}},
		Spec: config.SpecCfg{OutputSpec: config.OutputSpecCfg{
			VideoTargetBitrate: "4000k",
			VideoMaxBitrate:    "4500k",
			VideoBufferSize:    "8000k",
			AudioBitrate:       "128k",
			AudioSampleRateHz:  44100,
			MinimumFileSizeMB:  5,
		}},
		Concurrency: FullConcurrency(),
		Subtitle:    config.DefaultSubtitle(),
	}
}

func fullDedup() config.DedupCfg {
	return config.DedupCfg{
		GeometryTransform: config.GeometryTransformCfg{
			PixelShiftPX:          config.RangeF{Min: 10, Max: 18},
			ScaleJitterRatio:      .05,
			RotationMaxDegrees:    0.3,
			RotationProbability:   .7,
			DriftAmplitudePX:      config.RangeF{Min: .2, Max: 1.2},
			DriftSpeedPXPerSec:    config.RangeF{Min: .3, Max: 2},
			DriftPath:             "lissajous",
			ZoomKeyframeRatio:     config.RangeF{Min: 0, Max: .03},
			ZoomEase:              "sine",
			MirrorProbability:     .15,
			CropOffsetJitterPX:    config.RangeF{Min: 0, Max: 8},
			RotationOverscanRatio: 1.04,
		},
		TemporalProcessing: config.TemporalProcessingCfg{
			FrameRateCandidatesFPS:   []string{"23.8", "24.5", "25.5", "26.3", "27.5", "28.7", "29.2", "29.8"},
			InterpolationProbability: .6,
			InterpolationMode:        "linear",
			BlackFrameRatio:          config.RangeF{Min: .002, Max: .005},
			DropProbability:          .25,
			DropCandidatesFPS:        []string{"16.8", "18.5", "19.8", "21.5"},
		},
		ColorAdjustment: config.ColorAdjustmentCfg{
			EQJitterRatio:          .02,
			HueMaxDegrees:          1.5,
			HueProbability:         .7,
			TemperatureProbability: .4,
			TemperatureKelvin:      config.RangeF{Min: 3000, Max: 8000},
			TemperatureMixRatio:    config.RangeF{Min: .3, Max: .7},
			ExposureDrift:          config.RangeF{Min: 0, Max: .025},
			HueDriftDegrees:        config.RangeF{Min: 0, Max: .4},
			DriftPeriodSec:         config.RangeF{Min: 5, Max: 12},
		},
		NoiseDisturbance: config.NoiseDisturbanceCfg{
			Probability:          .7,
			Strength:             config.RangeF{Min: 1, Max: 3},
			TemporalBucketFrames: config.RangeF{Min: 1, Max: 4},
			LowFrequencyShare:    config.RangeF{Min: .1, Max: .16},
			HotPixelDensity:      config.RangeF{Min: .0001, Max: .0003},
		},
		SoftGlow: config.SoftGlowCfg{
			Probability:    .5,
			BlendMode:      "softlight",
			Opacity:        config.RangeF{Min: .15, Max: .3},
			Implementation: "tblend",
			Sigma:          config.RangeF{Min: 2, Max: 8},
		},
		AudioAdjustment: config.AudioAdjustmentCfg{
			TempoJitterRatio: .001,
			GainDB:           config.RangeF{Min: -2, Max: 3},
			PitchSemitone:    config.RangeF{Min: -.3, Max: .3},
			StereoWidth:      config.RangeF{Min: 0.9, Max: 1.1},
			EqBands:          []int{80, 250, 800, 2500, 8000},
			EqGain:           config.RangeF{Min: -2, Max: 2},
		},
		AudioTimbre: config.AudioTimbreCfg{Enabled: true, Fallback: "dsp"},
		DSPColoring: config.DSPColoringCfg{
			ReverbProbability: 1.0,
			ReverbDelayMS:     config.RangeF{Min: 40, Max: 65},
			ReverbDecay:       config.RangeF{Min: 0.2, Max: 0.35},
			ChorusProbability: 0.3,
			EQTiltPreset:      "warm",
		},
		StemSeparation: config.StemSeparationCfg{
			Enabled:     true,
			Model:       "htdemucs",
			VocalGain:   config.RangeF{Min: 0.95, Max: 1.05},
			BgmGain:     config.RangeF{Min: 0.88, Max: 0.98},
			BgmEqTilt:   "off",
			BgmTempoPct: 3,
		},
		VoiceConversion: config.VoiceConversionCfg{Enabled: true, Engine: "seed_vc", VoiceLibraryDir: "voices", VoicePick: "round_robin", FixedVoice: "", PitchShiftSemitones: 0},
		EncodingVariation: config.EncodingVariationCfg{
			CRFCandidates: []int{27, 28},
			GopJitter:     config.RangeF{Min: 48, Max: 96},
		},
		CurvesAndVibrance: config.CurvesAndVibranceCfg{
			ShadowsY:    config.RangeF{Min: .001, Max: .1},
			MidtonesY:   config.RangeF{Min: .4, Max: .6},
			HighlightsY: config.RangeF{Min: .9, Max: .999},
			Vibrance:    config.RangeF{Min: -.5, Max: .5},
		},
		ColorBalance:      config.ColorBalanceCfg{Strength: config.RangeF{Min: .3, Max: .8}},
		ContainerDuration: config.ContainerDurationCfg{DeclaredDurationSec: config.RangeF{Min: 10800, Max: 25200}},
		ContainerMetadata: config.ContainerMetadataCfg{MetadataJitter: true},
		DisplayMatrix:     config.DisplayMatrixCfg{ZeroKeyValues: true},
		BlockGlitch: config.BlockGlitchCfg{
			Probability: .4,
			Count:       config.RangeF{Min: 2, Max: 6},
			Frames:      config.RangeF{Min: 1, Max: 3},
			SizeRatio:   config.RangeF{Min: .02, Max: .08},
			Mode:        "mosaic",
		},
		Vignette: config.VignetteCfg{Probability: .5, Strength: config.RangeF{Min: 0, Max: .15}},
	}
}

// FullOverlay 与生产 DefaultCoreProfile 的 overlay 一致(整组属用户版 UI 可见域,
// 生产保留);此处独立副本供夹具自洽,不依赖生产默认。
func FullOverlay() config.OverlayCfg {
	return config.OverlayCfg{
		TemplateFusion: config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: 5, Opacity: 0.5},
		TopBand: config.BandCfg{
			Enabled:         true,
			AutomaticHeight: false,
			HeightPX:        config.RangeF{Min: 12, Max: 18},
			Opacity:         config.RangeF{Min: .05, Max: .12},
			Colors:          BandColors(),
		},
		BottomBand: config.BandCfg{
			Enabled:         true,
			AutomaticHeight: false,
			HeightPX:        config.RangeF{Min: 12, Max: 18},
			Opacity:         config.RangeF{Min: .05, Max: .12},
			Colors:          BandColors(),
		},
		Title: config.TitleCfg{
			TopEnabled:          true,
			BottomEnabled:       false,
			FontSizePX:          config.RangeF{Min: 12, Max: 16},
			FontFile:            "",
			FontBold:            false,
			FontStrokePX:        config.RangeF{},
			FontColors:          FontColors(),
			ScrollSpeedPXPerSec: config.RangeF{},
			Texts:               TitleTexts(),
		},
		ScrollingText: config.ScrollingTextCfg{
			TopEnabled:    false,
			BottomEnabled: true,
			FontSizePX:    config.RangeF{Min: 13, Max: 17},
			FontFile:      "",
			FontBold:      false,
			FontStrokePX:  config.RangeF{},
			FontColors:    FontColors(),
			SpeedPXPerSec: config.RangeF{Min: 100, Max: 180},
			Texts:         ScrollTexts(),
		},
	}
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
	return &config.Config{Project: "传奇捕蟹王：从被岳父赶下船开始", SrcDir: `W:\localhost\video_workflow\传奇捕蟹王：从被岳父赶下船开始`, EpisodeRegex: `^第(\d+)集\.mp4$`, OutName: "捕蟹王-{task}-{seq:03d}.mp4", VersionsPerProcess: 30, Master: p.Master, Dedup: p.Dedup, Overlay: p.Overlay, Encoding: p.Encoding, Spec: p.Spec, Concurrency: p.Concurrency, Subtitle: p.Subtitle, Env: config.EnvCfg{Font: `C:\Windows\Fonts\msyh.ttc`, Proxy: ""}}
}
