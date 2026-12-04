package dedup

import (
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	jsonstore "fengshen-slicer/engine/internal/dev/store"
)

func TestGenParamsAudioTimbreColoring(t *testing.T) {
	offCfg := configfixture.FullConfig()
	offCfg.Dedup.AudioTimbre.Enabled = false // 开发版默认已开,显式关闭测零值语义
	onCfg := configfixture.FullConfig()
	onCfg.Dedup.AudioTimbre.Enabled = true
	onCfg.Dedup.DSPColoring.ReverbProbability = 1
	onCfg.Dedup.DSPColoring.ChorusProbability = 1
	onCfg.Dedup.DSPColoring.EQTiltPreset = "warm"

	off := GenParams(rand.New(rand.NewSource(42)), offCfg, 981.4, nil, nil, nil)
	if off.ReverbDelay != 0 || off.ReverbDecay != 0 || off.Chorus || off.EQTilt != "" {
		t.Fatalf("总开关关闭时着色字段必须零值: %+v", off)
	}
	on := GenParams(rand.New(rand.NewSource(42)), onCfg, 981.4, nil, nil, nil)
	if on.ReverbDelay < 40 || on.ReverbDelay > 90 || on.ReverbDecay < 0.2 || on.ReverbDecay > 0.5 {
		t.Fatalf("混响物化须在配置区间内: delay=%v decay=%v", on.ReverbDelay, on.ReverbDecay)
	}
	if !on.Chorus || on.EQTilt != "warm" {
		t.Fatalf("概率 1 时合唱与 EQ 预设必须物化: chorus=%v tilt=%q", on.Chorus, on.EQTilt)
	}
	// 追加在抽参末尾:同种子下既有字段不受扰动
	if off.PixelShift != on.PixelShift || off.Atempo != on.Atempo || !reflect.DeepEqual(off.EqGains, on.EqGains) || off.PitchSemitone != on.PitchSemitone {
		t.Fatal("着色抽参不得扰动既有字段序列")
	}
	// 概率 0 时零物化(默认已是混响 1.0/合唱 0.3/warm,须显式归零)
	zeroCfg := configfixture.FullConfig()
	zeroCfg.Dedup.AudioTimbre.Enabled = true
	zeroCfg.Dedup.DSPColoring.ReverbProbability = 0
	zeroCfg.Dedup.DSPColoring.ChorusProbability = 0
	zeroCfg.Dedup.DSPColoring.EQTiltPreset = "off"
	zero := GenParams(rand.New(rand.NewSource(42)), zeroCfg, 981.4, nil, nil, nil)
	if zero.ReverbDelay != 0 || zero.Chorus || zero.EQTilt != "" {
		t.Fatalf("概率 0 且预设 off 时不得物化: %+v", zero)
	}
}

func TestGenParamsFullMode(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "full"
	rng := rand.New(rand.NewSource(42))
	p := GenParams(rng, cfg, 981.4, nil, nil, nil)
	if p.HeadCut != 0 {
		t.Fatalf("full mode must keep the beginning, head_cut=%v", p.HeadCut)
	}
	want := 981
	if p.TargetDuration != want {
		t.Fatalf("target %d, want %d", p.TargetDuration, want)
	}
	// 文字颜色对称规则:本侧文字颜色库 + 本侧当次色带颜色
	inPool := func(c string, pool []string, barColor string) bool {
		if c == barColor {
			return true
		}
		for _, x := range pool {
			if c == x {
				return true
			}
		}
		return false
	}
	if !inPool(p.ScrollFontColor, cfg.Overlay.ScrollingText.FontColors, p.BarBottomColor) {
		t.Fatalf("scroll color %q not in pool", p.ScrollFontColor)
	}
	if !inPool(p.TopFontColor, cfg.Overlay.Title.FontColors, p.BarTopColor) {
		t.Fatalf("top color %q not in pool", p.TopFontColor)
	}
}

func TestGenParamsFPSInterp(t *testing.T) {
	base := configfixture.FullConfig()
	offCfg := *base
	offCfg.Dedup.TemporalProcessing.InterpolationProbability = 0
	offCfg.Dedup.TemporalProcessing.InterpolationMode = ""
	offCfg.Dedup.TemporalProcessing.DropProbability = 0
	onCfg := *base
	onCfg.Dedup.TemporalProcessing.InterpolationProbability = 1
	onCfg.Dedup.TemporalProcessing.InterpolationMode = "blend"
	onCfg.Dedup.TemporalProcessing.DropProbability = 0

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.FPSInterp || off.FPSInterpMode != "linear" {
		t.Fatalf("disabled interp = %v/%q, want false/linear", off.FPSInterp, off.FPSInterpMode)
	}
	if !on.FPSInterp || on.FPSInterpMode != "blend" {
		t.Fatalf("enabled interp = %v/%q, want true/blend", on.FPSInterp, on.FPSInterpMode)
	}
	off.FPSInterp, on.FPSInterp = false, false
	off.FPSInterpMode, on.FPSInterpMode = "", ""
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("tail interp draw changed existing params:\noff=%+v\non=%+v", off, on)
	}
}

func TestGenParamsFPSDrop(t *testing.T) {
	base := configfixture.FullConfig()
	offCfg := *base
	offCfg.Dedup.TemporalProcessing.DropProbability = 0
	onCfg := *base
	onCfg.Dedup.TemporalProcessing.DropProbability = 1
	onCfg.Dedup.TemporalProcessing.InterpolationProbability = 1

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.FPSDrop {
		t.Fatal("drop probability 0 must never drop")
	}
	if !on.FPSDrop {
		t.Fatal("drop probability 1 must always drop")
	}
	candidates := map[string]bool{}
	for _, c := range onCfg.Dedup.TemporalProcessing.DropCandidatesFPS {
		candidates[c] = true
	}
	if !candidates[on.FPS] {
		t.Fatalf("dropped fps %q not in drop candidates", on.FPS)
	}
	if on.FPSInterp {
		t.Fatal("drop must force interpolation off for the same version")
	}
	off.FPSDrop, on.FPSDrop = false, false
	off.FPS, on.FPS = "", ""
	on.FPSInterp = off.FPSInterp
	// glitch 时间窗依赖 FPS(dur=frames/fps 决定 T 上界),减帧改了 FPS 必然改清单,比较前一并清空
	off.BlockGlitches, on.BlockGlitches = nil, nil
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("tail drop draw changed existing params:\noff=%+v\non=%+v", off, on)
	}
}

func TestGenParamsPitch(t *testing.T) {
	base := configfixture.FullConfig()
	offCfg := *base
	offCfg.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{}
	onCfg := *base
	onCfg.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: -0.3, Max: 0.3}

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.PitchSemitone != 0 || off.Asetrate != 0 || off.Aresample != 0 {
		t.Fatalf("disabled pitch = %v/%v/%v, want all zero", off.PitchSemitone, off.Asetrate, off.Aresample)
	}
	if on.PitchSemitone < -0.3 || on.PitchSemitone > 0.3 {
		t.Fatalf("pitch %v out of configured range", on.PitchSemitone)
	}
	sr := onCfg.Spec.OutputSpec.AudioSampleRateHz
	if on.PitchSemitone == 0 {
		if on.Asetrate != 0 || on.Aresample != 0 {
			t.Fatal("zero semitone must not emit solver coefficients")
		}
	} else {
		want := math.Round(float64(sr) * math.Pow(2, on.PitchSemitone/12))
		if on.Asetrate != want || on.Aresample != sr {
			t.Fatalf("solver coefficients = %v/%v, want %v/%v", on.Asetrate, on.Aresample, want, sr)
		}
		if on.Asetrate == float64(sr) {
			t.Fatal("rounded asetrate equal to source rate must be treated as no-pitch")
		}
	}
	off.PitchSemitone, on.PitchSemitone = 0, 0
	off.Asetrate, on.Asetrate = 0, 0
	off.Aresample, on.Aresample = 0, 0
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("tail pitch draw changed existing params:\noff=%+v\non=%+v", off, on)
	}
	// 采样率未知(Spec 零值)时变调整体归零,与关闭档逐字段一致
	noSR := *base
	noSR.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{Min: -0.3, Max: 0.3}
	noSR.Spec.OutputSpec.AudioSampleRateHz = 0
	zero := GenParams(rand.New(rand.NewSource(42)), &noSR, 981.4, nil, nil, nil)
	if zero.PitchSemitone != 0 || zero.Asetrate != 0 || zero.Aresample != 0 {
		t.Fatalf("unknown sample rate must disable pitch: %v/%v/%v", zero.PitchSemitone, zero.Asetrate, zero.Aresample)
	}
	if !reflect.DeepEqual(*off, *zero) {
		t.Fatal("unknown-sample-rate params must equal disabled params field by field")
	}
}

func TestGenParamsStereoEq(t *testing.T) {
	base := configfixture.FullConfig()
	base.Dedup.AudioTimbre.Enabled = false // 本测试聚焦 stereo/eq 尾抽次序;默认开启的音色抽参会消费 rng 流,关掉防干扰
	offCfg := *base
	offCfg.Dedup.AudioAdjustment.StereoWidth = config.RangeF{}
	offCfg.Dedup.AudioAdjustment.EqGain = config.RangeF{}
	offCfg.Dedup.AudioAdjustment.EqBands = nil
	onCfg := *base

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.StereoWidth != 0 {
		t.Fatalf("disabled stereo width = %v, want 0", off.StereoWidth)
	}
	if on.StereoWidth < 0.9 || on.StereoWidth > 1.1 {
		t.Fatalf("stereo width %v out of configured range", on.StereoWidth)
	}
	if !reflect.DeepEqual(on.EqBands, []int{80, 250, 800, 2500, 8000}) {
		t.Fatalf("eq bands must follow config: %v", on.EqBands)
	}
	if len(on.EqGains) != len(on.EqBands) || len(on.EqGains) != 5 {
		t.Fatalf("eq gains must align with bands: %v", on.EqGains)
	}
	nonZero := 0
	for _, g := range on.EqGains {
		if g != 0 {
			nonZero++
			if g < -2 || g > 2 {
				t.Fatalf("eq gain %v out of configured range", g)
			}
		}
	}
	if nonZero < 2 || nonZero > 3 {
		t.Fatalf("每版须抽 2~3 个频点注入增益: %v", on.EqGains)
	}
	// 缺键兜底:eq_bands 未配置落内置默认五点;eq_gain 零区间=关闭且零 rng 消耗,
	// 关闭档与开启档其余字段逐字一致(关闭档 EqGains 全零)
	zeroGains := make([]float64, 5)
	if !reflect.DeepEqual(off.EqBands, []int{80, 250, 800, 2500, 8000}) || !reflect.DeepEqual(off.EqGains, zeroGains) {
		t.Fatalf("disabled eq = %v/%v, want builtin bands + zero gains", off.EqBands, off.EqGains)
	}
	off.StereoWidth, on.StereoWidth = 0, 0
	off.EqBands, on.EqBands = nil, nil
	off.EqGains, on.EqGains = nil, nil
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("tail stereo/eq draw changed existing params:\noff=%+v\non=%+v", off, on)
	}
	explicitEmptyCfg := *base
	explicitEmptyCfg.Dedup.AudioAdjustment.EqBands = []int{}
	explicitEmpty := GenParams(rand.New(rand.NewSource(42)), &explicitEmptyCfg, 981.4, nil, nil, nil)
	if explicitEmpty.EqBands == nil || len(explicitEmpty.EqBands) != 0 || len(explicitEmpty.EqGains) != 0 {
		t.Fatalf("显式空 eq_bands 不得回落默认五点: %v/%v", explicitEmpty.EqBands, explicitEmpty.EqGains)
	}
	// 不同版本频点选择漂移:多种子下非零频点集合不恒定
	seen := map[string]bool{}
	for seed := int64(0); seed < 40; seed++ {
		p := GenParams(rand.New(rand.NewSource(seed)), &onCfg, 981.4, nil, nil, nil)
		var key string
		for i, g := range p.EqGains {
			if g != 0 {
				key += strconv.Itoa(p.EqBands[i]) + ";"
			}
		}
		seen[key] = true
	}
	if len(seen) < 2 {
		t.Fatalf("频点选择须逐版本漂移,40 种子只见 %v", seen)
	}
}

