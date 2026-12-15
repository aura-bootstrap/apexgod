package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fengshen-slicer/engine/internal/user/store"
)

type Config struct {
	Project             string         `json:"project"`
	SrcDir              string         `json:"src_dir"`
	OutDir              string         `json:"out_dir"`
	EpisodeRegex        string         `json:"episode_regex"`
	EpisodeFiles        []string       `json:"episode_files"`
	MasterFile          string         `json:"master_file"`
	OutName             string         `json:"out_name"`
	VersionsPerProcess  int            `json:"versions_per_process"`
	Master              MasterCfg      `json:"master"`
	Dedup               DedupCfg       `json:"dedup"`
	Overlay             OverlayCfg     `json:"overlay"`
	Encoding            EncodingCfg    `json:"encoding"`
	Spec                SpecCfg        `json:"spec"`
	Concurrency         ConcurrencyCfg `json:"concurrency"`
	Subtitle            SubtitleCfg    `json:"subtitle"`
	Highlight           HighlightCfg   `json:"highlight"`
	Env                 EnvCfg         `json:"env"`
	subtitleOverlayMask subtitleOverlayMask
	// HighlightOverride / HighlightExportOverride 是用户版本地高光覆盖层(管理版
	// 子集),仅存在于本地投影 config.json,运行时经 MergeCore 恒胜叠加服务器高光。
	// json:"-" 保证不进入完整配方/服务器 schema,也不改变既有配置字节与哈希。
	HighlightOverride       HighlightLocalOverrideCfg `json:"-"`
	HighlightExportOverride *HighlightExportCfg       `json:"-"`
	// HighlightModel 是版本化高光执行档(凭据指针/历史身份/分析调参),唯一落点
	// config.json highlight.model;任务快照另行冻结 highlight_execution,不携带它。
	HighlightModel *HighlightConfig `json:"-"`
}
type RangeF struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}
type MasterCfg struct {
	Assembly          MasterAssemblyCfg    `json:"assembly"`
	OverlapDetection  OverlapDetectionCfg  `json:"overlap_detection"`
	Bookends          BookendsCfg          `json:"bookends"`
	Cropping          CroppingCfg          `json:"cropping"`
	Transition        TransitionCfg        `json:"transition"`
	ShotAlignment     ShotAlignmentCfg     `json:"shot_alignment"`
	BadFrameAvoidance BadFrameAvoidanceCfg `json:"bad_frame_avoidance"`
}
type ShotAlignmentCfg struct {
	ShuffleAlignShot bool    `json:"shuffle_align_shot"`
	SceneThreshold   float64 `json:"scene_threshold"`
}
type BadFrameAvoidanceCfg struct {
	AvoidBadFrames bool    `json:"avoid_bad_frames"`
	BlackMinDur    float64 `json:"black_min_dur"`
	BlackPixTh     float64 `json:"black_pix_th"`
	FreezeMinDur   float64 `json:"freeze_min_dur"`
	SegBlackBudget float64 `json:"seg_black_budget"`
}
type MasterAssemblyCfg struct {
	TargetDurationSec float64 `json:"target_duration_sec"`
	MinimumOverlapSec float64 `json:"minimum_overlap_sec"`
}
type OverlapDetectionCfg struct {
	WindowSec          int `json:"window_sec"`
	SampleFPS          int `json:"sample_fps"`
	HashSize           int `json:"hash_size"`
	MaxHammingDistance int `json:"max_hamming_distance"`
}
type BookendsCfg struct {
	IntroEnabled bool   `json:"intro_enabled"`
	IntroPath    string `json:"intro_path"`
	OutroEnabled bool   `json:"outro_enabled"`
	OutroPath    string `json:"outro_path"`
}
type CroppingCfg struct {
	Mode                string  `json:"mode"`
	WindowDurationSec   RangeF  `json:"window_duration_sec"`
	MaxHeadTrimSec      float64 `json:"max_head_trim_sec"`
	ShuffleSegmentCount RangeF  `json:"shuffle_segment_count"`
	MicroSegmentCount   RangeF  `json:"micro_segment_count"`
}
type TransitionCfg struct {
	Probability float64 `json:"probability"`
	Kind        string  `json:"kind"`
	Frames      RangeF  `json:"frames"`
}
type DisplayMatrixCfg struct {
	ZeroKeyValues bool `json:"zero_key_values"`
}
type DedupCfg struct {
	DisplayMatrix      DisplayMatrixCfg      `json:"display_matrix"`
	GeometryTransform  GeometryTransformCfg  `json:"geometry_transform"`
	TemporalProcessing TemporalProcessingCfg `json:"temporal_processing"`
	ColorAdjustment    ColorAdjustmentCfg    `json:"color_adjustment"`
	NoiseDisturbance   NoiseDisturbanceCfg   `json:"noise_disturbance"`
	SoftGlow           SoftGlowCfg           `json:"soft_glow"`
	AudioAdjustment    AudioAdjustmentCfg    `json:"audio_adjustment"`
	AudioTimbre        AudioTimbreCfg        `json:"audio_timbre"`
	DSPColoring        DSPColoringCfg        `json:"dsp_coloring"`
	StemSeparation     StemSeparationCfg     `json:"stem_separation"`
	VoiceConversion    VoiceConversionCfg    `json:"voice_conversion"`
	EncodingVariation  EncodingVariationCfg  `json:"encoding_variation"`
	CurvesAndVibrance  CurvesAndVibranceCfg  `json:"curves_and_vibrance"`
	ColorBalance       ColorBalanceCfg       `json:"color_balance"`
	ContainerDuration  ContainerDurationCfg  `json:"container_duration"`
	ContainerMetadata  ContainerMetadataCfg  `json:"container_metadata"`
	BlockGlitch        BlockGlitchCfg        `json:"block_glitch"`
	Vignette           VignetteCfg           `json:"vignette"`
}
type GeometryTransformCfg struct {
	PixelShiftPX          RangeF  `json:"pixel_shift_px"`
	ScaleJitterRatio      float64 `json:"scale_jitter_ratio"`
	RotationMaxDegrees    float64 `json:"rotation_max_degrees"`
	RotationProbability   float64 `json:"rotation_probability"`
	DriftAmplitudePX      RangeF  `json:"drift_amplitude_px"`
	DriftSpeedPXPerSec    RangeF  `json:"drift_speed_px_per_sec"`
	DriftPath             string  `json:"drift_path"`
	ZoomKeyframeRatio     RangeF  `json:"zoom_keyframe_ratio"`
	ZoomEase              string  `json:"zoom_ease"`
	MirrorProbability     float64 `json:"mirror_probability"`
	CropOffsetJitterPX    RangeF  `json:"crop_offset_jitter_px"`
	RotationOverscanRatio float64 `json:"rotation_overscan_ratio"`
}
type TemporalProcessingCfg struct {
	FrameRateCandidatesFPS   []string `json:"frame_rate_candidates_fps"`
	InterpolationProbability float64  `json:"interpolation_probability"`
	InterpolationMode        string   `json:"interpolation_mode"`
	BlackFrameRatio          RangeF   `json:"black_frame_ratio"`
	DropProbability          float64  `json:"drop_probability"`
	DropCandidatesFPS        []string `json:"drop_candidates_fps"`
}
type ColorAdjustmentCfg struct {
	EQJitterRatio          float64 `json:"eq_jitter_ratio"`
	HueMaxDegrees          float64 `json:"hue_max_degrees"`
	HueProbability         float64 `json:"hue_probability"`
	TemperatureProbability float64 `json:"temperature_probability"`
	TemperatureKelvin      RangeF  `json:"temperature_kelvin"`
	TemperatureMixRatio    RangeF  `json:"temperature_mix_ratio"`
	ExposureDrift          RangeF  `json:"exposure_drift"`
	HueDriftDegrees        RangeF  `json:"hue_drift_degrees"`
	DriftPeriodSec         RangeF  `json:"drift_period_sec"`
}
type NoiseDisturbanceCfg struct {
	Probability          float64 `json:"probability"`
	Strength             RangeF  `json:"strength"`
	TemporalBucketFrames RangeF  `json:"temporal_bucket_frames"`
	LowFrequencyShare    RangeF  `json:"low_frequency_share"`
	HotPixelDensity      RangeF  `json:"hot_pixel_density"`
}
type SoftGlowCfg struct {
	Probability    float64 `json:"probability"`
	BlendMode      string  `json:"blend_mode"`
	Opacity        RangeF  `json:"opacity"`
	Implementation string  `json:"implementation"`
	Sigma          RangeF  `json:"sigma"`
}
type AudioAdjustmentCfg struct {
	TempoJitterRatio float64 `json:"tempo_jitter_ratio"`
	GainDB           RangeF  `json:"gain_db"`
	PitchSemitone    RangeF  `json:"pitch_semitone"`
	StereoWidth      RangeF  `json:"stereo_width"`
	EqBands          []int   `json:"eq_bands"`
	EqGain           RangeF  `json:"eq_gain"`
}
type AudioTimbreCfg struct {
	Enabled  bool   `json:"enabled"`
	Fallback string `json:"fallback"`
}
type DSPColoringCfg struct {
	ReverbProbability float64 `json:"reverb_probability"`
	ReverbDelayMS     RangeF  `json:"reverb_delay_ms"`
	ReverbDecay       RangeF  `json:"reverb_decay"`
	ChorusProbability float64 `json:"chorus_probability"`
	EQTiltPreset      string  `json:"eq_tilt_preset"`
}
type StemSeparationCfg struct {
	Enabled     bool    `json:"enabled"`
	Model       string  `json:"model"`
	VocalGain   RangeF  `json:"vocal_gain"`
	BgmGain     RangeF  `json:"bgm_gain"`
	BgmEqTilt   string  `json:"bgm_eq_tilt"`
	BgmTempoPct float64 `json:"bgm_tempo_pct"`
}
type VoiceConversionCfg struct {
	Enabled             bool    `json:"enabled"`
	Engine              string  `json:"engine"`
	VoiceLibraryDir     string  `json:"voice_library_dir"`
	VoicePick           string  `json:"voice_pick"`
	FixedVoice          string  `json:"fixed_voice"`
	PitchShiftSemitones float64 `json:"pitch_shift_semitones"`
}

// NeedsSeparation VC 开启时联动要求分离层(AC4.5):人声干声是 VC 的输入。
func (d DedupCfg) NeedsSeparation() bool {
	return d.AudioTimbre.Enabled && (d.StemSeparation.Enabled || d.VoiceConversion.Enabled)
}

