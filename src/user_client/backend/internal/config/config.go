package config

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"fengshen-slicer/internal/store"
)

// Config 峰神引擎-切片生成器全部界面配置参数（对应 工作流.txt 参数部分）。
type Config struct {
	Project            string   `json:"project"`
	SrcDir             string   `json:"src_dir"`
	OutDir             string   `json:"out_dir"`
	EpisodeRegex       string   `json:"episode_regex"`
	EpisodeFiles       []string `json:"episode_files"` // 手动指定模式的显式剧集文件列表(空=正则模式)
	MasterFile         string   `json:"master_file"`   // 自定义母版(用户自备母带视频);非空时跳过扫描/拼接/重叠,直接以其为母带
	OutName            string   `json:"out_name"`
	VersionsPerProcess int      `json:"versions_per_process"` // 运行页"生成目标数"

	Concurrency ConcurrencyCfg `json:"concurrency"`
	Concat      ConcatCfg      `json:"concat"`
	Clip        ClipCfg        `json:"clip"`
	Encode      EncodeCfg      `json:"encode"`
	Params      ParamsCfg      `json:"params"`
	Colors      ColorsCfg      `json:"colors"`
	Texts       TextsCfg       `json:"texts"`
	Env         EnvCfg         `json:"env"`
}

type ConcurrencyCfg struct {
	AutoConcurrency            bool `json:"auto_concurrency"` // 自动并发:服务端按上报硬件指派;关闭则所有人共用固化值
	TaskWorkers                int  `json:"task_workers"`
	VersionWorkers             int  `json:"version_workers"`
	FFmpegDecoderThreads       int  `json:"ffmpeg_decoder_threads"`
	FFmpegFilterThreads        int  `json:"ffmpeg_filter_threads"`
	FFmpegFilterComplexThreads int  `json:"ffmpeg_filter_complex_threads"`
	FFmpegEncoderThreads       int  `json:"ffmpeg_encoder_threads"`
}

func DefaultConcurrency() ConcurrencyCfg {
	return ConcurrencyCfg{
		TaskWorkers: 1, VersionWorkers: 1,
		FFmpegDecoderThreads: 1, FFmpegFilterThreads: 1,
		FFmpegFilterComplexThreads: 1, FFmpegEncoderThreads: 1,
	}
}

// defaultLocalConcurrency 本地并发出厂默认:自动并发开启(六项取服务端下发值);
// 固化值为全 1 兜底,关闭自动并发后界面上看到的即这组保守值,用户可自行调高。
func defaultLocalConcurrency() ConcurrencyCfg {
	c := DefaultConcurrency()
	c.AutoConcurrency = true
	return c
}

// CoreProfile 授权码服务端下发的配置节。
// concat/clip/params 为秘方:不落盘、不进 config.json/任务快照,仅 verify-task 后内存合并。
// encode/colors/texts 为远端托管的普通配置(非秘方):服务端全配置下发,但按界面开启机制,
// 本地开启的节(当前 colors/texts)以本地值为准;encode 界面关闭故随下发覆盖本地。
// env 与顶层任务字段(project/src_dir 等)是机器/任务范畴:虽随全配置下发,客户端不解不并。
type CoreProfile struct {
	Concurrency ConcurrencyCfg `json:"concurrency"`
	Concat      ConcatCfg      `json:"concat"`
	Clip        ClipCfg        `json:"clip"`
	Params      ParamsCfg      `json:"params"`
	Encode      EncodeCfg      `json:"encode"`
	Colors      ColorsCfg      `json:"colors"`
	Texts       TextsCfg       `json:"texts"`
}

func normalizeConcurrency(c ConcurrencyCfg) ConcurrencyCfg {
	if c.TaskWorkers < 1 {
		c.TaskWorkers = 1
	}
	if c.VersionWorkers < 1 {
		c.VersionWorkers = 1
	}
	if c.FFmpegDecoderThreads < 1 {
		c.FFmpegDecoderThreads = 1
	}
	if c.FFmpegFilterThreads < 1 {
		c.FFmpegFilterThreads = 1
	}
	if c.FFmpegFilterComplexThreads < 1 {
		c.FFmpegFilterComplexThreads = 1
	}
	if c.FFmpegEncoderThreads < 1 {
		c.FFmpegEncoderThreads = 1
	}
	return c
}