func TestGenParamsDrift(t *testing.T) {
	base := configfixture.FullConfig()
	offCfg := *base
	offCfg.Dedup.GeometryTransform.DriftAmplitudePX = config.RangeF{}
	offCfg.Dedup.GeometryTransform.DriftSpeedPXPerSec = config.RangeF{}
	offCfg.Dedup.GeometryTransform.DriftPath = ""
	offCfg.Dedup.GeometryTransform.ZoomKeyframeRatio = config.RangeF{}
	offCfg.Dedup.GeometryTransform.ZoomEase = ""
	onCfg := *base

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.DriftAmp != 0 || off.DriftSpeed != 0 || off.ZoomKeyframe != 0 {
		t.Fatalf("关闭档应为零值: %+v", off)
	}
	if off.DriftPath != "lissajous" || off.ZoomEase != "sine" {
		t.Fatalf("空枚举应兜底 lissajous/sine: %q/%q", off.DriftPath, off.ZoomEase)
	}
	if on.DriftAmp < 0.2 || on.DriftAmp > 1.2 || on.DriftSpeed < 0.3 || on.DriftSpeed > 2.0 {
		t.Fatalf("开启档漂移幅度/速度越界: %v/%v", on.DriftAmp, on.DriftSpeed)
	}
	if on.ZoomKeyframe < 0 || on.ZoomKeyframe > 0.03 {
		t.Fatalf("开启档缩放关键帧越界: %v", on.ZoomKeyframe)
	}
	if on.DriftPhase < 0 || on.DriftPhase >= 2*math.Pi {
		t.Fatalf("初相须在 [0,2π): %v", on.DriftPhase)
	}
	// 初相每版本独立:不同种子序列相邻两次抽取不得恒等
	rng := rand.New(rand.NewSource(7))
	prev := GenParams(rng, &onCfg, 981.4, nil, nil, nil).DriftPhase
	for i := 0; i < 10; i++ {
		if next := GenParams(rng, &onCfg, 981.4, nil, nil, nil).DriftPhase; next == prev {
			t.Fatal("相邻版本初相不得相同")
		} else {
			prev = next
		}
	}
	clear := func(p *Params) {
		p.DriftAmp, p.DriftSpeed, p.DriftPhase, p.ZoomKeyframe = 0, 0, 0, 0
		p.DriftPath, p.ZoomEase = "", ""
	}
	clear(off)
	clear(on)
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("tail drift draw changed existing params:\noff=%+v\non=%+v", off, on)
	}
}

func TestGenParamsSoftGlow(t *testing.T) {
	base := configfixture.FullConfig()
	offCfg := *base
	offCfg.Dedup.SoftGlow.Probability = 0
	offCfg.Dedup.SoftGlow.BlendMode = ""
	offCfg.Dedup.SoftGlow.Implementation = ""
	onCfg := *base
	onCfg.Dedup.SoftGlow.Probability = 1

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.SoftGlow {
		t.Fatal("概率 0 必须永不启用柔光")
	}
	if !on.SoftGlow {
		t.Fatal("概率 1 必须总是启用柔光")
	}
	if off.SoftGlowMode != "softlight" || off.SoftGlowImpl != "tblend" {
		t.Fatalf("空枚举应兜底 softlight/tblend: %q/%q", off.SoftGlowMode, off.SoftGlowImpl)
	}
	if on.SoftGlowOpacity < 0.15 || on.SoftGlowOpacity > 0.3 {
		t.Fatalf("柔光不透明度越界: %v", on.SoftGlowOpacity)
	}
	if on.SoftGlowSigma < 2 || on.SoftGlowSigma > 8 {
		t.Fatalf("柔光模糊半径越界: %v", on.SoftGlowSigma)
	}
	clear := func(p *Params) {
		p.SoftGlow = false
		p.SoftGlowMode, p.SoftGlowImpl = "", ""
		p.SoftGlowOpacity, p.SoftGlowSigma = 0, 0
	}
	clear(off)
	clear(on)
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("tail soft-glow draw changed existing params:\noff=%+v\non=%+v", off, on)
	}
}

func TestGenParamsGopMeta(t *testing.T) {
	base := configfixture.FullConfig()
	offCfg := *base
	offCfg.Dedup.EncodingVariation.GopJitter = config.RangeF{}
	offCfg.Dedup.ContainerMetadata.MetadataJitter = false
	onCfg := *base
	onCfg.Dedup.EncodingVariation.GopJitter = config.RangeF{Min: 48, Max: 96}
	onCfg.Dedup.ContainerMetadata.MetadataJitter = true

	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if off.GopJitter != 0 {
		t.Fatalf("gop_jitter {0,0} 必须跟随编码器默认: %d", off.GopJitter)
	}
	if on.GopJitter < 48 || on.GopJitter > 96 {
		t.Fatalf("GOP 帧数越界: %d", on.GopJitter)
	}
	if off.MetadataJitter || off.MetaEncoder != "" || off.MetaCreation != "" {
		t.Fatalf("metadata_jitter 关闭时不得产生元数据串: %+v", off)
	}
	if !on.MetadataJitter {
		t.Fatal("metadata_jitter 开启时必须产生元数据")
	}
	if !MetaKnown(on.MetaEncoder) {
		t.Fatalf("encoder 串必须命中伪装档案池: %q", on.MetaEncoder)
	}
	if strings.Contains(strings.ToLower(on.MetaEncoder), "fengshen") || strings.Contains(strings.ToLower(MetaComment(on.MetaEncoder)), "fengshen") {
		t.Fatal("元数据不得含工具特征串")
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000000Z", on.MetaCreation); err != nil {
		t.Fatalf("creation_time 须为 ISO8601: %q (%v)", on.MetaCreation, err)
	}
	clear := func(p *Params) {
		p.GopJitter = 0
		p.MetadataJitter = false
		p.MetaEncoder, p.MetaCreation = "", ""
	}
	// DeepEqual 用 rng 消耗对齐的一对:都开 Meta(消耗相同序列),只差 GopJitter 区间
	// (ri({0,0}) 与 ri({48,96}) 均恰消耗 1 次 Intn),off.Meta=false 与 on.Meta=true
	// 消耗不对齐,其后的 genBlockGlitches 一旦抽中即分叉,不能用于全字段比对
	sameA := *base
	sameA.Dedup.ContainerMetadata.MetadataJitter = true
	sameB := *base
	sameB.Dedup.EncodingVariation.GopJitter = config.RangeF{Min: 48, Max: 96}
	sameB.Dedup.ContainerMetadata.MetadataJitter = true
	pa := GenParams(rand.New(rand.NewSource(42)), &sameA, 981.4, nil, nil, nil)
	pb := GenParams(rand.New(rand.NewSource(42)), &sameB, 981.4, nil, nil, nil)
	clear(pa)
	clear(pb)
	if !reflect.DeepEqual(pa, pb) {
		t.Fatalf("tail gop/meta draw changed existing params:\noff=%+v\non=%+v", pa, pb)
	}
}

