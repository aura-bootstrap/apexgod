package dedup

import (
	"crypto/md5"
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/highlight/duration"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/store"
)

// Segment 乱序重组的一段(起点+时长,秒)。
type Segment struct {
	Start float64
	Dur   float64
}

// Transition 一处段间转场(清单型元素,design §6.3)。
type Transition struct {
	AfterSeg int    // 在第几段之后(0 起,即 Segments[AfterSeg] 与 Segments[AfterSeg+1] 之间)
	Kind     string // 已解析的具体 xfade 转场名(fade/dissolve/slideleft/slideright/slideup/slidedown)
	Frames   int    // 转场持续帧数;吃掉时长 = Frames / fps,由组装期前移后段读取窗口补偿
}

// ShotBoundary 母带镜头切换点(R9/R2.B 合并扫描产出,design §6.3)。
type ShotBoundary struct {
	T     float64 // 镜头切换时间点(秒)
	Score float64 // scene_score
}

// BadInterval 母带帧缺陷区间(R2.B/R9 合并扫描产出,design §6.3)。
type BadInterval struct {
	Start float64 // 秒
	End   float64
	Kind  string  // "black" / "freeze"
	Dur   float64 // End - Start
}

// BlockGlitch 一次时变局部扰动(清单型元素,design §6.3;首个非标量扰动)。
type BlockGlitch struct {
	T      float64 // 起始时间(秒,输出相对时间轴)
	Frames int     // 持续帧数,抽参强制钳制 ≤3(约0.1s)
	X, Y   float64 // 块左上角(占画面比例 0~1)
	W, H   float64 // 块边长(占画面比例),抽参强制钳制 ≤0.08
	Amp    float64 // 强度(bright/shift 手法消费)
	Mode   string  // mosaic / black / bright / shift
}

// Params 去重参数(62 维标量 + 可选乱序段 Segments + 段间转场清单 Transitions + 局部扰动清单 BlockGlitches,与 PHash/CHash 项数一致)。
type Params struct {
	PixelShift          int
	ScaleFactor         float64
	FPS                 string
	FPSInterp           bool
	FPSInterpMode       string
	FPSDrop             bool    // 本版是否减帧(抽中后 FPS 取自减帧候选,插值强制关闭)
	BlackRatio          float64 // 黑屏帧占输出帧比例(仅插值模式 black 生效)
	BlackSeed           int     // 黑屏帧落点种子(进 drawbox enable 的 random(n+seed))
	Saturation          float64
	Contrast            float64
	Brightness          float64
	Gamma               float64
	Hue                 float64
	ColorTemp           bool
	CtTemperature       int
	CtMix               float64
	NoiseStrength       int // 噪点强度(ffmpeg noise=alls 值),0=关闭
	NoiseTemporalBucket int // 噪点时间桶帧数 K(>0 时已解析兜底),K=1=帧间独立
	NoiseLowfreqShare   float64
	NoiseHotDensity     float64
	Rotate              float64
	DriftAmp            float64       // 亚像素漂移幅度 px(0=关闭,退回纯静态几何)
	DriftSpeed          float64       // 漂移速度 px/s
	DriftPath           string        // 漂移轨迹:lissajous/random_walk/linear
	DriftPhase          float64       // 轨迹初相 rad(每版本独立随机,不进配置)
	ZoomKeyframe        float64       // 首尾缩放关键帧幅度比(0=退回恒定 ScaleFactor)
	ZoomEase            string        // 缩放缓动:sine/linear/ease_in_out
	SoftGlow            bool          // 本版是否启用分层柔光(抽概率;关闭时链路不插滤镜,逐帧恒等)
	SoftGlowMode        string        // 混合模式:softlight/overlay/screen
	SoftGlowOpacity     float64       // 不透明度(上限 0.30,压 tblend 拖影风险)
	SoftGlowImpl        string        // 实现:tblend(主推,单输入逗号链)/gblur(备选,仅 CPU 前段)
	SoftGlowSigma       float64       // 高斯模糊半径(仅 gblur 路径消费)
	GopJitter           int           // 本版 keyint;0=跟随编码器默认 GOP
	MetadataJitter      bool          // 本版是否随机化容器元数据(只改容器字节,不动帧/样本)
	MetaEncoder         string        // 随机化后的 encoder 串(伪装常见编码器/相机,不得含工具特征)
	MetaCreation        string        // 随机化后的 creation_time(ISO8601)
	Transitions         []Transition  // 清单型:每处段间转场的 kind+frames(仅 shuffle/微裁多段;compose 组装时后段读取窗口前移 frames/fps 补偿,产物总时长与无转场一致)
	BlockGlitches       []BlockGlitch // 清单型:逐次局部扰动(全模式生效;按 T 稳定排序,只改窗口内块像素,不动时长/帧率/音频)
	Mirror              bool          // 本版是否水平镜像(hflip;rotate 之后色带/文字之前,色带字幕不被镜像)
	CropOffset          [4]int        // 四边裁切量(上右下左,非对称);零值=[N,0,0,N] 基线(N=PixelShift)
	Vignette            float64       // 暗角强度(0=关闭;CPU 前段 vignette 滤镜,不进 kernel)
	RotateOverscan      float64       // 旋转过扫系数(≤1=关闭;>1 且旋转激活时 CPU 前段过扫放大、旋转后居中裁回)
	ExposureDrift       float64       // 亮度时变漂移幅度(0=关闭;正弦叠加在 eq brightness/kernel 色彩段)
	HueDrift            float64       // 色调时变漂移幅度(度,0=关闭;正弦叠加在 hue 角)
	DriftPeriod         float64       // 色彩漂移周期(秒,每版随机;<1 视为关闭)
	BarTopColor         string
	BarTopAlpha         float64
	BarTopHeight        int
	BarTopWidth         int // 上色带宽度占画面百分比(100=全宽)
	BarBottomColor      string
	BarBottomAlpha      float64
	BarBottomHeight     int
	BarBottomWidth      int // 下色带宽度占画面百分比
	TopText             string
	TopFontSize         int
	TopFontColor        string
	TopFontFile         string
	TopFontBold         bool
	TopFontStroke       float64
	TopScrollSpeed      int // 标题滚动速度 px/s,0=静止(上/下标题层共用)
	TopScrollText       string
	TopScrollColor      string
	ScrollText          string
	ScrollFontSize      int
	ScrollFontColor     string
	ScrollFontFile      string
	ScrollFontBold      bool
	ScrollFontStroke    float64
	ScrollSpeed         int
	BottomTitleText     string
	BottomTitleColor    string
	Atempo              float64
	BassGain            float64
	TrebleGain          float64
	// R12 变调与音频时间轴变换系数求解器输出(全链只允许一组 atempo,R12.1/R12.3);
	// 零值=不变调,老 payload 天然兜底
	PitchSemitone float64 // 半音数,0=关闭
	Asetrate      float64 // 取整后的 asetrate 目标率,0=不变调
	Aresample     int     // 变调归一化采样率,0=不变调
	// R11 多点均衡与立体声宽度;零值=关闭,老 payload 天然兜底。
	StereoWidth float64   // extrastereo m 系数,0 或 ≈1=恒等
	EqBands     []int     // 均衡频点 Hz,与 EqGains 等长对齐
	EqGains     []float64 // 各频点增益 dB,|g|<0.5 视为零(全零=走既有 bass/treble 路径)
	// 音色着色(audio_timbre.dsp_coloring 物化;零值=关闭,老 payload 天然兜底;全部时长中性)。
	ReverbDelay          float64 // aecho 延迟 ms,0=关闭
	ReverbDecay          float64 // aecho 衰减 0~1
	Chorus               bool    // 合唱着色
	EQTilt               string  // EQ 预设倾斜:""/off=关闭,warm/bright/radio
	CRF                  int
	CurvesY0             float64
	CurvesMid            float64
	CurvesY1             float64
	Vibrance             float64
	ColorbalanceStrength float64
	// CBR/CBG/CBB 运行时由 compose 注入的逐源色彩平衡补偿(不参与 PHash)。
	CBR, CBG, CBB  float64
	HeadCut        float64
	TargetDuration int       // 保留整数用于既有窗口模式与冻结哈希。
	FullDuration   float64   // >0 为 full 模式:从头读取至 EOF,保留小数时长,不作输入裁剪。
	Segments       []Segment // mode="shuffle" 时的乱序段;window 微裁(R11)抽中多段时填连续拆分段
}

// Duration 返回实际处理时长;full 保留探测到的小数秒,旧参数沿用整数目标时长。
func (p *Params) Duration() float64 {
	if p.FullDuration > 0 {
		return p.FullDuration
	}
	return float64(p.TargetDuration)
}

func ri(rng *rand.Rand, r config.RangeF) int { return int(r.Min) + rng.Intn(int(r.Max)-int(r.Min)+1) }
func rf(rng *rand.Rand, r config.RangeF) float64 {
	return r.Min + rng.Float64()*(r.Max-r.Min)
}