type EncodingVariationCfg struct {
	CRFCandidates []int  `json:"crf_candidates"`
	GopJitter     RangeF `json:"gop_jitter"`
}
type CurvesAndVibranceCfg struct {
	ShadowsY    RangeF `json:"shadows_y"`
	MidtonesY   RangeF `json:"midtones_y"`
	HighlightsY RangeF `json:"highlights_y"`
	Vibrance    RangeF `json:"vibrance"`
}
type ColorBalanceCfg struct {
	Strength RangeF `json:"strength"`
}
type ContainerDurationCfg struct {
	DeclaredDurationSec RangeF `json:"declared_duration_sec"`
}
type ContainerMetadataCfg struct {
	MetadataJitter bool `json:"metadata_jitter"`
}
type BlockGlitchCfg struct {
	Probability float64 `json:"probability"`
	Count       RangeF  `json:"count"`
	Frames      RangeF  `json:"frames"`
	SizeRatio   RangeF  `json:"size_ratio"`
	Mode        string  `json:"mode"`
}
type VignetteCfg struct {
	Probability float64 `json:"probability"`
	Strength    RangeF  `json:"strength"`
}
type TemplateFusionCfg struct {
	Enabled     bool    `json:"enabled"`
	Mode        string  `json:"mode"`
	SkipSeconds float64 `json:"skip_seconds"`
	Opacity     float64 `json:"opacity"`
}
type OverlayCfg struct {
	TemplateFusion TemplateFusionCfg `json:"template_fusion"`
	TopBand        BandCfg           `json:"top_band"`
	BottomBand     BandCfg           `json:"bottom_band"`
	Title          TitleCfg          `json:"title"`
	ScrollingText  ScrollingTextCfg  `json:"scrolling_text"`
}
type BandCfg struct {
	Enabled         bool     `json:"enabled"`
	AutomaticHeight bool     `json:"automatic_height"`
	HeightPX        RangeF   `json:"height_px"`
	Opacity         RangeF   `json:"opacity"`
	Colors          []string `json:"colors"`
}
type TitleCfg struct {
	TopEnabled          bool     `json:"top_enabled"`
	BottomEnabled       bool     `json:"bottom_enabled"`
	FontSizePX          RangeF   `json:"font_size_px"`
	FontFile            string   `json:"font_file"`
	FontBold            bool     `json:"font_bold"`
	FontStrokePX        RangeF   `json:"font_stroke_px"`
	FontColors          []string `json:"font_colors"`
	ScrollSpeedPXPerSec RangeF   `json:"scroll_speed_px_per_sec"`
	Texts               []string `json:"texts"`
}
type ScrollingTextCfg struct {
	TopEnabled    bool     `json:"top_enabled"`
	BottomEnabled bool     `json:"bottom_enabled"`
	FontSizePX    RangeF   `json:"font_size_px"`
	FontFile      string   `json:"font_file"`
	FontBold      bool     `json:"font_bold"`
	FontStrokePX  RangeF   `json:"font_stroke_px"`
	FontColors    []string `json:"font_colors"`
	SpeedPXPerSec RangeF   `json:"speed_px_per_sec"`
	Texts         []string `json:"texts"`
}
type EncodingCfg struct {
	AutomaticEncoding AutomaticEncodingCfg `json:"automatic_encoding"`
	Encoder           EncoderCfg           `json:"encoder"`
	GPUColorPipeline  GPUColorPipelineCfg  `json:"gpu_color_pipeline"`
}
type AutomaticEncodingCfg struct {
	Enabled bool `json:"enabled"`
}
type EncoderCfg struct {
	Codec      string `json:"codec"`
	Preset     string `json:"preset"`
	TimeoutSec int    `json:"timeout_sec"`
}
type GPUColorPipelineCfg struct {
	Enabled bool `json:"enabled"`
}
type SpecCfg struct {
	OutputSpec OutputSpecCfg `json:"output_spec"`
}
type OutputSpecCfg struct {
	VideoTargetBitrate string `json:"video_target_bitrate"`
	VideoMaxBitrate    string `json:"video_max_bitrate"`
	VideoBufferSize    string `json:"video_buffer_size"`
	AudioBitrate       string `json:"audio_bitrate"`
	AudioSampleRateHz  int    `json:"audio_sample_rate_hz"`
	MinimumFileSizeMB  int    `json:"minimum_file_size_mb"`
}
type ConcurrencyCfg struct {
	AutomaticConcurrency AutomaticConcurrencyCfg `json:"automatic_concurrency"`
	TaskScheduling       TaskSchedulingCfg       `json:"task_scheduling"`
	FFmpegThreads        FFmpegThreadsCfg        `json:"ffmpeg_threads"`
}
type AutomaticConcurrencyCfg struct {
	Enabled bool `json:"enabled"`
}
type TaskSchedulingCfg struct {
	WorkerCount     int `json:"worker_count"`
	VersionsPerTask int `json:"versions_per_task"`
}
type FFmpegThreadsCfg struct {
	DecoderThreads       int `json:"decoder_threads"`
	FilterThreads        int `json:"filter_threads"`
	ComplexFilterThreads int `json:"complex_filter_threads"`
	EncoderThreads       int `json:"encoder_threads"`
}
type EnvCfg struct {
	Font      string `json:"font"`
	Proxy     string `json:"proxy"`
	FFmpegURL string `json:"ffmpeg_url"`
}
type CoreProfile struct {
	Master      MasterCfg      `json:"master"`
	Dedup       DedupCfg       `json:"dedup"`
	Overlay     OverlayCfg     `json:"overlay"`
	Encoding    EncodingCfg    `json:"encoding"`
	Spec        SpecCfg        `json:"spec"`
	Concurrency ConcurrencyCfg `json:"concurrency"`
	Subtitle    SubtitleCfg    `json:"subtitle"`
	Highlight   HighlightCfg   `json:"highlight"`
}

func (c *CoreProfile) IsZero() bool { return reflect.ValueOf(*c).IsZero() }

func (c *Config) ZeroizeCore() {
	bookends := c.Master.Bookends
	mode := c.Master.Cropping.Mode
	windowDuration := c.Master.Cropping.WindowDurationSec
	overlay := c.Overlay
	highlightLocal := c.Highlight.Local
	highlightOverride := c.HighlightOverride
	highlightExportOverride := c.HighlightExportOverride
	highlightModel := c.HighlightModel
	subtitle := subtitleLocalOnly(c.Subtitle)
	subtitleMask := c.subtitleOverlayMask
	*c = Config{Project: c.Project, SrcDir: c.SrcDir, OutDir: c.OutDir, EpisodeRegex: c.EpisodeRegex, EpisodeFiles: c.EpisodeFiles, MasterFile: c.MasterFile, OutName: c.OutName, VersionsPerProcess: c.VersionsPerProcess, Master: MasterCfg{Bookends: bookends, Cropping: CroppingCfg{Mode: mode, WindowDurationSec: windowDuration}}, Overlay: overlay, Subtitle: subtitle, Highlight: HighlightCfg{Local: highlightLocal}, Env: c.Env, HighlightOverride: highlightOverride, HighlightExportOverride: highlightExportOverride, HighlightModel: highlightModel, subtitleOverlayMask: subtitleMask}
}

// MergeCore 运行时把服务器下发的秘方 CoreProfile 合并进本地配置(内存态,不落盘)。
// 字段级优先级 = 本地可见域恒胜 > 服务器秘方域:
//   - overlay / master.bookends:纯本地域,恒取本地(服务器 overlay 被丢弃);
//   - master.cropping.mode:恒取本地(「跟随服务端」已移除,本地出厂即 shuffle——
//     对齐管理版当前默认,一定有确定模式);
//   - master.cropping.window_duration_sec:本地 min<=0(无覆盖)时取服务器,否则本地胜;
//   - master/dedup/encoding/spec/concurrency:秘方域,恒取服务器,且只在内存,
//     运行结束由调用方 ZeroizeCore 清零,绝不写回 config.json。
func MergeCore(local *Config, core *CoreProfile) *Config {
	out := *local
	out.Master = core.Master
	out.Master.Bookends = local.Master.Bookends
	out.Master.Cropping.Mode = local.Master.Cropping.Mode
	if local.Master.Cropping.WindowDurationSec.Min > 0 && local.Master.Cropping.WindowDurationSec.Max >= local.Master.Cropping.WindowDurationSec.Min {
		out.Master.Cropping.WindowDurationSec = local.Master.Cropping.WindowDurationSec
	}
	out.Dedup = core.Dedup
	out.Overlay = local.Overlay
	out.Encoding = core.Encoding
	out.Spec = core.Spec
	out.Concurrency = core.Concurrency
	out.Subtitle = mergeSubtitleOverlay(local, core.Subtitle)
	out.Highlight = core.Highlight
	out.Highlight.Local = local.Highlight.Local
	// 高光与剪辑页同款层级叠加:服务器/base 高光为底,本地子集非零字段恒胜。
	out.Highlight.HighlightAnalysisCfg = ApplyHighlightLocalOverride(core.Highlight.HighlightAnalysisCfg, local.HighlightOverride)
	out.HighlightOverride = local.HighlightOverride
	out.HighlightExportOverride = local.HighlightExportOverride
	return &out
}
func (c *Config) CoreEmpty() bool {
	master := c.Master
	master.Bookends = BookendsCfg{}
	master.Cropping.Mode = ""
	master.Cropping.WindowDurationSec = RangeF{}
	return reflect.ValueOf(CoreProfile{
		Master: master, Dedup: c.Dedup, Overlay: OverlayCfg{},
		Encoding: c.Encoding, Spec: c.Spec, Concurrency: c.Concurrency,
		Subtitle:  subtitleServerOnly(c.Subtitle),
		Highlight: HighlightCfg{AnalysisChain: c.Highlight.AnalysisChain, AudioFeatureSchema: c.Highlight.AudioFeatureSchema, Media: c.Highlight.Media, HighlightAnalysisCfg: c.Highlight.HighlightAnalysisCfg, Export: c.Highlight.Export},
	}).IsZero()
}
func DefaultConcurrency() ConcurrencyCfg {
	return ConcurrencyCfg{TaskScheduling: TaskSchedulingCfg{WorkerCount: 1, VersionsPerTask: 1}, FFmpegThreads: FFmpegThreadsCfg{DecoderThreads: 1, FilterThreads: 1, ComplexFilterThreads: 1, EncoderThreads: 1}}
}

var FFmpegBuilds = []struct{ Name, URL, Note string }{{"n8.0", "https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2025-09-30-13-19/ffmpeg-n8.0-16-gd8605a6b55-win64-gpl-8.0.zip", "推荐"}, {"9.x", "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip", "新驱动"}}