func TestGenParamsBlockGlitch(t *testing.T) {
	base := configfixture.FullConfig()
	base.Dedup.AudioTimbre.Enabled = false // 本测试聚焦 glitch 尾抽次序;默认开启的音色抽参会消费 rng 流,关掉防干扰
	onCfg := *base
	onCfg.Dedup.BlockGlitch.Probability = 1
	onCfg.Dedup.BlockGlitch.Count = config.RangeF{Min: 6, Max: 6}
	onCfg.Dedup.BlockGlitch.Frames = config.RangeF{Min: 2, Max: 9}         // 超 3 帧上限,抽参必须钳死
	onCfg.Dedup.BlockGlitch.SizeRatio = config.RangeF{Min: 0.03, Max: 0.2} // 超 0.08 上限,抽参必须钳死
	onCfg.Dedup.BlockGlitch.Mode = "bright"

	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if len(on.BlockGlitches) != 6 {
		t.Fatalf("概率=1 时条数须等于 count 抽值: %d", len(on.BlockGlitches))
	}
	fps, err := strconv.ParseFloat(on.FPS, 64)
	if err != nil {
		t.Fatal(err)
	}
	prev := -1.0
	for i, g := range on.BlockGlitches {
		if g.Frames < 1 || g.Frames > 3 {
			t.Fatalf("glitch[%d] 持续帧数未钳制到 ≤3: %d", i, g.Frames)
		}
		if g.W > 0.08 || g.H > 0.08 {
			t.Fatalf("glitch[%d] 块边长未钳制到 ≤0.08: %v/%v", i, g.W, g.H)
		}
		if g.Mode != "bright" {
			t.Fatalf("glitch[%d] 手法须随配置: %q", i, g.Mode)
		}
		dur := float64(g.Frames) / fps
		if g.T < 0 || g.T+dur > float64(on.TargetDuration)+1e-9 {
			t.Fatalf("glitch[%d] 时间窗越界: T=%v dur=%v target=%d", i, g.T, dur, on.TargetDuration)
		}
		if g.X < 0 || g.X+g.W > 1 || g.Y < 0 || g.Y+g.H > 1 {
			t.Fatalf("glitch[%d] 块位置越界: %+v", i, g)
		}
		if g.Amp < 0.2 || g.Amp > 0.5 {
			t.Fatalf("glitch[%d] 强度须在 0.2..0.5: %v", i, g.Amp)
		}
		if g.T < prev {
			t.Fatal("清单必须按 T 稳定排序")
		}
		prev = g.T
	}

	for name, mutate := range map[string]func(*config.Config){
		"probability=0": func(c *config.Config) { c.Dedup.BlockGlitch.Probability = 0 },
		"count 零区间":     func(c *config.Config) { c.Dedup.BlockGlitch.Count = config.RangeF{} },
		"frames 零区间":    func(c *config.Config) { c.Dedup.BlockGlitch.Frames = config.RangeF{} },
		"size 零区间":      func(c *config.Config) { c.Dedup.BlockGlitch.SizeRatio = config.RangeF{} },
	} {
		cfg := *base
		mutate(&cfg)
		if got := GenParams(rand.New(rand.NewSource(42)), &cfg, 981.4, nil, nil, nil); got.BlockGlitches != nil {
			t.Fatalf("%s 必须关闭局部扰动: %+v", name, got.BlockGlitches)
		}
	}

	offCfg := *base
	offCfg.Dedup.BlockGlitch.Probability = 0
	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	on2 := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	on2.BlockGlitches = nil
	// glitch 开关改变 rng 消耗量,尾部 R8 几何/R10 色彩漂移/R12 变调/R11 立体声均衡抽参随 rng 流偏移,不参与本断言
	off.Mirror, on2.Mirror = false, false
	off.CropOffset, on2.CropOffset = [4]int{}, [4]int{}
	off.Vignette, on2.Vignette = 0, 0
	off.ExposureDrift, on2.ExposureDrift = 0, 0
	off.HueDrift, on2.HueDrift = 0, 0
	off.DriftPeriod, on2.DriftPeriod = 0, 0
	off.PitchSemitone, on2.PitchSemitone = 0, 0
	off.Asetrate, on2.Asetrate = 0, 0
	off.Aresample, on2.Aresample = 0, 0
	off.StereoWidth, on2.StereoWidth = 0, 0
	off.EqBands, on2.EqBands = nil, nil
	off.EqGains, on2.EqGains = nil, nil
	if !reflect.DeepEqual(off, on2) {
		t.Fatalf("tail glitch draw changed existing params:\noff=%+v\non=%+v", off, on2)
	}
}

func TestGenParamsConstGeometry(t *testing.T) {
	base := configfixture.FullConfig()

	onCfg := *base
	onCfg.Dedup.GeometryTransform.MirrorProbability = 1
	onCfg.Dedup.GeometryTransform.CropOffsetJitterPX = config.RangeF{Min: 4, Max: 4}
	onCfg.Dedup.Vignette.Probability = 1
	onCfg.Dedup.Vignette.Strength = config.RangeF{Min: 0.1, Max: 0.1}
	on := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	if !on.Mirror {
		t.Fatal("mirror_probability=1 必须镜像")
	}
	bases := [4]int{on.PixelShift, 0, 0, on.PixelShift}
	for i, v := range on.CropOffset {
		if v < 0 {
			t.Fatalf("CropOffset[%d] 出现负值: %d", i, v)
		}
		if d := v - bases[i]; d < -4 || d > 4 {
			t.Fatalf("CropOffset[%d]=%d 偏离基线 %d 超过 ±4", i, v, bases[i])
		}
	}
	if on.CropOffset == bases {
		t.Fatal("jitter=4 时四边不应全部停在基线(概率极低,若偶发则换种子)")
	}
	if on.Vignette != 0.1 {
		t.Fatalf("vignette 强度须抽中定值 0.1: %v", on.Vignette)
	}
	if on.RotateOverscan != onCfg.Dedup.GeometryTransform.RotationOverscanRatio {
		t.Fatalf("过扫系数须直取配置: %v", on.RotateOverscan)
	}

	offCfg := *base
	offCfg.Dedup.GeometryTransform.MirrorProbability = 0
	offCfg.Dedup.GeometryTransform.CropOffsetJitterPX = config.RangeF{}
	offCfg.Dedup.Vignette.Probability = 0
	offCfg.Dedup.GeometryTransform.RotationOverscanRatio = 0
	off := GenParams(rand.New(rand.NewSource(42)), &offCfg, 981.4, nil, nil, nil)
	if off.Mirror {
		t.Fatal("mirror_probability=0 不得镜像")
	}
	wantBase := [4]int{off.PixelShift, 0, 0, off.PixelShift}
	if off.CropOffset != wantBase {
		t.Fatalf("抖动零区间必须落在四边基线(上N/右0/下0/左N): %v", off.CropOffset)
	}
	if off.Vignette != 0 {
		t.Fatalf("vignette 概率 0 必须关闭: %v", off.Vignette)
	}
	if off.RotateOverscan != 1 {
		t.Fatalf("过扫系数 <1 必须钳到 1(关闭): %v", off.RotateOverscan)
	}

	on2 := GenParams(rand.New(rand.NewSource(42)), &onCfg, 981.4, nil, nil, nil)
	on2.Mirror, on2.CropOffset, on2.Vignette, on2.RotateOverscan = false, [4]int{}, 0, 0
	off.Mirror, off.CropOffset, off.Vignette, off.RotateOverscan = false, [4]int{}, 0, 0
	// R8 开关改变 rng 消耗量,尾部 R10 色彩漂移/R12 变调/R11 立体声均衡抽参随 rng 流偏移,不参与本断言
	off.ExposureDrift, on2.ExposureDrift = 0, 0
	off.HueDrift, on2.HueDrift = 0, 0
	off.DriftPeriod, on2.DriftPeriod = 0, 0
	off.PitchSemitone, on2.PitchSemitone = 0, 0
	off.Asetrate, on2.Asetrate = 0, 0
	off.Aresample, on2.Aresample = 0, 0
	off.StereoWidth, on2.StereoWidth = 0, 0
	off.EqBands, on2.EqBands = nil, nil
	off.EqGains, on2.EqGains = nil, nil
	if !reflect.DeepEqual(off, on2) {
		t.Fatalf("tail const-geometry draw changed existing params:\noff=%+v\non=%+v", off, on2)
	}
}

func TestGenParamsColorDrift(t *testing.T) {
	base := configfixture.FullConfig()
	base.Dedup.ColorAdjustment.ExposureDrift = config.RangeF{Min: 0.01, Max: 0.03}
	base.Dedup.ColorAdjustment.HueDriftDegrees = config.RangeF{Min: 1, Max: 3}
	base.Dedup.ColorAdjustment.DriftPeriodSec = config.RangeF{Min: 5, Max: 12}
	for seed := int64(0); seed < 200; seed++ {
		p := GenParams(rand.New(rand.NewSource(seed)), base, 981.4, nil, nil, nil)
		if p.ExposureDrift < 0.01 || p.ExposureDrift > 0.03 {
			t.Fatalf("曝光漂移越界: %v", p.ExposureDrift)
		}
		if p.HueDrift < 1 || p.HueDrift > 3 {
			t.Fatalf("色相漂移越界: %v", p.HueDrift)
		}
		if p.DriftPeriod < 5 || p.DriftPeriod > 12 {
			t.Fatalf("漂移周期越界: %v", p.DriftPeriod)
		}
	}

	short := *base
	short.Dedup.ColorAdjustment.DriftPeriodSec = config.RangeF{Min: 0.2, Max: 0.9}
	p := GenParams(rand.New(rand.NewSource(42)), &short, 981.4, nil, nil, nil)
	if p.ExposureDrift != 0 || p.HueDrift != 0 || p.DriftPeriod != 0 {
		t.Fatalf("周期 <1s 必须强制关闭漂移: %+v", p)
	}

	off := *base
	off.Dedup.ColorAdjustment.ExposureDrift = config.RangeF{}
	off.Dedup.ColorAdjustment.HueDriftDegrees = config.RangeF{}
	off.Dedup.ColorAdjustment.DriftPeriodSec = config.RangeF{}
	p = GenParams(rand.New(rand.NewSource(42)), &off, 981.4, nil, nil, nil)
	if p.ExposureDrift != 0 || p.HueDrift != 0 || p.DriftPeriod != 0 {
		t.Fatalf("零区间必须关闭漂移: %+v", p)
	}
}

func TestGenParamsBandDisabled(t *testing.T) {
	cfg := configfixture.FullConfig()
	cfg.Overlay.TopBand.Enabled = false
	cfg.Overlay.BottomBand.Enabled = false
	p := GenParams(rand.New(rand.NewSource(42)), cfg, 981.4, nil, nil, nil)
	if p.BarTopAlpha != 0 || p.BarTopHeight != 0 || p.BarBottomAlpha != 0 || p.BarBottomHeight != 0 {
		t.Fatalf("关闭色带后色带参数应为零: %+v", p)
	}
	// 色带开关不再联动文字层:层开关仍开则照常抽文案
	if p.TopText == "" || p.ScrollText == "" {
		t.Fatal("色带关闭不应影响文本层抽取")
	}
}

func TestGenParamsBandIndependent(t *testing.T) {
	cfg := configfixture.FullConfig()
	cfg.Overlay.BottomBand.Enabled = false
	p := GenParams(rand.New(rand.NewSource(42)), cfg, 981.4, nil, nil, nil)
	if p.BarTopHeight == 0 || p.TopText == "" {
		t.Fatal("上色带应正常抽取")
	}
	if p.BarBottomAlpha != 0 || p.BarBottomHeight != 0 {
		t.Fatal("下色带关闭后色带参数应为零")
	}
	// 文字层与色带解耦:下滚动层开关仍开,滚动文字照常抽取
	if p.ScrollText == "" {
		t.Fatal("下滚动层不受色带开关影响")
	}
}