// IsZero 三组秘方是否全零(反射;Zeroize 后断言/门禁判空用)。
func (c *CoreProfile) IsZero() bool {
	return reflect.ValueOf(*c).IsZero()
}

// ZeroizeCore 尽力清零内存中的服务端托管秘方(任务结束后调用)。
// 切片先逐元素置零再释放引用;诚实边界:GC 中间副本不可尽清,承诺限于字段主动置零。
// 本地界面开启的核心节(LocalOverrideSections)和本地色带开关不是秘方,不清零。
func (c *Config) ZeroizeCore() {
	// 并发六项数值在自动并发下来自服务端下发,一并清零;开关本身是本地配置,保留。
	c.Concurrency = ConcurrencyCfg{AutoConcurrency: c.Concurrency.AutoConcurrency}
	if !localOverride("params") {
		bandEnable := c.Params.BandEnable
		for i := range c.Params.FPSChoices {
			c.Params.FPSChoices[i] = ""
		}
		for i := range c.Params.CRFChoices {
			c.Params.CRFChoices[i] = 0
		}
		c.Params = ParamsCfg{BandEnable: bandEnable}
	}
	if !localOverride("concat") {
		c.Concat = ConcatCfg{}
	}
	if !localOverride("clip") {
		lo, hi := c.Clip.TargetMin, c.Clip.TargetMax
		c.Clip = ClipCfg{TargetMin: lo, TargetMax: hi}
	}
}

// LocalOverrideSections 本地界面开启(UI 左侧栏可见)的配置节:
// MergeCore 合并时这些节以本地配置为准,覆盖服务端下发的同名字段;远端仍保留全配置。
// 界面关闭的秘方节(concat/clip/params)= 服务端托管:本地不存(Load/StripCore 归零剥离)、
// 不编、合并时被下发值覆盖;普通节(colors/texts/encode)= 落盘保留,取值见下。
// 与前端 lib/models.dart 的 kEnabledConfigNavIds 保持一致(texts 页 = colors + texts 两节)。
// 当前 concurrency/colors/texts/encode 本地管理;要本地接管其他节,在此与前端同步加项。
// concurrency/encode 特例:界面开启(落盘、可编辑),但合并取值由本地开关决定
// (自动并发/自动编码开=服务端下发值,关=本地固化值),见 MergeCore。
var LocalOverrideSections = map[string]bool{
	"concurrency": true,
	"colors":      true,
	"texts":       true,
	"encode":      true,
}

// localOverride 该核心节是否本地界面开启(开启则合并时保留本地值、不剥离)。
func localOverride(section string) bool { return LocalOverrideSections[section] }

// MergeCore 本地配置 + 服务端下发 → 完整运行配置(内存合并)。
// 秘方节(concat/clip/params):界面关闭=服务端托管,下发值整体替换 local(正常 local 为零值);
//
//	界面开启(LocalOverrideSections)= 保留本地值覆盖远端。
//
// 普通下发节(colors/texts,非秘方):界面开启=本地值为准;
//
//	界面关闭且下发非零=下发覆盖本地(本地 config.json 的值作激活前探测/兜底用,如 ffmpeg 启动检查);
//	下发为零值(旧版三段 payload 未含该节)= 保留本地,防升级窗口期拿到空配置。
//
// 开关节(concurrency/encode):界面常开,取值来源由本地 auto_* 开关决定(开=下发,关=本地)。
//
// env 与顶层任务字段不并(机器/任务范畴)。
func MergeCore(local *Config, core *CoreProfile) *Config {
	out := *local
	// 并发节:开关本地管理,取值来源由开关决定。
	// 自动并发开启=服务端按上报硬件指派的下发值;关闭=本地界面固化的六项值。
	if local.Concurrency.AutoConcurrency {
		out.Concurrency = normalizeConcurrency(core.Concurrency)
		out.Concurrency.AutoConcurrency = true
	} else {
		out.Concurrency = normalizeConcurrency(local.Concurrency)
	}
	if !localOverride("concat") {
		out.Concat = core.Concat
	}
	if !localOverride("clip") {
		lo, hi := local.Clip.TargetMin, local.Clip.TargetMax
		out.Clip = core.Clip
		if lo > 0 && hi >= lo {
			out.Clip.TargetMin, out.Clip.TargetMax = lo, hi
		}
	}
	if !localOverride("params") {
		bandEnable := local.Params.BandEnable
		out.Params = core.Params
		out.Params.BandEnable = bandEnable
	}
	// 编码节:开关本地管理,取值来源由开关决定(与并发节同构)。
	// 自动编码开启=服务端按上报硬件下发的 codec/preset/timeout/gpu_chain 等;
	// 下发为零值(旧版 payload 未含该节)时保留本地兜底;关闭=本地界面固化值。
	if local.Encode.AutoEncode {
		if !reflect.ValueOf(core.Encode).IsZero() {
			out.Encode = core.Encode
		}
		out.Encode.AutoEncode = true
	}
	if !localOverride("colors") && !reflect.ValueOf(core.Colors).IsZero() {
		out.Colors = core.Colors
	}
	if !localOverride("texts") && !reflect.ValueOf(core.Texts).IsZero() {
		out.Texts = core.Texts
	}
	return &out
}