func DefaultCoreProfile() *CoreProfile {
	return &CoreProfile{
		Master: MasterCfg{Assembly: MasterAssemblyCfg{TargetDurationSec: 900, MinimumOverlapSec: 1}, OverlapDetection: OverlapDetectionCfg{WindowSec: 120, SampleFPS: 2, HashSize: 8, MaxHammingDistance: 10},
			Cropping:          CroppingCfg{Mode: "full", WindowDurationSec: RangeF{600, 720}, MaxHeadTrimSec: 1.5, ShuffleSegmentCount: RangeF{6, 12}, MicroSegmentCount: RangeF{1, 1}},
			Transition:        TransitionCfg{Probability: 0.4, Kind: "random", Frames: RangeF{3, 9}},
			ShotAlignment:     ShotAlignmentCfg{SceneThreshold: 0.3},
			BadFrameAvoidance: BadFrameAvoidanceCfg{BlackMinDur: 0.5, BlackPixTh: 0.10, FreezeMinDur: 1.0}},
		Dedup:       DedupCfg{GeometryTransform: GeometryTransformCfg{RangeF{10, 18}, .05, 1.2, .7, RangeF{.2, 1.2}, RangeF{.3, 2}, "lissajous", RangeF{0, .03}, "sine", .15, RangeF{0, 8}, 1.04}, TemporalProcessing: TemporalProcessingCfg{[]string{"23.8", "24.5", "25.5", "26.3", "27.5", "28.7", "29.2", "29.8"}, .6, "linear", RangeF{.002, .005}, .25, []string{"16.8", "18.5", "19.8", "21.5"}}, ColorAdjustment: ColorAdjustmentCfg{.02, 1.5, .7, .4, RangeF{3000, 8000}, RangeF{.3, .7}, RangeF{0, .025}, RangeF{0, .4}, RangeF{5, 12}}, NoiseDisturbance: NoiseDisturbanceCfg{.7, RangeF{1, 3}, RangeF{1, 4}, RangeF{.1, .16}, RangeF{.0001, .0003}}, SoftGlow: SoftGlowCfg{.5, "softlight", RangeF{.15, .3}, "tblend", RangeF{2, 8}}, AudioAdjustment: AudioAdjustmentCfg{.001, RangeF{-2, 3}, RangeF{0, 0}, RangeF{0.9, 1.1}, []int{80, 250, 800, 2500, 8000}, RangeF{-2, 2}}, AudioTimbre: AudioTimbreCfg{Enabled: false, Fallback: "dsp"}, DSPColoring: DSPColoringCfg{ReverbProbability: 0, ReverbDelayMS: RangeF{40, 90}, ReverbDecay: RangeF{0.2, 0.5}, ChorusProbability: 0, EQTiltPreset: "off"}, StemSeparation: StemSeparationCfg{Enabled: false, Model: "htdemucs", VocalGain: RangeF{0.9, 1.1}, BgmGain: RangeF{0.85, 1.0}, BgmEqTilt: "off", BgmTempoPct: 0}, VoiceConversion: VoiceConversionCfg{Enabled: false, Engine: "seed_vc", VoiceLibraryDir: "voices", VoicePick: "random", FixedVoice: "", PitchShiftSemitones: 0}, EncodingVariation: EncodingVariationCfg{[]int{27, 28}, RangeF{0, 0}}, CurvesAndVibrance: CurvesAndVibranceCfg{RangeF{.001, .1}, RangeF{.4, .6}, RangeF{.9, .999}, RangeF{-.5, .5}}, ColorBalance: ColorBalanceCfg{RangeF{.3, .8}}, ContainerDuration: ContainerDurationCfg{RangeF{10800, 25200}}, ContainerMetadata: ContainerMetadataCfg{true}, BlockGlitch: BlockGlitchCfg{.4, RangeF{2, 6}, RangeF{1, 3}, RangeF{.02, .08}, "mosaic"}, Vignette: VignetteCfg{.5, RangeF{0, .15}}},
		Overlay:     OverlayCfg{TemplateFusion: TemplateFusionCfg{Mode: "mode1", SkipSeconds: 5, Opacity: 0.5}, TopBand: BandCfg{true, false, RangeF{12, 18}, RangeF{.05, .12}, bandColors()}, BottomBand: BandCfg{true, false, RangeF{12, 18}, RangeF{.05, .12}, bandColors()}, Title: TitleCfg{true, false, RangeF{12, 16}, "", false, RangeF{}, fontColors(), RangeF{}, titleTexts()}, ScrollingText: ScrollingTextCfg{false, true, RangeF{13, 17}, "", false, RangeF{}, fontColors(), RangeF{100, 180}, scrollTexts()}},
		Encoding:    EncodingCfg{AutomaticEncoding: AutomaticEncodingCfg{true}, Encoder: EncoderCfg{"h264_nvenc", "p6", 1800}, GPUColorPipeline: GPUColorPipelineCfg{false}},
		Spec:        SpecCfg{OutputSpec: OutputSpecCfg{"4000k", "4500k", "8000k", "128k", 44100, 5}},
		Concurrency: DefaultConcurrency(),
		Subtitle:    DefaultSubtitle(),
		Highlight:   DefaultHighlightCore(),
	}
}
func bandColors() []string {
	return []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"}
}
func fontColors() []string {
	return []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"}
}
func titleTexts() []string {
	return []string{
		"[爆] 高能名场面", "[对] 经典台词", "[荐] 年度最佳",
		"[笑] 笑到肚子疼", "[泪] 眼泪止不住", "[必] 千万别错过",
		"[刷] 值得N刷", "[神] 神级反转", "[满] 满分推荐",
		"[演] 全员在线", "[赞] 太好看了", "[藏] 建议收藏",
		"高能名场面即将来袭", "神仙阵容！全员演技在线", "年度最佳实至名归",
	}
}
func scrollTexts() []string {
	return []string{
		"谁懂啊！这段看的我眼泪止不住地流",
		"高能名场面即将来袭", "神仙阵容！全员演技在线",
		"这才是真正的神剧", "每一集都在破防", "编剧你是懂观众的",
		"经典台词句句扎心", "看完彻底睡不着了", "这部剧值得N刷",
		"演技炸裂全场", "神仙选角太绝了", "全员下线预警",
		"这个反转我看懵了", "年度最佳实至名归", "细节控狂喜",
	}
}
func Default() *Config {
	p := DefaultCoreProfile()
	return &Config{Project: "传奇捕蟹王：从被岳父赶下船开始", SrcDir: `W:\localhost\video_workflow\传奇捕蟹王：从被岳父赶下船开始`, EpisodeRegex: `^第(\d+)集\.mp4$`, OutName: "捕蟹王-{task}-{seq:03d}.mp4", VersionsPerProcess: 30, Master: p.Master, Dedup: p.Dedup, Overlay: p.Overlay, Encoding: p.Encoding, Spec: p.Spec, Concurrency: p.Concurrency, Subtitle: p.Subtitle, Highlight: HighlightCfg{Local: DefaultHighlightLocal(), Media: p.Highlight.Media, HighlightAnalysisCfg: p.Highlight.HighlightAnalysisCfg}, Env: EnvCfg{`C:\Windows\Fonts\msyh.ttc`, "", FFmpegBuilds[0].URL}, subtitleOverlayMask: subtitleOverlayAll}
}

// DefaultLocal 用户版本地出厂态(全新安装无 config.json 时的起点):
// 只保留任务向导与现有配置 UI 对应字段。示例项目、输出命名模板、引擎内部 env
// 和高光旧版 local 环境不落盘；任务字段由向导补齐，服务器稀疏项按运行时下发。
// 秘方核心域(master/dedup/encoding/spec/concurrency)留空，运行时由服务器按授权码
// 下发、只在内存。前段六叶与蒙版可见字段保留代码默认，快速模式显式默认关闭。
// 与 Default 的区别:Default 是完整出厂配方(引擎无服务器时的兜底与测试基线),
// DefaultLocal 是本地投影起点(CoreEmpty),即用户在全新安装里看到与持久化的状态。
func DefaultLocal() *Config {
	c := Default()
	c.ZeroizeCore()
	c.Project, c.SrcDir, c.EpisodeRegex, c.OutName = "", "", "", ""
	c.Env = EnvCfg{}
	c.Highlight.Local = DefaultHighlightLocal()
	c.Master.Cropping.Mode = "shuffle"
	fastMode := false
	c.HighlightOverride.Quality.ScoringSelectionDisabled = &fastMode
	return c
}

// legacyConfig schema 拆分前的旧版配置形态(顶层含 colors/texts/encode/params,无 overlay)。
// 仅 MigrateLegacy 识别与映射用;encode.* 属秘方域,一律丢弃不迁移。
type legacyConfig struct {
	Project            string   `json:"project"`
	SrcDir             string   `json:"src_dir"`
	OutDir             string   `json:"out_dir"`
	EpisodeRegex       string   `json:"episode_regex"`
	EpisodeFiles       []string `json:"episode_files"`
	MasterFile         string   `json:"master_file"`
	OutName            string   `json:"out_name"`
	VersionsPerProcess int      `json:"versions_per_process"`
	Colors             struct {
		Bar     []string `json:"bar"`
		TopFont []string `json:"top_font"`
	} `json:"colors"`
	Params struct {
		BandEnable *bool `json:"band_enable"`
	} `json:"params"`
	Texts struct {
		Top    []string `json:"top"`
		Scroll []string `json:"scroll"`
	} `json:"texts"`
	Env struct {
		Font      string `json:"font"`
		Proxy     string `json:"proxy"`
		FFmpegURL string `json:"ffmpeg_url"`
	} `json:"env"`
}

// MigrateLegacy 尝试把旧 schema 配置映射为当前本地投影 JSON。
// 返回 (新 JSON, 是否识别为旧 schema, error)。保真迁移:保留用户旧的开关与素材库,
// 旧配置未显式给出的项随出厂默认(对齐管理版当前默认值);秘方域(encode.*)丢弃。
// 映射:params.band_enable→top/bottom_band.enabled;colors.bar→两色带 colors;
// colors.top_font→标题/滚动 font_colors;texts.top/scroll→标题/滚动 texts;env 保留三项。
func MigrateLegacy(raw []byte) ([]byte, bool, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, false, err
	}
	// 新本地投影恒含 overlay,旧 schema(拆分前)恒无 overlay——以 overlay 存在与否为主判据,
	// 避免把「损坏的新 schema」误判为旧配置而丢弃用户数据。
	if _, hasOverlay := probe["overlay"]; hasOverlay {
		return nil, false, nil
	}
	_, hasColors := probe["colors"]
	_, hasTexts := probe["texts"]
	_, hasEncode := probe["encode"]
	_, hasParams := probe["params"]
	if !(hasColors || hasTexts || hasEncode || hasParams) {
		return nil, false, nil // 非旧 schema:交由调用方按硬失败处理(备份+默认)
	}
	var old legacyConfig
	if err := json.Unmarshal(raw, &old); err != nil {
		return nil, true, err
	}
	c := DefaultLocal()
	if old.Project != "" {
		c.Project = old.Project
	}
	if old.SrcDir != "" {
		c.SrcDir = old.SrcDir
	}
	if old.OutDir != "" {
		c.OutDir = old.OutDir
	}
	if old.EpisodeRegex != "" {
		c.EpisodeRegex = old.EpisodeRegex
	}
	if old.EpisodeFiles != nil {
		c.EpisodeFiles = old.EpisodeFiles
	}
	if old.MasterFile != "" {
		c.MasterFile = old.MasterFile
	}
	if old.OutName != "" {
		c.OutName = old.OutName
	}
	if old.VersionsPerProcess > 0 {
		c.VersionsPerProcess = old.VersionsPerProcess
	}
	if old.Params.BandEnable != nil {
		c.Overlay.TopBand.Enabled = *old.Params.BandEnable
		c.Overlay.BottomBand.Enabled = *old.Params.BandEnable
	}
	if len(old.Colors.Bar) > 0 {
		c.Overlay.TopBand.Colors = old.Colors.Bar
		c.Overlay.BottomBand.Colors = old.Colors.Bar
	}
	if len(old.Colors.TopFont) > 0 {
		c.Overlay.Title.FontColors = old.Colors.TopFont
		c.Overlay.ScrollingText.FontColors = old.Colors.TopFont
	}
	if len(old.Texts.Top) > 0 {
		c.Overlay.Title.Texts = old.Texts.Top
	}
	if len(old.Texts.Scroll) > 0 {
		c.Overlay.ScrollingText.Texts = old.Texts.Scroll
	}
	if old.Env.Font != "" {
		c.Env.Font = old.Env.Font
	}
	if old.Env.Proxy != "" {
		c.Env.Proxy = old.Env.Proxy
	}
	if old.Env.FFmpegURL != "" {
		c.Env.FFmpegURL = old.Env.FFmpegURL
	}
	out, err := MarshalLocal(c)
	return out, true, err
}

var fullDomains = []string{"master", "dedup", "overlay", "encoding", "spec", "concurrency", "subtitle", "highlight"}