func TestGenParamsLayerCombos(t *testing.T) {
	// 16 种层开关组合:层开且文案库非空→该层抽文案;层关→空串
	for mask := 0; mask < 16; mask++ {
		cfg := configfixture.FullConfig()
		cfg.Overlay.Title.TopEnabled = mask&1 != 0
		cfg.Overlay.ScrollingText.TopEnabled = mask&2 != 0
		cfg.Overlay.ScrollingText.BottomEnabled = mask&4 != 0
		cfg.Overlay.Title.BottomEnabled = mask&8 != 0
		p := GenParams(rand.New(rand.NewSource(int64(mask))), cfg, 981.4, nil, nil, nil)
		got := (p.TopText != "") != cfg.Overlay.Title.TopEnabled
		if got {
			t.Fatalf("mask=%04b 上标题文案与开关不符: %+v", mask, p)
		}
		if (p.TopScrollText != "") != cfg.Overlay.ScrollingText.TopEnabled {
			t.Fatalf("mask=%04b 上滚动文案与开关不符", mask)
		}
		if (p.ScrollText != "") != cfg.Overlay.ScrollingText.BottomEnabled {
			t.Fatalf("mask=%04b 下滚动文案与开关不符", mask)
		}
		if (p.BottomTitleText != "") != cfg.Overlay.Title.BottomEnabled {
			t.Fatalf("mask=%04b 下标题文案与开关不符", mask)
		}
		// 文案库为空:层开也抽不出文案(空串=不渲染)
		cfg.Overlay.Title.Texts = nil
		cfg.Overlay.ScrollingText.Texts = nil
		p2 := GenParams(rand.New(rand.NewSource(int64(mask))), cfg, 981.4, nil, nil, nil)
		if p2.TopText != "" || p2.TopScrollText != "" || p2.ScrollText != "" || p2.BottomTitleText != "" {
			t.Fatalf("mask=%04b 空文案库应全空串", mask)
		}
	}
	// 仅文字层组合不同的版本指纹必须不同(同种子同文案库)
	hashOf := func(mask int) string {
		cfg := configfixture.FullConfig()
		cfg.Overlay.Title.TopEnabled = mask&1 != 0
		cfg.Overlay.ScrollingText.TopEnabled = mask&2 != 0
		cfg.Overlay.ScrollingText.BottomEnabled = mask&4 != 0
		cfg.Overlay.Title.BottomEnabled = mask&8 != 0
		return PHash(GenParams(rand.New(rand.NewSource(7)), cfg, 981.4, nil, nil, nil))
	}
	if hashOf(0b0101) == hashOf(0b0111) {
		t.Fatal("上标题+下滚动 与 上标题+上滚动+下滚动 的指纹应不同")
	}
}

func TestGenParamsStackedBarHeight(t *testing.T) {
	// 顶部两层(标题+滚动)自动厚度=(标题字号+滚动字号)×[1.3,1.8]
	cfg := configfixture.FullConfig()
	cfg.Overlay.ScrollingText.TopEnabled = true
	cfg.Overlay.TopBand.AutomaticHeight = true
	cfg.Overlay.Title.FontSizePX = config.RangeF{Min: 20, Max: 20}
	cfg.Overlay.ScrollingText.FontSizePX = config.RangeF{Min: 30, Max: 30}
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 200; i++ {
		p := GenParams(rng, cfg, 981.4, nil, nil, nil)
		if p.BarTopHeight < 65 || p.BarTopHeight > 91 {
			t.Fatalf("叠层自动厚度 %d 应在 [65,91](50×1.3~1.8)", p.BarTopHeight)
		}
	}
	// 无文字层纯色带:沿用旧字号基准(上=标题字号)
	cfg.Overlay.Title.TopEnabled = false
	cfg.Overlay.ScrollingText.TopEnabled = false
	p := GenParams(rand.New(rand.NewSource(5)), cfg, 981.4, nil, nil, nil)
	if p.BarTopHeight < 26 || p.BarTopHeight > 37 {
		t.Fatalf("纯色带自动厚度 %d 应在 [26,37](20×1.3~1.8)", p.BarTopHeight)
	}
}

func TestGenParamsAutoBarHeight(t *testing.T) {
	cfg := configfixture.FullConfig()
	cfg.Overlay.TopBand.AutomaticHeight = true
	cfg.Overlay.BottomBand.AutomaticHeight = true
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 200; i++ {
		p := GenParams(rng, cfg, 981.4, nil, nil, nil)
		if p.BarTopHeight < 8 || p.BarTopHeight > 200 {
			t.Fatalf("auto 上厚度 %d 越界", p.BarTopHeight)
		}
		if p.BarBottomHeight < 8 || p.BarBottomHeight > 200 {
			t.Fatalf("auto 下厚度 %d 越界", p.BarBottomHeight)
		}
		// 厚度 = 字号 × [1.3,1.8](±1 取整容差)
		lo := int(float64(p.TopFontSize)*1.3) - 1
		hi := int(float64(p.TopFontSize)*1.8) + 2
		if p.BarTopHeight < lo || p.BarTopHeight > hi {
			t.Fatalf("auto 上厚度 %d 与字号 %d 不成比例", p.BarTopHeight, p.TopFontSize)
		}
	}
}

func TestGenParamsWindowMode(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "window"
	rng := rand.New(rand.NewSource(7))
	p := GenParams(rng, cfg, 3900, nil, nil, nil)
	if p.HeadCut < 0 || p.HeadCut > 3900-600 {
		t.Fatalf("head_cut %v out of range", p.HeadCut)
	}
	if p.TargetDuration < 600 || p.TargetDuration > 900 {
		t.Fatalf("target %d out of [600,900]", p.TargetDuration)
	}
	if float64(p.TargetDuration) > 3900-p.HeadCut {
		t.Fatal("target exceeds remaining")
	}
}

func TestGenParamsBounds(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	// 极端：概率全 1
	cfg.Dedup.ColorAdjustment.HueProbability = 1
	cfg.Dedup.ColorAdjustment.TemperatureProbability = 1
	cfg.Dedup.NoiseDisturbance.Probability = 1
	cfg.Dedup.GeometryTransform.RotationProbability = 1
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 100; i++ {
		p := GenParams(rng, cfg, 1000, nil, nil, nil)
		if !p.ColorTemp || p.NoiseStrength < 1 || p.NoiseStrength > 3 {
			t.Fatalf("prob=1 should always enable; noise strength %d out of [1,3]", p.NoiseStrength)
		}
		if p.Hue < -1.5 || p.Hue > 1.5 {
			t.Fatalf("hue %v out of range", p.Hue)
		}
		if p.Rotate < -1.2 || p.Rotate > 1.2 {
			t.Fatalf("rotate %v out of range", p.Rotate)
		}
		if p.CtTemperature < 3000 || p.CtTemperature > 8000 {
			t.Fatalf("ct temp %d out of range", p.CtTemperature)
		}
		if p.BarTopAlpha < 0.05 || p.BarTopAlpha > 0.12 {
			t.Fatalf("bar top alpha %v out of range", p.BarTopAlpha)
		}
	}
}

func TestGenParamsNoiseComponentsAndZeroStrength(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Dedup.NoiseDisturbance.Probability = 1
	cfg.Dedup.NoiseDisturbance.Strength = config.RangeF{Min: 1, Max: 1}
	cfg.Dedup.NoiseDisturbance.TemporalBucketFrames = config.RangeF{} // 三成分缺省时落内置默认
	cfg.Dedup.NoiseDisturbance.LowFrequencyShare = config.RangeF{}
	cfg.Dedup.NoiseDisturbance.HotPixelDensity = config.RangeF{}
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 20; i++ {
		p := GenParams(rng, cfg, 1000, nil, nil, nil)
		if p.NoiseStrength != 1 {
			t.Fatalf("固定强度区间应抽取 1: %d", p.NoiseStrength)
		}
		if p.NoiseTemporalBucket != 2 || p.NoiseLowfreqShare != 0.13 || p.NoiseHotDensity != 2e-4 {
			t.Fatalf("三成分兜底应为 2/0.13/2e-4: %d/%v/%v",
				p.NoiseTemporalBucket, p.NoiseLowfreqShare, p.NoiseHotDensity)
		}
	}
	// 显式区间:抽取值须在区间内
	cfg.Dedup.NoiseDisturbance.TemporalBucketFrames = config.RangeF{Min: 1, Max: 4}
	cfg.Dedup.NoiseDisturbance.LowFrequencyShare = config.RangeF{Min: 0.10, Max: 0.16}
	cfg.Dedup.NoiseDisturbance.HotPixelDensity = config.RangeF{Min: 0.0001, Max: 0.0003}
	for i := 0; i < 50; i++ {
		p := GenParams(rng, cfg, 1000, nil, nil, nil)
		if p.NoiseTemporalBucket < 1 || p.NoiseTemporalBucket > 4 {
			t.Fatalf("时间桶 %d 超出 [1,4]", p.NoiseTemporalBucket)
		}
		if p.NoiseLowfreqShare < 0.10 || p.NoiseLowfreqShare > 0.16 {
			t.Fatalf("低频占比 %v 超出 [0.10,0.16]", p.NoiseLowfreqShare)
		}
		if p.NoiseHotDensity < 0.0001 || p.NoiseHotDensity > 0.0003 {
			t.Fatalf("热像素密度 %v 超出 [1e-4,3e-4]", p.NoiseHotDensity)
		}
	}
	for _, tc := range []struct {
		name        string
		probability float64
		strength    config.RangeF
	}{
		{name: "概率为零", probability: 0, strength: config.RangeF{Min: 1, Max: 1}},
		{name: "强度区间显式为零", probability: 1, strength: config.RangeF{}},
	} {
		cfg.Dedup.NoiseDisturbance.Probability = tc.probability
		cfg.Dedup.NoiseDisturbance.Strength = tc.strength
		if p := GenParams(rng, cfg, 1000, nil, nil, nil); p.NoiseStrength != 0 ||
			p.NoiseTemporalBucket != 0 || p.NoiseLowfreqShare != 0 || p.NoiseHotDensity != 0 {
			t.Fatalf("%s不应启用噪点: %+v", tc.name, p)
		}
	}
}

func TestPHashUniqueness(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	rng := rand.New(rand.NewSource(99))
	seen := map[string]bool{}
	for i := 0; i < 10000; i++ {
		p := GenParams(rng, cfg, 981.4, nil, nil, nil)
		h := PHash(p)
		if seen[h] {
			t.Fatalf("duplicate phash at i=%d", i)
		}
		seen[h] = true
	}
}

func TestGenParamsShuffleMode(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "shuffle"
	rng := rand.New(rand.NewSource(3))
	total := 0.0
	for i := 0; i < 50; i++ {
		p := GenParams(rng, cfg, 3900, nil, nil, nil)
		if len(p.Segments) < 6 || len(p.Segments) > 12 {
			t.Fatalf("segments %d out of [6,12]", len(p.Segments))
		}
		total = 0
		for _, s := range p.Segments {
			if s.Start < 0 || s.Dur <= 0 {
				t.Fatalf("bad segment %+v", s)
			}
			if s.Start+s.Dur > 3900 {
				t.Fatalf("segment %+v exceeds master", s)
			}
			total += s.Dur
		}
		// 段长按 0.01s 量化,允许 ±0.1s 舍入漂移
		if total < float64(cfg.Master.Cropping.WindowDurationSec.Min)-0.1 || total > float64(cfg.Master.Cropping.WindowDurationSec.Max)+0.1 {
			t.Fatalf("total %v out of [%v,%v]", total, cfg.Master.Cropping.WindowDurationSec.Min, cfg.Master.Cropping.WindowDurationSec.Max)
		}
	}
}