// CoreEmpty 三组服务端秘方是否全零(未 verify-task 的本地配置)。
func (c *Config) CoreEmpty() bool {
	params := c.Params
	params.BandEnable = false
	clip := c.Clip
	clip.TargetMin, clip.TargetMax = 0, 0
	return reflect.ValueOf(c.Concat).IsZero() &&
		reflect.ValueOf(clip).IsZero() &&
		reflect.ValueOf(params).IsZero()
}

// DefaultCoreProfile 参考配方(下发六节默认值,与出厂参数库全配置对应部分一致)。
// 用途:① 管理端首配播种的参考(PUT /admin/params 的初始 payload 另含顶层任务字段与 env,
// 全量参考见管理端「插入参考配置」);② 测试构造完整配置。
// 正常用户路径不经这里——配置来自 verify-task 下发。
func DefaultCoreProfile() *CoreProfile {
	return &CoreProfile{
		Concurrency: DefaultConcurrency(),
		Concat: ConcatCfg{
			TargetLength: 900, DetectWindow: 120, SampleFPS: 2,
			HashSize: 8, HammingMax: 10, MinOverlap: 1.0,
		},
		Clip: ClipCfg{Mode: "full", TargetMin: 600, TargetMax: 720, HeadTrimMax: 1.5, ShuffleSegments: RangeF{6, 12}},
		Params: ParamsCfg{
			BandEnable:     true,
			PixelShift:     RangeF{6, 14},
			ScaleJitter:    0.03,
			FPSChoices:     []string{"23.8", "24.5", "25.5", "26.3", "27.5", "28.7", "29.2", "29.8"},
			EqJitter:       0.02,
			HueMax:         1.5,
			HueProb:        0.7,
			ColorTempProb:  0.4,
			CtTemperature:  RangeF{3000, 8000},
			CtMix:          RangeF{0.3, 0.7},
			NoiseProb:      0.4,
			RotateMax:      0.3,
			RotateProb:     0.7,
			BarAlpha:       RangeF{0.30, 0.50},
			BarHeight:      RangeF{20, 35},
			BarWidth:       RangeF{100, 100},
			TopFontSize:    RangeF{18, 24},
			ScrollFontSize: RangeF{20, 26},
			ScrollSpeed:    RangeF{100, 180},
			AtempoJitter:   0.001,
			AudioGain:      RangeF{-2, 3},
			CRFChoices:     []int{27, 28},
			// 默认开启:伪装声明时长 3~7 小时随机(下限拖到 ≤0 即关闭)
			DeclaredDuration: RangeF{10800, 25200},
			// AA 移植:三点曲线(全随机)+ 自然饱和度 + 逐源色彩平衡
			CurvesEnable:         true,
			CurvesY0:             RangeF{0.001, 0.10},
			CurvesMid:            RangeF{0.40, 0.60},
			CurvesY1:             RangeF{0.90, 0.999},
			Vibrance:             RangeF{-0.5, 0.5},
			ColorbalanceEnable:   true,
			ColorbalanceStrength: RangeF{0.3, 0.8},
		},
		// 普通下发节默认值(与 Default() 对齐;界面开启的 colors/texts 以本地为准,此处供测试/播种)
		Encode: EncodeCfg{
			Codec: "h264_nvenc", Preset: "p6", Bitrate: "4000k", Maxrate: "4500k",
			Bufsize: "8000k", AudioBitrate: "128k", AudioSampleRate: 44100,
			Timeout: 1800, MinSizeMB: 5,
		},
		Colors: ColorsCfg{
			Bar:     []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"},
			TopFont: []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"},
		},
		Texts: TextsCfg{
			Top: []string{
				"[爆] 高能名场面", "[对] 经典台词", "[荐] 年度最佳",
				"[笑] 笑到肚子疼", "[泪] 眼泪止不住", "[必] 千万别错过",
				"[刷] 值得N刷", "[神] 神级反转", "[满] 满分推荐",
				"[演] 全员在线", "[赞] 太好看了", "[藏] 建议收藏",
				"高能名场面即将来袭", "神仙阵容！全员演技在线", "年度最佳实至名归",
			},
			Scroll: []string{
				"谁懂啊！这段看的我眼泪止不住地流",
				"高能名场面即将来袭",
				"神仙阵容！全员演技在线",
				"这才是真正的神剧",
				"每一集都在破防",
				"编剧你是懂观众的",
				"经典台词句句扎心",
				"看完彻底睡不着了",
				"这部剧值得N刷",
				"演技炸裂全场",
				"神仙选角太绝了",
				"全员下线预警",
				"这个反转我看懵了",
				"年度最佳实至名归",
				"细节控狂喜",
			},
		},
	}
}