// pickBarHeight 色带厚度:auto 模式=当次抽取字号×随机系数[1.3,1.8]取整并钳制[8,200];
// 手动模式在 px 区间内抽取。
func pickBarHeight(rng *rand.Rand, auto bool, r config.RangeF, fontSize int) int {
	if !auto {
		return ri(rng, r)
	}
	h := int(float64(fontSize)*(1.3+rng.Float64()*0.5) + 0.5)
	if h < 8 {
		return 8
	}
	if h > 200 {
		return 200
	}
	return h
}

// GenParams 按配置随机生成参数。裁剪按 clip.mode 分支。
// shots 为母带镜头边界(R9),仅 shuffle+shuffle_align_shot 开启时消费;
// bads 为母带帧缺陷区间(R2.B),仅 shuffle+avoid_bad_frames 开启时消费(只避开 black 区间);logf 可 nil。
func GenParams(rng *rand.Rand, cfg *config.Config, masterDur float64, shots []ShotBoundary, bads []BadInterval, logf func(string, ...any)) *Params {
	c := cfg
	p := &Params{}
	dc := c.Dedup
	ov := c.Overlay
	p.PixelShift = ri(rng, dc.GeometryTransform.PixelShiftPX)
	p.ScaleFactor = 1.0 + (rng.Float64()*2-1)*dc.GeometryTransform.ScaleJitterRatio
	p.ScaleFactor = round(p.ScaleFactor, 6)
	p.FPS = dc.TemporalProcessing.FrameRateCandidatesFPS[rng.Intn(len(dc.TemporalProcessing.FrameRateCandidatesFPS))]
	p.Saturation = round(1.0+(rng.Float64()*2-1)*dc.ColorAdjustment.EQJitterRatio, 4)
	p.Contrast = round(1.0+(rng.Float64()*2-1)*dc.ColorAdjustment.EQJitterRatio, 4)
	p.Brightness = round((rng.Float64()*2-1)*dc.ColorAdjustment.EQJitterRatio, 4)
	p.Gamma = round(1.0+(rng.Float64()*2-1)*dc.ColorAdjustment.EQJitterRatio, 4)
	if rng.Float64() < dc.ColorAdjustment.HueProbability {
		p.Hue = round((rng.Float64()*2-1)*dc.ColorAdjustment.HueMaxDegrees, 3)
	}
	p.ColorTemp = rng.Float64() < dc.ColorAdjustment.TemperatureProbability
	if p.ColorTemp {
		p.CtTemperature = ri(rng, dc.ColorAdjustment.TemperatureKelvin)
		p.CtMix = round(rf(rng, dc.ColorAdjustment.TemperatureMixRatio), 2)
	}
	if rng.Float64() < dc.NoiseDisturbance.Probability {
		ns := dc.NoiseDisturbance.Strength
		if ns.Max <= 0 && ns.Min <= 0 {
			// 升级窗口兜底:旧 payload 无 noise_strength 键时按旧行为 alls=1;全网迁移后可删
			ns = config.RangeF{Min: 1, Max: 1}
		}
		p.NoiseStrength = ri(rng, ns)
		// 三成分模型参数:上下限均 0(旧 payload 无键)时落回内置默认
		ntb := dc.NoiseDisturbance.TemporalBucketFrames
		if ntb.Max <= 0 && ntb.Min <= 0 {
			ntb = config.RangeF{Min: 2, Max: 2}
		}
		p.NoiseTemporalBucket = ri(rng, ntb)
		if p.NoiseTemporalBucket < 1 {
			p.NoiseTemporalBucket = 1
		}
		nls := dc.NoiseDisturbance.LowFrequencyShare
		if nls.Max <= 0 && nls.Min <= 0 {
			nls = config.RangeF{Min: 0.13, Max: 0.13}
		}
		p.NoiseLowfreqShare = round(rf(rng, nls), 4)
		nhd := dc.NoiseDisturbance.HotPixelDensity
		if nhd.Max <= 0 && nhd.Min <= 0 {
			nhd = config.RangeF{Min: 2e-4, Max: 2e-4}
		}
		p.NoiseHotDensity = rf(rng, nhd)
	}
	if rng.Float64() < dc.GeometryTransform.RotationProbability {
		p.Rotate = round((rng.Float64()*2-1)*dc.GeometryTransform.RotationMaxDegrees, 3)
	}
	// 上下色带各自独立抽颜色;库为空则留空串(Validate 已把关开启侧非空,此处防御)
	pickColor := func(pool []string) string {
		if len(pool) == 0 {
			return ""
		}
		return pool[rng.Intn(len(pool))]
	}
	p.BarTopColor = pickColor(c.Overlay.TopBand.Colors)
	p.BarBottomColor = pickColor(c.Overlay.BottomBand.Colors)
	// 色带水平方向恒铺满:宽度随机化会周期性产出左右留空的版本(缺陷)。
	// 配置里的宽度区间保留读取/校验(旧配置与锁定快照兼容)但不再参与抽参。
	p.BarTopWidth = 100
	p.BarBottomWidth = 100
	p.TopFontSize = ri(rng, ov.Title.FontSizePX)
	p.TopFontFile = ov.Title.FontFile
	p.TopFontBold = ov.Title.FontBold
	p.TopFontStroke = round(rf(rng, ov.Title.FontStrokePX), 1)
	p.TopScrollSpeed = ri(rng, ov.Title.ScrollSpeedPXPerSec)
	p.ScrollFontSize = ri(rng, ov.ScrollingText.FontSizePX)
	p.ScrollFontFile = ov.ScrollingText.FontFile
	p.ScrollFontBold = ov.ScrollingText.FontBold
	p.ScrollFontStroke = round(rf(rng, ov.ScrollingText.FontStrokePX), 1)
	p.ScrollSpeed = ri(rng, ov.ScrollingText.SpeedPXPerSec)
	// 四个文本层独立开关,与色带开关解耦:层开且对应文案库非空时抽文案(空串=不渲染)。
	// 文字颜色对称规则:本层文字颜色库 + 本侧当次色带颜色 共 N+1 选 1(每层独立抽取)。
	if ov.Title.TopEnabled {
		p.TopFontColor = pickColor(append(append([]string{}, c.Overlay.Title.FontColors...), p.BarTopColor))
		if len(c.Overlay.Title.Texts) > 0 {
			p.TopText = c.Overlay.Title.Texts[rng.Intn(len(c.Overlay.Title.Texts))]
		}
	}
	if ov.ScrollingText.TopEnabled {
		p.TopScrollColor = pickColor(append(append([]string{}, c.Overlay.ScrollingText.FontColors...), p.BarTopColor))
		if len(c.Overlay.ScrollingText.Texts) > 0 {
			p.TopScrollText = c.Overlay.ScrollingText.Texts[rng.Intn(len(c.Overlay.ScrollingText.Texts))]
		}
	}
	if ov.ScrollingText.BottomEnabled {
		p.ScrollFontColor = pickColor(append(append([]string{}, c.Overlay.ScrollingText.FontColors...), p.BarBottomColor))
		if len(c.Overlay.ScrollingText.Texts) > 0 {
			p.ScrollText = c.Overlay.ScrollingText.Texts[rng.Intn(len(c.Overlay.ScrollingText.Texts))]
		}
	}
	if ov.Title.BottomEnabled {
		p.BottomTitleColor = pickColor(append(append([]string{}, c.Overlay.Title.FontColors...), p.BarBottomColor))
		if len(c.Overlay.Title.Texts) > 0 {
			p.BottomTitleText = c.Overlay.Title.Texts[rng.Intn(len(c.Overlay.Title.Texts))]
		}
	}
	// 色带只由 band 开关控制:开关关闭时厚度/透明度留零(不绘制)。
	// 自动厚度=该端启用文字层字号合计×随机系数[1.3,1.8];该端无文字层时沿用旧字号基准(纯色带)。
	if ov.TopBand.Enabled {
		p.BarTopAlpha = round(rf(rng, ov.TopBand.Opacity), 2)
		topSum := 0
		if ov.Title.TopEnabled {
			topSum += p.TopFontSize
		}
		if ov.ScrollingText.TopEnabled {
			topSum += p.ScrollFontSize
		}
		if topSum == 0 {
			topSum = p.TopFontSize
		}
		p.BarTopHeight = pickBarHeight(rng, ov.TopBand.AutomaticHeight, ov.TopBand.HeightPX, topSum)
	}
	if ov.BottomBand.Enabled {
		p.BarBottomAlpha = round(rf(rng, ov.BottomBand.Opacity), 2)
		bottomSum := 0
		if ov.ScrollingText.BottomEnabled {
			bottomSum += p.ScrollFontSize
		}
		if ov.Title.BottomEnabled {
			bottomSum += p.TopFontSize
		}
		if bottomSum == 0 {
			bottomSum = p.ScrollFontSize
		}
		p.BarBottomHeight = pickBarHeight(rng, ov.BottomBand.AutomaticHeight, ov.BottomBand.HeightPX, bottomSum)
	}
	p.Atempo = round(1.0+(rng.Float64()*2-1)*dc.AudioAdjustment.TempoJitterRatio, 6)
	p.BassGain = round(rf(rng, dc.AudioAdjustment.GainDB), 1)
	p.TrebleGain = round(rf(rng, dc.AudioAdjustment.GainDB), 1)
	p.CRF = dc.EncodingVariation.CRFCandidates[rng.Intn(len(dc.EncodingVariation.CRFCandidates))]
	p.CurvesY0 = round(rf(rng, dc.CurvesAndVibrance.ShadowsY), 3)
	p.CurvesMid = round(rf(rng, dc.CurvesAndVibrance.MidtonesY), 3)
	p.CurvesY1 = round(rf(rng, dc.CurvesAndVibrance.HighlightsY), 3)
	p.Vibrance = round(rf(rng, dc.CurvesAndVibrance.Vibrance), 3)
	p.ColorbalanceStrength = round(rf(rng, dc.ColorBalance.Strength), 2)

	switch {
	// 空模式=旧版用户客户端「跟随服务端」配置的遗留形态(新版已移除,出厂即 full),按 full 处理
	case c.Clip.Cropping.Mode == "full" || c.Clip.Cropping.Mode == "":
		// 完整保留母带,即使旧配置仍启用片头裁剪或微裁也不能删掉任何时间区间。
		// 继续消耗旧片头抽样的一个随机数,避免改变其余效果的抽参顺序。
		rng.Float64()
		p.FullDuration = masterDur
		p.TargetDuration = int(masterDur)
		if p.TargetDuration < 1 {
			p.TargetDuration = 1
		}
	case c.Clip.Cropping.Mode == "shuffle":
		p.Segments = genSegments(rng, c, masterDur, shots, bads, logf)
		p.Transitions = genTransitions(rng, c, p)
		p.HeadCut = 0
		total := 0
		for _, s := range p.Segments {
			total += int(s.Dur)
		}
		p.TargetDuration = total
		if p.TargetDuration < 1 {
			p.TargetDuration = 1
		}
	case c.Clip.Cropping.Mode == "window" && masterDur > float64(c.Clip.Cropping.WindowDurationSec.Max):
		maxS := masterDur - float64(c.Clip.Cropping.WindowDurationSec.Min)
		p.HeadCut = round(rng.Float64()*maxS, 2)
		upper := int(c.Clip.Cropping.WindowDurationSec.Max)
		if rest := int(masterDur - p.HeadCut); rest < upper {
			upper = rest
		}
		p.TargetDuration = int(c.Clip.Cropping.WindowDurationSec.Min)
		if upper > int(c.Clip.Cropping.WindowDurationSec.Min) {
			p.TargetDuration += rng.Intn(upper - int(c.Clip.Cropping.WindowDurationSec.Min) + 1)
		}
	default:
		// window 短母带的旧回退:片头随机裁 0~min(head_trim_max, dur×5%)。
		// head_cut 保留 3 位小数（Python 版为 2 位）：0.001s 粒度把内容哈希空间
		// 扩大到 ~1501×秒数组合，大批量（数百版）也不易耗尽
		trim := c.Clip.Cropping.MaxHeadTrimSec
		if m := masterDur * 0.05; m < trim {
			trim = m
		}
		if trim < 0 {
			trim = 0
		}
		p.HeadCut = round(rng.Float64()*trim, 3)
		p.TargetDuration = int(masterDur - p.HeadCut)
		if p.TargetDuration < 1 {
			p.TargetDuration = 1
		}
	}
	p.FPSInterp = rng.Float64() < dc.TemporalProcessing.InterpolationProbability
	p.FPSInterpMode = dc.TemporalProcessing.InterpolationMode
	if p.FPSInterpMode == "" {
		p.FPSInterpMode = "linear"
	}
	p.BlackRatio = round(rf(rng, dc.TemporalProcessing.BlackFrameRatio), 4)
	p.BlackSeed = rng.Intn(1 << 30)
	p.FPSDrop = rng.Float64() < dc.TemporalProcessing.DropProbability
	dropIdx := 0
	if n := len(dc.TemporalProcessing.DropCandidatesFPS); n > 0 {
		dropIdx = rng.Intn(n)
	}
	if p.FPSDrop {
		if len(dc.TemporalProcessing.DropCandidatesFPS) > 0 {
			p.FPS = dc.TemporalProcessing.DropCandidatesFPS[dropIdx]
		} else {
			p.FPSDrop = false
		}
	}
	if p.FPSDrop {
		// 减帧与插值同版互斥:目标帧率已低于源片,插值无意义;fps 滤镜丢帧保时长,不动音频
		p.FPSInterp = false
	}
	// 时间轴微裁(R11):仅 window 抽中多段时改走 Segments+.ffconcat 通路。
	// full 始终禁用微裁;{1,1}=关闭且不消耗随机数。
	genMicroCuts(rng, c, p, masterDur)
	// 时变几何漂移:追加在末尾不动既有抽参顺序;RangeF {0,0}=关闭,不做 NoiseStrength 式兜底
	p.DriftAmp = round(rf(rng, dc.GeometryTransform.DriftAmplitudePX), 3)
	p.DriftSpeed = round(rf(rng, dc.GeometryTransform.DriftSpeedPXPerSec), 3)
	p.DriftPath = dc.GeometryTransform.DriftPath
	if p.DriftPath == "" {
		p.DriftPath = "lissajous"
	}
	p.DriftPhase = rng.Float64() * 2 * math.Pi
	p.ZoomKeyframe = round(rf(rng, dc.GeometryTransform.ZoomKeyframeRatio), 4)
	p.ZoomEase = dc.GeometryTransform.ZoomEase
	if p.ZoomEase == "" {
		p.ZoomEase = "sine"
	}
	// 分层柔光:追加在末尾不动既有抽参顺序;枚举空值兜底,关闭档只落开关=false
	p.SoftGlow = rng.Float64() < dc.SoftGlow.Probability
	p.SoftGlowMode = dc.SoftGlow.BlendMode
	if p.SoftGlowMode == "" {
		p.SoftGlowMode = "softlight"
	}
	p.SoftGlowOpacity = round(rf(rng, dc.SoftGlow.Opacity), 4)
	p.SoftGlowImpl = dc.SoftGlow.Implementation
	if p.SoftGlowImpl == "" {
		p.SoftGlowImpl = "tblend"
	}
	p.SoftGlowSigma = round(rf(rng, dc.SoftGlow.Sigma), 3)
	// GOP/容器元数据:追加在末尾不动既有抽参顺序;{0,0}=跟随编码器默认 GOP
	p.GopJitter = ri(rng, dc.EncodingVariation.GopJitter)
	p.MetadataJitter = dc.ContainerMetadata.MetadataJitter
	if p.MetadataJitter {
		profile := metaProfiles[rng.Intn(len(metaProfiles))]
		p.MetaEncoder = profile.encoder
		p.MetaCreation = randomCreationTime(rng)
	}
	// 时变局部扰动:追加在末尾不动既有抽参顺序;全模式生效(不限 shuffle)
	p.BlockGlitches = genBlockGlitches(rng, c, p)
	// 恒定几何补充(R8):追加在末尾不动既有抽参顺序;老 payload 零值=关闭,天然兜底
	p.Mirror = rng.Float64() < dc.GeometryTransform.MirrorProbability
	d := ri(rng, dc.GeometryTransform.CropOffsetJitterPX)
	if d < 0 {
		d = 0
	}
	// 四边基线 上N/右0/下0/左N(与原 crop=iw-N:ih-N:N:N 逐字等价),各边 ±d 独立抖动并钳非负
	// (越界钳制在抽参阶段:侧值 <0 即钳 0;总量远小于画面边长,Validate 已钳 d≤32)
	jit := func(base int) int {
		v := base + rng.Intn(2*d+1) - d
		if v < 0 {
			v = 0
		}
		return v
	}
	p.CropOffset = [4]int{jit(p.PixelShift), jit(0), jit(0), jit(p.PixelShift)}
	if rng.Float64() < dc.Vignette.Probability {
		p.Vignette = round(rf(rng, dc.Vignette.Strength), 4)
	}
	p.RotateOverscan = dc.GeometryTransform.RotationOverscanRatio
	if p.RotateOverscan < 1 {
		p.RotateOverscan = 1 // 老 payload 无键/非法值 → 关闭过扫(逐帧恒等)
	}
	// 时变色彩漂移(R10):追加在末尾不动既有抽参顺序;幅度零值=关闭,老 payload 零值天然兜底。
	// 周期每版随机;周期 <1s 时强制关闭(防直造 Params 除零/高频闪烁)
	p.ExposureDrift = round(rf(rng, dc.ColorAdjustment.ExposureDrift), 4)
	p.HueDrift = round(rf(rng, dc.ColorAdjustment.HueDriftDegrees), 3)
	p.DriftPeriod = round(rf(rng, dc.ColorAdjustment.DriftPeriodSec), 2)
	if p.DriftPeriod < 1 {
		p.ExposureDrift, p.HueDrift, p.DriftPeriod = 0, 0, 0
	}
	// R12 变调:追加在末尾不动既有抽参顺序;RangeF {0,0}=关闭,老 payload 零值天然兜底。
	// 求解器一次性算出 asetrate/aresample(R12.1):asetrate 滤镜只收整数率,取整后等于原率
	// 或采样率未知则归零,保证关闭档与直造 Params 零值逐字恒等;补偿 atempo 由 BuildAudioChain
	// 按取整值推导,时长严格守恒
	p.PitchSemitone = round(rf(rng, dc.AudioAdjustment.PitchSemitone), 2)
	if p.PitchSemitone != 0 {
		sr := c.Spec.OutputSpec.AudioSampleRateHz
		asetrate := math.Round(float64(sr) * math.Pow(2, p.PitchSemitone/12))
		if sr > 0 && asetrate != float64(sr) {
			p.Asetrate = asetrate
			p.Aresample = sr
		} else {
			p.PitchSemitone = 0
		}
	}
	// R11 立体声宽度+多点均衡:追加在变调后不动既有抽参顺序;eq_gain 零区间=关闭且零 rng
	// 消耗,关闭档与既有行为逐字一致;eq_bands 缺键落内置默认五点;每版随机抽 2~3 个频点
	// 注入增益、其余为零,保证频点选择本身也逐版本漂移
	p.StereoWidth = round(rf(rng, dc.AudioAdjustment.StereoWidth), 3)
	p.EqBands = dc.AudioAdjustment.EqBands
	if len(p.EqBands) == 0 {
		p.EqBands = []int{80, 250, 800, 2500, 8000}
	}
	p.EqGains = make([]float64, len(p.EqBands))
	if eg := dc.AudioAdjustment.EqGain; eg.Max > eg.Min {
		n := 2 + rng.Intn(2)
		if n > len(p.EqBands) {
			n = len(p.EqBands)
		}
		for _, i := range rng.Perm(len(p.EqBands))[:n] {
			p.EqGains[i] = round(rf(rng, eg), 1)
		}
	}
	// audio_timbre DSP 着色:追加在末尾不动既有抽参顺序;总开关关闭时零 rng 消耗,
	// 关闭档与既有行为逐字一致;三件套均时长中性,不进 atempo 求解
	if at := dc.AudioTimbre; at.Enabled {
		if rng.Float64() < at.DSPColoring.ReverbProbability {
			p.ReverbDelay = round(rf(rng, at.DSPColoring.ReverbDelayMS), 1)
			p.ReverbDecay = round(rf(rng, at.DSPColoring.ReverbDecay), 2)
		}
		if rng.Float64() < at.DSPColoring.ChorusProbability {
			p.Chorus = true
		}
		if at.DSPColoring.EQTiltPreset != "off" {
			p.EQTilt = at.DSPColoring.EQTiltPreset
		}
	}
	if cfg.FixedExportDurationSec > 0 {
		p.Atempo = 1
		p.HeadCut = 0
		p.FullDuration = masterDur
		p.TargetDuration = cfg.FixedExportDurationSec
		p.Segments = nil
		p.Transitions = nil
	}
	return p
}