var rangeShape = map[string]any{"min": nil, "max": nil}
var highlightLocalShape = map[string]any{
	"subtitle_enabled": nil, "scene_threshold": nil,
}
var highlightMediaShape = map[string]any{
	"subtitle_enabled": nil, "scene_threshold": nil,
}
var highlightQualityShape = map[string]any{
	"min_highlight_score": nil, "min_completeness_score": nil,
	"min_highlights_per_episode": nil, "max_highlights_per_episode": nil,
	"max_candidates_per_episode": nil, "candidate_workers": nil,
	"scoring_selection_disabled": nil,
}
var highlightWindowShape = map[string]any{
	"candidate_min_sec": nil, "candidate_target_sec": nil, "candidate_max_sec": nil,
	"long_shot_step_sec": nil, "min_candidate_start_gap_sec": nil,
	"statement_pause_sec": nil, "max_context_expansion_sec": nil,
	"max_event_duration_sec": nil, "max_lead_sec": nil, "max_trail_sec": nil,
	"min_mean_word_probability": nil, "min_boundary_word_probability": nil,
	"duplicate_overlap_ratio": nil,
}
var highlightStreamShape = map[string]any{
	"stream_window_sec": nil, "stream_step_sec": nil, "stream_stable_rounds": nil,
	"stream_timestamp_tolerance_sec": nil, "stream_finalize_delay_sec": nil,
}
var highlightLocalAudioShape = map[string]any{
	"vad_noise_floor_percentile": nil, "vad_enter_offset_db": nil, "vad_exit_offset_db": nil,
	"vad_absolute_enter_dbfs": nil, "vad_absolute_exit_dbfs": nil,
	"vad_enter_frames": nil, "vad_exit_frames": nil,
	"vad_min_speech_duration_sec": nil, "vad_merge_speech_gap_sec": nil, "vad_pause_threshold_sec": nil,
	"pitch_min_hz": nil, "pitch_max_hz": nil, "pitch_min_rms": nil, "pitch_min_confidence": nil, "pitch_max_zero_crossing_rate": nil,
	"overlap_min_consecutive_frames": nil, "overlap_min_confidence": nil,
}

// 用户版本地高光覆盖层与服务端同路径嵌套:quality(每集数量 + 评分开关)与
// window(候选窗口)的稀疏子集。质量/完整度门槛不下放用户版,不在键集内:
// 旧配置残留值由 normalizeLocalHighlight 丢弃。
var highlightQualityOverrideShape = map[string]any{
	"min_highlights_per_episode": nil, "max_highlights_per_episode": nil,
	"scoring_selection_disabled": nil,
}
var highlightWindowOverrideShape = map[string]any{
	"candidate_min_sec": nil, "candidate_target_sec": nil, "candidate_max_sec": nil,
}
var highlightExportShape = map[string]any{
	"schema": optionalValue{}, "export_duration_seconds": map[string]any{"min": nil, "max": nil, "default": nil},
}

// highlightModelShape 是版本化高光执行档(config.json highlight.model)的键集。
// 旧档由一次性迁移并入;流式/本地音频指标与身份字段带 omitempty,故全部子域
// 按可选宽松形状放行,未知键与类型由随后的严格解码拒绝。
var highlightModelShape = optionalShape(map[string]any{
	"version": nil, "secret_revision": nil,
	"analysis_chain": nil, "audio_feature_schema": nil, "prompt_version": nil,
	"model_execution": nil, "score_route": nil,
	"local":       optionalShape(highlightLocalShape),
	"media":       optionalShape(highlightMediaShape),
	"quality":     optionalShape(highlightQualityShape),
	"window":      optionalShape(highlightWindowShape),
	"stream":      optionalShape(highlightStreamShape),
	"local_audio": optionalShape(highlightLocalAudioShape),
	"export":      optionalShape(highlightExportShape),
})
var coreShape = map[string]any{
	"master": map[string]any{
		"assembly":          map[string]any{"target_duration_sec": nil, "minimum_overlap_sec": nil},
		"overlap_detection": map[string]any{"window_sec": nil, "sample_fps": nil, "hash_size": nil, "max_hamming_distance": nil},
		"bookends":          map[string]any{"intro_enabled": nil, "intro_path": nil, "outro_enabled": nil, "outro_path": nil}, "cropping": map[string]any{"mode": nil, "window_duration_sec": rangeShape, "max_head_trim_sec": nil, "shuffle_segment_count": rangeShape, "micro_segment_count": rangeShape},
		"transition":     map[string]any{"probability": nil, "kind": nil, "frames": rangeShape},
		"shot_alignment": map[string]any{"shuffle_align_shot": nil, "scene_threshold": nil},
		"bad_frame_avoidance": map[string]any{"avoid_bad_frames": nil, "black_min_dur": nil,
			"black_pix_th": nil, "freeze_min_dur": nil, "seg_black_budget": nil},
	},
	"dedup": map[string]any{
		"geometry_transform":  map[string]any{"pixel_shift_px": rangeShape, "scale_jitter_ratio": nil, "rotation_max_degrees": nil, "rotation_probability": nil, "drift_amplitude_px": rangeShape, "drift_speed_px_per_sec": rangeShape, "drift_path": nil, "zoom_keyframe_ratio": rangeShape, "zoom_ease": nil, "mirror_probability": nil, "crop_offset_jitter_px": rangeShape, "rotation_overscan_ratio": nil},
		"temporal_processing": map[string]any{"frame_rate_candidates_fps": nil, "interpolation_probability": nil, "interpolation_mode": nil, "black_frame_ratio": rangeShape, "drop_probability": nil, "drop_candidates_fps": nil},
		"color_adjustment":    map[string]any{"eq_jitter_ratio": nil, "hue_max_degrees": nil, "hue_probability": nil, "temperature_probability": nil, "temperature_kelvin": rangeShape, "temperature_mix_ratio": rangeShape, "exposure_drift": rangeShape, "hue_drift_degrees": rangeShape, "drift_period_sec": rangeShape},
		"noise_disturbance":   map[string]any{"probability": nil, "strength": rangeShape, "temporal_bucket_frames": rangeShape, "low_frequency_share": rangeShape, "hot_pixel_density": rangeShape},
		"soft_glow":           map[string]any{"probability": nil, "blend_mode": nil, "opacity": rangeShape, "implementation": nil, "sigma": rangeShape},
		"audio_adjustment":    map[string]any{"tempo_jitter_ratio": nil, "gain_db": rangeShape, "pitch_semitone": rangeShape, "stereo_width": rangeShape, "eq_bands": nil, "eq_gain": rangeShape},
		"audio_timbre":        map[string]any{"enabled": nil, "fallback": nil},
		"dsp_coloring":        map[string]any{"reverb_probability": nil, "reverb_delay_ms": rangeShape, "reverb_decay": rangeShape, "chorus_probability": nil, "eq_tilt_preset": nil},
		"stem_separation":     map[string]any{"enabled": nil, "model": nil, "vocal_gain": rangeShape, "bgm_gain": rangeShape, "bgm_eq_tilt": nil, "bgm_tempo_pct": nil},
		"voice_conversion":    map[string]any{"enabled": nil, "engine": nil, "voice_library_dir": nil, "voice_pick": nil, "fixed_voice": nil, "pitch_shift_semitones": nil},
		"encoding_variation":  map[string]any{"crf_candidates": nil, "gop_jitter": rangeShape},
		"curves_and_vibrance": map[string]any{"shadows_y": rangeShape, "midtones_y": rangeShape, "highlights_y": rangeShape, "vibrance": rangeShape},
		"color_balance":       map[string]any{"strength": rangeShape},
		"container_duration":  map[string]any{"declared_duration_sec": rangeShape},
		"display_matrix":      map[string]any{"zero_key_values": nil},
		"container_metadata":  map[string]any{"metadata_jitter": nil},
		"block_glitch":        map[string]any{"probability": nil, "count": rangeShape, "frames": rangeShape, "size_ratio": rangeShape, "mode": nil},
		"vignette":            map[string]any{"probability": nil, "strength": rangeShape},
	},
	"overlay": map[string]any{
		"template_fusion": map[string]any{"enabled": nil, "mode": nil, "skip_seconds": nil, "opacity": nil},
		"top_band":        map[string]any{"enabled": nil, "automatic_height": nil, "height_px": rangeShape, "opacity": rangeShape, "colors": nil},
		"bottom_band":     map[string]any{"enabled": nil, "automatic_height": nil, "height_px": rangeShape, "opacity": rangeShape, "colors": nil},
		"title":           map[string]any{"top_enabled": nil, "bottom_enabled": nil, "font_size_px": rangeShape, "font_file": nil, "font_bold": nil, "font_stroke_px": rangeShape, "font_colors": nil, "scroll_speed_px_per_sec": rangeShape, "texts": nil},
		"scrolling_text":  map[string]any{"top_enabled": nil, "bottom_enabled": nil, "font_size_px": rangeShape, "font_file": nil, "font_bold": nil, "font_stroke_px": rangeShape, "font_colors": nil, "speed_px_per_sec": rangeShape, "texts": nil},
	},
	"encoding":    map[string]any{"automatic_encoding": map[string]any{"enabled": nil}, "encoder": map[string]any{"codec": nil, "preset": nil, "timeout_sec": nil}, "gpu_color_pipeline": map[string]any{"enabled": nil}},
	"spec":        map[string]any{"output_spec": map[string]any{"video_target_bitrate": nil, "video_max_bitrate": nil, "video_buffer_size": nil, "audio_bitrate": nil, "audio_sample_rate_hz": nil, "minimum_file_size_mb": nil}},
	"concurrency": map[string]any{"automatic_concurrency": map[string]any{"enabled": nil}, "task_scheduling": map[string]any{"worker_count": nil, "versions_per_task": nil}, "ffmpeg_threads": map[string]any{"decoder_threads": nil, "filter_threads": nil, "complex_filter_threads": nil, "encoder_threads": nil}},
	"subtitle":    subtitleCoreShape,
	"highlight": map[string]any{
		"analysis_chain": optionalValue{}, "audio_feature_schema": optionalValue{},
		"local": optionalShape(highlightLocalShape), "media": highlightMediaShape,
		"quality": optionalShape(highlightQualityShape),
		"window":  optionalShape(highlightWindowShape), "stream": optionalShape(highlightStreamShape),
		"local_audio": optionalShape(highlightLocalAudioShape), "export": optionalShape(highlightExportShape),
	},
}

// optionalShape 标记一个「可选 + 宽松」子域:键可缺省(零值=未覆盖),出现的键
// 必须落在形状内(拒绝未知键),但不要求键集完整。用于用户版本地高光覆盖层。
type optionalShape map[string]any

// optionalValue 标记可选标量，例如服务器高光协议身份字段；存在时仍由严格
// JSON decoder 校验类型，缺失时不触发“字段不完整”。
type optionalValue struct{}

func validateShape(raw json.RawMessage, shape map[string]any, path string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return fmt.Errorf("%s 须为对象", path)
	}
	required := 0
	for _, child := range shape {
		switch child.(type) {
		case optionalShape, optionalValue:
			continue
		default:
			required++
		}
	}
	if len(object) < required || len(object) > len(shape) {
		return fmt.Errorf("%s 字段不完整或包含旧字段", path)
	}
	for key, child := range shape {
		value, ok := object[key]
		if !ok {
			switch child.(type) {
			case optionalShape, optionalValue:
				continue
			}
			return fmt.Errorf("缺少配置字段 %s.%s", path, key)
		}
		switch childShape := child.(type) {
		case map[string]any:
			if err := validateShape(value, childShape, path+"."+key); err != nil {
				return err
			}
		case optionalShape:
			if err := validateLooseShape(value, map[string]any(childShape), path+"."+key); err != nil {
				return err
			}
		}
	}
	for key := range object {
		if _, ok := shape[key]; !ok {
			return fmt.Errorf("不支持配置字段 %s.%s", path, key)
		}
	}
	return nil
}