// StripCoreJSON 剥除配置 JSON 顶层的服务端托管核心段(任务快照/迁移共用)。
// params 仅保留本地色带开关,其余字段仍视为服务端秘方。
func StripCoreJSON(b []byte) ([]byte, error) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	delete(m, "workers") // 历史遗留键,一律不采信
	if !localOverride("concurrency") {
		delete(m, "concurrency")
	}
	for _, k := range []string{"concat"} {
		if !localOverride(k) {
			delete(m, k)
		}
	}
	if !localOverride("clip") {
		lo, hi := 600, 720
		if clip, ok := m["clip"].(map[string]any); ok {
			if v, ok := clip["target_min"].(float64); ok {
				lo = int(v)
			}
			if v, ok := clip["target_max"].(float64); ok {
				hi = int(v)
			}
		}
		m["clip"] = map[string]any{"target_min": lo, "target_max": hi}
	}
	if !localOverride("params") {
		bandEnable := true
		if params, ok := m["params"].(map[string]any); ok {
			if value, ok := params["band_enable"].(bool); ok {
				bandEnable = value
			}
		}
		m["params"] = map[string]any{"band_enable": bandEnable}
	}
	return json.Marshal(m)
}

// StripCoreSections 启动迁移:剥除 config.json 残留的服务端托管核心段并落盘
// (仿 migrateOutNamePrefix;返回是否真有改动)。托管秘方只来自服务端下发,本地文件不存;
// 本地界面开启的核心节不动。
func StripCoreSections(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	out, err := StripCoreJSON(raw)
	if err != nil {
		return false, err
	}
	if string(out) == string(raw) {
		return false, nil
	}
	return true, os.WriteFile(path, out, 0o644)
}

type ConcatCfg struct {
	TargetLength float64 `json:"target_length"` // <=0 拼全剧
	DetectWindow int     `json:"detect_window"`
	SampleFPS    int     `json:"sample_fps"`
	HashSize     int     `json:"hash_size"`
	HammingMax   int     `json:"hamming_max"`
	MinOverlap   float64 `json:"min_overlap"`
}

type ClipCfg struct {
	Mode        string  `json:"mode"` // "full" | "window" | "shuffle"
	TargetMin   int     `json:"target_min"`
	TargetMax   int     `json:"target_max"`
	HeadTrimMax float64 `json:"head_trim_max"`
	// ShuffleSegments 乱序重组段数区间(仅 mode="shuffle" 生效)。
	ShuffleSegments RangeF `json:"shuffle_segments"`
}

type EncodeCfg struct {
	Codec           string `json:"codec"`
	Preset          string `json:"preset"`
	Bitrate         string `json:"bitrate"`
	Maxrate         string `json:"maxrate"`
	Bufsize         string `json:"bufsize"`
	AudioBitrate    string `json:"audio_bitrate"`
	AudioSampleRate int    `json:"audio_sample_rate"`
	Timeout         int    `json:"timeout"`
	MinSizeMB       int    `json:"min_size_mb"`
	// GPUChain 由服务端按上报的 OpenCL 可用性下发:开启后把去重的逐像素变换
	// (色温/饱和度/曲线/色彩平衡/旋转/噪点)合成一个 OpenCL kernel 在 GPU 上
	// 一次算完,CPU 只留解码与编码调度。纯性能项,不改产出规格。
	GPUChain bool `json:"gpu_chain"`
	// AutoEncode 本地开关(随本地配置落盘,服务端不下发):开启=编码段取值
	// 来自服务端按硬件下发的 EncodePlan;关闭=用本地界面固化值。
	AutoEncode bool `json:"auto_encode"`
}