// metaProfile 元数据伪装档案:encoder/comment 成对,均为常见编码器/相机串,不含本工具任何特征(R5.4)。
// encoder 串统一 12 字符,与 muxer 强写的 "Lavf62.3.100" 等长,供 mediadur.PatchEncoder 出产后等长改写;
// comment 由 ffmpeg -metadata 写入,Lavf 旧版本串条目 comment 为空(真实 ffmpeg 产物无 comment)。
type metaProfile struct{ encoder, comment string }

var metaProfiles = []metaProfile{
	{"DJI Pocket 3", "DJI Osmo Pocket 3"},
	{"GoPro HERO12", "GoPro HERO12 Black"},
	{"Canon EOS R5", "Canon EOS R5 footage"},
	{"Panasonic S5", "Panasonic DC-S5"},
	{"Nikon Z6 III", "Nikon Z 6III"},
	{"Insta360 GO3", "Insta360 GO 3"},
	{"Lavf61.7.100", ""},
	{"Lavf60.3.100", ""},
}

// MetaComment 与 MetaEncoder 成对的 comment 串;未知或无 comment 的档案返回空串(不写入)。
func MetaComment(encoder string) string {
	for _, mp := range metaProfiles {
		if mp.encoder == encoder {
			return mp.comment
		}
	}
	return ""
}