// validateLooseShape 校验可选子域:键可缺省,出现的键须在形状内且类型合法。
func validateLooseShape(raw json.RawMessage, shape map[string]any, path string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return fmt.Errorf("%s 须为对象", path)
	}
	for key, value := range object {
		child, ok := shape[key]
		if !ok {
			return fmt.Errorf("不支持配置字段 %s.%s", path, key)
		}
		switch childShape := child.(type) {
		case map[string]any:
			if err := validateShape(value, childShape, path+"."+key); err != nil {
				return err
			}
		case optionalShape:
			if err := validateLooseShape(value, map[string]any(childShape), path+"."+key); err != nil {
				return err
			}
		}
	}
	return nil
}

// pruneToShape 递归丢弃形状外的键,保留已知键的原始字节。用于历史投影裁剪与
// 服务器参数包前向兼容:解码结果中的已知字段与裁剪前逐字段等价。
func pruneToShape(raw json.RawMessage, shape map[string]any) json.RawMessage {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return raw
	}
	kept := map[string]json.RawMessage{}
	for key, value := range object {
		child, ok := shape[key]
		if !ok {
			continue
		}
		switch childShape := child.(type) {
		case map[string]any:
			kept[key] = pruneToShape(value, childShape)
		case optionalShape:
			kept[key] = pruneToShape(value, map[string]any(childShape))
		default:
			kept[key] = value
		}
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return raw
	}
	return out
}

// normalizeOptionalFeatures upgrades complete older snapshots. Only absent
// feature groups get defaults; partial groups, nulls and unknown fields remain
// for the strict schema check to reject. Local projections pass false so their
// sparse subtitle Overlay is not expanded with server-owned fields.
func normalizeOptionalFeatures(data []byte, includeSubtitle ...bool) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("配置顶层须为对象")
	}
	for _, item := range []struct {
		domain, field string
		value         any
	}{
		{"master", "bookends", BookendsCfg{}},
		{"dedup", "display_matrix", DisplayMatrixCfg{}},
		{"overlay", "template_fusion", TemplateFusionCfg{Mode: "mode1", SkipSeconds: 5, Opacity: 0.5}},
	} {
		var domain map[string]json.RawMessage
		if raw, ok := object[item.domain]; !ok || json.Unmarshal(raw, &domain) != nil || domain == nil {
			continue
		}
		if raw, exists := domain[item.field]; exists {
			if item.field == "template_fusion" {
				value, err := normalizeFusionMode(raw)
				if err != nil {
					return nil, err
				}
				domain[item.field] = value
				object[item.domain], err = json.Marshal(domain)
				if err != nil {
					return nil, err
				}
			}
			continue
		}
		value, err := json.Marshal(item.value)
		if err != nil {
			return nil, err
		}
		domain[item.field] = value
		object[item.domain], err = json.Marshal(domain)
		if err != nil {
			return nil, err
		}
	}
	if raw, exists := object["highlight"]; exists {
		var highlight map[string]json.RawMessage
		if json.Unmarshal(raw, &highlight) == nil && highlight != nil {
			if _, present := highlight["media"]; !present {
				media, err := json.Marshal(DefaultHighlightMedia())
				if err != nil {
					return nil, err
				}
				highlight["media"] = media
				object["highlight"], err = json.Marshal(highlight)
				if err != nil {
					return nil, err
				}
			}
		}
	} else {
		highlight := DefaultHighlightCore()
		highlight.Local = DefaultHighlightLocal()
		value, err := json.Marshal(highlight)
		if err != nil {
			return nil, err
		}
		object["highlight"] = value
	}
	if len(includeSubtitle) == 0 || includeSubtitle[0] {
		if raw, exists := object["subtitle"]; exists {
			var subtitle map[string]json.RawMessage
			if json.Unmarshal(raw, &subtitle) == nil && subtitle != nil {
				var style map[string]json.RawMessage
				if styleRaw, ok := subtitle["style"]; ok && json.Unmarshal(styleRaw, &style) == nil && style != nil {
					if _, present := style["auto_fit_font_size"]; !present {
						var fontSize *int
						if sizeRaw, ok := style["font_size"]; ok && json.Unmarshal(sizeRaw, &fontSize) == nil && fontSize != nil {
							// 新增开关前以 font_size<=0 表示自动适配，只给缺省叶补历史语义。
							autoFit, _ := json.Marshal(*fontSize <= 0)
							style["auto_fit_font_size"] = autoFit
							styleValue, err := json.Marshal(style)
							if err != nil {
								return nil, err
							}
							subtitle["style"] = styleValue
							subtitleValue, err := json.Marshal(subtitle)
							if err != nil {
								return nil, err
							}
							object["subtitle"] = subtitleValue
						}
					}
				}
			}
		} else {
			value, err := json.Marshal(DefaultSubtitle())
			if err != nil {
				return nil, err
			}
			object["subtitle"] = value
		}
	}
	return json.Marshal(object)
}