type RangeF struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type ParamsCfg struct {
	BandEnable     bool     `json:"band_enable"`
	PixelShift     RangeF   `json:"pixel_shift"`
	ScaleJitter    float64  `json:"scale_jitter"`
	FPSChoices     []string `json:"fps_choices"` // 以字符串存，输出时直用
	EqJitter       float64  `json:"eq_jitter"`
	HueMax         float64  `json:"hue_max"`
	HueProb        float64  `json:"hue_prob"`
	ColorTempProb  float64  `json:"color_temp_prob"`
	CtTemperature  RangeF   `json:"ct_temperature"`
	CtMix          RangeF   `json:"ct_mix"`
	NoiseProb      float64  `json:"noise_prob"`
	RotateMax      float64  `json:"rotate_max"`
	RotateProb     float64  `json:"rotate_prob"`
	BarAlpha       RangeF   `json:"bar_alpha"`
	BarHeight      RangeF   `json:"bar_height"`
	BarWidth       RangeF   `json:"bar_width"` // 色带宽度占画面百分比
	TopFontSize    RangeF   `json:"top_font_size"`
	ScrollFontSize RangeF   `json:"scroll_font_size"`
	ScrollSpeed    RangeF   `json:"scroll_speed"`
	AtempoJitter   float64  `json:"atempo_jitter"`
	AudioGain      RangeF   `json:"audio_gain"`
	CRFChoices     []int    `json:"crf_choices"`
	// DeclaredDuration 容器声明时长改写(秒):Min<=0 关闭;
	// 开启后每个版本在 [Min,Max] 内独立随机,改写 mvhd/tkhd/mdhd(不动内容)。
	DeclaredDuration RangeF `json:"declared_duration"`
	// CurvesEnable 三点曲线调色开关(与 eq 叠加);开启后三控制点 y 值在各自区间全随机。
	CurvesEnable bool   `json:"curves_enable"`
	CurvesY0     RangeF `json:"curves_y0"`  // 暗部控制点(x=0)
	CurvesMid    RangeF `json:"curves_mid"` // 中间调控制点(x=0.5)
	CurvesY1     RangeF `json:"curves_y1"`  // 亮部控制点(x=1)
	// Vibrance 自然饱和度 intensity 区间(保护肤色,与 eq=saturation 叠加)。
	Vibrance RangeF `json:"vibrance"`
	// ColorbalanceEnable 分通道色彩平衡开关;补偿值由源色偏分析×Strength 得出(逐源自动)。
	ColorbalanceEnable   bool   `json:"colorbalance_enable"`
	ColorbalanceStrength RangeF `json:"colorbalance_strength"` // 0..1 补偿强度
}

type ColorsCfg struct {
	Bar     []string `json:"bar"`
	TopFont []string `json:"top_font"`
	// 滚动文字颜色 = 顶部6色 + 当前色带颜色 共7选1（运行时动态组合，无需配置）
}

type TextsCfg struct {
	Top    []string `json:"top"`
	Scroll []string `json:"scroll"`
}

type EnvCfg struct {
	Font      string `json:"font"`
	Proxy     string `json:"proxy"`
	FFmpegURL string `json:"ffmpeg_url"`
	TempRoot  string `json:"temp_root"`
}

// FFmpegBuilds 界面可选的 ffmpeg 构建（驱动要求注明）。
var FFmpegBuilds = []struct {
	Name, URL, Note string
}{
	{"n8.0（驱动≥580，推荐）", "https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2025-09-30-13-19/ffmpeg-n8.0-16-gd8605a6b55-win64-gpl-8.0.zip", "兼容较老驱动"},
	{"9.x（驱动≥610）", "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip", "需要较新驱动"},
}