// MetaKnown 判定 encoder 串是否出自伪装档案池。
func MetaKnown(encoder string) bool {
	for _, mp := range metaProfiles {
		if mp.encoder == encoder {
			return true
		}
	}
	return false
}

// randomCreationTime 近 400 天内随机一秒,ISO8601 UTC。
func randomCreationTime(rng *rand.Rand) string {
	sec := time.Now().Add(-400*24*time.Hour).Unix() + rng.Int63n(400*24*3600)
	return time.Unix(sec, 0).UTC().Format("2006-01-02T15:04:05.000000Z")
}

// nearestShot 在镜头边界清单中找离 t 最近且落在 [lo,hi] 内的边界;无合格边界 ok=false。
func nearestShot(shots []ShotBoundary, t, lo, hi float64) (float64, bool) {
	best, ok := 0.0, false
	for _, s := range shots {
		if s.T < lo || s.T > hi {
			continue
		}
		if !ok || math.Abs(s.T-t) < math.Abs(best-t) {
			best, ok = s.T, true
		}
	}
	return best, ok
}

// genSegments 乱序重组:段数取自 ShuffleSegments,总长落在 [TargetMin,TargetMax],
// 各段起点独立均匀随机(叙事乱序),片头尾各避让 3~15s。
// 修复 AA 的提前 break 缺陷:先定总长再按均值±30% 抖动分配,末段吃掉剩余,保证总长达标。
// R9 吸附(ShuffleAlignShot 且 shots 非空):每段把 start/end 吸附到最近镜头边界,不切断镜头;
// 吸附后时长越出 [segMin,segMax] 或可用区内无边界 → 该段回退不吸附并记日志(R9.4)。
// R2.B 避开(AvoidBadFrames 且 bads 非空):候选段起点/终点不落入任何黑帧区间,
// 且段内黑帧累计 ≤ SegBlackBudget(R2.B.14);不满足则重抽至多 8 次,仍不满足按末次候选出片并记日志。
// 开关关闭或清单为空时 rng 消耗与输出逐字不变(R9.5/R2.B.18)。
func genSegments(rng *rand.Rand, c *config.Config, masterDur float64, shots []ShotBoundary, bads []BadInterval, logf func(string, ...any)) []Segment {
	n := ri(rng, c.Clip.Cropping.ShuffleSegmentCount)
	if n < 2 {
		n = 2
	}
	target := float64(ri(rng, config.RangeF{Min: float64(c.Clip.Cropping.WindowDurationSec.Min), Max: float64(c.Clip.Cropping.WindowDurationSec.Max)}))
	if target > masterDur {
		target = masterDur
	}
	avoid := 3.0 + rng.Float64()*12.0 // 片头尾避让 3~15s
	usable := masterDur - 2*avoid
	if usable <= 0 {
		avoid = 0
		usable = masterDur
	}
	avg := target / float64(n)
	segMin := math.Max(5, avg*0.7)
	segMax := math.Max(segMin, avg*1.3)
	align := c.Clip.ShuffleAlignShot && len(shots) > 0
	avoidBad := c.Clip.AvoidBadFrames && len(BlackIntervals(bads)) > 0
	budget := c.Clip.SegBlackBudget
	segs := make([]Segment, 0, n)
	remaining := target
	for i := 0; i < n && remaining > 0; i++ {
		t := segMin + rng.Float64()*(segMax-segMin)
		last := i == n-1 || t > remaining
		if last {
			t = remaining
		}
		if t <= 0 {
			break
		}
		maxStart := usable - t
		if maxStart < 0 {
			maxStart = 0
		}
		start := avoid + rng.Float64()*maxStart
		dur := t
		// 末段不吸附:吸附会改变段长,末段须吃满剩余配额保总长达标(缺口实测:300~330 档出 291.6s)
		if align && !last {
			snapped, d, reason := snapToShots(shots, start, t, avoid, avoid+maxStart, masterDur-avoid, segMin, segMax)
			if reason == "" {
				start, dur = snapped, d
			} else if logf != nil {
				logf("段 %d 回退不吸附: %s", i+1, reason)
			}
		}
		if avoidBad {
			ok := segBlackOK(bads, start, dur, budget)
			for try := 0; !ok && try < 7; try++ {
				start = avoid + rng.Float64()*maxStart
				dur = t
				if align && !last {
					snapped, d, reason := snapToShots(shots, start, t, avoid, avoid+maxStart, masterDur-avoid, segMin, segMax)
					if reason == "" {
						start, dur = snapped, d
					} else if logf != nil {
						logf("段 %d 回退不吸附: %s", i+1, reason)
					}
				}
				ok = segBlackOK(bads, start, dur, budget)
			}
			if !ok {
				// 平移补救(design §4.2 重抽或平移):整体平移到黑帧区间外沿,保持时长不变
				if shifted, ok2 := shiftOffBlack(bads, start, dur, budget, avoid, masterDur-avoid); ok2 {
					start, ok = shifted, true
				}
			}
			if !ok && logf != nil {
				logf("段 %d 避开失败,按末次候选出片(段内黑帧 %.2fs,预算 %.2fs)", i+1, blackOverlap(bads, start, start+dur), budget)
			}
		}
		// 配额按实际段长扣减:吸附后 dur 与计划 t 可能不同,按 t 扣会吞掉吸附缩掉的时长,
		// 后续段配额被挤占、总长跌出窗口下限
		if dur > remaining {
			dur = remaining
		}
		segs = append(segs, Segment{Start: round(start, 2), Dur: round(dur, 2)})
		remaining -= dur
	}
	return segs
}

