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
	Spec        SpecCfg        `json:"spec"`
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
	Spec        SpecCfg        `json:"spec"`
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
	c.Concurrency = ConcurrencyCfg{}
	if !localOverride("params") {
		bandTop, bandBottom := c.Params.BandTopEnable, c.Params.BandBottomEnable
		tt, ts := c.Params.TopTitleEnable, c.Params.TopScrollEnable
		bs, bt := c.Params.BottomScrollEnable, c.Params.BottomTitleEnable
		for i := range c.Params.FPSChoices {
			c.Params.FPSChoices[i] = ""
		}
		for i := range c.Params.CRFChoices {
			c.Params.CRFChoices[i] = 0
		}
		c.Params = ParamsCfg{
			BandTopEnable: bandTop, BandBottomEnable: bandBottom,
			TopTitleEnable: tt, TopScrollEnable: ts,
			BottomScrollEnable: bs, BottomTitleEnable: bt,
		}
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
// 不编、合并时被下发值覆盖;界面关闭的普通节(encode)= 下发覆盖本地(本地值仅作激活前兜底)。
// 并发节同为服务端托管:本地不存不编,合并时一律取下发的六项(自动/固定由参数库决定)。
// 与前端 lib/models.dart 的 kEnabledConfigNavIds 保持一致(texts 页 = colors + texts 两节)。
// 当前仅 colors/texts 本地管理;要本地接管其他节,在此与前端同步加项。
var LocalOverrideSections = map[string]bool{
	"colors": true,
	"texts":  true,
}

// localOverride 该核心节是否本地界面开启(开启则合并时保留本地值、不剥离)。
func localOverride(section string) bool { return LocalOverrideSections[section] }

// MergeCore 本地配置 + 服务端下发 → 完整运行配置(内存合并)。
// 秘方节(concat/clip/params):界面关闭=服务端托管,下发值整体替换 local(正常 local 为零值);
//
//	界面开启(LocalOverrideSections)= 保留本地值覆盖远端。
//
// 普通下发节(encode/colors/texts,非秘方):界面开启=本地值为准;
//
//	界面关闭且下发非零=下发覆盖本地(本地 config.json 的值作激活前探测/兜底用,如 ffmpeg 启动检查);
//	下发为零值(旧版三段 payload 未含该节)= 保留本地,防升级窗口期拿到空配置。
//
// env 与顶层任务字段不并(机器/任务范畴)。
func MergeCore(local *Config, core *CoreProfile) *Config {
	out := *local
	// 并发节服务端托管:一律取下发的六项(是否按硬件指派由参数库 auto_concurrency 决定)
	out.Concurrency = normalizeConcurrency(core.Concurrency)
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
		lp := local.Params
		out.Params = core.Params
		out.Params.BandTopEnable = lp.BandTopEnable
		out.Params.BandBottomEnable = lp.BandBottomEnable
		out.Params.TopTitleEnable = lp.TopTitleEnable
		out.Params.TopScrollEnable = lp.TopScrollEnable
		out.Params.BottomScrollEnable = lp.BottomScrollEnable
		out.Params.BottomTitleEnable = lp.BottomTitleEnable
	}
	if !localOverride("encode") && !reflect.ValueOf(core.Encode).IsZero() {
		out.Encode = core.Encode
	}
	if !localOverride("spec") && !reflect.ValueOf(core.Spec).IsZero() {
		out.Spec = core.Spec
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
	params.BandTopEnable, params.BandBottomEnable = false, false
	params.TopTitleEnable, params.TopScrollEnable = false, false
	params.BottomScrollEnable, params.BottomTitleEnable = false, false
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
			BandTopEnable:       true,
			BandBottomEnable:    true,
			TopTitleEnable:      true,
			BottomScrollEnable:  true,
			PixelShift:          RangeF{6, 14},
			ScaleJitter:         0.03,
			FPSChoices:          []string{"23.8", "24.5", "25.5", "26.3", "27.5", "28.7", "29.2", "29.8"},
			EqJitter:            0.02,
			HueMax:              1.5,
			HueProb:             0.7,
			ColorTempProb:       0.4,
			CtTemperature:       RangeF{3000, 8000},
			CtMix:               RangeF{0.3, 0.7},
			NoiseProb:           0.4,
			NoiseStrength:       RangeF{1, 3},
			NoiseTemporalBucket: RangeF{1, 4},
			NoiseLowfreqShare:   RangeF{0.10, 0.16},
			NoiseHotDensity:     RangeF{0.0001, 0.0003},
			RotateMax:           0.3,
			RotateProb:          0.7,
			BarTopAlpha:         RangeF{0.30, 0.50},
			BarBottomAlpha:      RangeF{0.30, 0.50},
			BarTopHeight:        RangeF{20, 35},
			BarBottomHeight:     RangeF{20, 35},
			BarTopWidth:         RangeF{100, 100},
			BarBottomWidth:      RangeF{100, 100},
			TopFontSize:         RangeF{18, 24},
			ScrollFontSize:      RangeF{20, 26},
			TopScrollSpeed:      RangeF{0, 0},
			ScrollSpeed:         RangeF{100, 180},
			AtempoJitter:        0.001,
			AudioGain:           RangeF{-2, 3},
			CRFChoices:          []int{27, 28},
			// 默认开启:伪装声明时长 3~7 小时随机(下限拖到 ≤0 即关闭)
			DeclaredDuration: RangeF{10800, 25200},
			// AA 移植:三点曲线(全随机)+ 自然饱和度 + 逐源色彩平衡
			CurvesY0:             RangeF{0.001, 0.10},
			CurvesMid:            RangeF{0.40, 0.60},
			CurvesY1:             RangeF{0.90, 0.999},
			Vibrance:             RangeF{-0.5, 0.5},
			ColorbalanceStrength: RangeF{0.3, 0.8},
		},
		// 普通下发节默认值(与 Default() 对齐;界面开启的 colors/texts 以本地为准,此处供测试/播种)
		Encode: EncodeCfg{
			Codec: "h264_nvenc", Preset: "p6",
			Timeout: 1800,
		},
		Spec: SpecCfg{
			Bitrate: "4000k", Maxrate: "4500k",
			Bufsize: "8000k", AudioBitrate: "128k", AudioSampleRate: 44100,
			MinSizeMB: 5,
		},
		Colors: ColorsCfg{
			BarTop:     []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"},
			BarBottom:  []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"},
			TopFont:    []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"},
			ScrollFont: []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"},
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
	delete(m, "concurrency")
	delete(m, "workers") // 历史遗留键,一律不采信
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
		bandTop, bandBottom := true, true
		layer := map[string]any{}
		if params, ok := m["params"].(map[string]any); ok {
			if value, ok := params["band_enable"].(bool); ok {
				bandTop, bandBottom = value, value
			}
			if value, ok := params["band_top_enable"].(bool); ok {
				bandTop = value
			}
			if value, ok := params["band_bottom_enable"].(bool); ok {
				bandBottom = value
			}
			for _, k := range []string{"top_title_enable", "top_scroll_enable", "bottom_scroll_enable", "bottom_title_enable"} {
				if value, ok := params[k].(bool); ok {
					layer[k] = value
				}
			}
		}
		// 层开关缺省时按迁移规则派生(上标题=上色带、下滚动=下色带,其余关),六个开关恒全量写出
		if _, has := layer["top_title_enable"]; !has {
			layer["top_title_enable"] = bandTop
		}
		if _, has := layer["bottom_scroll_enable"]; !has {
			layer["bottom_scroll_enable"] = bandBottom
		}
		if _, has := layer["top_scroll_enable"]; !has {
			layer["top_scroll_enable"] = false
		}
		if _, has := layer["bottom_title_enable"]; !has {
			layer["bottom_title_enable"] = false
		}
		layer["band_top_enable"] = bandTop
		layer["band_bottom_enable"] = bandBottom
		m["params"] = layer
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
	Codec   string `json:"codec"`
	Preset  string `json:"preset"`
	Timeout int    `json:"timeout"`
	// GPUChain 由服务端按上报的 OpenCL 可用性下发:开启后把去重的逐像素变换
	// (色温/饱和度/曲线/色彩平衡/旋转/噪点)合成一个 OpenCL kernel 在 GPU 上
	// 一次算完,CPU 只留解码与编码调度。纯性能项,不改产出规格。
	GPUChain bool `json:"gpu_chain"`
}

// SpecCfg 产出规格:码率与体积要求(独立 spec 子项,与「规格」配置页一一对应)。
type SpecCfg struct {
	Bitrate         string `json:"bitrate"`
	Maxrate         string `json:"maxrate"`
	Bufsize         string `json:"bufsize"`
	AudioBitrate    string `json:"audio_bitrate"`
	AudioSampleRate int    `json:"audio_sample_rate"`
	MinSizeMB       int    `json:"min_size_mb"`
}

type RangeF struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type ParamsCfg struct {
	BandTopEnable    bool     `json:"band_top_enable"`    // 上色带开关(只控色带绘制,文字层由独立开关控制)
	BandBottomEnable bool     `json:"band_bottom_enable"` // 下色带开关(只控色带绘制)
	// 文本层开关:标题/滚动位置自由组合(顶部=标题在上滚动在下,底部=滚动在上标题在下)。
	// 旧配置缺省时由 MigrateLayerToggles 从 band_*_enable 派生(上标题/下滚动),上滚动/下标题默认关。
	TopTitleEnable     bool `json:"top_title_enable"`
	TopScrollEnable    bool `json:"top_scroll_enable"`
	BottomScrollEnable bool `json:"bottom_scroll_enable"`
	BottomTitleEnable  bool `json:"bottom_title_enable"`
	PixelShift         RangeF   `json:"pixel_shift"`
	ScaleJitter      float64  `json:"scale_jitter"`
	FPSChoices       []string `json:"fps_choices"` // 以字符串存，输出时直用
	EqJitter         float64  `json:"eq_jitter"`
	HueMax           float64  `json:"hue_max"`
	HueProb          float64  `json:"hue_prob"`
	ColorTempProb    float64  `json:"color_temp_prob"`
	CtTemperature    RangeF   `json:"ct_temperature"`
	CtMix            RangeF   `json:"ct_mix"`
	NoiseProb        float64  `json:"noise_prob"`
	// 噪点强度区间(ffmpeg noise=alls 值,掷中 noise_prob 后在区间内取整);
	// 上限硬顶 8(观感安全线),Max=0 等价全局关闭噪点
	NoiseStrength RangeF `json:"noise_strength"`
	// 噪点三成分模型参数(仅 GPU 链生效,CPU 兜底链只用强度,等价性原则见 gpuchain.go 头注);
	// 上下限均 0=用内置默认(时间桶 2 帧/低频占比 0.13/热像素密度 2e-4)
	NoiseTemporalBucket RangeF  `json:"noise_temporal_bucket"` // 时间桶帧数 K,区间内取整;K=1=帧间独立
	NoiseLowfreqShare   RangeF  `json:"noise_lowfreq_share"`   // 低频场占比(细颗粒份额=1-占比)
	NoiseHotDensity     RangeF  `json:"noise_hot_density"`     // 热像素密度(每像素每帧概率)
	RotateMax           float64 `json:"rotate_max"`
	RotateProb          float64 `json:"rotate_prob"`
	BarTopAlpha         RangeF  `json:"bar_top_alpha"`
	BarBottomAlpha      RangeF  `json:"bar_bottom_alpha"`
	BarTopHeight        RangeF  `json:"bar_top_height"`    // 手动模式厚度 px 区间
	BarBottomHeight     RangeF  `json:"bar_bottom_height"` // 手动模式厚度 px 区间
	// 自动厚度模式:厚度=当版本抽取文字字号×随机系数[1.3,1.8],钳制[8,200];
	// 开启时对应手动厚度区间不生效。
	BarTopHeightAuto    bool   `json:"bar_top_height_auto"`
	BarBottomHeightAuto bool   `json:"bar_bottom_height_auto"`
	BarTopWidth         RangeF `json:"bar_top_width"`    // 上色带宽度占画面百分比(100=全宽)
	BarBottomWidth      RangeF `json:"bar_bottom_width"` // 下色带宽度占画面百分比
	TopFontSize         RangeF `json:"top_font_size"`
	ScrollFontSize      RangeF `json:"scroll_font_size"`
	TopScrollSpeed      RangeF `json:"top_scroll_speed"` // 标题滚动速度 px/s,上限 0=静止
	ScrollSpeed         RangeF `json:"scroll_speed"`
	// 字体文件名(引擎目录 fonts/ 下,空=跟随 env.font);加粗/描边为开关与 px 区间。
	TopFontFile      string  `json:"top_font_file"`
	ScrollFontFile   string  `json:"scroll_font_file"`
	TopFontBold      bool    `json:"top_font_bold"`
	ScrollFontBold   bool    `json:"scroll_font_bold"`
	TopFontStroke    RangeF  `json:"top_font_stroke"`    // 描边宽度 px,0=关
	ScrollFontStroke RangeF  `json:"scroll_font_stroke"` // 描边宽度 px,0=关
	AtempoJitter     float64 `json:"atempo_jitter"`
	AudioGain        RangeF  `json:"audio_gain"`
	CRFChoices       []int   `json:"crf_choices"`
	// DeclaredDuration 容器声明时长改写(秒):Min<=0 关闭;
	// 开启后每个版本在 [Min,Max] 内独立随机,改写 mvhd/tkhd/mdhd(不动内容)。
	DeclaredDuration RangeF `json:"declared_duration"`
	CurvesY0         RangeF `json:"curves_y0"`  // 暗部控制点(x=0)
	CurvesMid        RangeF `json:"curves_mid"` // 中间调控制点(x=0.5)
	CurvesY1         RangeF `json:"curves_y1"`  // 亮部控制点(x=1)
	// Vibrance 自然饱和度 intensity 区间(保护肤色,与 eq=saturation 叠加)。
	Vibrance RangeF `json:"vibrance"`
	// 色彩平衡补偿值由源色偏分析×Strength 得出(逐源自动)。
	ColorbalanceStrength RangeF `json:"colorbalance_strength"` // 0..1 补偿强度
}

type ColorsCfg struct {
	BarTop     []string `json:"bar_top"`     // 上色带颜色库
	BarBottom  []string `json:"bar_bottom"`  // 下色带颜色库
	TopFont    []string `json:"top_font"`    // 标题文字颜色库
	ScrollFont []string `json:"scroll_font"` // 滚动字幕颜色库
	// 文字颜色 = 本侧文字颜色库 + 本侧当次色带颜色 共 N+1 选 1(运行时动态组合)
}

type TextsCfg struct {
	Top    []string `json:"top"`
	Scroll []string `json:"scroll"`
}

type EnvCfg struct {
	Font      string `json:"font"`
	Proxy     string `json:"proxy"`
	FFmpegURL string `json:"ffmpeg_url"`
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
		// Concat、Params 与 Concurrency 只由授权码服务端 verify-task 下发;
		// 上下色带开关与 Clip 截取区间(target_min/target_max)是落盘并覆盖远端的本地字段。
		Clip:   ClipCfg{TargetMin: 600, TargetMax: 720},
		Params: ParamsCfg{BandTopEnable: true, BandBottomEnable: true, TopTitleEnable: true, BottomScrollEnable: true},
		Encode: EncodeCfg{
			Codec: "h264_nvenc", Preset: "p6",
			Timeout: 1800,
		},
		Spec: SpecCfg{
			Bitrate: "4000k", Maxrate: "4500k",
			Bufsize: "8000k", AudioBitrate: "128k", AudioSampleRate: 44100,
			MinSizeMB: 5,
		},
		Colors: ColorsCfg{
			BarTop:     []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"},
			BarBottom:  []string{"0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"},
			TopFont:    []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"},
			ScrollFont: []string{"white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"},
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
	MigrateBandParams(data)
	MigrateLayerToggles(data)
	// 经 map 中转做"缺字段补默认"
	merged, err := mergeJSON(cfg, data)
	if err != nil {
		return cfg, fmt.Errorf("配置 %s 字段非法: %v", path, err)
	}
	// 服务端托管核心节不读本地产物:剥除归零(等 verify-task 下发后 MergeCore);
	// 本地界面开启的核心节保留本地值(合并时覆盖远端下发)
	merged.Concurrency = ConcurrencyCfg{}
	if !localOverride("concat") {
		merged.Concat = ConcatCfg{}
	}
	if !localOverride("clip") {
		lo, hi := merged.Clip.TargetMin, merged.Clip.TargetMax
		merged.Clip = ClipCfg{TargetMin: lo, TargetMax: hi}
	}
	if !localOverride("params") {
		p := merged.Params
		merged.Params = ParamsCfg{
			BandTopEnable: p.BandTopEnable, BandBottomEnable: p.BandBottomEnable,
			TopTitleEnable: p.TopTitleEnable, TopScrollEnable: p.TopScrollEnable,
			BottomScrollEnable: p.BottomScrollEnable, BottomTitleEnable: p.BottomTitleEnable,
		}
	}
	return merged, nil
}

// MigrateBandParams 旧色带字段迁移为上下独立字段:旧字段存在且对应新字段缺失时拷贝同值,
// 随后删除旧字段。幂等。params 段:band_enable/bar_alpha/bar_height/bar_width;
// colors 段:bar→bar_top/bar_bottom,scroll_font 缺失时复制 top_font(旧 7选1 池的等价默认)。
func MigrateBandParams(data map[string]any) {
	if params, ok := data["params"].(map[string]any); ok {
		migrate := func(oldKey, newTop, newBottom string) {
			v, ok := params[oldKey]
			if !ok {
				return
			}
			if _, has := params[newTop]; !has {
				params[newTop] = v
			}
			if _, has := params[newBottom]; !has {
				params[newBottom] = v
			}
			delete(params, oldKey)
		}
		migrate("band_enable", "band_top_enable", "band_bottom_enable")
		migrate("bar_alpha", "bar_top_alpha", "bar_bottom_alpha")
		migrate("bar_height", "bar_top_height", "bar_bottom_height")
		migrate("bar_width", "bar_top_width", "bar_bottom_width")
	}
	colors, ok := data["colors"].(map[string]any)
	if !ok {
		return
	}
	if v, has := colors["bar"]; has {
		if _, ok := colors["bar_top"]; !ok {
			colors["bar_top"] = v
		}
		if _, ok := colors["bar_bottom"]; !ok {
			colors["bar_bottom"] = v
		}
		delete(colors, "bar")
	}
	if _, has := colors["scroll_font"]; !has {
		if v, ok := colors["top_font"]; ok {
			colors["scroll_font"] = v
		}
	}
}

// MigrateLayerToggles 文本层开关迁移:四个新开关全缺省时由色带开关派生
// (上标题=band_top_enable、下滚动=band_bottom_enable;上滚动/下标题缺省=false,
// 由 Default 兜底),任一新开关已存在则不插手。band_*_enable 保留(收窄为只控色带)。幂等。
func MigrateLayerToggles(data map[string]any) {
	params, ok := data["params"].(map[string]any)
	if !ok {
		return
	}
	for _, k := range []string{"top_title_enable", "top_scroll_enable", "bottom_scroll_enable", "bottom_title_enable"} {
		if _, has := params[k]; has {
			return
		}
	}
	if v, ok := params["band_top_enable"].(bool); ok {
		params["top_title_enable"] = v
	}
	if v, ok := params["band_bottom_enable"].(bool); ok {
		params["bottom_scroll_enable"] = v
	}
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
		checkRange("params.bar_top_alpha", c.Params.BarTopAlpha)
		checkRange("params.bar_bottom_alpha", c.Params.BarBottomAlpha)
		checkRange("params.bar_top_height", c.Params.BarTopHeight)
		checkRange("params.bar_bottom_height", c.Params.BarBottomHeight)
		checkRange("params.bar_top_width", c.Params.BarTopWidth)
		checkRange("params.bar_bottom_width", c.Params.BarBottomWidth)
		for _, w := range []struct {
			enable bool
			field  string
			r      RangeF
		}{
			{c.Params.BandTopEnable, "params.bar_top_width", c.Params.BarTopWidth},
			{c.Params.BandBottomEnable, "params.bar_bottom_width", c.Params.BarBottomWidth},
		} {
			if w.enable && (w.r.Min < 10 || w.r.Max > 100) {
				add(w.field, "色带宽度须在 10~100% 之间")
			}
		}
		bandRanges := []struct {
			enable   bool
			auto     bool
			alphaFld string
			alpha    RangeF
			hFld     string
			height   RangeF
		}{
			{c.Params.BandTopEnable, c.Params.BarTopHeightAuto, "params.bar_top_alpha", c.Params.BarTopAlpha, "params.bar_top_height", c.Params.BarTopHeight},
			{c.Params.BandBottomEnable, c.Params.BarBottomHeightAuto, "params.bar_bottom_alpha", c.Params.BarBottomAlpha, "params.bar_bottom_height", c.Params.BarBottomHeight},
		}
		for _, b := range bandRanges {
			if !b.enable {
				continue
			}
			if b.alpha.Min < 0 || b.alpha.Max > 1 {
				add(b.alphaFld, "色带透明度须在 0~1 之间")
			}
			if !b.auto && (b.height.Min < 8 || b.height.Max > 200) {
				add(b.hFld, "手动色带厚度须在 8~200px 之间(或改用自动厚度)")
			}
		}
		checkRange("params.top_font_stroke", c.Params.TopFontStroke)
		checkRange("params.scroll_font_stroke", c.Params.ScrollFontStroke)
		if c.Params.TopFontStroke.Min < 0 || c.Params.TopFontStroke.Max > 6 {
			add("params.top_font_stroke", "描边宽度须在 0~6px 之间")
		}
		if c.Params.ScrollFontStroke.Min < 0 || c.Params.ScrollFontStroke.Max > 6 {
			add("params.scroll_font_stroke", "描边宽度须在 0~6px 之间")
		}
		if strings.ContainsAny(c.Params.TopFontFile, `/\`) {
			add("params.top_font_file", "字体只能填 fonts/ 目录下的文件名,不能含路径")
		}
		if strings.ContainsAny(c.Params.ScrollFontFile, `/\`) {
			add("params.scroll_font_file", "字体只能填 fonts/ 目录下的文件名,不能含路径")
		}
		checkRange("params.top_font_size", c.Params.TopFontSize)
		checkRange("params.scroll_font_size", c.Params.ScrollFontSize)
		checkRange("params.top_scroll_speed", c.Params.TopScrollSpeed)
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
		checkRange("params.noise_strength", c.Params.NoiseStrength)
		if c.Params.NoiseStrength.Min < 0 || c.Params.NoiseStrength.Max > 8 {
			add("params.noise_strength", "噪点强度须在 0~8 之间")
		}
		checkRange("params.noise_temporal_bucket", c.Params.NoiseTemporalBucket)
		if c.Params.NoiseTemporalBucket.Min < 0 || c.Params.NoiseTemporalBucket.Max > 8 {
			add("params.noise_temporal_bucket", "噪点时间桶须在 0~8 帧之间")
		}
		checkRange("params.noise_lowfreq_share", c.Params.NoiseLowfreqShare)
		if c.Params.NoiseLowfreqShare.Min < 0 || c.Params.NoiseLowfreqShare.Max > 0.5 {
			add("params.noise_lowfreq_share", "噪点低频占比须在 0~0.5 之间")
		}
		checkRange("params.noise_hot_density", c.Params.NoiseHotDensity)
		if c.Params.NoiseHotDensity.Min < 0 || c.Params.NoiseHotDensity.Max > 0.001 {
			add("params.noise_hot_density", "噪点热像素密度须在 0~0.001 之间")
		}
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
	if c.Params.BandTopEnable {
		if len(c.Colors.BarTop) == 0 {
			add("colors.bar_top", "上色带颜色库不能为空")
		}
		if len(c.Colors.TopFont) == 0 {
			add("colors.top_font", "标题文字颜色库不能为空")
		}
		if len(c.Texts.Top) == 0 {
			add("texts.top", "顶部文案库不能为空")
		}
	}
	if c.Params.BandBottomEnable {
		if len(c.Colors.BarBottom) == 0 {
			add("colors.bar_bottom", "下色带颜色库不能为空")
		}
		if len(c.Colors.ScrollFont) == 0 {
			add("colors.scroll_font", "滚动字幕颜色库不能为空")
		}
		if len(c.Texts.Scroll) == 0 {
			add("texts.scroll", "滚动文案库不能为空")
		}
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