func Default() *Config {
	return &Config{
		Project:            "传奇捕蟹王：从被岳父赶下船开始",
		SrcDir:             `W:\localhost\video_workflow\传奇捕蟹王：从被岳父赶下船开始`,
		OutDir:             "", // 空=未选素材目录;选目录后由界面自动生成 <素材目录>\切片
		EpisodeRegex:       `^第(\d+)集\.mp4$`,
		OutName:            "捕蟹王-{task}-{seq:03d}.mp4",
		VersionsPerProcess: 30,
		// Concat 与 Params 只由授权码服务端 verify-task 下发;
		// Concurrency、BandEnable 与 Clip 截取区间(target_min/target_max)是
		// 落盘的本地字段。出厂默认开启自动并发与自动编码(取值来自服务端按
		// 上报硬件指派/下发的值,关闭则用本地固化值)。
		Concurrency: defaultLocalConcurrency(),
		Clip:        ClipCfg{TargetMin: 600, TargetMax: 720},
		Params: ParamsCfg{BandEnable: true},
		Encode: EncodeCfg{
			Codec: "h264_nvenc", Preset: "p6", Bitrate: "4000k", Maxrate: "4500k",
			Bufsize: "8000k", AudioBitrate: "128k", AudioSampleRate: 44100,
			Timeout: 1800, MinSizeMB: 5, AutoEncode: true,
		},
		Colors: ColorsCfg{
			Bar:     []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"},
			TopFont: []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"},
		},
		Texts: TextsCfg{
			Top: []string{
				"[爆] 高能名场面", "[对] 经典台词", "[荐] 年度最佳",
				"[笑] 笑到肚子疼", "[泪] 眼泪止不住", "[必] 千万别错过",
				"[刷] 值得N刷", "[神] 神级反转", "[满] 满分推荐",
				"[演] 全员在线", "[赞] 太好看了", "[藏] 建议收藏",
				"高能名场面即将来袭", "神仙阵容！全员演技在线", "年度最佳实至名归",
			},
			Scroll: []string{
				"谁懂啊！这段看的我眼泪止不住地流",
				"高能名场面即将来袭", "神仙阵容！全员演技在线",
				"这才是真正的神剧", "每一集都在破防", "编剧你是懂观众的",
				"经典台词句句扎心", "看完彻底睡不着了", "这部剧值得N刷",
				"演技炸裂全场", "神仙选角太绝了", "全员下线预警",
				"这个反转我看懵了", "年度最佳实至名归", "细节控狂喜",
			},
		},
		Env: EnvCfg{
			Font:      `C:\Windows\Fonts\msyh.ttc`,
			Proxy:     "http://127.0.0.1:7897",
			FFmpegURL: FFmpegBuilds[0].URL,
			TempRoot:  "workspace",
		},
	}
}

// Load 读取配置；文件不存在/损坏时回退 Default 并报错(损坏不覆盖原文件,不崩溃)。
// 文件里残留的 concat/clip/params 段一律忽略(秘方不读本地产物;启动迁移负责剥除落盘)。
func Load(path string) (*Config, error) {
	cfg := Default()
	data, err := store.LoadJSON(path, map[string]any{})
	if err != nil {
		return cfg, fmt.Errorf("配置 %s 解析失败: %v", path, err)
	}
	if len(data) == 0 {
		return cfg, nil
	}
	// 经 map 中转做"缺字段补默认"
	merged, err := mergeJSON(cfg, data)
	if err != nil {
		return cfg, fmt.Errorf("配置 %s 字段非法: %v", path, err)
	}
	// 服务端托管核心节不读本地产物:剥除归零(等 verify-task 下发后 MergeCore);
	// 本地界面开启的核心节保留本地值(合并时覆盖远端下发)
	if localOverride("concurrency") {
		merged.Concurrency = normalizeConcurrency(merged.Concurrency)
	} else {
		merged.Concurrency = ConcurrencyCfg{}
	}
	if !localOverride("concat") {
		merged.Concat = ConcatCfg{}
	}
	if !localOverride("clip") {
		lo, hi := merged.Clip.TargetMin, merged.Clip.TargetMax
		merged.Clip = ClipCfg{TargetMin: lo, TargetMax: hi}
	}
	if !localOverride("params") {
		bandEnable := merged.Params.BandEnable
		merged.Params = ParamsCfg{BandEnable: bandEnable}
	}
	return merged, nil
}

func mergeJSON(base *Config, override map[string]any) (*Config, error) {
	b, err := store.MarshalBase(base)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := store.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	mergeMap(m, override)
	out := Default()
	if err := store.Remarshal(m, out); err != nil {
		return nil, err
	}
	return out, nil
}

func mergeMap(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok := dst[k].(map[string]any); ok {
				mergeMap(dv, sv)
				continue
			}
		}
		dst[k] = v
	}
}