// segBlackOK R2.B.14:段起点/终点均不落入任何黑帧区间,且段内黑帧累计 ≤ budget。
// 静帧区间不参与避开(仅上报与反馈重叠检测)。
func segBlackOK(bads []BadInterval, start, dur, budget float64) bool {
	end := start + dur
	if insideBlack(bads, start) || insideBlack(bads, end) {
		return false
	}
	return blackOverlap(bads, start, end) <= budget
}

// shiftOffBlack 平移补救(design §4.2):把段整体平移到某黑帧区间外沿(贴 b.End 或 b.Start-dur,
// 保持时长不变),取离原起点最近且满足 [lo,endLimit] 边界与预算的平移;无可行平移 ok=false。
func shiftOffBlack(bads []BadInterval, start, dur, budget, lo, endLimit float64) (float64, bool) {
	best, ok := 0.0, false
	for _, b := range bads {
		if b.Kind != "black" {
			continue
		}
		for _, cand := range []float64{b.End, b.Start - dur} {
			if cand < lo || cand+dur > endLimit {
				continue
			}
			if !segBlackOK(bads, cand, dur, budget) {
				continue
			}
			if !ok || math.Abs(cand-start) < math.Abs(best-start) {
				best, ok = cand, true
			}
		}
	}
	return best, ok
}

// insideBlack 时刻 t 是否严格落在某黑帧区间内部(贴边界不算)。
func insideBlack(bads []BadInterval, t float64) bool {
	for _, b := range bads {
		if b.Kind != "black" {
			continue
		}
		if t > b.Start && t < b.End {
			return true
		}
	}
	return false
}

// blackOverlap [lo,hi] 与全部黑帧区间的累计相交时长。
func blackOverlap(bads []BadInterval, lo, hi float64) float64 {
	total := 0.0
	for _, b := range bads {
		if b.Kind != "black" {
			continue
		}
		if o := math.Min(hi, b.End) - math.Max(lo, b.Start); o > 0 {
			total += o
		}
	}
	return total
}

// BlackIntervals 筛出黑帧区间(R2.B.14 只避开 black;静帧仅上报,design §6.4)。
func BlackIntervals(bads []BadInterval) []BadInterval {
	out := make([]BadInterval, 0, len(bads))
	for _, b := range bads {
		if b.Kind == "black" {
			out = append(out, b)
		}
	}
	return out
}

// AvoidFeasible 三级降级梯子的静态可行性判据(design §9.3):
// 扣除全部黑帧区间后剩余时长能否凑出最低目标时长。
func AvoidFeasible(masterDur float64, bads []BadInterval, minTarget float64) bool {
	return masterDur-blackOverlap(bads, 0, masterDur) >= minTarget
}

// DropShortBlack 剔除 Dur < minDur 的黑帧区间(§9.3 第 2 级:允许短黑帧入段),返回剩余清单与剔除数。
func DropShortBlack(bads []BadInterval, minDur float64) ([]BadInterval, int) {
	out := make([]BadInterval, 0, len(bads))
	dropped := 0
	for _, b := range bads {
		if b.Kind == "black" && b.Dur < minDur {
			dropped++
			continue
		}
		out = append(out, b)
	}
	return out, dropped
}

// snapToShots 把 [start,start+t] 两端各自吸附到最近镜头边界;成功返回新起点与时长,reason 为空。
// 起点边界限 [startLo,startHi](保片头避让与可用区),终点边界限 (起点, endHi](保片尾避让)。
func snapToShots(shots []ShotBoundary, start, t, startLo, startHi, endHi, segMin, segMax float64) (float64, float64, string) {
	s, ok := nearestShot(shots, start, startLo, startHi)
	if !ok {
		return 0, 0, "可用区内无起点镜头边界"
	}
	e, ok := nearestShot(shots, start+t, s+0.04, endHi)
	if !ok {
		return 0, 0, "可用区内无终点镜头边界"
	}
	d := e - s
	if d < segMin || d > segMax {
		return 0, 0, fmt.Sprintf("吸附后时长 %.2fs 越出 [%.2f,%.2f]", d, segMin, segMax)
	}
	return s, d, ""
}

// genMicroCuts 时间轴微裁(R11):window 抽中多段时把连续读窗口拆成 n 段,
// n-1 个交界处各删 1~5 帧,输出总时长守恒=TargetDuration(读窗口相应加长 totalCut)。
// 母带尾部放不下加长窗口时从末尾减交界重试,一处都放不下则整体放弃(Segments 留 nil,
// 行为与关闭一致)。段时长按均值±30% 抖动分配、末段吃剩余,与 genSegments 同一定式。
func genMicroCuts(rng *rand.Rand, c *config.Config, p *Params, masterDur float64) {
	if c.Clip.Cropping.Mode == "shuffle" || c.Clip.Cropping.Mode == "full" || c.Clip.Cropping.Mode == "" {
		return
	}
	mr := c.Clip.Cropping.MicroSegmentCount
	if mr.Max < 2 {
		return
	}
	n := ri(rng, mr)
	if n < 2 {
		return
	}
	if n > 4 {
		n = 4 // 抽参钳制上限(R11.1):交界处最多 3 处
	}
	fps, err := strconv.ParseFloat(p.FPS, 64)
	if err != nil || fps <= 0 {
		return
	}
	cuts := make([]float64, n-1)
	for i := range cuts {
		cuts[i] = round(float64(1+rng.Intn(5))/fps, 2)
	}
	// 从全部交界递减到 1 处,取母带尾部放得下的最多交界数
	m := 0
	totalCut := 0.0
	for k := len(cuts); k >= 1; k-- {
		totalCut = 0
		for i := 0; i < k; i++ {
			totalCut += cuts[i]
		}
		if p.HeadCut+float64(p.TargetDuration)+totalCut <= masterDur {
			m = k
			break
		}
	}
	if m == 0 {
		return
	}
	n = m + 1
	avg := float64(p.TargetDuration) / float64(n)
	if avg < 6 {
		return
	}
	segMin := math.Max(5, avg*0.7)
	segMax := math.Max(segMin, avg*1.3)
	segs := make([]Segment, 0, n)
	start := p.HeadCut
	remaining := float64(p.TargetDuration)
	for i := 0; i < n && remaining > 0; i++ {
		d := segMin + rng.Float64()*(segMax-segMin)
		if i == n-1 || d > remaining {
			d = remaining
		}
		d = round(d, 2)
		if d <= 0 {
			break
		}
		segs = append(segs, Segment{Start: round(start, 2), Dur: d})
		start += d
		if i < m {
			start += cuts[i]
		}
		remaining -= d
	}
	if len(segs) < 2 {
		return
	}
	p.Segments = segs
	p.Transitions = genTransitions(rng, c, p)
}

// genTransitions 乱序多段的段间转场抽参:每个交界处独立按概率抽取。
// 抽中要求后段起点 ≥ frames/fps(组装期把后段读取窗口前移这么多补偿 xfade 吃掉的
// 重叠时长);已在片头附近放不下补偿的交界处放弃转场。不改写 Segments 名义值。
func genTransitions(rng *rand.Rand, c *config.Config, p *Params) []Transition {
	tcfg := c.Clip.Transition
	if len(p.Segments) < 2 || tcfg.Probability <= 0 || tcfg.Frames.Max < 1 {
		return nil
	}
	fps, err := strconv.ParseFloat(p.FPS, 64)
	if err != nil || fps <= 0 {
		return nil
	}
	var out []Transition
	for i := 0; i+1 < len(p.Segments); i++ {
		if rng.Float64() >= tcfg.Probability {
			continue
		}
		frames := ri(rng, tcfg.Frames)
		if frames < 1 {
			continue
		}
		if p.Segments[i+1].Start < float64(frames)/fps {
			continue
		}
		out = append(out, Transition{AfterSeg: i, Kind: resolveTransitionKind(rng, tcfg.Kind), Frames: frames})
	}
	return out
}