// 微裁(R11):window 抽中多段时拆连续读窗口,交界处删 1~5 帧,输出时长守恒。
func TestGenParamsMicroCuts(t *testing.T) {
	newCfg := func(mode string) *config.Config {
		cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
		cfg.Master.Cropping.Mode = mode
		cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 2, Max: 4}
		return cfg
	}
	// window 保留既有微裁行为,仅统计成功样本校验时长与段间隙。
	for _, mode := range []string{"window"} {
		cfg := newCfg(mode)
		rng := rand.New(rand.NewSource(11))
		ok := 0
		for i := 0; i < 200; i++ {
			p := GenParams(rng, cfg, 3900.9, nil, nil, nil)
			if len(p.Segments) == 0 {
				continue
			}
			ok++
			if len(p.Segments) < 2 || len(p.Segments) > 4 {
				t.Fatalf("%s micro segments %d out of [2,4]", mode, len(p.Segments))
			}
			fps, _ := strconv.ParseFloat(p.FPS, 64)
			total := 0.0
			for j, s := range p.Segments {
				if s.Dur <= 0 || s.Start < 0 {
					t.Fatalf("%s bad micro segment %+v", mode, s)
				}
				if s.Start+s.Dur > 3900.9+1e-9 {
					t.Fatalf("%s micro segment %+v exceeds master", mode, s)
				}
				total += s.Dur
				if j == 0 {
					continue
				}
				prev := p.Segments[j-1]
				gap := s.Start - (prev.Start + prev.Dur)
				// 交界处删 1~5 帧(按 0.01s 量化):gap∈[round(1/fps,2), round(5/fps,2)],减帧候选最低 16.8fps → 上限 0.30s
				if gap < 0.02-1e-9 || gap > 0.31 || gap*fps < 0.5 || gap*fps > 6.5 {
					t.Fatalf("%s micro gap %v (fps %v) not 1~5 frames", mode, gap, fps)
				}
			}
			// 时长守恒:段时长之和 = TargetDuration(±0.1s 舍入漂移)
			if math.Abs(total-float64(p.TargetDuration)) > 0.1 {
				t.Fatalf("%s micro total %v != TargetDuration %d", mode, total, p.TargetDuration)
			}
		}
		if ok == 0 {
			t.Fatalf("%s micro cut never engaged in 200 draws", mode)
		}
	}

	// full 即使显式开启微裁也必须忽略。
	cfg := newCfg("full")
	cfg.Master.Cropping.MaxHeadTrimSec = 0
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 2, Max: 2}
	for i := 0; i < 20; i++ {
		if p := GenParams(rand.New(rand.NewSource(int64(100+i))), cfg, 3900, nil, nil, nil); len(p.Segments) != 0 {
			t.Fatal("zero slack master must abandon micro cut")
		}
	}
	// 放弃路径 2:段均值 <6s(TargetDuration 8 拆 4 段)→ 放弃
	cfg = newCfg("window")
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 8, Max: 8}
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 4, Max: 4}
	for i := 0; i < 20; i++ {
		if p := GenParams(rand.New(rand.NewSource(int64(200+i))), cfg, 3900.9, nil, nil, nil); len(p.Segments) != 0 {
			t.Fatal("avg<6s must abandon micro cut")
		}
	}

	// 关闭档 {1,1}:full/window 既不填 Segments 也不填 Transitions,零 rng 消耗
	for _, mode := range []string{"full", "window"} {
		cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
		cfg.Master.Cropping.Mode = mode
		p := GenParams(rand.New(rand.NewSource(7)), cfg, 3900.9, nil, nil, nil)
		if len(p.Segments) != 0 || len(p.Transitions) != 0 {
			t.Fatalf("%s disabled micro cut must leave Segments/Transitions nil", mode)
		}
	}

	// 与转场合并(AC7):window 转场概率 1 时每个微裁交界处都抽到转场
	cfg = newCfg("window")
	cfg.Master.Transition.Probability = 1
	cfg.Master.Transition.Kind = "fade"
	cfg.Master.Transition.Frames = config.RangeF{Min: 3, Max: 3}
	rng := rand.New(rand.NewSource(13))
	merged := 0
	for i := 0; i < 200; i++ {
		p := GenParams(rng, cfg, 3900.9, nil, nil, nil)
		if len(p.Segments) == 0 {
			continue
		}
		merged++
		if len(p.Transitions) != len(p.Segments)-1 {
			t.Fatalf("transitions %d != junctions %d", len(p.Transitions), len(p.Segments)-1)
		}
	}
	if merged == 0 {
		t.Fatal("micro+transition never engaged in 200 draws")
	}
}

// 10.5:微裁 Segments 经既有 CHash 序列化自动纳入防撞库;PHash 不升代(HeadCut/TargetDuration 不变)。
func TestMicroCutsHashInclusion(t *testing.T) {
	base := hashFixture()
	micro := hashFixture()
	micro.Segments = []Segment{{Start: 1.234, Dur: 490}, {Start: 491.274, Dur: 490}}
	micro2 := hashFixture()
	micro2.Segments = []Segment{{Start: 1.234, Dur: 490}, {Start: 491.294, Dur: 490}}
	if CHash(base) == CHash(micro) {
		t.Fatal("micro segments must change CHash")
	}
	if CHash(micro) == CHash(micro2) {
		t.Fatal("different micro cut points must give different CHash")
	}
	if PHash(base) != PHash(micro) {
		t.Fatal("PHash must not include Segments (no hash generation bump for R11)")
	}
}

func TestCHash(t *testing.T) {
	a := CHash(&Params{HeadCut: 1.23, TargetDuration: 980})
	b := CHash(&Params{HeadCut: 1.23, TargetDuration: 980})
	c := CHash(&Params{HeadCut: 1.24, TargetDuration: 980})
	if a != b {
		t.Fatal("same input should give same hash")
	}
	if a == c {
		t.Fatal("different head_cut should give different hash")
	}
	// shuffle:不同段序列给出不同哈希,同序列给出相同哈希
	s1 := &Params{Segments: []Segment{{Start: 10, Dur: 60}, {Start: 200, Dur: 70}}}
	s2 := &Params{Segments: []Segment{{Start: 200, Dur: 70}, {Start: 10, Dur: 60}}}
	s3 := &Params{Segments: []Segment{{Start: 10, Dur: 60}, {Start: 200, Dur: 70}}}
	if CHash(s1) != CHash(s3) {
		t.Fatal("same segments should give same hash")
	}
	if CHash(s1) == CHash(s2) {
		t.Fatal("different segment order should give different hash")
	}
	if CHash(s1) == a {
		t.Fatal("shuffle hash should differ from full-mode hash")
	}
}

func hashFixture() *Params {
	return &Params{
		PixelShift: 3, ScaleFactor: 1.00125, FPS: "29.97",
		FPSInterp: true, FPSInterpMode: "blend",
		Saturation: 1.01, Contrast: 0.99, Brightness: 0.001, Gamma: 1.02,
		Hue: -0.5, ColorTemp: true, CtTemperature: 5200, CtMix: 0.35,
		NoiseStrength: 2, NoiseTemporalBucket: 3, NoiseLowfreqShare: 0.13, NoiseHotDensity: 0.0002,
		Rotate: 0.15, BassGain: 0.5, TrebleGain: -0.5, Atempo: 1.0005,
		BarTopColor: "0x112233", BarTopAlpha: 0.4, BarTopHeight: 31, BarTopWidth: 100,
		BarBottomColor: "0x445566", BarBottomAlpha: 0.35, BarBottomHeight: 29, BarBottomWidth: 100,
		CRF: 27, TopText: "top", TopFontSize: 22, TopFontColor: "white",
		TopFontFile: "font-a.ttf", TopFontBold: true, TopFontStroke: 1.5, TopScrollSpeed: 90,
		ScrollFontSize: 24, ScrollFontColor: "yellow", ScrollFontFile: "font-b.ttf",
		ScrollFontBold: false, ScrollFontStroke: 1, ScrollSpeed: 120, ScrollText: "scroll",
		TopScrollText: "top-scroll", TopScrollColor: "cyan", BottomTitleText: "bottom", BottomTitleColor: "lime",
		CurvesY0: 0.01, CurvesMid: 0.51, CurvesY1: 0.99, Vibrance: 0.02, ColorbalanceStrength: 0.03,
		HeadCut: 1.234, TargetDuration: 980,
	}
}