func (c *Config) Save(path string) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	clean, err := StripCoreJSON(raw)
	if err != nil {
		return err
	}
	var persistent map[string]any
	if err := json.Unmarshal(clean, &persistent); err != nil {
		return err
	}
	return store.SaveJSON(path, persistent)
}

// FieldError 字段级校验错误。
type FieldError struct {
	Field, Msg string
}

func (e FieldError) Error() string { return e.Field + ": " + e.Msg }

func (c *Config) Validate() []FieldError {
	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{field, msg}) }

	re, err := regexp.Compile(c.EpisodeRegex)
	if err != nil {
		add("episode_regex", "正则不可编译: "+err.Error())
	} else if re.NumSubexp() < 1 {
		add("episode_regex", "正则必须包含至少一个捕获组（用于提取集数）")
	}
	if strings.TrimSpace(c.SrcDir) == "" {
		add("src_dir", "素材目录不能为空")
	}
	// out_dir 允许为空(选定素材目录后自动生成;生成时才硬性要求,见 compose.Version)
	if !strings.Contains(c.OutName, "{seq") {
		add("out_name", "输出命名模板应包含 {seq} 占位符")
	}
	if !reflect.ValueOf(c.Concurrency).IsZero() {
		concurrency := []struct {
			field string
			value int
		}{
			{"task_workers", c.Concurrency.TaskWorkers},
			{"version_workers", c.Concurrency.VersionWorkers},
			{"ffmpeg_decoder_threads", c.Concurrency.FFmpegDecoderThreads},
			{"ffmpeg_filter_threads", c.Concurrency.FFmpegFilterThreads},
			{"ffmpeg_filter_complex_threads", c.Concurrency.FFmpegFilterComplexThreads},
			{"ffmpeg_encoder_threads", c.Concurrency.FFmpegEncoderThreads},
		}
		for _, item := range concurrency {
			if item.value < 1 || item.value > 64 {
				add("concurrency."+item.field, "须为 1..64 的整数")
			}
		}
	}
	if c.VersionsPerProcess < 1 {
		add("versions_per_process", "生成目标数至少为 1")
	}
	// 三组秘方为零值(未 verify-task)时跳过其校验:激活下发后经 MergeCore 才会带值,
	// 运行入口(任务运行/续跑)会对合并后的完整配置再校验。
	coreEmpty := c.CoreEmpty()
	if !coreEmpty && c.Concat.TargetLength > 0 && c.Concat.TargetLength < float64(c.Clip.TargetMax) {
		add("concat.target_length", "拼接目标长度>0 时不得小于裁剪上限 target_max")
	}
	checkRange := func(name string, r RangeF) {
		if r.Min > r.Max {
			add(name, "区间 min 不得大于 max")
		}
	}
	if !coreEmpty {
		checkRange("params.pixel_shift", c.Params.PixelShift)
		checkRange("params.ct_temperature", c.Params.CtTemperature)
		checkRange("params.ct_mix", c.Params.CtMix)
		checkRange("params.bar_alpha", c.Params.BarAlpha)
		checkRange("params.bar_height", c.Params.BarHeight)
		checkRange("params.bar_width", c.Params.BarWidth)
		if c.Params.BarWidth.Min < 10 || c.Params.BarWidth.Max > 100 {
			add("params.bar_width", "色带宽度须在 10~100% 之间")
		}
		checkRange("params.top_font_size", c.Params.TopFontSize)
		checkRange("params.scroll_font_size", c.Params.ScrollFontSize)
		checkRange("params.scroll_speed", c.Params.ScrollSpeed)
		checkRange("params.audio_gain", c.Params.AudioGain)
		checkRange("params.declared_duration", c.Params.DeclaredDuration)
		checkRange("params.curves_y0", c.Params.CurvesY0)
		checkRange("params.curves_mid", c.Params.CurvesMid)
		checkRange("params.curves_y1", c.Params.CurvesY1)
		checkRange("params.vibrance", c.Params.Vibrance)
		checkRange("params.colorbalance_strength", c.Params.ColorbalanceStrength)
		if s := c.Params.ColorbalanceStrength; s.Min < 0 || s.Max > 1 {
			add("params.colorbalance_strength", "色彩平衡强度须在 0~1 之间")
		}
		checkRange("clip.shuffle_segments", c.Clip.ShuffleSegments)
		// 声明时长开启(下限>0)时,上限不能超过 32 位字段可表达范围
		// (按常见 timescale 90000 估算约 13 小时;更大的值运行时按文件校验并报错)
		if d := c.Params.DeclaredDuration; d.Min > 0 && d.Max > 47000 {
			add("params.declared_duration", "声明时长上限过大(约 47000 秒以上无法写入 32 位时长字段)")
		}
		prob := func(name string, v float64) {
			if v < 0 || v > 1 {
				add(name, "概率须在 0~1 之间")
			}
		}
		prob("params.hue_prob", c.Params.HueProb)
		prob("params.color_temp_prob", c.Params.ColorTempProb)
		prob("params.noise_prob", c.Params.NoiseProb)
		prob("params.rotate_prob", c.Params.RotateProb)
		if len(c.Params.FPSChoices) == 0 {
			add("params.fps_choices", "帧率选项不能为空")
		}
		if len(c.Params.CRFChoices) == 0 {
			add("params.crf_choices", "CRF 选项不能为空")
		}
		if c.Clip.Mode != "full" && c.Clip.Mode != "window" && c.Clip.Mode != "shuffle" {
			add("clip.mode", "裁剪模式只能是 full、window 或 shuffle")
		}
		if c.Clip.TargetMin > c.Clip.TargetMax {
			add("clip.target_min", "裁剪下限不得大于上限")
		}
	} // end if !coreEmpty(三组秘方校验)
	if len(c.Colors.Bar) == 0 {
		add("colors.bar", "色带颜色库不能为空")
	}
	if len(c.Colors.TopFont) == 0 {
		add("colors.top_font", "顶部文字颜色库不能为空")
	}
	if len(c.Texts.Top) == 0 {
		add("texts.top", "顶部文案库不能为空")
	}
	if len(c.Texts.Scroll) == 0 {
		add("texts.scroll", "滚动文案库不能为空")
	}
	return errs
}