// resolveTransitionKind 把配置枚举解析为具体 xfade 转场名:random 三选一,slide 随机方向。
// 落进 Params 的必须是解析后的具体名,否则同一参数两次序列化可能不同(哈希稳定性)。
func resolveTransitionKind(rng *rand.Rand, kind string) string {
	if kind == "random" {
		kind = []string{"fade", "dissolve", "slide"}[rng.Intn(3)]
	}
	if kind == "slide" {
		return []string{"slideleft", "slideright", "slideup", "slidedown"}[rng.Intn(4)]
	}
	return kind
}

// genBlockGlitches 时变局部扰动抽参:全模式生效(不限 shuffle),条数由 count 抽出。
// 抽参阶段强制钳制(不靠配置自觉):每次持续 ≤3 帧、块边长 ≤0.08 画面比例;
// 超出即钳死,保证观感上正常播放不可察觉(8.8 验收口径)。
// 关闭口径:probability≤0 或 count/frames/size_ratio 任一上限不足 → nil(零清单逐帧恒等)。
func genBlockGlitches(rng *rand.Rand, c *config.Config, p *Params) []BlockGlitch {
	g := c.Dedup.BlockGlitch
	if g.Probability <= 0 || g.Count.Max < 1 || g.Frames.Max < 1 || g.SizeRatio.Max <= 0 {
		return nil
	}
	fps, err := strconv.ParseFloat(p.FPS, 64)
	if err != nil || fps <= 0 {
		return nil
	}
	mode := g.Mode
	if mode == "" {
		mode = "mosaic"
	}
	n := ri(rng, g.Count)
	if n < 1 {
		return nil
	}
	out := make([]BlockGlitch, 0, n)
	for i := 0; i < n; i++ {
		if rng.Float64() >= g.Probability {
			continue
		}
		frames := ri(rng, g.Frames)
		if frames < 1 {
			continue
		}
		if frames > 3 {
			frames = 3
		}
		dur := float64(frames) / fps
		upper := float64(p.TargetDuration) - dur
		if upper <= 0 {
			continue
		}
		w := math.Min(rf(rng, g.SizeRatio), 0.08)
		h := math.Min(rf(rng, g.SizeRatio), 0.08)
		out = append(out, BlockGlitch{
			T:      round(rng.Float64()*upper, 3),
			Frames: frames,
			X:      round(rng.Float64()*(1-w), 4),
			Y:      round(rng.Float64()*(1-h), 4),
			W:      round(w, 4),
			H:      round(h, 4),
			Amp:    round(0.2+rng.Float64()*0.3, 2),
			Mode:   mode,
		})
	}
	if len(out) == 0 {
		return nil
	}
	// 稳定排序:同一清单产出同一序列化,否则 Reserve 假冲突
	sort.SliceStable(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

func round(v float64, digits int) float64 {
	p := 1.0
	for i := 0; i < digits; i++ {
		p *= 10
	}
	return float64(int(v*p+0.5)) / p
}

func pHashV1Parts(p *Params) []string {
	return []string{
		strconv.Itoa(p.PixelShift), strconv.FormatFloat(p.ScaleFactor, 'f', -1, 64),
		p.FPS,
		strconv.FormatFloat(p.Saturation, 'f', -1, 64), strconv.FormatFloat(p.Contrast, 'f', -1, 64),
		strconv.FormatFloat(p.Brightness, 'f', -1, 64), strconv.FormatFloat(p.Gamma, 'f', -1, 64),
		strconv.FormatFloat(p.Hue, 'f', -1, 64), strconv.FormatBool(p.ColorTemp),
		strconv.Itoa(p.CtTemperature), strconv.FormatFloat(p.CtMix, 'f', -1, 64),
		strconv.Itoa(p.NoiseStrength),
		strconv.Itoa(p.NoiseTemporalBucket),
		strconv.FormatFloat(p.NoiseLowfreqShare, 'f', -1, 64),
		strconv.FormatFloat(p.NoiseHotDensity, 'f', -1, 64),
		strconv.FormatFloat(p.Rotate, 'f', -1, 64),
		strconv.FormatFloat(p.BassGain, 'f', -1, 64), strconv.FormatFloat(p.TrebleGain, 'f', -1, 64),
		strconv.FormatFloat(p.Atempo, 'f', -1, 64),
		p.BarTopColor,
		strconv.FormatFloat(p.BarTopAlpha, 'f', -1, 64), strconv.Itoa(p.BarTopHeight),
		strconv.Itoa(p.BarTopWidth),
		p.BarBottomColor,
		strconv.FormatFloat(p.BarBottomAlpha, 'f', -1, 64), strconv.Itoa(p.BarBottomHeight),
		strconv.Itoa(p.BarBottomWidth),
		strconv.Itoa(p.CRF),
		p.TopText, strconv.Itoa(p.TopFontSize), p.TopFontColor,
		p.TopFontFile, strconv.FormatBool(p.TopFontBold), strconv.FormatFloat(p.TopFontStroke, 'f', -1, 64),
		strconv.Itoa(p.TopScrollSpeed),
		strconv.Itoa(p.ScrollFontSize), p.ScrollFontColor,
		p.ScrollFontFile, strconv.FormatBool(p.ScrollFontBold), strconv.FormatFloat(p.ScrollFontStroke, 'f', -1, 64),
		strconv.Itoa(p.ScrollSpeed), p.ScrollText,
		p.TopScrollText, p.TopScrollColor, p.BottomTitleText, p.BottomTitleColor,
		strconv.FormatFloat(p.CurvesY0, 'f', -1, 64), strconv.FormatFloat(p.CurvesMid, 'f', -1, 64), strconv.FormatFloat(p.CurvesY1, 'f', -1, 64),
		strconv.FormatFloat(p.Vibrance, 'f', -1, 64), strconv.FormatFloat(p.ColorbalanceStrength, 'f', -1, 64),
		strconv.FormatFloat(p.HeadCut, 'f', -1, 64), strconv.Itoa(p.TargetDuration),
	}
}

// PHashV1 冻结升级前的 34 键参数哈希，历史无前缀 Store 与噪点种子依赖此算法。
func PHashV1(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV1Parts(p), "|"))))
}

// pHashV2Parts V2 键表 = V1 34 键 + 帧率插值开关与模式，共 36 键。
func pHashV2Parts(p *Params) []string {
	return append(pHashV1Parts(p), strconv.FormatBool(p.FPSInterp), p.FPSInterpMode)
}

// PHashV2 冻结 36 键参数哈希，历史 "v2:" 前缀 Store 记录依赖此算法。
func PHashV2(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV2Parts(p), "|"))))
}

// pHashV3Parts V3 键表 = V2 36 键 + 减帧开关与黑屏帧占比/落点种子，共 39 键。
func pHashV3Parts(p *Params) []string {
	return append(pHashV2Parts(p), strconv.FormatBool(p.FPSDrop),
		strconv.FormatFloat(p.BlackRatio, 'f', -1, 64), strconv.Itoa(p.BlackSeed))
}

// PHashV3 冻结 39 键参数哈希，历史 "v3:" 前缀 Store 记录依赖此算法。
func PHashV3(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV3Parts(p), "|"))))
}

// pHashV4Parts V4 键表 = V3 39 键 + 时变几何漂移六键(幅度/速度/轨迹/初相/缩放关键帧/缓动)，共 45 键。
func pHashV4Parts(p *Params) []string {
	return append(pHashV3Parts(p),
		strconv.FormatFloat(p.DriftAmp, 'f', -1, 64), strconv.FormatFloat(p.DriftSpeed, 'f', -1, 64),
		p.DriftPath, strconv.FormatFloat(p.DriftPhase, 'f', -1, 64),
		strconv.FormatFloat(p.ZoomKeyframe, 'f', -1, 64), p.ZoomEase)
}

// PHashV4 冻结 45 键参数哈希，历史 "v4:" 前缀 Store 记录依赖此算法。
func PHashV4(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV4Parts(p), "|"))))
}

// pHashV5Parts V5 键表 = V4 45 键 + 分层柔光五键(开关/模式/不透明度/实现/模糊半径)，共 50 键。
func pHashV5Parts(p *Params) []string {
	return append(pHashV4Parts(p),
		strconv.FormatBool(p.SoftGlow), p.SoftGlowMode,
		strconv.FormatFloat(p.SoftGlowOpacity, 'f', -1, 64), p.SoftGlowImpl,
		strconv.FormatFloat(p.SoftGlowSigma, 'f', -1, 64))
}