func TestHashVersions(t *testing.T) {
	p := hashFixture()
	if got, want := PHashV1(p), "2e3a39959e303910481d540f5a8bc803"; got != want {
		t.Fatalf("PHashV1 golden changed: got %s want %s", got, want)
	}
	if got, want := CHashV1(p), "aae41828c5104ab35b9586d32a425316"; got != want {
		t.Fatalf("CHashV1 golden changed: got %s want %s", got, want)
	}
	if got, want := PHashV2(p), "36521209a1dc451493166c11ea839e86"; got != want {
		t.Fatalf("PHashV2 golden changed: got %s want %s", got, want)
	}
	if got, want := CHashV2(p), "182094a3f8105447f791d76dc4fb727a"; got != want {
		t.Fatalf("CHashV2 golden changed: got %s want %s", got, want)
	}
	p1, c1, seed := PHashV1(p), CHashV1(p), NoiseSeed(p)
	p2, c2 := PHashV2(p), CHashV2(p)
	p3, c3 := PHashV3(p), CHashV3(p)
	p4 := PHashV4(p)
	p5 := PHashV5(p)
	p6 := PHashV6(p)
	p7, c4 := PHashV7(p), CHashV4(p)
	p8 := PHashV8(p)
	p9 := PHashV9(p)
	p10 := PHashV10(p)
	p11 := PHashV11(p)
	p12 := PHashV12(p)
	if PHash(p) != p12 || CHash(p) != c4 {
		t.Fatal("current hashes must use V12/V4")
	}
	legacy := hashFixture()
	legacy.FPSInterp = false
	legacy.FPSInterpMode = "linear"
	if PHashV1(legacy) != p1 || CHashV1(legacy) != c1 {
		t.Fatal("V1 hashes must ignore interpolation fields")
	}
	if PHashV2(legacy) == p2 || CHashV2(legacy) == c2 {
		t.Fatal("V2 hashes must include interpolation fields")
	}
	drop := hashFixture()
	drop.FPSDrop = true
	drop.BlackRatio = 0.003
	drop.BlackSeed = 12345
	if PHashV2(drop) != p2 || CHashV2(drop) != c2 {
		t.Fatal("V2 hashes must ignore drop/black fields")
	}
	if PHashV3(drop) == p3 || CHashV3(drop) == c3 {
		t.Fatal("V3 hashes must include drop/black fields")
	}
	drift := hashFixture()
	drift.DriftAmp = 0.7
	drift.DriftSpeed = 1.1
	drift.DriftPath = "random_walk"
	drift.DriftPhase = 1.234
	drift.ZoomKeyframe = 0.02
	drift.ZoomEase = "ease_in_out"
	if PHashV3(drift) != p3 {
		t.Fatal("V3 hashes must ignore drift fields")
	}
	if PHashV4(drift) == p4 {
		t.Fatal("V4 hashes must include drift fields")
	}
	if NoiseSeed(drift) != seed {
		t.Fatal("drift fields must not change the GPU noise seed")
	}
	if NoiseSeed(drop) != seed {
		t.Fatal("drop/black fields must not change the GPU noise seed")
	}
	glow := hashFixture()
	glow.SoftGlow = true
	glow.SoftGlowMode = "overlay"
	glow.SoftGlowOpacity = 0.22
	glow.SoftGlowImpl = "gblur"
	glow.SoftGlowSigma = 4.5
	if PHashV4(glow) != p4 {
		t.Fatal("V4 hashes must ignore soft-glow fields")
	}
	if PHashV5(glow) == p5 {
		t.Fatal("V5 hashes must include soft-glow fields")
	}
	if NoiseSeed(glow) != seed {
		t.Fatal("soft-glow fields must not change the GPU noise seed")
	}
	gop := hashFixture()
	gop.GopJitter = 120
	gop.MetadataJitter = true
	gop.MetaEncoder = "HandBrake 1.7.3"
	gop.MetaCreation = "2025-06-01T12:00:00.000000Z"
	if PHashV5(gop) != p5 {
		t.Fatal("V5 hashes must ignore gop/meta fields")
	}
	if PHashV6(gop) == p6 {
		t.Fatal("V6 hashes must include gop/meta fields")
	}
	if NoiseSeed(gop) != seed {
		t.Fatal("gop/meta fields must not change the GPU noise seed")
	}
	trans := hashFixture()
	trans.Transitions = []Transition{{AfterSeg: 1, Kind: "dissolve", Frames: 6}}
	if PHashV6(trans) != p6 || CHashV3(trans) != c3 {
		t.Fatal("V6/CHashV3 hashes must ignore transition fields")
	}
	if PHashV7(trans) == p7 || CHashV4(trans) == c4 {
		t.Fatal("V7/CHashV4 hashes must include transition fields")
	}
	if NoiseSeed(trans) != seed {
		t.Fatal("transition fields must not change the GPU noise seed")
	}
	glitch := hashFixture()
	glitch.BlockGlitches = []BlockGlitch{{T: 3.5, Frames: 2, X: 0.1, Y: 0.2, W: 0.05, H: 0.06, Amp: 0.35, Mode: "mosaic"}}
	if PHashV7(glitch) != p7 || CHashV4(glitch) != c4 {
		t.Fatal("V7/CHashV4 hashes must ignore glitch fields")
	}
	if PHashV8(glitch) == p8 {
		t.Fatal("V8 hashes must include glitch fields")
	}
	if NoiseSeed(glitch) != seed {
		t.Fatal("glitch fields must not change the GPU noise seed")
	}
	geom := hashFixture()
	geom.Mirror = true
	geom.CropOffset = [4]int{12, 1, 0, 9}
	geom.Vignette = 0.12
	geom.RotateOverscan = 1.04
	if PHashV8(geom) != p8 || CHashV4(geom) != c4 {
		t.Fatal("V8/CHashV4 hashes must ignore mirror/crop/vignette/overscan fields")
	}
	if PHashV9(geom) == p9 {
		t.Fatal("V9 hashes must include mirror/crop/vignette/overscan fields")
	}
	if NoiseSeed(geom) != seed {
		t.Fatal("mirror/crop/vignette/overscan fields must not change the GPU noise seed")
	}
	cdrift := hashFixture()
	cdrift.ExposureDrift = 0.02
	cdrift.HueDrift = 1.5
	cdrift.DriftPeriod = 8
	if PHashV9(cdrift) != p9 || CHashV4(cdrift) != c4 {
		t.Fatal("V9/CHashV4 hashes must ignore color-drift fields")
	}
	if PHashV10(cdrift) == p10 {
		t.Fatal("V10 hashes must include color-drift fields")
	}
	if NoiseSeed(cdrift) != seed {
		t.Fatal("color-drift fields must not change the GPU noise seed")
	}
	pitch := hashFixture()
	pitch.PitchSemitone = 0.3
	pitch.Asetrate = 44872
	pitch.Aresample = 44100
	if PHashV10(pitch) != p10 || CHashV4(pitch) != c4 {
		t.Fatal("V10/CHashV4 hashes must ignore pitch fields")
	}
	if PHashV11(pitch) == p11 {
		t.Fatal("V11 hashes must include pitch fields")
	}
	if NoiseSeed(pitch) != seed {
		t.Fatal("pitch fields must not change the GPU noise seed")
	}
	stereo := hashFixture()
	stereo.StereoWidth = 1.1
	stereo.EqBands = []int{80, 250}
	stereo.EqGains = []float64{1.5, -2}
	if PHashV11(stereo) != p11 || CHashV4(stereo) != c4 {
		t.Fatal("V11/CHashV4 hashes must ignore stereo/eq fields")
	}
	if PHashV12(stereo) == p12 {
		t.Fatal("V12 hashes must include stereo/eq fields")
	}
	if NoiseSeed(stereo) != seed {
		t.Fatal("stereo/eq fields must not change the GPU noise seed")
	}
	if NoiseSeed(p) != seed {
		t.Fatal("interpolation fields must not change the GPU noise seed")
	}
	parsed, err := strconv.ParseUint(p1[:8], 16, 32)
	if err != nil || NoiseSeed(p) != uint32(parsed) {
		t.Fatalf("noise seed must equal PHashV1 prefix: %v/%d", err, parsed)
	}
}