// normalizeLocalHighlight 对本地高光域执行“默认值 + 宽松覆盖”。未知本地键
// 在严格本地投影校验前被丢弃；已知键的错误类型和取值仍由后续解码/范围校验拒绝。
func normalizeLocalHighlight(data []byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	raw, exists := object["highlight"]
	if !exists {
		return data, nil
	}
	var highlight map[string]json.RawMessage
	if err := json.Unmarshal(raw, &highlight); err != nil || highlight == nil {
		return data, nil
	}
	result := map[string]json.RawMessage{}
	if localRaw, ok := highlight["local"]; ok {
		defaults, _ := json.Marshal(DefaultHighlightLocal())
		var merged map[string]json.RawMessage
		_ = json.Unmarshal(defaults, &merged)
		var local map[string]json.RawMessage
		if err := json.Unmarshal(localRaw, &local); err == nil && local != nil {
			for key := range highlightLocalShape {
				if value, exists := local[key]; exists {
					merged[key] = value
				}
			}
		} else {
			merged = nil
		}
		if merged == nil {
			result["local"] = json.RawMessage(`null`)
		} else {
			localValue, err := json.Marshal(merged)
			if err != nil {
				return nil, err
			}
			result["local"] = localValue
		}
	}
	// 本地高光覆盖层(quality/window 稀疏子集 + 成片时长)随投影保留;未知键宽松丢弃。
	// 空覆盖不落分组键,保持零覆盖配置字节稳定(哈希/历史对账不受影响)。
	for group, shape := range map[string]map[string]any{"quality": highlightQualityOverrideShape, "window": highlightWindowOverrideShape} {
		groupRaw, ok := highlight[group]
		if !ok {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(groupRaw, &fields); err == nil && fields != nil {
			cleaned := map[string]json.RawMessage{}
			for key := range shape {
				if value, exists := fields[key]; exists {
					cleaned[key] = value
				}
			}
			if len(cleaned) > 0 {
				if value, err := json.Marshal(cleaned); err == nil {
					result[group] = value
				}
			}
		}
	}
	if exportRaw, ok := highlight["export"]; ok {
		result["export"] = exportRaw
	}
	// 版本化高光执行档按形状裁剪后透传:scoring/local_vision/whisper 路径子域已整域
	// 删除,只留在只读 legacy wire 里供旧档案对账。磁盘上的旧投影仍带这些键,原样
	// 透传会让整份 config.json 严格解码失败并每秒回退出厂默认。
	if modelRaw, ok := highlight["model"]; ok {
		result["model"] = pruneToShape(modelRaw, map[string]any(highlightModelShape))
	}
	value, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	object["highlight"] = value
	return json.Marshal(object)
}

// stripTaskSnapshotFields 将任务执行元数据与本地配置投影分离。普通旧快照
// 不含这些字段；只有显式高光任务由 MarshalTaskSnapshot 写入。
func stripTaskSnapshotFields(data []byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	delete(object, "task_mode")
	delete(object, "task_target")
	delete(object, "highlight_execution")
	return json.Marshal(object)
}

func DecodeStrict(data []byte, out any) error {
	switch out.(type) {
	case *Config, *CoreProfile:
		var err error
		data, err = normalizeOptionalFeatures(data)
		if err != nil {
			return err
		}
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if c, ok := out.(*Config); ok {
		c.subtitleOverlayMask = subtitleOverlayAll
	}
	return nil
}
func RequireFullSchema(data []byte) error {
	var err error
	data, err = normalizeOptionalFeatures(data)
	if err != nil {
		return err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if len(m) != len(fullDomains) {
		return fmt.Errorf("顶层必须且只能包含八个配置域")
	}
	for _, k := range fullDomains {
		v, ok := m[k]
		if !ok {
			return fmt.Errorf("缺少配置域 %s", k)
		}
		if err := validateShape(v, coreShape[k].(map[string]any), k); err != nil {
			return err
		}
	}
	return nil
}

// DecodeServerCore 解码服务器下发的 CoreProfile。服务器新增的顶层域和已知域内
// 新增的嵌套字段都属于前向兼容输入:客户端尚未认识就递归忽略,不参与校验。
// 已知字段仍须完整、类型正确;缺域、缺已知字段、null 和错误类型继续拒绝。
// 该宽松边界只用于服务器参数包,本地配置与管理端全量配置仍走 RequireFullSchema/
// DecodeStrict,不得借此夹带未知字段。
func DecodeServerCore(data []byte, out *CoreProfile) error {
	data, err := normalizeOptionalFeatures(data)
	if err != nil {
		return err
	}
	data = pruneToShape(data, coreShape)
	if err := RequireFullSchema(data); err != nil {
		return err
	}
	return DecodeStrict(data, out)
}

var localShape = map[string]any{
	"project":              nil,
	"src_dir":              nil,
	"out_dir":              nil,
	"episode_regex":        nil,
	"episode_files":        nil,
	"master_file":          nil,
	"out_name":             optionalValue{},
	"versions_per_process": nil,
	"master": map[string]any{
		"bookends": map[string]any{"intro_enabled": nil, "intro_path": nil, "outro_enabled": nil, "outro_path": nil},
		"cropping": map[string]any{"mode": nil, "window_duration_sec": rangeShape},
	},
	"overlay":   coreShape["overlay"],
	"subtitle":  optionalShape(subtitleLocalShape),
	"highlight": map[string]any{"local": optionalShape(highlightLocalShape), "quality": optionalShape(highlightQualityOverrideShape), "window": optionalShape(highlightWindowOverrideShape), "export": optionalShape(highlightExportShape), "model": highlightModelShape},
	"env":       optionalShape(map[string]any{"font": nil, "proxy": nil, "ffmpeg_url": nil}),
}

type localProjection struct {
	Project            string   `json:"project"`
	SrcDir             string   `json:"src_dir"`
	OutDir             string   `json:"out_dir"`
	EpisodeRegex       string   `json:"episode_regex"`
	EpisodeFiles       []string `json:"episode_files"`
	MasterFile         string   `json:"master_file"`
	OutName            string   `json:"out_name,omitempty"`
	VersionsPerProcess int      `json:"versions_per_process"`
	Master             struct {
		Bookends BookendsCfg `json:"bookends"`
		Cropping struct {
			Mode              string `json:"mode"`
			WindowDurationSec RangeF `json:"window_duration_sec"`
		} `json:"cropping"`
	} `json:"master"`
	Overlay   OverlayCfg       `json:"overlay"`
	Subtitle  *SubtitleOverlay `json:"subtitle,omitempty"`
	Highlight struct {
		Local   *HighlightLocalCfg           `json:"local,omitempty"`
		Quality *HighlightQualityOverrideCfg `json:"quality,omitempty"`
		Window  *HighlightWindowOverrideCfg  `json:"window,omitempty"`
		Export  *HighlightExportCfg          `json:"export,omitempty"`
		Model   *HighlightConfig             `json:"model,omitempty"`
	} `json:"highlight"`
	Env *EnvCfg `json:"env,omitempty"`
}

func makeLocalProjection(c *Config) localProjection {
	p := localProjection{Project: c.Project, SrcDir: c.SrcDir, OutDir: c.OutDir, EpisodeRegex: c.EpisodeRegex, EpisodeFiles: c.EpisodeFiles, MasterFile: c.MasterFile, OutName: c.OutName, VersionsPerProcess: c.VersionsPerProcess, Overlay: c.Overlay}
	p.Master.Bookends = c.Master.Bookends
	p.Master.Cropping.Mode = c.Master.Cropping.Mode
	p.Master.Cropping.WindowDurationSec = c.Master.Cropping.WindowDurationSec
	p.Subtitle = subtitleOverlayProjection(c)
	if c.Highlight.Local != (HighlightLocalCfg{}) && c.Highlight.Local != DefaultHighlightLocal() {
		local := c.Highlight.Local
		p.Highlight.Local = &local
	}
	if c.Env != (EnvCfg{}) {
		env := c.Env
		p.Env = &env
	}
	if !c.HighlightOverride.Quality.IsZero() {
		quality := c.HighlightOverride.Quality
		p.Highlight.Quality = &quality
	}
	if !c.HighlightOverride.Window.IsZero() {
		window := c.HighlightOverride.Window
		p.Highlight.Window = &window
	}
	p.Highlight.Export = c.HighlightExportOverride
	p.Highlight.Model = c.HighlightModel
	return p
}

func MarshalLocal(c *Config) ([]byte, error) { return json.Marshal(makeLocalProjection(c)) }

func DecodeLocal(data []byte) (*Config, error) {
	var err error
	data, err = stripTaskSnapshotFields(data)
	if err != nil {
		return nil, err
	}
	data, err = normalizeOptionalFeatures(data, false)
	if err != nil {
		return nil, err
	}
	data, err = normalizeLocalHighlight(data)
	if err != nil {
		return nil, err
	}
	data, err = normalizeLocalCropMode(data)
	if err != nil {
		return nil, err
	}
	if err := validateShape(data, localShape, "localProjection"); err != nil {
		return nil, err
	}
	var p localProjection
	if err := DecodeStrict(data, &p); err != nil {
		return nil, err
	}
	c := Default()
	c.Project, c.SrcDir, c.OutDir = p.Project, p.SrcDir, p.OutDir
	c.EpisodeRegex, c.EpisodeFiles = p.EpisodeRegex, p.EpisodeFiles
	c.MasterFile, c.OutName, c.VersionsPerProcess = p.MasterFile, p.OutName, p.VersionsPerProcess
	c.Master.Bookends = p.Master.Bookends
	c.Master.Cropping.Mode = p.Master.Cropping.Mode
	c.Master.Cropping.WindowDurationSec = p.Master.Cropping.WindowDurationSec
	c.Overlay = p.Overlay
	if p.Subtitle != nil {
		c.subtitleOverlayMask = 0
		c.ApplySubtitleOverlay(p.Subtitle)
	}
	c.Highlight.Local = DefaultHighlightLocal()
	if p.Highlight.Local != nil {
		c.Highlight.Local = *p.Highlight.Local
	}
	if p.Env != nil {
		c.Env = *p.Env
	} else {
		c.Env = EnvCfg{}
	}
	if p.Highlight.Quality != nil {
		c.HighlightOverride.Quality = *p.Highlight.Quality
	}
	if p.Highlight.Window != nil {
		c.HighlightOverride.Window = *p.Highlight.Window
	}
	c.HighlightExportOverride = p.Highlight.Export
	c.HighlightModel = p.Highlight.Model
	c.ZeroizeCore()
	return c, nil
}

// LoadReport 描述一次加载的磁盘副作用(供上层记非致命日志)。
type LoadReport struct {
	Migrated   bool   // 旧 schema 已成功迁移并落盘
	BackupPath string // 原文件无法恢复,已备份到此路径(空=未备份)
}

// LoadWithReport 加载配置并报告迁移/备份情形:
//   - 文件不存在 → 本地出厂态 DefaultLocal()(全新安装起点,可见域初始值对齐管理版当前默认);
//   - 当前 schema 解析成功 → 原样返回;
//   - 解析失败但识别为旧 schema → 迁移映射 + 落盘迁移后文件 + Migrated=true;
//   - 既无法解析也无法迁移 → 备份原文件到 config.json.bak-<时间戳> + 回退 DefaultLocal()
//   - 返回非致命 error(供上层记告警,不阻断启动)。
func LoadWithReport(path string) (*Config, LoadReport, error) {
	var rep LoadReport
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return DefaultLocal(), rep, nil
	}
	if err != nil {
		return DefaultLocal(), rep, err
	}
	if c, derr := DecodeLocal(data); derr == nil {
		return c, rep, nil
	} else if migrated, ok, merr := MigrateLegacy(data); ok && merr == nil {
		// 当前 schema 解析失败 → 尝试旧 schema 迁移,成功则落盘迁移后文件
		if mc, cerr := DecodeLocal(migrated); cerr == nil {
			if serr := mc.Save(path); serr == nil {
				rep.Migrated = true
				return mc, rep, nil
			}
		}
	}
	// 仍无法恢复 → 备份原文件 + 回退出厂默认(非致命)
	backup := fmt.Sprintf("%s.bak-%d", path, time.Now().Unix())
	if werr := os.WriteFile(backup, data, 0o644); werr == nil {
		rep.BackupPath = backup
	}
	return DefaultLocal(), rep, fmt.Errorf("配置 %s 不符合当前 Schema 且无法迁移", path)
}

func Load(path string) (*Config, error) {
	c, _, err := LoadWithReport(path)
	return c, err
}
func (c *Config) Save(path string) error {
	return store.SaveJSON(path, makeLocalProjection(c))
}

type FieldError struct{ Field, Msg string }

func (e FieldError) Error() string { return e.Field + ": " + e.Msg }

// Validate checks a complete runnable configuration, including selected media paths.
func (c *Config) Validate() []FieldError {
	return c.validate(true, false, false)
}

// ValidateForHighlight retains non-editing checks while ignoring the traditional
// editing domain that fixed and streaming highlight queues do not execute.
func (c *Config) ValidateForHighlight() []FieldError {
	return c.validate(true, true, false)
}

// ValidateForSave allows autosaving between enabling a feature and choosing its
// media. Numeric/schema checks remain strict; Run still calls Validate. Task-only
// fields may remain empty here because the creation wizard supplies them later.
func (c *Config) ValidateForSave() []FieldError {
	// Only local fields are persisted. A first GET may contain complete defaults;
	// server-owned defaults must not reject a local "follow server" selection.
	local := *c
	local.ZeroizeCore()
	return local.validate(false, false, true)
}

func (c *Config) validate(requireMediaPaths bool, skipTraditionalEditing bool, allowEmptyTaskFields bool) []FieldError {
	var es []FieldError
	add := func(field, msg string) { es = append(es, FieldError{field, msg}) }
	if c.Subtitle != (SubtitleCfg{}) || c.subtitleOverlayMask != 0 {
		es = append(es, validateSubtitleConfig(c.Subtitle, !c.CoreEmpty())...)
	}
	es = append(es, c.validateHighlight()...)

	if !allowEmptyTaskFields || strings.TrimSpace(c.EpisodeRegex) != "" {
		re, err := regexp.Compile(c.EpisodeRegex)
		if err != nil {
			add("episode_regex", "正则不可编译: "+err.Error())
		} else if re.NumSubexp() < 1 {
			add("episode_regex", "正则必须包含至少一个捕获组（用于提取集数）")
		}
	}
	if !allowEmptyTaskFields && strings.TrimSpace(c.SrcDir) == "" {
		add("src_dir", "素材目录不能为空")
	}
	if !allowEmptyTaskFields || strings.TrimSpace(c.OutName) != "" {
		if !strings.Contains(c.OutName, "{seq") {
			add("out_name", "输出命名模板应包含 {seq} 占位符")
		}
	}
	if c.VersionsPerProcess < 1 {
		add("versions_per_process", "生成目标数至少为 1")
	}

	if !skipTraditionalEditing {
		if requireMediaPaths && c.Master.Bookends.IntroEnabled && strings.TrimSpace(c.Master.Bookends.IntroPath) == "" {
			add("master.bookends.intro_path", "启用片头拼接时须选择本地视频")
		}
		if requireMediaPaths && c.Master.Bookends.OutroEnabled && strings.TrimSpace(c.Master.Bookends.OutroPath) == "" {
			add("master.bookends.outro_path", "启用片尾拼接时须选择本地视频")
		}
		if !validLocalCropMode(c.Master.Cropping.Mode) {
			add("master.cropping.mode", "裁剪模式只能是 full、window 或 shuffle")
		}
	}
	fusion := c.Overlay.TemplateFusion
	if math.IsNaN(fusion.SkipSeconds) || math.IsInf(fusion.SkipSeconds, 0) || fusion.SkipSeconds < 0 {
		add("overlay.template_fusion.skip_seconds", "前 N 秒不处理须为大于等于 0 的有限秒数")
	}
	if math.IsNaN(fusion.Opacity) || math.IsInf(fusion.Opacity, 0) || fusion.Opacity < 0 || fusion.Opacity > 1 || (fusion.Enabled && fusion.Opacity == 0) {
		add("overlay.template_fusion.opacity", "启用时模板透明度须大于 0 且不超过 1")
	}
	if fusion.Mode != "mode1" && fusion.Mode != "mode2" {
		add("overlay.template_fusion.mode", "模板融合模式只能是模式一或模式二")
	}
	if !reflect.ValueOf(c.Concurrency).IsZero() {
		for _, item := range []struct {
			field string
			value int
		}{
			{"concurrency.task_scheduling.worker_count", c.Concurrency.TaskScheduling.WorkerCount},
			{"concurrency.task_scheduling.versions_per_task", c.Concurrency.TaskScheduling.VersionsPerTask},
			{"concurrency.ffmpeg_threads.decoder_threads", c.Concurrency.FFmpegThreads.DecoderThreads},
			{"concurrency.ffmpeg_threads.filter_threads", c.Concurrency.FFmpegThreads.FilterThreads},
			{"concurrency.ffmpeg_threads.complex_filter_threads", c.Concurrency.FFmpegThreads.ComplexFilterThreads},
			{"concurrency.ffmpeg_threads.encoder_threads", c.Concurrency.FFmpegThreads.EncoderThreads},
		} {
			if item.value < 1 || item.value > 64 {
				add(item.field, "须为 1..64 的整数")
			}
		}
	}

	checkRange := func(field string, r RangeF) {
		if r.Min > r.Max {
			add(field, "区间 min 不得大于 max")
		}
	}
	checkProbability := func(field string, value float64) {
		if value < 0 || value > 1 {
			add(field, "概率须在 0..1 之间")
		}
	}
	if !skipTraditionalEditing {
		checkRange("master.cropping.window_duration_sec", c.Master.Cropping.WindowDurationSec)
	}
	if !c.CoreEmpty() {
		if !skipTraditionalEditing {
			if c.Master.Assembly.TargetDurationSec > 0 && c.Master.Assembly.TargetDurationSec < c.Master.Cropping.WindowDurationSec.Max {
				add("master.assembly.target_duration_sec", "拼接目标长度大于 0 时不得小于裁剪上限")
			}
			if c.Master.Cropping.Mode != "full" && c.Master.Cropping.Mode != "window" && c.Master.Cropping.Mode != "shuffle" {
				add("master.cropping.mode", "裁剪模式只能是 full、window 或 shuffle")
			}
			checkRange("master.cropping.shuffle_segment_count", c.Master.Cropping.ShuffleSegmentCount)
			checkRange("master.cropping.micro_segment_count", c.Master.Cropping.MicroSegmentCount)
			if r := c.Master.Cropping.MicroSegmentCount; r.Max > 0 && (r.Min != float64(int(r.Min)) || r.Max != float64(int(r.Max)) || r.Min < 1 || r.Max > 4) {
				add("master.cropping.micro_segment_count", "微裁段数须为整数且在 1..4 之间({1,1}=不启用微裁)")
			}
			checkProbability("master.transition.probability", c.Master.Transition.Probability)
			if k := c.Master.Transition.Kind; k != "fade" && k != "dissolve" && k != "slide" && k != "random" {
				add("master.transition.kind", "转场手法只能是 fade、dissolve、slide 或 random")
			}
			checkRange("master.transition.frames", c.Master.Transition.Frames)
			if r := c.Master.Transition.Frames; r.Max > 0 && (r.Min < 1 || r.Max > 60) {
				add("master.transition.frames", "转场帧数须在 1..60 之间({0,0}=不启用转场)")
			}
			if t := c.Master.ShotAlignment.SceneThreshold; t < 0.05 || t > 0.95 {
				add("master.shot_alignment.scene_threshold", "镜头边界检测阈值须在 0.05..0.95 之间")
			}
			if c.Master.BadFrameAvoidance.AvoidBadFrames {
				if d := c.Master.BadFrameAvoidance.BlackMinDur; d < 0.1 || d > 10 {
					add("master.bad_frame_avoidance.black_min_dur", "黑帧最短时长须在 0.1..10 秒之间")
				}
				if p := c.Master.BadFrameAvoidance.BlackPixTh; p < 0.01 || p > 0.5 {
					add("master.bad_frame_avoidance.black_pix_th", "黑帧亮度阈值须在 0.01..0.5 之间")
				}
				if d := c.Master.BadFrameAvoidance.FreezeMinDur; d < 0.2 || d > 30 {
					add("master.bad_frame_avoidance.freeze_min_dur", "静帧最短时长须在 0.2..30 秒之间")
				}
				if b := c.Master.BadFrameAvoidance.SegBlackBudget; b < 0 || b > 30 {
					add("master.bad_frame_avoidance.seg_black_budget", "单段黑帧预算须在 0..30 秒之间")
				}
			}
		}

		checkRange("dedup.geometry_transform.pixel_shift_px", c.Dedup.GeometryTransform.PixelShiftPX)
		checkProbability("dedup.geometry_transform.rotation_probability", c.Dedup.GeometryTransform.RotationProbability)
		checkRange("dedup.geometry_transform.drift_amplitude_px", c.Dedup.GeometryTransform.DriftAmplitudePX)
		checkRange("dedup.geometry_transform.drift_speed_px_per_sec", c.Dedup.GeometryTransform.DriftSpeedPXPerSec)
		if p := c.Dedup.GeometryTransform.DriftPath; p != "lissajous" && p != "random_walk" && p != "linear" {
			add("dedup.geometry_transform.drift_path", "漂移轨迹只能是 lissajous、random_walk 或 linear")
		}
		checkRange("dedup.geometry_transform.zoom_keyframe_ratio", c.Dedup.GeometryTransform.ZoomKeyframeRatio)
		if e := c.Dedup.GeometryTransform.ZoomEase; e != "sine" && e != "linear" && e != "ease_in_out" {
			add("dedup.geometry_transform.zoom_ease", "缩放缓动只能是 sine、linear 或 ease_in_out")
		}
		checkProbability("dedup.geometry_transform.mirror_probability", c.Dedup.GeometryTransform.MirrorProbability)
		checkRange("dedup.geometry_transform.crop_offset_jitter_px", c.Dedup.GeometryTransform.CropOffsetJitterPX)
		if r := c.Dedup.GeometryTransform.CropOffsetJitterPX; r.Min < 0 || r.Max > 32 {
			add("dedup.geometry_transform.crop_offset_jitter_px", "裁切抖动须在 0..32px 之间({0,0}=四边固定)")
		}
		if k := c.Dedup.GeometryTransform.RotationOverscanRatio; k < 1 || k > 1.2 {
			add("dedup.geometry_transform.rotation_overscan_ratio", "旋转过扫系数须在 1.0..1.2 之间(1.0=关闭过扫)")
		}
		checkProbability("dedup.vignette.probability", c.Dedup.Vignette.Probability)
		checkRange("dedup.vignette.strength", c.Dedup.Vignette.Strength)
		if r := c.Dedup.Vignette.Strength; r.Min < 0 || r.Max > 0.5 {
			add("dedup.vignette.strength", "暗角强度须在 0..0.5 之间({0,0}=关闭)")
		}
		if len(c.Dedup.TemporalProcessing.FrameRateCandidatesFPS) == 0 {
			add("dedup.temporal_processing.frame_rate_candidates_fps", "帧率选项不能为空")
		}
		checkProbability("dedup.temporal_processing.interpolation_probability", c.Dedup.TemporalProcessing.InterpolationProbability)
		if mode := c.Dedup.TemporalProcessing.InterpolationMode; mode != "linear" && mode != "blend" && mode != "duplicate" && mode != "black" {
			add("dedup.temporal_processing.interpolation_mode", "插值模式只能是 linear、blend、duplicate 或 black")
		}
		checkRange("dedup.temporal_processing.black_frame_ratio", c.Dedup.TemporalProcessing.BlackFrameRatio)
		if r := c.Dedup.TemporalProcessing.BlackFrameRatio; r.Min < 0 || r.Max > 0.02 {
			add("dedup.temporal_processing.black_frame_ratio", "黑屏帧占比须在 0..0.02 之间")
		}
		checkProbability("dedup.temporal_processing.drop_probability", c.Dedup.TemporalProcessing.DropProbability)
		if c.Dedup.TemporalProcessing.DropProbability > 0 && len(c.Dedup.TemporalProcessing.DropCandidatesFPS) == 0 {
			add("dedup.temporal_processing.drop_candidates_fps", "减帧概率大于 0 时减帧帧率选项不能为空")
		}
		checkProbability("dedup.color_adjustment.hue_probability", c.Dedup.ColorAdjustment.HueProbability)
		checkProbability("dedup.color_adjustment.temperature_probability", c.Dedup.ColorAdjustment.TemperatureProbability)
		checkRange("dedup.color_adjustment.temperature_kelvin", c.Dedup.ColorAdjustment.TemperatureKelvin)
		checkRange("dedup.color_adjustment.temperature_mix_ratio", c.Dedup.ColorAdjustment.TemperatureMixRatio)
		checkRange("dedup.color_adjustment.exposure_drift", c.Dedup.ColorAdjustment.ExposureDrift)
		checkRange("dedup.color_adjustment.hue_drift_degrees", c.Dedup.ColorAdjustment.HueDriftDegrees)
		checkRange("dedup.color_adjustment.drift_period_sec", c.Dedup.ColorAdjustment.DriftPeriodSec)
		if r := c.Dedup.ColorAdjustment.ExposureDrift; r.Min < 0 || r.Max > 0.1 {
			add("dedup.color_adjustment.exposure_drift", "亮度漂移幅度须在 0..0.1 之间(0=关闭)")
		}
		if r := c.Dedup.ColorAdjustment.HueDriftDegrees; r.Min < 0 || r.Max > 5 {
			add("dedup.color_adjustment.hue_drift_degrees", "色调漂移幅度须在 0..5 度之间(0=关闭)")
		}
		if r := c.Dedup.ColorAdjustment.DriftPeriodSec; r.Max > 0 && (r.Min < 1 || r.Max > 120) {
			add("dedup.color_adjustment.drift_period_sec", "漂移周期须在 1..120 秒之间")
		}
		checkProbability("dedup.noise_disturbance.probability", c.Dedup.NoiseDisturbance.Probability)
		checkRange("dedup.noise_disturbance.strength", c.Dedup.NoiseDisturbance.Strength)
		if r := c.Dedup.NoiseDisturbance.Strength; r.Min < 0 || r.Max > 8 {
			add("dedup.noise_disturbance.strength", "噪点强度须在 0..8 之间")
		}
		checkRange("dedup.noise_disturbance.temporal_bucket_frames", c.Dedup.NoiseDisturbance.TemporalBucketFrames)
		if r := c.Dedup.NoiseDisturbance.TemporalBucketFrames; r.Min < 0 || r.Max > 8 {
			add("dedup.noise_disturbance.temporal_bucket_frames", "噪点时间桶须在 0..8 帧之间")
		}
		checkRange("dedup.noise_disturbance.low_frequency_share", c.Dedup.NoiseDisturbance.LowFrequencyShare)
		if r := c.Dedup.NoiseDisturbance.LowFrequencyShare; r.Min < 0 || r.Max > 0.5 {
			add("dedup.noise_disturbance.low_frequency_share", "噪点低频占比须在 0..0.5 之间")
		}
		checkRange("dedup.noise_disturbance.hot_pixel_density", c.Dedup.NoiseDisturbance.HotPixelDensity)
		if r := c.Dedup.NoiseDisturbance.HotPixelDensity; r.Min < 0 || r.Max > 0.001 {
			add("dedup.noise_disturbance.hot_pixel_density", "噪点热像素密度须在 0..0.001 之间")
		}
		checkProbability("dedup.soft_glow.probability", c.Dedup.SoftGlow.Probability)
		if m := c.Dedup.SoftGlow.BlendMode; m != "softlight" && m != "overlay" && m != "screen" {
			add("dedup.soft_glow.blend_mode", "柔光混合模式只能是 softlight、overlay 或 screen")
		}
		checkRange("dedup.soft_glow.opacity", c.Dedup.SoftGlow.Opacity)
		if r := c.Dedup.SoftGlow.Opacity; r.Min < 0 || r.Max > 0.3 {
			add("dedup.soft_glow.opacity", "柔光不透明度须在 0..0.30 之间(上限压拖影风险)")
		}
		if i := c.Dedup.SoftGlow.Implementation; i != "tblend" && i != "gblur" {
			add("dedup.soft_glow.implementation", "柔光实现只能是 tblend 或 gblur")
		}
		checkRange("dedup.soft_glow.sigma", c.Dedup.SoftGlow.Sigma)
		checkProbability("dedup.block_glitch.probability", c.Dedup.BlockGlitch.Probability)
		checkRange("dedup.block_glitch.count", c.Dedup.BlockGlitch.Count)
		if r := c.Dedup.BlockGlitch.Count; r.Max > 0 && (r.Min < 1 || r.Max > 16) {
			add("dedup.block_glitch.count", "扰动次数须在 1..16 之间({0,0}=不启用局部扰动)")
		}
		checkRange("dedup.block_glitch.frames", c.Dedup.BlockGlitch.Frames)
		if r := c.Dedup.BlockGlitch.Frames; r.Max > 0 && (r.Min < 1 || r.Max > 3) {
			add("dedup.block_glitch.frames", "扰动持续帧数须在 1..3 之间(每次扰动不超过约0.1秒)")
		}
		checkRange("dedup.block_glitch.size_ratio", c.Dedup.BlockGlitch.SizeRatio)
		if r := c.Dedup.BlockGlitch.SizeRatio; r.Max > 0 && (r.Min < 0.005 || r.Max > 0.08) {
			add("dedup.block_glitch.size_ratio", "扰动块边长须在 0.005..0.08 之间(不超过画面8%)")
		}
		if m := c.Dedup.BlockGlitch.Mode; m != "mosaic" && m != "black" && m != "bright" && m != "shift" {
			add("dedup.block_glitch.mode", "扰动手法只能是 mosaic、black、bright 或 shift")
		}
		checkRange("dedup.audio_adjustment.gain_db", c.Dedup.AudioAdjustment.GainDB)
		checkRange("dedup.audio_adjustment.pitch_semitone", c.Dedup.AudioAdjustment.PitchSemitone)
		if c.Dedup.AudioAdjustment.PitchSemitone.Min < -2 || c.Dedup.AudioAdjustment.PitchSemitone.Max > 2 {
			add("dedup.audio_adjustment.pitch_semitone", "变调幅度须在 ±2 半音之间")
		}
		checkRange("dedup.audio_adjustment.stereo_width", c.Dedup.AudioAdjustment.StereoWidth)
		if c.Dedup.AudioAdjustment.StereoWidth.Min < 0.5 || c.Dedup.AudioAdjustment.StereoWidth.Max > 2 {
			add("dedup.audio_adjustment.stereo_width", "立体声宽度须在 0.5..2 之间")
		}
		checkRange("dedup.audio_adjustment.eq_gain", c.Dedup.AudioAdjustment.EqGain)
		if c.Dedup.AudioAdjustment.EqGain.Min < -6 || c.Dedup.AudioAdjustment.EqGain.Max > 6 {
			add("dedup.audio_adjustment.eq_gain", "均衡增益须在 ±6 dB 之间")
		}
		if len(c.Dedup.AudioAdjustment.EqBands) > 10 {
			add("dedup.audio_adjustment.eq_bands", "均衡频点不能超过 10 个")
		}
		for _, f := range c.Dedup.AudioAdjustment.EqBands {
			if f < 20 || f > 20000 {
				add("dedup.audio_adjustment.eq_bands", "均衡频点须在 20..20000 Hz 之间")
				break
			}
		}
		if f := c.Dedup.AudioTimbre.Fallback; f != "dsp" && f != "original" {
			add("dedup.audio_timbre.fallback", "回落策略只能是 dsp 或 original")
		}
		checkProbability("dedup.dsp_coloring.reverb_probability", c.Dedup.DSPColoring.ReverbProbability)
		checkRange("dedup.dsp_coloring.reverb_delay_ms", c.Dedup.DSPColoring.ReverbDelayMS)
		if r := c.Dedup.DSPColoring.ReverbDelayMS; r.Min < 10 || r.Max > 500 {
			add("dedup.dsp_coloring.reverb_delay_ms", "混响延迟须在 10..500 毫秒之间")
		}
		checkRange("dedup.dsp_coloring.reverb_decay", c.Dedup.DSPColoring.ReverbDecay)
		if r := c.Dedup.DSPColoring.ReverbDecay; r.Min < 0.05 || r.Max > 0.9 {
			add("dedup.dsp_coloring.reverb_decay", "混响衰减须在 0.05..0.9 之间")
		}
		checkProbability("dedup.dsp_coloring.chorus_probability", c.Dedup.DSPColoring.ChorusProbability)
		if p := c.Dedup.DSPColoring.EQTiltPreset; p != "off" && p != "warm" && p != "bright" && p != "radio" {
			add("dedup.dsp_coloring.eq_tilt_preset", "EQ 预设只能是 off、warm、bright 或 radio")
		}
		if m := c.Dedup.StemSeparation.Model; m != "htdemucs" && m != "htdemucs_ft" {
			add("dedup.stem_separation.model", "分离模型只能是 htdemucs 或 htdemucs_ft")
		}
		checkRange("dedup.stem_separation.vocal_gain", c.Dedup.StemSeparation.VocalGain)
		if r := c.Dedup.StemSeparation.VocalGain; r.Min < 0.5 || r.Max > 2 {
			add("dedup.stem_separation.vocal_gain", "人声增益须在 0.5..2 之间")
		}
		checkRange("dedup.stem_separation.bgm_gain", c.Dedup.StemSeparation.BgmGain)
		if r := c.Dedup.StemSeparation.BgmGain; r.Min < 0.5 || r.Max > 2 {
			add("dedup.stem_separation.bgm_gain", "伴奏增益须在 0.5..2 之间")
		}
		if t := c.Dedup.StemSeparation.BgmEqTilt; t != "off" && t != "warm" && t != "bright" {
			add("dedup.stem_separation.bgm_eq_tilt", "伴奏 EQ 倾斜只能是 off、warm 或 bright")
		}
		if p := c.Dedup.StemSeparation.BgmTempoPct; p < -10 || p > 10 {
			add("dedup.stem_separation.bgm_tempo_pct", "伴奏微变速须在 ±10% 之间")
		}
		if e := c.Dedup.VoiceConversion.Engine; e != "seed_vc" {
			add("dedup.voice_conversion.engine", "语音转换引擎只能是 seed_vc")
		}
		if p := c.Dedup.VoiceConversion.VoicePick; p != "random" && p != "round_robin" && p != "fixed" {
			add("dedup.voice_conversion.voice_pick", "音色选取策略只能是 random、round_robin 或 fixed")
		}
		if c.Dedup.VoiceConversion.VoicePick == "fixed" && c.Dedup.VoiceConversion.FixedVoice == "" {
			add("dedup.voice_conversion.fixed_voice", "fixed 策略下 fixed_voice 不能为空")
		}
		if s := c.Dedup.VoiceConversion.PitchShiftSemitones; s < -6 || s > 6 {
			add("dedup.voice_conversion.pitch_shift_semitones", "音高偏移须在 ±6 半音之间")
		}
		if len(c.Dedup.EncodingVariation.CRFCandidates) == 0 {
			add("dedup.encoding_variation.crf_candidates", "CRF 选项不能为空")
		}
		checkRange("dedup.encoding_variation.gop_jitter", c.Dedup.EncodingVariation.GopJitter)
		if r := c.Dedup.EncodingVariation.GopJitter; r.Max > 600 {
			add("dedup.encoding_variation.gop_jitter", "GOP 帧数上限须在 0..600 之间({0,0}=跟随编码器默认)")
		}
		if c.Dedup.EncodingVariation.GopJitter.Max > 0 && c.Spec.OutputSpec.MinimumFileSizeMB <= 0 {
			add("dedup.encoding_variation.gop_jitter", "开启 GOP 随机化时必须保留最小文件体积门槛(spec.output_spec.minimum_file_size_mb>0),防止体积收缩时静默产出小文件")
		}
		checkRange("dedup.curves_and_vibrance.shadows_y", c.Dedup.CurvesAndVibrance.ShadowsY)
		checkRange("dedup.curves_and_vibrance.midtones_y", c.Dedup.CurvesAndVibrance.MidtonesY)
		checkRange("dedup.curves_and_vibrance.highlights_y", c.Dedup.CurvesAndVibrance.HighlightsY)
		checkRange("dedup.curves_and_vibrance.vibrance", c.Dedup.CurvesAndVibrance.Vibrance)
		checkRange("dedup.color_balance.strength", c.Dedup.ColorBalance.Strength)
		if r := c.Dedup.ColorBalance.Strength; r.Min < 0 || r.Max > 1 {
			add("dedup.color_balance.strength", "色彩平衡强度须在 0..1 之间")
		}
		checkRange("dedup.container_duration.declared_duration_sec", c.Dedup.ContainerDuration.DeclaredDurationSec)
		if r := c.Dedup.ContainerDuration.DeclaredDurationSec; r.Min > 0 && r.Max > 47000 {
			add("dedup.container_duration.declared_duration_sec", "声明时长上限过大（约 47000 秒以上无法写入 32 位时长字段）")
		}
	}

	validateBand := func(path string, band BandCfg) {
		checkRange(path+".height_px", band.HeightPX)
		checkRange(path+".opacity", band.Opacity)
		if band.Opacity.Min < 0 || band.Opacity.Max > 1 {
			add(path+".opacity", "色带透明度须在 0..1 之间")
		}
		if band.Enabled {
			if !band.AutomaticHeight && (band.HeightPX.Min < 8 || band.HeightPX.Max > 200) {
				add(path+".height_px", "手动色带厚度须在 8..200px 之间（或改用自动厚度）")
			}
			if len(band.Colors) == 0 {
				add(path+".colors", "启用的色带颜色库不能为空")
			}
		}
	}
	validateBand("overlay.top_band", c.Overlay.TopBand)
	validateBand("overlay.bottom_band", c.Overlay.BottomBand)
	validateText := func(path, speedField string, enabled bool, fontSize, stroke, speed RangeF, fontFile string, colors, texts []string) {
		checkRange(path+".font_size_px", fontSize)
		checkRange(path+".font_stroke_px", stroke)
		checkRange(path+"."+speedField, speed)
		if stroke.Min < 0 || stroke.Max > 6 {
			add(path+".font_stroke_px", "描边宽度须在 0..6px 之间")
		}
		if strings.ContainsAny(fontFile, `/\`) {
			add(path+".font_file", "字体只能填 fonts/ 目录下的文件名，不能含路径")
		}
		if enabled {
			if len(colors) == 0 {
				add(path+".font_colors", "文字颜色库不能为空")
			}
			if len(texts) == 0 {
				add(path+".texts", "文案库不能为空")
			}
		}
	}
	validateText("overlay.title", "scroll_speed_px_per_sec", c.Overlay.Title.TopEnabled || c.Overlay.Title.BottomEnabled, c.Overlay.Title.FontSizePX, c.Overlay.Title.FontStrokePX, c.Overlay.Title.ScrollSpeedPXPerSec, c.Overlay.Title.FontFile, c.Overlay.Title.FontColors, c.Overlay.Title.Texts)
	validateText("overlay.scrolling_text", "speed_px_per_sec", c.Overlay.ScrollingText.TopEnabled || c.Overlay.ScrollingText.BottomEnabled, c.Overlay.ScrollingText.FontSizePX, c.Overlay.ScrollingText.FontStrokePX, c.Overlay.ScrollingText.SpeedPXPerSec, c.Overlay.ScrollingText.FontFile, c.Overlay.ScrollingText.FontColors, c.Overlay.ScrollingText.Texts)
	return es
}
func OutNameFromProject(project string) string {
	b := SanitizeFilePart(project)
	if b == "" {
		b = "切片"
	}
	return b + "-{task}-{seq:03d}.mp4"
}
func SanitizeFilePart(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return -1
		}
		if strings.ContainsRune(`\/:*?"<>|`, r) {
			return -1
		}
		return r
	}, s)
	return strings.Trim(s, " .")
}
func RenderOutName(t, prefix, task string, seq int) (string, error) {
	o := strings.ReplaceAll(strings.ReplaceAll(t, "{prefix}", prefix), "{task}", task)
	for {
		i := strings.Index(o, "{seq")
		if i < 0 {
			break
		}
		j := strings.Index(o[i:], "}")
		if j < 0 {
			return "", fmt.Errorf("缺少 }")
		}
		x := o[i+4 : i+j]
		r := ""
		if x == "" {
			r = strconv.Itoa(seq)
		} else if strings.HasPrefix(x, ":0") && strings.HasSuffix(x, "d") {
			w, e := strconv.Atoi(x[2 : len(x)-1])
			if e != nil {
				return "", e
			}
			r = fmt.Sprintf("%0*d", w, seq)
		} else {
			return "", fmt.Errorf("未知占位符")
		}
		o = o[:i] + r + o[i+j+1:]
	}
	if strings.Contains(o, "{") {
		return "", fmt.Errorf("未知占位符")
	}
	return o, nil
}