// PHashV5 冻结 50 键参数哈希，历史 "v5:" 前缀 Store 记录依赖此算法。
func PHashV5(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV5Parts(p), "|"))))
}

// pHashV6Parts V6 键表 = V5 50 键 + GOP/容器元数据四键(keyint/元数据开关/encoder 串/creation_time)，共 54 键。
func pHashV6Parts(p *Params) []string {
	return append(pHashV5Parts(p),
		strconv.Itoa(p.GopJitter), strconv.FormatBool(p.MetadataJitter),
		p.MetaEncoder, p.MetaCreation)
}

// PHashV6 冻结 54 键参数哈希，历史 "v6:" 前缀 Store 记录依赖此算法。
func PHashV6(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV6Parts(p), "|"))))
}

// transitionsMaterial 转场清单稳定序列化(抽参按 AfterSeg 升序生成,顺序天然稳定;
// 否则同一清单产出不同哈希 → Reserve 假冲突)。
func transitionsMaterial(p *Params) string {
	var b strings.Builder
	for _, t := range p.Transitions {
		fmt.Fprintf(&b, "%d_%s_%d;", t.AfterSeg, t.Kind, t.Frames)
	}
	return b.String()
}

// pHashV7Parts V7 键表 = V6 54 键 + 段间转场清单序列化，共 55 键。
func pHashV7Parts(p *Params) []string {
	return append(pHashV6Parts(p), transitionsMaterial(p))
}

// PHashV7 冻结 55 键参数哈希，历史 "v7:" 前缀 Store 记录依赖此算法。
func PHashV7(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV7Parts(p), "|"))))
}

// glitchMaterial 局部扰动清单稳定序列化(抽参已按 T 稳定排序;否则同一清单产出不同哈希 → Reserve 假冲突)。
func glitchMaterial(p *Params) string {
	var b strings.Builder
	for _, g := range p.BlockGlitches {
		fmt.Fprintf(&b, "%.3f_%d_%.4f_%.4f_%.4f_%.4f_%.2f_%s;", g.T, g.Frames, g.X, g.Y, g.W, g.H, g.Amp, g.Mode)
	}
	return b.String()
}

// pHashV8Parts V8 键表 = V7 55 键 + 局部扰动清单序列化，共 56 键。
func pHashV8Parts(p *Params) []string {
	return append(pHashV7Parts(p), glitchMaterial(p))
}

// PHashV8 冻结 56 键参数哈希，历史 "v8:" 前缀 Store 记录依赖此算法。
func PHashV8(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV8Parts(p), "|"))))
}

// pHashV9Parts V9 键表 = V8 56 键 + 恒定几何补充四键(镜像/四边裁切量/暗角/旋转过扫)，共 60 键。
func pHashV9Parts(p *Params) []string {
	return append(pHashV8Parts(p),
		strconv.FormatBool(p.Mirror),
		fmt.Sprintf("%d_%d_%d_%d", p.CropOffset[0], p.CropOffset[1], p.CropOffset[2], p.CropOffset[3]),
		strconv.FormatFloat(p.Vignette, 'f', -1, 64),
		strconv.FormatFloat(p.RotateOverscan, 'f', -1, 64))
}

// PHashV9 冻结 60 键参数哈希，历史 "v9:" 前缀 Store 记录依赖此算法。
func PHashV9(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV9Parts(p), "|"))))
}

// pHashV10Parts V10 键表 = V9 60 键 + 时变色彩漂移三项(亮度幅度/色调幅度/周期)，共 63 键。
func pHashV10Parts(p *Params) []string {
	return append(pHashV9Parts(p),
		strconv.FormatFloat(p.ExposureDrift, 'f', -1, 64),
		strconv.FormatFloat(p.HueDrift, 'f', -1, 64),
		strconv.FormatFloat(p.DriftPeriod, 'f', -1, 64))
}

// PHashV10 冻结 63 键参数哈希，历史 "v10:" 前缀 Store 记录依赖此算法。
func PHashV10(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV10Parts(p), "|"))))
}

// pHashV11Parts V11 键表 = V10 63 键 + 变调半音数(Asetrate/Aresample 为其与采样率的派生,不重复计键)，共 64 键。
func pHashV11Parts(p *Params) []string {
	return append(pHashV10Parts(p),
		strconv.FormatFloat(p.PitchSemitone, 'f', -1, 64))
}

// PHashV11 冻结 64 键参数哈希，历史 "v11:" 前缀 Store 记录依赖此算法。
func PHashV11(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV11Parts(p), "|"))))
}

// pHashV12Parts V12 键表 = V11 64 键 + 立体声宽度/均衡频点/均衡增益三键(清单按下划线稳定序列化)，共 67 键。
func pHashV12Parts(p *Params) []string {
	bands := make([]string, len(p.EqBands))
	for i, f := range p.EqBands {
		bands[i] = strconv.Itoa(f)
	}
	gains := make([]string, len(p.EqGains))
	for i, g := range p.EqGains {
		gains[i] = strconv.FormatFloat(g, 'f', -1, 64)
	}
	return append(pHashV11Parts(p),
		strconv.FormatFloat(p.StereoWidth, 'f', -1, 64),
		strings.Join(bands, "_"),
		strings.Join(gains, "_"))
}

// PHashV12 当前 67 键参数哈希，Store 新记录写 "v12:" 前缀。
func PHashV12(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(pHashV12Parts(p), "|"))))
}

func PHash(p *Params) string { return PHashV12(p) }

func cHashV1Material(p *Params) string {
	if len(p.Segments) > 0 {
		var b strings.Builder
		for _, s := range p.Segments {
			fmt.Fprintf(&b, "%.2f_%.2f;", s.Start, s.Dur)
		}
		return b.String()
	}
	return fmt.Sprintf("%.3f_%d", p.HeadCut, p.TargetDuration)
}

// CHashV1 冻结升级前的内容哈希。
func CHashV1(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(cHashV1Material(p))))
}

func cHashV2Material(p *Params) string {
	return strings.Join([]string{cHashV1Material(p), strconv.FormatBool(p.FPSInterp), p.FPSInterpMode}, "|")
}

// CHashV2 冻结含帧率插值开关与模式的内容哈希，历史 "v2:" 前缀 Store 记录依赖此算法。
func CHashV2(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(cHashV2Material(p))))
}

func cHashV3Material(p *Params) string {
	return strings.Join([]string{cHashV2Material(p), strconv.FormatBool(p.FPSDrop),
		strconv.FormatFloat(p.BlackRatio, 'f', -1, 64), strconv.Itoa(p.BlackSeed)}, "|")
}

// CHashV3 在 V2 素材末尾追加减帧开关与黑屏帧占比/落点种子,历史 "v3:"~"v6:" 前缀记录依赖此算法。
func CHashV3(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(cHashV3Material(p))))
}

// CHashV4 在 V3 素材末尾追加段间转场清单(转场使段读取窗口前移补偿,内容维度必须可见)。
func CHashV4(p *Params) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(cHashV3Material(p)+"|"+transitionsMaterial(p))))
}

func CHash(p *Params) string { return CHashV4(p) }

func NoiseSeed(p *Params) uint32 {
	seed, _ := strconv.ParseUint(PHashV1(p)[:8], 16, 32)
	return uint32(seed)
}

// Store 去重库（进程内并发安全 + JSON 原子落盘）。
type Store struct {
	mu      sync.Mutex
	dir     string
	params  map[string]string // 版本号 → phash
	content map[string]string // 版本号 → chash
	done    map[string]struct{}
	skipped map[string]struct{}
	shots   []ShotBoundary       // R9 母带镜头边界,nil=不吸附
	bads    []BadInterval        // R2.B 母带帧缺陷区间,nil=不避开
	logf    func(string, ...any) // 吸附/避开回退等原因日志,nil 安全
}

// SetScan 登记母带扫描产物(R9 镜头边界 + R2.B 缺陷区间)与日志回调;nil 清单=关闭对应行为。
func (s *Store) SetScan(shots []ShotBoundary, bads []BadInterval, logf func(string, ...any)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shots = shots
	s.bads = bads
	s.logf = logf
}

func OpenStore(dir string) (*Store, error) {
	s := &Store{dir: dir}
	var err error
	if s.params, err = store.LoadJSON(filepath.Join(dir, "params_db.json"), map[string]string{}); err != nil {
		s.params = map[string]string{}
	}
	if s.content, err = store.LoadJSON(filepath.Join(dir, "content_db.json"), map[string]string{}); err != nil {
		s.content = map[string]string{}
	}
	if s.done, err = store.LoadTokenSet(filepath.Join(dir, "done.txt")); err != nil {
		return nil, err
	}
	if s.skipped, err = store.LoadTokenSet(filepath.Join(dir, "skipped.txt")); err != nil {
		return nil, err
	}
	return s, nil
}