// OutNameFromProject 从项目名派生输出命名模板:"<项目名>-{task}-{seq:03d}.mp4".
// {task}=批次号(任务 ID),渲染时由引擎按运行任务注入(见 RenderOutName);
// 项目名先按 Windows 文件名规则净化(见 SanitizeFilePart);净化后为空时兜底 "切片".
func OutNameFromProject(project string) string {
	base := SanitizeFilePart(project)
	if base == "" {
		base = "切片"
	}
	return base + "-{task}-{seq:03d}.mp4"
}

// SanitizeFilePart 剔除 Windows 文件名非法字符(\/:*?"<>| 及控制字符),
// 并修剪首尾的空格与点(Windows 不允许文件名以此结尾).
func SanitizeFilePart(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return -1
		}
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			return -1
		}
		return r
	}, s)
	return strings.Trim(s, " .")
}

// RenderOutName 渲染输出命名模板:{prefix}、{task}、{seq}、{seq:03d}(宽度补零)。
// task=批次号(任务 ID);headless 无任务概念,调用方传 "0"。
// 旧模板不含 {task} 不受影响;{prefix} 为协程调试标记,新模板已不携带,此处仅留兼容。
func RenderOutName(tmpl, prefix, task string, seq int) (string, error) {
	out := tmpl
	out = strings.ReplaceAll(out, "{prefix}", prefix)
	out = strings.ReplaceAll(out, "{task}", task)
	// 处理 {seq} 与 {seq:0Nd}
	for {
		i := strings.Index(out, "{seq")
		if i < 0 {
			break
		}
		j := strings.Index(out[i:], "}")
		if j < 0 {
			return "", fmt.Errorf("模板中 {seq 缺少 }")
		}
		expr := out[i+4 : i+j] // "{seq" 之后、} 之前（含冒号）
		repl := ""
		if expr == "" {
			repl = strconv.Itoa(seq)
		} else if strings.HasPrefix(expr, ":0") && strings.HasSuffix(expr, "d") {
			w, err := strconv.Atoi(expr[2 : len(expr)-1])
			if err != nil || w < 1 || w > 10 {
				return "", fmt.Errorf("非法 seq 宽度 %q", expr)
			}
			repl = fmt.Sprintf("%0*d", w, seq)
		} else {
			return "", fmt.Errorf("未知占位符 {%s}", "seq"+expr)
		}
		out = out[:i] + repl + out[i+j+1:]
	}
	if strings.Contains(out, "{") {
		return "", fmt.Errorf("模板含未知占位符: %s", out)
	}
	return out, nil
}