func TestHashVersionCollisionDomains(t *testing.T) {
	p := hashFixture()
	legacy, mid, v3, v4, v5, v6, v7, v8, v9, v10, v11, current := splitHashVersions(map[string]string{
		"1":  PHashV1(p),
		"2":  "v2:" + PHashV2(p),
		"3":  "v3:" + PHashV3(p),
		"4":  "v4:" + PHashV4(p),
		"5":  "v5:" + PHashV5(p),
		"6":  "v6:" + PHashV6(p),
		"7":  "v7:" + PHashV7(p),
		"8":  "v8:" + PHashV8(p),
		"9":  "v9:" + PHashV9(p),
		"10": "v10:" + PHashV10(p),
		"11": "v11:" + PHashV11(p),
		"12": "v12:" + PHashV12(p),
	})
	if _, ok := legacy[PHashV1(p)]; !ok {
		t.Fatal("legacy unprefixed hash not classified as V1")
	}
	if _, ok := mid[PHashV2(p)]; !ok {
		t.Fatal("v2-prefixed hash not classified as V2")
	}
	if _, ok := v3[PHashV3(p)]; !ok {
		t.Fatal("v3-prefixed hash not classified as V3")
	}
	if _, ok := v4[PHashV4(p)]; !ok {
		t.Fatal("v4-prefixed hash not classified as V4")
	}
	if _, ok := v5[PHashV5(p)]; !ok {
		t.Fatal("v5-prefixed hash not classified as V5")
	}
	if _, ok := v6[PHashV6(p)]; !ok {
		t.Fatal("v6-prefixed hash not classified as V6")
	}
	if _, ok := v7[PHashV7(p)]; !ok {
		t.Fatal("v7-prefixed hash not classified as V7")
	}
	if _, ok := v8[PHashV8(p)]; !ok {
		t.Fatal("v8-prefixed hash not classified as V8")
	}
	if _, ok := v9[PHashV9(p)]; !ok {
		t.Fatal("v9-prefixed hash not classified as V9")
	}
	if _, ok := v10[PHashV10(p)]; !ok {
		t.Fatal("v10-prefixed hash not classified as V10")
	}
	if _, ok := v11[PHashV11(p)]; !ok {
		t.Fatal("v11-prefixed hash not classified as V11")
	}
	if _, ok := current[PHashV12(p)]; !ok {
		t.Fatal("v12-prefixed hash not classified as V12")
	}
	empty := map[string]struct{}{}
	cases := []struct {
		name                                                                                                                                  string
		paramsV1, paramsV2, paramsV3, paramsV4, paramsV5, paramsV6, paramsV7, paramsV8, paramsV9, paramsV10, paramsV11, paramsV12             map[string]struct{}
		contentV1, contentV2, contentV3, contentV4, contentV5, contentV6, contentV7, contentV8, contentV9, contentV10, contentV11, contentV12 map[string]struct{}
	}{
		{"legacy params", map[string]struct{}{PHashV1(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v2 params", empty, map[string]struct{}{PHashV2(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v3 params", empty, empty, map[string]struct{}{PHashV3(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v4 params", empty, empty, empty, map[string]struct{}{PHashV4(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v5 params", empty, empty, empty, empty, map[string]struct{}{PHashV5(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v6 params", empty, empty, empty, empty, empty, map[string]struct{}{PHashV6(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v7 params", empty, empty, empty, empty, empty, empty, map[string]struct{}{PHashV7(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v8 params", empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{PHashV8(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v9 params", empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{PHashV9(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v10 params", empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{PHashV10(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v11 params", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{PHashV11(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"current params", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{PHashV12(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"legacy content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV1(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v2 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV2(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v3 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV3(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v4 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV3(p): {}}, empty, empty, empty, empty, empty, empty, empty, empty},
		{"v5 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV3(p): {}}, empty, empty, empty, empty, empty, empty, empty},
		{"v6 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV3(p): {}}, empty, empty, empty, empty, empty, empty},
		{"v7 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV4(p): {}}, empty, empty, empty, empty, empty},
		{"v8 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV4(p): {}}, empty, empty, empty, empty},
		{"v9 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV4(p): {}}, empty, empty, empty},
		{"v10 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV4(p): {}}, empty, empty},
		{"v11 content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV4(p): {}}, empty},
		{"current content", empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, map[string]struct{}{CHashV4(p): {}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !hashesConflict(p, tc.paramsV1, tc.paramsV2, tc.paramsV3, tc.paramsV4, tc.paramsV5, tc.paramsV6, tc.paramsV7, tc.paramsV8, tc.paramsV9, tc.paramsV10, tc.paramsV11, tc.paramsV12, tc.contentV1, tc.contentV2, tc.contentV3, tc.contentV4, tc.contentV5, tc.contentV6, tc.contentV7, tc.contentV8, tc.contentV9, tc.contentV10, tc.contentV11, tc.contentV12) {
				t.Fatal("matching hash generation must conflict")
			}
		})
	}
	if hashesConflict(p, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty, empty) {
		t.Fatal("empty hash sets must not conflict")
	}
}

func TestStoreHashVersionPersistence(t *testing.T) {
	dir := t.TempDir()
	legacyParams := "legacy-params"
	legacyContent := "legacy-content"
	if err := jsonstore.SaveJSON(filepath.Join(dir, "params_db.json"), map[string]string{"old": legacyParams}); err != nil {
		t.Fatal(err)
	}
	if err := jsonstore.SaveJSON(filepath.Join(dir, "content_db.json"), map[string]string{"old": legacyContent}); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	p, err := s.Reserve(2, 981.4, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s.params["old"] != legacyParams || s.content["old"] != legacyContent {
		t.Fatal("legacy Store records must remain unmodified")
	}
	if s.params["2"] != "v12:"+PHashV12(p) || s.content["2"] != "v12:"+CHashV4(p) {
		t.Fatalf("new Store records must use v12 prefixes: %q/%q", s.params["2"], s.content["2"])
	}
	for _, file := range []string{"params_db.json", "content_db.json"} {
		values, err := jsonstore.LoadJSON(filepath.Join(dir, file), map[string]string{})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(values["2"], "v12:") || values["old"] == "" {
			t.Fatalf("mixed-generation persistence failed for %s: %#v", file, values)
		}
	}
	reloaded, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.params["old"] != legacyParams || reloaded.params["2"] != s.params["2"] ||
		reloaded.content["old"] != legacyContent || reloaded.content["2"] != s.content["2"] {
		t.Fatal("Store reload must preserve legacy and V2 records")
	}
}

func TestStoreReserveConcurrent(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const workers, perWorker = 8, 125
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	results := make(chan *Params, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				v := base*perWorker + i + 1
				p, err := s.Reserve(v, 981.4, cfg)
				if err != nil {
					errs <- err
					return
				}
				results <- p
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		t.Fatal(err)
	}
	seenP, seenC := map[string]bool{}, map[string]bool{}
	n := 0
	for p := range results {
		ph, ch := PHash(p), CHash(p)
		if seenP[ph] || seenC[ch] {
			t.Fatal("duplicate reserved hash")
		}
		seenP[ph] = true
		seenC[ch] = true
		n++
	}
	if n != workers*perWorker {
		t.Fatalf("reserved %d, want %d", n, workers*perWorker)
	}
}

func TestStorePendingAndResume(t *testing.T) {
	dir := t.TempDir()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	s, _ := OpenStore(dir)
	if p := s.Pending(5); len(p) != 5 {
		t.Fatalf("initial pending = %v", p)
	}
	p1, err := s.Reserve(1, 981.4, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDone(1); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSkipped(2); err != nil {
		t.Fatal(err)
	}
	_ = p1
	// 模拟重启
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pend := s2.Pending(5)
	if len(pend) != 3 || pend[0] != 3 || pend[1] != 4 || pend[2] != 5 {
		t.Fatalf("resume pending = %v", pend)
	}
	if !s2.IsDone(1) {
		t.Fatal("v1 should be done after reload")
	}
	// 已存在的哈希值不应被再次预约（1 号版本的哈希已在库中）
	if _, err := s2.Reserve(1, 981.4, cfg); err != nil {
		t.Fatal(err) // 允许覆盖自己的 key，但新哈希不得与他人冲突（由内部保证）
	}
}

// 12.4/12.5/12.6:R9 镜头级吸附。开启时段边界吸附到最近镜头边界;
// 时长越出 [segMin,segMax] 或可用区无边界 → 该段回退并记日志(9.4);
// 关闭/空清单逐字不变(9.5);吸附零 rng 消耗(后续转场清单不受影响);
// 无新增 PHash 键,CHash 由 Segments 序列化自动覆盖(12.5)。
func TestGenParamsShotAlign(t *testing.T) {
	mk := func(align bool) *config.Config {
		cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
		cfg.Master.Cropping.Mode = "shuffle"
		cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 4, Max: 4}
		cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 200, Max: 200}
		cfg.Master.ShotAlignment.ShuffleAlignShot = align
		cfg.Master.ShotAlignment.SceneThreshold = 0.3
		return cfg
	}
	// 每 10s 一个镜头边界:avg=50 → segMin=35/segMax=65,吸附后 40/50/60s 合法,70s 回退
	shots := make([]ShotBoundary, 0, 97)
	for i := 1; i <= 97; i++ {
		shots = append(shots, ShotBoundary{T: float64(i) * 10, Score: 0.5})
	}
	isBoundary := func(v float64) bool {
		for _, s := range shots {
			if math.Abs(v-s.T) < 0.051 { // round(...,2) 容差
				return true
			}
		}
		return false
	}
	snapped, reverted, draws := 0, 0, 60
	for i := 0; i < draws; i++ {
		p := GenParams(rand.New(rand.NewSource(int64(300+i))), mk(true), 981.4, shots, nil, nil)
		if len(p.Segments) == 0 {
			t.Fatal("shuffle must produce segments")
		}
		total := 0
		for _, s := range p.Segments {
			if s.Start < 0 || s.Start+s.Dur > 981.4 {
				t.Fatalf("seed %d segment %+v out of master", 300+i, s)
			}
			if isBoundary(s.Start) && isBoundary(s.Start+s.Dur) {
				snapped++
			} else {
				reverted++
			}
			total += int(s.Dur)
		}
		if total != p.TargetDuration {
			t.Fatalf("seed %d total %d != TargetDuration %d", 300+i, total, p.TargetDuration)
		}
	}
	if snapped == 0 {
		t.Fatal("no segment snapped in 60 draws")
	}
	t.Logf("snapped %d segments, reverted %d in %d draws", snapped, reverted, draws)

	// 12.5:吸附改变段边界 → CHash 变(Segments 序列化覆盖);PHash 不升代(键数由 TestHashVersions 锁定)
	off := GenParams(rand.New(rand.NewSource(42)), mk(false), 981.4, shots, nil, nil)
	on := GenParams(rand.New(rand.NewSource(42)), mk(true), 981.4, shots, nil, nil)
	if !reflect.DeepEqual(off.Transitions, on.Transitions) {
		t.Fatal("snapping must not consume rng: Transitions differ")
	}
	if CHash(off) == CHash(on) {
		t.Fatal("CHash must change when segments snap to shot boundaries")
	}

	// 9.5 零差异①:开关关闭时给不给 shots 输出逐字段一致
	offNil := GenParams(rand.New(rand.NewSource(42)), mk(false), 981.4, nil, nil, nil)
	if !reflect.DeepEqual(off, offNil) {
		t.Fatal("align=false must be identical with/without shots")
	}
	// 9.5 零差异②:开关开但清单为空 == 关闭
	onEmpty := GenParams(rand.New(rand.NewSource(42)), mk(true), 981.4, nil, nil, nil)
	if !reflect.DeepEqual(off, onEmpty) {
		t.Fatal("align=true with empty shots must equal align=false")
	}
}

// 9.4:可用区内无任何镜头边界 → 全部回退并逐段记日志,且整体输出与关闭档逐字段一致。
func TestGenParamsShotAlignFullRevert(t *testing.T) {
	mk := func(align bool) *config.Config {
		cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
		cfg.Master.Cropping.Mode = "shuffle"
		cfg.Master.ShotAlignment.ShuffleAlignShot = align
		return cfg
	}
	// 所有边界都在母带时长之外 → 每段必回退
	far := []ShotBoundary{{T: 5000, Score: 0.9}, {T: 6000, Score: 0.9}}
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	on := GenParams(rand.New(rand.NewSource(7)), mk(true), 981.4, far, nil, logf)
	off := GenParams(rand.New(rand.NewSource(7)), mk(false), 981.4, far, nil, nil)
	if len(logs) == 0 {
		t.Fatal("expected revert logs for every segment")
	}
	if !strings.Contains(logs[0], "回退") {
		t.Fatalf("revert log missing reason: %q", logs[0])
	}
	if !reflect.DeepEqual(on, off) {
		t.Fatal("full revert must equal align=false verbatim")
	}
}

// 窗口达成率回归:shuffle+吸附下总长必须落在 [WindowMin,WindowMax]。
// 旧实现按计划 t 扣配额,吸附缩段后配额被吞,生产实测 300~330 档产出 291.6s。
func TestGenSegmentsWindowAttainment(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 11, Max: 11}
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 300, Max: 330}
	cfg.Master.ShotAlignment.ShuffleAlignShot = true
	// 类生产的不规则镜头边界(2~9s 间距)铺满母带
	brng := rand.New(rand.NewSource(99))
	var shots []ShotBoundary
	for x := 4.0 + brng.Float64()*5; x < 975; x += 2.0 + brng.Float64()*7 {
		shots = append(shots, ShotBoundary{T: x, Score: 0.5})
	}
	for seed := int64(0); seed < 100; seed++ {
		p := GenParams(rand.New(rand.NewSource(seed)), cfg, 981.4, shots, nil, nil)
		total := 0.0
		for _, s := range p.Segments {
			total += s.Dur
		}
		if total < 300-0.1 || total > 330+0.1 {
			t.Fatalf("seed %d total %.2f out of [300,330], segments=%d", seed, total, len(p.Segments))
		}
	}
}

// Store 接线:SetShots 登记后 Reserve 抽参走吸附路径。
func TestStoreReserveShotAlign(t *testing.T) {
	dir := t.TempDir()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.ShotAlignment.ShuffleAlignShot = true
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	shots := make([]ShotBoundary, 0, 97)
	for i := 1; i <= 97; i++ {
		shots = append(shots, ShotBoundary{T: float64(i) * 10, Score: 0.5})
	}
	s.SetScan(shots, nil, nil)
	p, err := s.Reserve(1, 981.4, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Segments) == 0 {
		t.Fatal("shuffle reserve must produce segments")
	}
	// 至少一段两端都落在 10s 网格上(吸附生效)
	ok := false
	for _, seg := range p.Segments {
		if math.Abs(math.Mod(seg.Start, 10)) < 0.051 && math.Abs(math.Mod(seg.Start+seg.Dur, 10)) < 0.051 {
			ok = true
		}
	}
	if !ok {
		t.Fatal("no segment snapped via Store.SetShots")
	}
}

// 13.4/13.7/13.8:R2.B 帧缺陷避开。开启时段起点/终点不落入任何黑帧区间且段内黑帧累计≤预算;
// 候选失败重抽至多 8 次仍失败按末次候选出片并记日志;关闭/空清单逐字段零差异(13.8);
// 无新增 Params 标量 → PHash 不升代(键数由 TestHashVersions 锁定),避开结果由 Segments 进 CHash(13.7)。
func TestGenParamsAvoidBadFrames(t *testing.T) {
	mk := func(avoid bool) *config.Config {
		cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
		cfg.Master.Cropping.Mode = "shuffle"
		cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 4, Max: 4}
		cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 200, Max: 200}
		cfg.Master.BadFrameAvoidance.AvoidBadFrames = avoid
		return cfg
	}
	bads := []BadInterval{{Start: 400, End: 600, Kind: "black", Dur: 200}}
	intersects := func(s Segment) bool { return s.Start < 600 && s.Start+s.Dur > 400 }
	for i := 0; i < 60; i++ {
		p := GenParams(rand.New(rand.NewSource(int64(300+i))), mk(true), 981.4, nil, bads, nil)
		if len(p.Segments) == 0 {
			t.Fatal("shuffle must produce segments")
		}
		for _, s := range p.Segments {
			if intersects(s) {
				t.Fatalf("seed %d avoid on still intersects black: %+v", 300+i, s)
			}
		}
	}
	// 13.7:找一个关闭档必撞黑帧区间的种子,避开后段边界变 → CHash 变
	diffSeed := -1
	for i := 0; i < 200; i++ {
		p := GenParams(rand.New(rand.NewSource(int64(i))), mk(false), 981.4, nil, nil, nil)
		hit := false
		for _, s := range p.Segments {
			if intersects(s) {
				hit = true
				break
			}
		}
		if hit {
			diffSeed = i
			break
		}
	}
	if diffSeed < 0 {
		t.Fatal("no seed intersects black interval in 200 draws")
	}
	off := GenParams(rand.New(rand.NewSource(int64(diffSeed))), mk(false), 981.4, nil, bads, nil)
	on := GenParams(rand.New(rand.NewSource(int64(diffSeed))), mk(true), 981.4, nil, bads, nil)
	if CHash(off) == CHash(on) {
		t.Fatal("CHash must change when segments avoid black intervals")
	}
	// 13.8 零差异①:开关关闭时给不给 bads 输出逐字段一致
	offNil := GenParams(rand.New(rand.NewSource(int64(diffSeed))), mk(false), 981.4, nil, nil, nil)
	if !reflect.DeepEqual(off, offNil) {
		t.Fatal("avoid=false must be identical with/without bads")
	}
	// 13.8 零差异②:开关开但清单为空 == 关闭
	onEmpty := GenParams(rand.New(rand.NewSource(int64(diffSeed))), mk(true), 981.4, nil, nil, nil)
	if !reflect.DeepEqual(off, onEmpty) {
		t.Fatal("avoid=true with empty bads must equal avoid=false")
	}
}

// 13.4 回退:整段可用区都是黑帧时,重抽 8 次仍失败 → 按末次候选出片并逐段记日志,不 panic 不死循环。
func TestGenParamsAvoidBadFramesFallback(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 3, Max: 3}
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 60, Max: 60}
	cfg.Master.BadFrameAvoidance.AvoidBadFrames = true
	bads := []BadInterval{{Start: 0, End: 200, Kind: "black", Dur: 200}} // 整母带皆黑
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	p := GenParams(rand.New(rand.NewSource(7)), cfg, 200, nil, bads, logf)
	if len(p.Segments) == 0 {
		t.Fatal("fallback must still produce segments")
	}
	if len(logs) == 0 {
		t.Fatal("expected fallback logs")
	}
	if !strings.Contains(logs[0], "避开失败") {
		t.Fatalf("fallback log missing: %q", logs[0])
	}
}

// 13.4 单元:起点/终点入区间即拒(与预算无关);区间相交累计按预算放行;静帧不参与避开;贴边界不算入。
func TestSegBlackOK(t *testing.T) {
	bads := []BadInterval{
		{Start: 10, End: 12, Kind: "black", Dur: 2},
		{Start: 20, End: 21, Kind: "freeze", Dur: 1},
	}
	if segBlackOK(bads, 11, 5, 100) {
		t.Fatal("start inside black must fail regardless of budget")
	}
	if segBlackOK(bads, 5, 6, 100) {
		t.Fatal("end inside black must fail regardless of budget")
	}
	if segBlackOK(bads, 8, 6, 1) {
		t.Fatal("overlap 2s over budget 1s must fail")
	}
	if !segBlackOK(bads, 8, 6, 2) {
		t.Fatal("overlap 2s within budget 2s must pass")
	}
	if !segBlackOK(bads, 12, 3, 0) {
		t.Fatal("touching interval boundary must pass")
	}
	if !segBlackOK(bads, 20.5, 5, 0) {
		t.Fatal("freeze interval must not participate in avoidance")
	}
}

// 13.5 梯子助手:黑帧过滤/静态可行性/短区间剔除。
func TestAvoidLadderHelpers(t *testing.T) {
	bads := []BadInterval{
		{Start: 0, End: 2, Kind: "black", Dur: 2},
		{Start: 5, End: 5.3, Kind: "black", Dur: 0.3},
		{Start: 8, End: 9, Kind: "freeze", Dur: 1},
	}
	if got := len(BlackIntervals(bads)); got != 2 {
		t.Fatalf("BlackIntervals=%d want 2", got)
	}
	if AvoidFeasible(10, bads, 8.5) {
		t.Fatal("10-2.3=7.7 < 8.5 must be infeasible")
	}
	if !AvoidFeasible(10, bads, 7.7) {
		t.Fatal("10-2.3=7.7 >= 7.7 must be feasible")
	}
	rest, dropped := DropShortBlack(bads, 0.5)
	if dropped != 1 || len(rest) != 2 {
		t.Fatalf("DropShortBlack dropped=%d rest=%d, want 1/2", dropped, len(rest))
	}
	if !AvoidFeasible(10, rest, 8) {
		t.Fatal("dropping short black must restore feasibility")
	}
}

// 13.4 平移补救:贴区间外沿保时长,取离原起点最近者;无可行平移 ok=false。
func TestShiftOffBlack(t *testing.T) {
	bads := []BadInterval{{Start: 8, End: 10, Kind: "black", Dur: 2}}
	// 起点入区间:平移到 b.End=10(b.Start-dur=0.61 越出 lo=4)
	if s, ok := shiftOffBlack(bads, 9.11, 7.39, 0, 4, 20); !ok || s != 10 {
		t.Fatalf("shift = %v ok=%v, want 10/true", s, ok)
	}
	// 终点入区间且右侧放不下:平移到 b.Start-dur
	if s, ok := shiftOffBlack(bads, 7, 5, 0, 0, 12); !ok || s != 3 {
		t.Fatalf("shift = %v ok=%v, want 3/true", s, ok)
	}
	// 整可用区皆黑:无可行平移
	allBlack := []BadInterval{{Start: 0, End: 100, Kind: "black", Dur: 100}}
	if _, ok := shiftOffBlack(allBlack, 5, 10, 0, 0, 100); ok {
		t.Fatal("all-black master must have no feasible shift")
	}
}

func TestGenParamsFullDoesNotMicroCut(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "full"
	cfg.Master.Cropping.MaxHeadTrimSec = 12
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 4, Max: 4}
	cfg.Master.Transition.Probability = 1
	for seed := int64(0); seed < 100; seed++ {
		p := GenParams(rand.New(rand.NewSource(seed)), cfg, 3900.9, nil, nil, nil)
		if len(p.Segments) != 0 || len(p.Transitions) != 0 {
			t.Fatalf("full mode must preserve every interval, seed=%d segments=%+v", seed, p.Segments)
		}
	}
}

func TestGenParamsFullPreservesFractionalDuration(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "full"
	cfg.Master.Cropping.MaxHeadTrimSec = 12
	for _, duration := range []float64{0.04, 0.48, 1.04, 981.4} {
		p := GenParams(rand.New(rand.NewSource(42)), cfg, duration, nil, nil, nil)
		if p.HeadCut != 0 || p.FullDuration != duration || p.Duration() != duration {
			t.Fatalf("duration %v lost: head=%v full=%v actual=%v", duration, p.HeadCut, p.FullDuration, p.Duration())
		}
	}
	if got := (&Params{TargetDuration: 42}).Duration(); got != 42 {
		t.Fatalf("legacy target duration changed: %v", got)
	}
}

func TestStoreReserveFullBatch(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "full"
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for version := 1; version <= 200; version++ {
		p, err := s.Reserve(version, 0.48, cfg)
		if err != nil {
			t.Fatalf("full batch version %d: %v", version, err)
		}
		if p.HeadCut != 0 || p.Duration() != 0.48 {
			t.Fatalf("full batch changed temporal interval: %+v", p)
		}
	}
}

// ReserveWithScan 使用显式扫描产物，不读取/不污染 Store.SetScan 的共享状态。
// 多母版并发预约时，每个版本必须使用自己的 shots/bads/logf 和 masterDur。
func TestStoreReserveWithScanIsolatesSources(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 12, Max: 12}
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 200, Max: 200}
	cfg.Master.ShotAlignment.ShuffleAlignShot = true
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sharedShots := []ShotBoundary{{T: 10}, {T: 20}, {T: 30}, {T: 40}}
	s.SetScan(sharedShots, nil, nil)
	shotsA := make([]ShotBoundary, 0, 90)
	for i := 1; i <= 90; i++ {
		shotsA = append(shotsA, ShotBoundary{T: float64(i) * 10, Score: 0.5})
	}
	var logA, logB int
	var mu sync.Mutex
	var wg sync.WaitGroup
	var pA, pB *Params
	var errA, errB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		pA, errA = s.ReserveWithScan(1, 981.4, cfg, shotsA, nil, func(string, ...any) {
			mu.Lock()
			logA++
			mu.Unlock()
		})
	}()
	go func() {
		defer wg.Done()
		pB, errB = s.ReserveWithScan(2, 600.0, cfg, nil, nil, func(string, ...any) {
			mu.Lock()
			logB++
			mu.Unlock()
		})
	}()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("reserve errors: A=%v B=%v", errA, errB)
	}
	snapped := false
	for _, seg := range pA.Segments {
		if math.Abs(math.Mod(seg.Start, 10)) < 0.051 && math.Abs(math.Mod(seg.Start+seg.Dur, 10)) < 0.051 {
			snapped = true
		}
	}
	if !snapped {
		t.Fatal("source A did not snap using its own shots")
	}
	for _, seg := range pB.Segments {
		if seg.Start+seg.Dur > 600.0+0.05 {
			t.Fatalf("source B segment exceeds its own master duration: %+v", seg)
		}
	}
	_ = logA
	_ = logB
}