func splitHashVersions(values map[string]string) (map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}, map[string]struct{}) {
	v1 := map[string]struct{}{}
	v2 := map[string]struct{}{}
	v3 := map[string]struct{}{}
	v4 := map[string]struct{}{}
	v5 := map[string]struct{}{}
	v6 := map[string]struct{}{}
	v7 := map[string]struct{}{}
	v8 := map[string]struct{}{}
	v9 := map[string]struct{}{}
	v10 := map[string]struct{}{}
	v11 := map[string]struct{}{}
	v12 := map[string]struct{}{}
	for _, value := range values {
		switch {
		case strings.HasPrefix(value, "v12:"):
			v12[strings.TrimPrefix(value, "v12:")] = struct{}{}
		case strings.HasPrefix(value, "v11:"):
			v11[strings.TrimPrefix(value, "v11:")] = struct{}{}
		case strings.HasPrefix(value, "v10:"):
			v10[strings.TrimPrefix(value, "v10:")] = struct{}{}
		case strings.HasPrefix(value, "v9:"):
			v9[strings.TrimPrefix(value, "v9:")] = struct{}{}
		case strings.HasPrefix(value, "v8:"):
			v8[strings.TrimPrefix(value, "v8:")] = struct{}{}
		case strings.HasPrefix(value, "v7:"):
			v7[strings.TrimPrefix(value, "v7:")] = struct{}{}
		case strings.HasPrefix(value, "v6:"):
			v6[strings.TrimPrefix(value, "v6:")] = struct{}{}
		case strings.HasPrefix(value, "v5:"):
			v5[strings.TrimPrefix(value, "v5:")] = struct{}{}
		case strings.HasPrefix(value, "v4:"):
			v4[strings.TrimPrefix(value, "v4:")] = struct{}{}
		case strings.HasPrefix(value, "v3:"):
			v3[strings.TrimPrefix(value, "v3:")] = struct{}{}
		case strings.HasPrefix(value, "v2:"):
			v2[strings.TrimPrefix(value, "v2:")] = struct{}{}
		default:
			v1[value] = struct{}{}
		}
	}
	return v1, v2, v3, v4, v5, v6, v7, v8, v9, v10, v11, v12
}

func hashesConflict(
	p *Params,
	paramsV1, paramsV2, paramsV3, paramsV4, paramsV5, paramsV6, paramsV7, paramsV8, paramsV9, paramsV10, paramsV11, paramsV12, contentV1, contentV2, contentV3, contentV4, contentV5, contentV6, contentV7, contentV8, contentV9, contentV10, contentV11, contentV12 map[string]struct{},
) bool {
	if _, exists := paramsV1[PHashV1(p)]; exists {
		return true
	}
	if _, exists := paramsV2[PHashV2(p)]; exists {
		return true
	}
	if _, exists := paramsV3[PHashV3(p)]; exists {
		return true
	}
	if _, exists := paramsV4[PHashV4(p)]; exists {
		return true
	}
	if _, exists := paramsV5[PHashV5(p)]; exists {
		return true
	}
	if _, exists := paramsV6[PHashV6(p)]; exists {
		return true
	}
	if _, exists := paramsV7[PHashV7(p)]; exists {
		return true
	}
	if _, exists := paramsV8[PHashV8(p)]; exists {
		return true
	}
	if _, exists := paramsV9[PHashV9(p)]; exists {
		return true
	}
	if _, exists := paramsV10[PHashV10(p)]; exists {
		return true
	}
	if _, exists := paramsV11[PHashV11(p)]; exists {
		return true
	}
	if _, exists := paramsV12[PHashV12(p)]; exists {
		return true
	}
	if _, exists := contentV1[CHashV1(p)]; exists {
		return true
	}
	if _, exists := contentV2[CHashV2(p)]; exists {
		return true
	}
	if _, exists := contentV3[CHashV3(p)]; exists {
		return true
	}
	if _, exists := contentV4[CHashV3(p)]; exists {
		return true
	}
	if _, exists := contentV5[CHashV3(p)]; exists {
		return true
	}
	if _, exists := contentV6[CHashV3(p)]; exists {
		return true
	}
	if _, exists := contentV7[CHashV4(p)]; exists {
		return true
	}
	if _, exists := contentV8[CHashV4(p)]; exists {
		return true
	}
	_, exists := contentV9[CHashV4(p)]
	if exists {
		return true
	}
	_, exists = contentV10[CHashV4(p)]
	if exists {
		return true
	}
	_, exists = contentV11[CHashV4(p)]
	if exists {
		return true
	}
	_, exists = contentV12[CHashV4(p)]
	return exists
}

// Reserve 锁内查重预约：100 次内找到不冲突的参数并落盘。
func (s *Store) Reserve(v int, masterDur float64, cfg *config.Config) (*Params, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserveLocked(v, masterDur, cfg, s.shots, s.bads, s.logf)
}

// ReserveWithScan 使用本次母版自己的扫描产物预约，避免多母版并发时 SetScan 串扰。
// 与 Reserve 共用同一把锁和查重/落盘路径；调用方无需先 SetScan。
func (s *Store) ReserveWithScan(v int, masterDur float64, cfg *config.Config, shots []ShotBoundary, bads []BadInterval, logf func(string, ...any)) (*Params, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserveLocked(v, masterDur, cfg, shots, bads, logf)
}

func (s *Store) reserveLocked(v int, masterDur float64, cfg *config.Config, shots []ShotBoundary, bads []BadInterval, logf func(string, ...any)) (*Params, error) {
	if cfg.FixedExportDurationSec < 0 || cfg.FixedExportDurationSec > 600 {
		return nil, fmt.Errorf("fixed export duration must be 0 or 1..600 seconds: %d", cfg.FixedExportDurationSec)
	}
	base := time.Now().UnixMilli() % 1000000000
	key := strconv.Itoa(v)
	existingP1, existingP2, existingP3, existingP4, existingP5, existingP6, existingP7, existingP8, existingP9, existingP10, existingP11, existingP12 := splitHashVersions(s.params)
	existingC1, existingC2, existingC3, existingC4, existingC5, existingC6, existingC7, existingC8, existingC9, existingC10, existingC11, existingC12 := splitHashVersions(s.content)
	feasible := false
	for retry := 0; retry < 100; retry++ {
		seed := base + int64(v)*12345 + int64(retry)*7919
		rng := rand.New(rand.NewSource(seed))
		p := GenParams(rng, cfg, masterDur, shots, bads, logf)
		if cfg.FixedExportDurationSec > 0 && !fixedExportFeasible(masterDur, cfg.FixedExportDurationSec, cfg.Spec.OutputSpec.AudioSampleRateHz, p.FPS) {
			continue
		}
		feasible = true
		ph12, ch4 := PHashV12(p), CHashV4(p)
		if hashesConflict(p, existingP1, existingP2, existingP3, existingP4, existingP5, existingP6, existingP7, existingP8, existingP9, existingP10, existingP11, existingP12, existingC1, existingC2, existingC3, existingC4, existingC5, existingC6, existingC7, existingC8, existingC9, existingC10, existingC11, existingC12) {
			continue
		}
		s.params[key] = "v12:" + ph12
		s.content[key] = "v12:" + ch4
		existingP12[ph12] = struct{}{}
		existingC12[ch4] = struct{}{}
		if err := store.SaveJSON(filepath.Join(s.dir, "params_db.json"), s.params); err != nil {
			return nil, err
		}
		if err := store.SaveJSON(filepath.Join(s.dir, "content_db.json"), s.content); err != nil {
			return nil, err
		}
		return p, nil
	}
	if cfg.FixedExportDurationSec > 0 && !feasible {
		return nil, fmt.Errorf("%w: version %d: no feasible FPS draw in 100 attempts", duration.ErrUnachievable, v)
	}
	return nil, fmt.Errorf("版本 %d: 100 次冲突", v)
}

// Pending 未完成的版本号列表。
func (s *Store) Pending(count int) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for v := 1; v <= count; v++ {
		k := strconv.Itoa(v)
		if _, ok := s.done[k]; ok {
			continue
		}
		if _, ok := s.skipped[k]; ok {
			continue
		}
		out = append(out, v)
	}
	return out
}

func (s *Store) MarkDone(v int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strconv.Itoa(v)
	if err := store.AppendToken(filepath.Join(s.dir, "done.txt"), k); err != nil {
		return err
	}
	s.done[k] = struct{}{}
	return nil
}

func (s *Store) MarkSkipped(v int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strconv.Itoa(v)
	if err := store.AppendToken(filepath.Join(s.dir, "skipped.txt"), k); err != nil {
		return err
	}
	s.skipped[k] = struct{}{}
	return nil
}

// IsDone 查询某版本是否已完成（供 UI 展示）。
func (s *Store) IsDone(v int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.done[strconv.Itoa(v)]
	return ok
}
