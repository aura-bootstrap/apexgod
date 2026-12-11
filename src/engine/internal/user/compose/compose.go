package compose

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fengshen-slicer/engine/internal/shared/mediadur"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/shared/textimg"

	"fengshen-slicer/engine/internal/user/colorstat"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func ffpath(p string) string { return strings.ReplaceAll(p, `\`, `/`) }

// buildEqPart 拼装 eq 滤镜(yuv 域轻量,CPU/GPU 两条链共用);无生效项返回空串。
// 亮度时变漂移(R10):抽中漂移时 brightness 改逐帧正弦表达式并加 eval=frame;
// 未抽中走原静态路径,链路逐字恒等(回归零差异)。
func buildEqPart(p *dedup.Params) string {
	var eq []string
	if math.Abs(p.Saturation-1) >= 0.005 {
		eq = append(eq, "saturation="+trimFloat(p.Saturation, 4))
	}
	if math.Abs(p.Contrast-1) >= 0.005 {
		eq = append(eq, "contrast="+trimFloat(p.Contrast, 4))
	}
	expDrift := p.ExposureDrift > 0 && p.DriftPeriod >= 1
	if expDrift {
		eq = append(eq, fmt.Sprintf("brightness='%s+%s*sin(2*PI*t/%s)'",
			trimFloat(p.Brightness, 4), trimFloat(p.ExposureDrift, 4), trimFloat(p.DriftPeriod, 2)))
	} else if math.Abs(p.Brightness) >= 0.005 {
		eq = append(eq, "brightness="+trimFloat(p.Brightness, 4))
	}
	if math.Abs(p.Gamma-1) >= 0.005 {
		eq = append(eq, "gamma="+trimFloat(p.Gamma, 4))
	}
	if len(eq) == 0 {
		return ""
	}
	if expDrift {
		eq = append(eq, "eval=frame")
	}
	return "eq=" + strings.Join(eq, ":")
}

// buildSoftGlowPart 分层柔光(R4):tblend 主推(单输入混相邻帧,逗号单链直接插入);
// gblur 备选(split+gblur+blend 分号段,模糊支路 format= 对齐;段内嵌「;」后
// 调用方继续以「,」追加滤镜/以「[vout]」等收尾仍构成合法 filter_complex)。
// 未抽中(SoftGlow=false)返回空串,链路与产物逐帧恒等(回归零差异)。
func buildSoftGlowPart(p *dedup.Params) string {
	if !p.SoftGlow {
		return ""
	}
	mode := p.SoftGlowMode
	if mode == "" {
		mode = "softlight"
	}
	opacity := trimFloat(p.SoftGlowOpacity, 4)
	if p.SoftGlowImpl == "gblur" {
		return fmt.Sprintf("split[sga][sgb];[sgb]format=rgba,gblur=sigma=%s[sgblur];[sga]format=rgba[sgaf];[sgaf][sgblur]blend=all_mode=%s:all_opacity=%s",
			trimFloat(p.SoftGlowSigma, 3), mode, opacity)
	}
	return fmt.Sprintf("tblend=all_mode=%s:all_opacity=%s", mode, opacity)
}

// BuildVideoChain 视频滤镜链（裁边→缩放→fps→eq→色温/色调/噪点/旋转→上下色带）。
func BuildVideoChain(p *dedup.Params) string {
	return glitchGraphTail(p, strings.Join(buildVideoParts(p), ","))
}

// buildVideoParts 是 BuildVideoChain 的逐项形式,供流程痕迹精确计数:
// 链串内含转义逗号(如 blackFrame 的 enable 表达式),按分隔符数会数错。
func buildVideoParts(p *dedup.Params) []string {
	var vf []string
	// 音频微变速(atempo)只缩放音频时长;视频不按同一系数缩放时间轴会产生渐进性音画不同步
	// Atempo 未设置时为 0,不能拼 setpts=PTS/0(除零,与 gpuchain 同款守卫)
	if p.Atempo > 0 && math.Abs(p.Atempo-1) >= 0.0001 {
		vf = append(vf, fmt.Sprintf("setpts=PTS/%s", trimFloat(p.Atempo, 6)))
	}
	vf = append(vf, buildCropPart(p))
	sf := p.ScaleFactor
	if overscanActive(p) {
		sf *= p.RotateOverscan // 过扫放大:旋转后居中裁回,四角不留黑三角(R8.7)
	}
	// 宽度按输入 SAR 先换算为显示宽,再应用等比抖动;reset_sar=1 防止独立偶数取整
	// 重新写出非方形像素。自定义母带未经 master.Build 时也必须保持显示比例。
	vf = append(vf, fmt.Sprintf("scale=trunc(iw*sar*%s/2)*2:trunc(ih*%s/2)*2:reset_sar=1",
		strconv.FormatFloat(sf, 'f', 6, 64), strconv.FormatFloat(sf, 'f', 6, 64)))
	fpsFilter := "fps=" + p.FPS
	if p.FPSInterp {
		switch p.FPSInterpMode {
		case "blend":
			fpsFilter = "minterpolate=mi_mode=blend:fps=" + p.FPS
		case "duplicate":
			fpsFilter = "minterpolate=mi_mode=dup:fps=" + p.FPS
		case "black":
			// 黑屏帧:目标帧率靠 fps= 复制达到,抽中帧由 blackFrameFilter 在整链末尾整帧刷黑
		default: // linear 及空值兜底
			fpsFilter = "framerate=fps=" + p.FPS
		}
	}
	vf = append(vf, fpsFilter)
	if eq := buildEqPart(p); eq != "" {
		vf = append(vf, eq)
	}
	if p.Vignette > 0 {
		vf = append(vf, "vignette=angle=PI*"+trimFloat(p.Vignette, 4))
	}
	if glow := buildSoftGlowPart(p); glow != "" {
		vf = append(vf, glow)
	}
	// AA 移植:自然饱和度 + 三点曲线(全随机) + 逐源色彩平衡(与 eq 叠加)
	if math.Abs(p.Vibrance) >= 0.005 {
		vf = append(vf, "vibrance=intensity="+trimFloat(p.Vibrance, 3))
	}
	if p.CurvesY1 > 0 {
		vf = append(vf, fmt.Sprintf("curves=master='0/%s 0.5/%s 1/%s'",
			trimFloat(p.CurvesY0, 3), trimFloat(p.CurvesMid, 3), trimFloat(p.CurvesY1, 3)))
	}
	if p.ColorbalanceStrength > 0 && (p.CBR != 0 || p.CBG != 0 || p.CBB != 0) {
		vf = append(vf, colorstat.Filter(p.CBR, p.CBG, p.CBB))
	}
	if p.ColorTemp {
		vf = append(vf, fmt.Sprintf("colortemperature=temperature=%d:mix=%.2f", p.CtTemperature, p.CtMix))
	}
	// 色调时变漂移(R10):hue 的 h 表达式逐帧求值,直接拼正弦;未抽中走原静态路径
	if p.HueDrift > 0 && p.DriftPeriod >= 1 {
		vf = append(vf, fmt.Sprintf("hue=h='%s+%s*sin(2*PI*t/%s)'",
			trimFloat(p.Hue, 3), trimFloat(p.HueDrift, 3), trimFloat(p.DriftPeriod, 2)))
	} else if math.Abs(p.Hue) > 0.2 {
		vf = append(vf, "hue=h="+trimFloat(p.Hue, 3))
	}
	if p.NoiseStrength > 0 {
		// allf=t+a:时域平均噪点,近似 GPU kernel 的三成分时域相关模型;
		// 低频场/热像素仅 GPU 链有(兜底链允许简化,等价性原则见 gpuchain.go 头注)
		vf = append(vf, fmt.Sprintf("noise=alls=%d:allf=t+a", p.NoiseStrength))
	}
	if math.Abs(p.Rotate) > 0.01 {
		vf = append(vf, fmt.Sprintf("rotate=%.6f:bilinear=0", p.Rotate*3.14159/180))
	}
	if cb := overscanCropBack(p); cb != "" {
		vf = append(vf, cb)
	}
	if p.Mirror {
		// hflip 必须在 rotate 之后、色带 drawbox 与文字 overlay 之前:色带与字幕不被镜像(R8.1)
		vf = append(vf, "hflip")
	}
	vf = append(vf, buildBarParts(p)...)
	return vf
}

// glitchGraphTail 时变局部扰动的 CPU 链嵌图(任务 8.5,依赖任务 1.6 实测 enable= 可靠):
// 每个 glitch 一组 split→crop→手法→overlay 分号段,时间窗由 overlay 的
// enable='between(t,T0,T1)' 圈定(T 用输出相对秒,fps/minterpolate 之后时间轴 0 基)。
// 末段 overlay 不带输出标签,由调用点原样追加 [vimg]/[vout](所有调用点零改动);
// 零清单逐字返回 head(回归零差异)。时间窗内只改块内像素,不动时长/帧率/音频。
func glitchGraphTail(p *dedup.Params, head string) string {
	if len(p.BlockGlitches) == 0 {
		return head
	}
	fps, err := strconv.ParseFloat(p.FPS, 64)
	if err != nil || fps <= 0 {
		return head // 防御:GenParams 已保证 FPS 可解析
	}
	var b strings.Builder
	b.WriteString(head + "[g0]")
	prev := "g0"
	for i, g := range p.BlockGlitches {
		effect := "null"
		xRatio := g.X
		switch g.Mode {
		case "mosaic":
			effect = "pixelize=w=8:h=8:mode=avg"
		case "black":
			effect = "drawbox=x=0:y=0:w=iw:h=ih:color=black:t=fill"
		case "bright":
			effect = "eq=brightness=" + trimFloat(g.Amp*0.5, 2)
		case "shift":
			xRatio = g.X + g.Amp*g.W // 块副本右移 amp×块宽叠回,形成错位重影
		}
		next := ""
		if i < len(p.BlockGlitches)-1 {
			next = fmt.Sprintf("[g%d]", i+1)
		}
		fmt.Fprintf(&b, ";[%s]split[gb%d][gf%d];[gf%d]crop=w=%s*iw:h=%s*ih:x=%s*iw:y=%s*ih[gc%d];[gc%d]%s[ge%d];[gb%d][ge%d]overlay=x='%s*W':y='%s*H':enable='between(t\\,%s\\,%s)'%s",
			prev, i, i, i,
			trimFloat(g.W, 4), trimFloat(g.H, 4), trimFloat(g.X, 4), trimFloat(g.Y, 4), i,
			i, effect, i,
			i, i, trimFloat(xRatio, 4), trimFloat(g.Y, 4),
			trimFloat(g.T, 3), trimFloat(g.T+float64(g.Frames)/fps, 3), next)
		prev = fmt.Sprintf("g%d", i+1)
	}
	return b.String()
}

// buildCropPart 四边裁切(上右下左独立,含非对称,R8.5)。基线 {N,0,0,N}(N=PixelShift)
// 或零值数组时输出旧格式 crop=iw-N:ih-N:N:N,与改动前逐字一致(回归零差异);
// 任一偏离基线才输出四边独立格式。compose.go 与 gpuchain.go 两处 crop 共用本函数。
func buildCropPart(p *dedup.Params) string {
	t, r, b, l := p.CropOffset[0], p.CropOffset[1], p.CropOffset[2], p.CropOffset[3]
	if p.CropOffset == [4]int{} {
		t, r, b, l = p.PixelShift, 0, 0, p.PixelShift
	}
	if t == p.PixelShift && r == 0 && b == 0 && l == p.PixelShift {
		return fmt.Sprintf("crop=iw-%d:ih-%d:%d:%d", p.PixelShift, p.PixelShift, p.PixelShift, p.PixelShift)
	}
	return fmt.Sprintf("crop=iw-%d-%d:ih-%d-%d:%d:%d", l, r, t, b, l, t)
}

// overscanActive 旋转过扫生效条件:系数 >1 且本版确有旋转(无旋转时过扫放大+裁回
// 纯属多一次重采样,零差异原则下跳过)。
func overscanActive(p *dedup.Params) bool {
	return p.RotateOverscan > 1 && math.Abs(p.Rotate) > 0.01
}

// overscanCropBack 旋转后的居中裁回:crop 默认居中(x/y 省略),iw/ih 为过扫后的尺寸。
func overscanCropBack(p *dedup.Params) string {
	if !overscanActive(p) {
		return ""
	}
	k := trimFloat(p.RotateOverscan, 4)
	return fmt.Sprintf("crop=w='trunc(iw/%s/2)*2':h='trunc(ih/%s/2)*2'", k, k)
}

// buildBarParts 上下色带的 drawbox 半透明填充(宽度各自=画面宽 × 本侧宽度%);
// 每条色带仅在其厚度>0 且透明度>0 时生成,CPU 链与 GPU 兜底链共用。
func buildBarParts(p *dedup.Params) []string {
	var out []string
	if p.BarTopHeight > 0 && p.BarTopAlpha > 0 {
		bw := trimFloat(float64(p.BarTopWidth)/100, 2)
		out = append(out, fmt.Sprintf("drawbox=x=(iw-iw*%s)/2:y=0:w=iw*%s:h=%d:color=%s@%.2f:t=fill",
			bw, bw, p.BarTopHeight, p.BarTopColor, p.BarTopAlpha))
	}
	if p.BarBottomHeight > 0 && p.BarBottomAlpha > 0 {
		bw := trimFloat(float64(p.BarBottomWidth)/100, 2)
		out = append(out, fmt.Sprintf("drawbox=x=(iw-iw*%s)/2:y=ih-%d:w=iw*%s:h=%d:color=%s@%.2f:t=fill",
			bw, p.BarBottomHeight, bw, p.BarBottomHeight, p.BarBottomColor, p.BarBottomAlpha))
	}
	return out
}

// blackFrameFilter 黑屏帧滤镜:仅插值模式 black 且占比>0 时生成。
// 必须拼在整条视频链(含色带与文字叠加)末尾,抽中帧才是严格全黑;
// random(n+seed) 逐帧定值:同版本落点可复现,异版本由种子错开;单帧刷黑不动时长与音频。
func blackFrameFilter(p *dedup.Params) string {
	return blackFrameFilterAt(p, 0)
}

// blackFrameFilterAt frameOff>0 为 CPU 分段并行专用:每段 drawbox 的 n 从 0 重启,
// seed 追加段起始帧号后黑帧落点与整段编码逐帧一致。
func blackFrameFilterAt(p *dedup.Params, frameOff int64) string {
	if !p.FPSInterp || p.FPSInterpMode != "black" || p.BlackRatio <= 0 {
		return ""
	}
	return fmt.Sprintf("drawbox=x=0:y=0:w=iw:h=ih:color=black:t=fill:enable='lt(random(n+%d)\\,%s)'",
		int64(p.BlackSeed)+frameOff, trimFloat(p.BlackRatio, 4))
}

// TextLayer 一条待叠加的文字层:渲染成功的 PNG 路径与像素高(堆叠定位用)。PNG 空=该层不叠加。
type TextLayer struct {
	PNG    string
	Height int
}

// TextLayers 四个文字层:顶部=标题在上滚动在下,底部=滚动在上标题在下。
type TextLayers struct {
	TopTitle, TopScroll, BottomScroll, BottomTitle TextLayer
}

// Any 是否有任何文字层。
func (l TextLayers) Any() bool {
	return l.TopTitle.PNG != "" || l.TopScroll.PNG != "" || l.BottomScroll.PNG != "" || l.BottomTitle.PNG != ""
}

// PNGs 按固定顺序(上标题/上滚动/下滚动/下标题)返回启用层的 PNG,
// ffmpeg -i 输入装配与滤镜图输入索引共用同一顺序。
func (l TextLayers) PNGs() []string {
	var out []string
	for _, ly := range []TextLayer{l.TopTitle, l.TopScroll, l.BottomScroll, l.BottomTitle} {
		if ly.PNG != "" {
			out = append(out, ly.PNG)
		}
	}
	return out
}

// fitTextBars 只增高已启用的色带，容纳实际文字层及 2px 外边距/层间距。
func fitTextBars(p *dedup.Params, l TextLayers) *dedup.Params {
	q := *p
	fit := func(height int, layers ...TextLayer) int {
		if height <= 0 {
			return height
		}
		required, count := 4, 0
		for _, layer := range layers {
			if layer.PNG == "" {
				continue
			}
			required += layer.Height
			count++
		}
		if count == 0 {
			return height
		}
		if count > 1 {
			required += 2
		}
		if required > height {
			return required
		}
		return height
	}
	q.BarTopHeight = fit(q.BarTopHeight, l.TopTitle, l.TopScroll)
	q.BarBottomHeight = fit(q.BarBottomHeight, l.BottomScroll, l.BottomTitle)
	return &q
}

// topScrollY 上滚动 y:有上标题贴其下方;无标题有色带贴带下沿;皆无贴顶。
func (l TextLayers) topScrollY(p *dedup.Params) string {
	if l.TopTitle.PNG != "" {
		return strconv.Itoa(l.TopTitle.Height + 4)
	}
	if p.BarTopHeight > 0 {
		return strconv.Itoa(p.BarTopHeight - l.TopScroll.Height - 2)
	}
	return "2"
}

// bottomScrollY 下滚动 y:有色带贴带上沿(与旧版一致);无带有下标题叠其上方;皆无贴底。
func (l TextLayers) bottomScrollY(p *dedup.Params) string {
	if p.BarBottomHeight > 0 {
		return fmt.Sprintf("H-%d+2", p.BarBottomHeight)
	}
	if l.BottomTitle.PNG != "" {
		return fmt.Sprintf("H-%d", l.BottomTitle.Height+l.BottomScroll.Height+6)
	}
	return fmt.Sprintf("H-%d", l.BottomScroll.Height+2)
}

// bottomTitleY 下标题 y:恒贴底。
func (l TextLayers) bottomTitleY() string {
	return fmt.Sprintf("H-%d", l.BottomTitle.Height+2)
}

// overlayChain 按启用层拼 overlay 片段(顺序=上标题/上滚动/下滚动/下标题),
// cur=起始标签,baseIdx=首个文字 PNG 的输入索引;末段输出 vout,无层时 null 收尾。
// 标题层 TopScrollSpeed>0 时按滚动字幕同式跑马灯,否则 x=4 静止;滚动层恒跑马灯。
func overlayChain(p *dedup.Params, l TextLayers, cur string, baseIdx int) []string {
	return overlayChainAt(p, l, cur, baseIdx, 0)
}

// overlayChainAt frameOff 透传黑帧 seed 偏移(CPU 分段并行),其余与 overlayChain 一致。
func overlayChainAt(p *dedup.Params, l TextLayers, cur string, baseIdx int, frameOff int64) []string {
	type ov struct{ x, y string }
	var ovs []ov
	titleX := "4"
	if p.TopScrollSpeed > 0 {
		titleX = fmt.Sprintf("W-mod(t*%d,W+w)", p.TopScrollSpeed)
	}
	scrollX := fmt.Sprintf("W-mod(t*%d,W+w)", p.ScrollSpeed)
	if l.TopTitle.PNG != "" {
		ovs = append(ovs, ov{titleX, "2"})
	}
	if l.TopScroll.PNG != "" {
		ovs = append(ovs, ov{scrollX, l.topScrollY(p)})
	}
	if l.BottomScroll.PNG != "" {
		ovs = append(ovs, ov{scrollX, l.bottomScrollY(p)})
	}
	if l.BottomTitle.PNG != "" {
		ovs = append(ovs, ov{titleX, l.bottomTitleY()})
	}
	black := blackFrameFilterAt(p, frameOff)
	if len(ovs) == 0 {
		if black != "" {
			return []string{fmt.Sprintf("[%s]null,%s[vout]", cur, black)}
		}
		return []string{fmt.Sprintf("[%s]null[vout]", cur)}
	}
	var parts []string
	for i, o := range ovs {
		out := "vout"
		if i < len(ovs)-1 || black != "" {
			out = fmt.Sprintf("vt%d", i)
		}
		parts = append(parts, fmt.Sprintf("[%s][%d:v]overlay=x='%s':y=%s[%s]", cur, baseIdx+i, o.x, o.y, out))
		cur = out
	}
	if black != "" {
		parts = append(parts, fmt.Sprintf("[%s]%s[vout]", cur, black))
	}
	return parts
}

// BuildAudioChain 音频滤镜链（空则返回 ""）。
// R12.1 音频时间轴变换系数求解器输出端:变调(asetrate/aresample)与微变速(atempo)合并为
// 全链唯一一组 atempo(R12.3,串两套会与视频 setpts 补偿打架);视频侧 setpts=PTS/Atempo 只
// 补偿微变速部分,变调时长中性不补偿。Asetrate 已取整,补偿系数按取整值推导,时长严格守恒。
func BuildAudioChain(p *dedup.Params) string {
	return strings.Join(buildAudioParts(p), ",")
}

// buildAudioParts 是 BuildAudioChain 的逐项形式,供流程痕迹精确计数。
func buildAudioParts(p *dedup.Params) []string {
	var af []string
	pitchOn := p.Asetrate > 0 && p.Aresample > 0
	if pitchOn {
		// 变调不变速 n8.0 定式(R12.2,禁用 aresample async):前置 aresample 把任意输入率
		// 归一化到 Aresample,自定义母带采样率未知时变调量与时长仍严格成立
		af = append(af, "aresample="+strconv.Itoa(p.Aresample))
		af = append(af, "asetrate="+strconv.Itoa(int(p.Asetrate)))
		af = append(af, "aresample="+strconv.Itoa(p.Aresample))
	}
	// 全链唯一 atempo:微变速 × 变调补偿(Aresample/Asetrate=1/k_eff);
	// Atempo 未设置时为 0 按 1 计,atempo 合法域 0.5~100,不能拼 atempo=0(与视频链同口径守卫)
	audioTempo := p.Atempo
	if audioTempo <= 0 {
		audioTempo = 1
	}
	if pitchOn {
		audioTempo *= float64(p.Aresample) / p.Asetrate
	}
	if math.Abs(audioTempo-1) >= 0.0001 {
		af = append(af, "atempo="+trimFloat(audioTempo, 6))
	}
	// audio_timbre DSP 着色:混响/合唱/EQ 预设倾斜全部时长中性(不碰时间轴),
	// 位于唯一 atempo 之后、多点均衡之前;零值关闭档链串与既有逐字一致
	if p.ReverbDelay > 0 && p.ReverbDecay > 0 {
		af = append(af, "aecho=0.8:0.9:"+trimFloat(p.ReverbDelay, 1)+":"+trimFloat(p.ReverbDecay, 2))
	}
	if p.Chorus {
		af = append(af, "chorus=0.7:0.9:55:0.4:0.25:2")
	}
	switch p.EQTilt {
	case "warm":
		af = append(af, "equalizer=f=250:width_type=q:w=1:g=2.5", "equalizer=f=8000:width_type=q:w=1:g=-2.5")
	case "bright":
		af = append(af, "equalizer=f=250:width_type=q:w=1:g=-2", "equalizer=f=8000:width_type=q:w=1:g=3")
	case "radio":
		af = append(af, "highpass=f=300", "lowpass=f=3400", "equalizer=f=1000:width_type=q:w=1:g=2")
	}
	// R11 多点均衡:任一频点 |增益|≥0.5 即接管,逐频点 equalizer(q=1) 替代既有 bass/treble
	// 两固定点;|g|<0.5 的频点跳过(接管跳过逻辑)。全零时走既有路径,零差异回归由此锁定。
	eqOn := false
	for _, g := range p.EqGains {
		if math.Abs(g) >= 0.5 {
			eqOn = true
			break
		}
	}
	if eqOn {
		for i, f := range p.EqBands {
			if i >= len(p.EqGains) {
				break
			}
			if g := p.EqGains[i]; math.Abs(g) >= 0.5 {
				af = append(af, "equalizer=f="+strconv.Itoa(f)+":width_type=q:w=1:g="+trimFloat(g, 1))
			}
		}
	} else {
		if math.Abs(p.BassGain) >= 0.5 {
			af = append(af, "bass=g="+trimFloat(p.BassGain, 1)+":f=110")
		}
		if math.Abs(p.TrebleGain) >= 0.5 {
			af = append(af, "treble=g="+trimFloat(p.TrebleGain, 1)+":f=3000")
		}
	}
	// R11 立体声宽度:extrastereo m=1 为恒等点,0(未设置)与 ≈1 跳过
	if w := p.StereoWidth; w > 0 && math.Abs(w-1) >= 0.001 {
		af = append(af, "extrastereo=m="+trimFloat(w, 3))
	}
	return af
}

// BuildFilterComplex 完整 filter_complex（无任何文字层时回退为纯 vf 链）。
// 文字 PNG 输入只传实际启用的:[0:v]=母带,其后按 PNGs() 顺序排文字层 PNG。
func BuildFilterComplex(p *dedup.Params, vfStr string, layers TextLayers) (fc string, audioMapped bool) {
	afStr := BuildAudioChain(p)
	if !layers.Any() {
		if black := blackFrameFilter(p); black != "" {
			vfStr += "," + black
		}
		fc = fmt.Sprintf("[0:v]%s[vout]", vfStr)
		return fc, afStr != ""
	}
	parts := []string{fmt.Sprintf("[0:v]%s[vimg]", vfStr)}
	parts = append(parts, overlayChain(p, layers, "vimg", 1)...)
	if afStr != "" {
		parts = append(parts, fmt.Sprintf("[0:a]%s[aud]", afStr))
	}
	return strings.Join(parts, ";"), afStr != ""
}

// BuildArgs 组装完整 ffmpeg 参数。full 从头读取到 EOF;窗口模式的 -ss/-t 在 -i 前。
func BuildArgs(p *dedup.Params, cfg *config.Config, masterPath, outPath, workDir string, layers TextLayers) []string {
	inputPath := masterPath
	if len(p.Segments) > 0 {
		inputPath += ".ffconcat"
	}
	return buildArgs(p, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, masterPath, inputPath, outPath, workDir, layers)
}

// buildArgs 同 BuildArgs,但编码器/档位显式传入:RunEncode 回退 CPU 软编时换参数重组。
func buildArgs(p *dedup.Params, cfg *config.Config, codec, preset, masterPath, inputPath, outPath, workDir string, layers TextLayers) []string {
	args, _ := buildArgsWithGPU(p, cfg, codec, preset, masterPath, inputPath, outPath, workDir, layers, true)
	return args
}

// buildArgsWithGPU 第二个返回值为本次组装是否真走 GPU 色彩链(kernel 落盘成功),
// 供流程痕迹按事实记录而非按配置开关推断。
func buildArgsWithGPU(p *dedup.Params, cfg *config.Config, codec, preset, masterPath, inputPath, outPath, workDir string, layers TextLayers, allowGPUColor bool) ([]string, bool) {
	p = fitTextBars(p, layers)
	// GPU 色彩流水线:服务端下发开启且这组参数有色彩变换可搬时启用(分段模式同样可搬)。
	gpuKernel := ""
	if allowGPUColor && cfg.Encoding.GPUColorPipeline.Enabled && GPUChainable(p) {
		// 必须落在 workDir:ffmpeg 以该目录为工作目录,program_opencl 用相对文件名解析。
		// 文件名必须纯 ASCII:直接用产物名会带中文(kernel_捕蟹王-0-001.cl),
		// ffmpeg 解析滤镜参数时报 "No such file or directory"(真机实测踩到)。
		// 用产物名的哈希做后缀:既唯一(多版本并发不互相覆盖)又只含 ASCII。
		h := fnv.New32a()
		h.Write([]byte(outPath))
		gpuKernel = filepath.Join(workDir, fmt.Sprintf("kernel_%08x.cl", h.Sum32()))
		if err := os.WriteFile(gpuKernel, []byte(BuildGPUKernel(p)), 0o644); err != nil {
			gpuKernel = "" // 落盘失败即回退 CPU 链,不让出片失败
		}
	}
	if gpuKernel != "" {
		if len(p.Segments) > 0 {
			return buildGPUSegmentsArgs(p, cfg, codec, preset, inputPath, masterPath, outPath, layers, gpuKernel), true
		}
		return buildGPUArgs(p, cfg, codec, preset, masterPath, outPath, layers, gpuKernel), true
	}
	vfStr := BuildVideoChain(p)
	var head []string
	if len(p.Segments) > 0 {
		head = serialSegmentsHead(p, vfStr, inputPath, masterPath, layers)
	} else {
		fc, audioFiltered := BuildFilterComplex(p, vfStr, layers)
		head = append([]string{"-y"}, sourceInputArgs(p, masterPath)...)
		for _, png := range layers.PNGs() {
			head = append(head, "-i", ffpath(png))
		}
		head = append(head, "-filter_complex", fc, "-map", "[vout]")
		if layers.Any() {
			if audioFiltered {
				head = append(head, "-map", "[aud]")
			} else {
				head = append(head, "-map", "0:a?")
			}
		} else {
			head = append(head, "-map", "0:a?")
			if af := BuildAudioChain(p); af != "" {
				head = append(head, "-af", af)
			}
		}
	}
	return append(head, encodeTail(p, cfg, codec, preset, outPath)...), false
}

// sourceInputArgs 让 CPU/GPU 对 full 采用同一语义:不 seek、不按整数秒提前截尾。
func sourceInputArgs(p *dedup.Params, masterPath string) []string {
	if p.FullDuration > 0 {
		return []string{"-i", ffpath(masterPath)}
	}
	return []string{"-ss", trimFloat(p.HeadCut, 3),
		"-t", strconv.Itoa(p.TargetDuration), "-i", ffpath(masterPath)}
}

// chunkTiling 第 i 段(共 n 段)在输出时间轴上的 [start, start+dur):
// 段长对齐输出帧率帧格(段边界落在整帧上,接缝不吞/不重帧),末段吃舍入余量。
func chunkTiling(i, n int, totalSec, fps float64) (start, dur float64) {
	l := totalSec / float64(n)
	if fps > 0 {
		l = math.Round(l*fps) / fps
	}
	start = float64(i) * l
	if i == n-1 {
		return start, totalSec - start
	}
	return start, l
}

// buildChunkArgs CPU 软编分段并行的第 i 段参数(仅完整视频模式,分段剪辑模式
// 的 concat 清单输入无法 -ss 截段,调用方不传 chunkBuild)。
// 相位连续定式:t 类滤镜(曝光/色调漂移、glitch enable、滚动字幕 mod(t))看到的
// 时间轴必须与整段编码一致——头部注入 setpts=PTS+(start×Atempo)/TB(加在既有
// setpts=PTS/Atempo 之前,除法对加法分配后 t 恰好平移 start);段产物落盘前在
// 最终 [vout] 再 setpts=PTS-STARTPTS 归一(归一化必须晚于 overlay 链,否则滚动
// 字幕的 t 断相位);黑帧 random(n+seed) 的 n 每段从 0 重启,seed 追加段起始帧号。
func buildChunkArgs(p *dedup.Params, cfg *config.Config, codec, preset, masterPath, outPath string,
	layers TextLayers, i, n int, totalSec float64) []string {
	p = fitTextBars(p, layers)
	fps, _ := dedup.ParseFPS(p.FPS)
	atempoV := p.Atempo
	if atempoV <= 0 {
		atempoV = 1
	}
	start, dur := chunkTiling(i, n, totalSec, fps)
	inStart := start * atempoV
	if p.FullDuration <= 0 {
		inStart += p.HeadCut
	}
	inDur := dur * atempoV
	if i == n-1 {
		inDur += 0.5 // 末段放宽防舍入截尾;多读不越界(-t 超出 EOF 无害)
	}
	var frameOff int64
	if fps > 0 {
		frameOff = int64(math.Round(start * fps))
	}
	vfStr := fmt.Sprintf("setpts=PTS+%s/TB,", trimFloat(start*atempoV, 6)) + BuildVideoChain(p)
	args := []string{"-y", "-ss", trimFloat(inStart, 3), "-t", trimFloat(inDur, 3), "-i", ffpath(masterPath)}
	for _, png := range layers.PNGs() {
		args = append(args, "-i", ffpath(png))
	}
	// 音频链无 t 类滤镜,段内独立 -ss/-t 截取后归一即可(与串行分段音频定式同源)
	afStr := BuildAudioChain(p)
	if afStr != "" {
		afStr += ",asetpts=PTS-STARTPTS"
	} else {
		afStr = "asetpts=PTS-STARTPTS"
	}
	if !layers.Any() {
		if black := blackFrameFilterAt(p, frameOff); black != "" {
			vfStr += "," + black
		}
		fc := fmt.Sprintf("[0:v]%s,setpts=PTS-STARTPTS[vout]", vfStr)
		args = append(args, "-filter_complex", fc, "-map", "[vout]", "-map", "0:a?", "-af", afStr)
	} else {
		parts := []string{fmt.Sprintf("[0:v]%s[vimg]", vfStr)}
		ov := overlayChainAt(p, layers, "vimg", 1, frameOff)
		ov[len(ov)-1] = strings.TrimSuffix(ov[len(ov)-1], "[vout]") + "[vpre]"
		parts = append(parts, ov...)
		parts = append(parts, "[vpre]setpts=PTS-STARTPTS[vout]")
		if BuildAudioChain(p) != "" {
			parts = append(parts, fmt.Sprintf("[0:a]%s[aud]", afStr))
			args = append(args, "-filter_complex", strings.Join(parts, ";"), "-map", "[vout]", "-map", "[aud]")
		} else {
			args = append(args, "-filter_complex", strings.Join(parts, ";"), "-map", "[vout]", "-map", "0:a?")
		}
	}
	tail := encodeTail(p, cfg, codec, preset, outPath)
	// 分段中间产物的音频用 PCM:分段 AAC 会在每条接缝累积 ~35ms 帧量化+priming
	// 偏移(实测 3 段 +0.104s,16 段可漂 0.5s 音画错位);PCM 采样级精确,合并时
	// 一次性重编 AAC,同步误差与段数无关。-c:a 后写覆盖 encodeTail 的 aac(同名
	// 选项后者生效);-b:a 对 PCM 无害保留,合并端还从段参数里解析它做重编码率。
	tail = append(tail[:len(tail)-1], "-c:a", "pcm_s16le", tail[len(tail)-1])
	return append(args, tail...)
}

// encodeTail 编码尾段(CPU 链与两条 GPU 链共用):编码器/码控/pix_fmt/音频/容器。
func encodeTail(p *dedup.Params, cfg *config.Config, codec, preset, outPath string) []string {
	spec := cfg.Spec
	tail := ffmpeg.VideoEncoderArgs(codec, preset)
	tail = append(tail,
		"-b:v", spec.OutputSpec.VideoTargetBitrate, "-maxrate:v", spec.OutputSpec.VideoMaxBitrate, "-bufsize:v", spec.OutputSpec.VideoBufferSize)
	if ffmpeg.SupportsCRF(codec) {
		tail = append(tail, "-crf", strconv.Itoa(p.CRF))
	}
	// GOP 随机化:非零时固定本版 keyint 并关场景切换插 I 帧,否则 jitter 无效;零值完全跟随编码器默认
	if p.GopJitter > 0 {
		tail = append(tail, "-g", strconv.Itoa(p.GopJitter), "-keyint_min", strconv.Itoa(p.GopJitter), "-sc_threshold", "0")
	}
	// 容器元数据伪装:只写 tags 不动帧/样本;encoder 标签被 muxer 强制覆盖,
	// 改由出产后 mediadur.PatchEncoder 等长二进制替换;mediadur 对 mvhd/tkhd/mdhd 的声明时长
	// 改写同样不触碰 tags,三者互不冲突(R5.6)
	if p.MetadataJitter && p.MetaEncoder != "" {
		tail = append(tail, "-metadata", "creation_time="+p.MetaCreation)
		if comment := dedup.MetaComment(p.MetaEncoder); comment != "" {
			tail = append(tail, "-metadata", "comment="+comment)
		}
	}
	if spec.OutputSpec.AudioSampleRateHz > 0 {
		tail = append(tail, "-ar", strconv.Itoa(spec.OutputSpec.AudioSampleRateHz))
	}
	return append(tail,
		"-pix_fmt", ffmpeg.VideoPixelFormat(codec), "-c:a", "aac", "-b:a", spec.OutputSpec.AudioBitrate,
		"-movflags", "+faststart", ffpath(outPath))
}

// serialSegmentsHead 视频走 concat demuxer 单链顺序读分段;音频每段独立 -ss/-t 输入。
// 输入索引:0=分段清单 1..N=分段音频(仅音频),其后按 PNGs() 顺序排文字层 PNG(只传实际启用的)。
func serialSegmentsHead(p *dedup.Params, vfStr, listPath, masterPath string, layers TextLayers) []string {
	if len(p.Transitions) > 0 {
		return transitionSegmentsHead(p, vfStr, masterPath, layers)
	}
	n := len(p.Segments)
	fc := []string{}
	if layers.Any() {
		fc = append(fc, fmt.Sprintf("[0:v]select=concatdec_select,%s[vimg]", vfStr))
		fc = append(fc, overlayChain(p, layers, "vimg", n+1)...)
	} else {
		if black := blackFrameFilter(p); black != "" {
			vfStr += "," + black
		}
		fc = append(fc, fmt.Sprintf("[0:v]select=concatdec_select,%s[vout]", vfStr))
	}
	fc = append(fc, segmentsAudioChain(p)+"[aud]")
	args := []string{"-y", "-copyts", "-vsync", "0", "-segment_time_metadata", "1",
		"-f", "concat", "-safe", "0", "-i", ffpath(listPath)}
	args = append(args, segmentsAudioInputs(p, masterPath)...)
	for _, png := range layers.PNGs() {
		args = append(args, "-i", ffpath(png))
	}
	return append(args, "-filter_complex", strings.Join(fc, ";"), "-map", "[vout]", "-map", "[aud]")
}

// segmentsAudioInputs 每段一个 -ss/-t 独立输入(只取音频,视频流不解码不占资源)。
//
// 为什么不用 [0:a]aselect=concatdec_select:内置 ffmpeg(n8.0 快照)实测 aselect
// 表达式整体失效(eq(n,0) 也全放通),且 concat demuxer 不给包打 concatdec_select
// 元数据;demuxer 为视频关键帧对齐会把每段 ≤1 个 GOP 的预卷音频一并吐出,无任何
// 滤镜拦截即漏进链。atempo 把泄漏量摊进连续时间轴,产物音长多出 段数×~0.6s,
// 听感为每段边界重复/渐进音画不同步。独立输入由 demuxer 精确裁剪(±1 采样)。
func segmentsAudioInputs(p *dedup.Params, masterPath string) []string {
	var args []string
	for _, seg := range p.Segments {
		path, start, dur := seg.Input(masterPath)
		args = append(args, "-ss", trimFloat(start, 3), "-t", trimFloat(dur, 3),
			"-i", ffpath(path))
	}
	return args
}

// segmentsAudioChain 音频分支:N 路分段输入各自 asetpts 归零后由 concat 滤镜拼成连续流,
// 再接 atempo 等。asetpts 不可省:-copyts 会保留 -ss 输入的原始时间轴,concat 在其上
// 叠加偏移会把段间空隙计入时长(实测 10s 内容产出 30s 时间轴)。
func segmentsAudioChain(p *dedup.Params) string {
	var parts []string
	var cats strings.Builder
	for i := range p.Segments {
		parts = append(parts, fmt.Sprintf("[%d:a]asetpts=PTS-STARTPTS[a%d]", i+1, i))
		fmt.Fprintf(&cats, "[a%d]", i)
	}
	chain := fmt.Sprintf("%sconcat=n=%d:v=0:a=1", cats.String(), len(p.Segments))
	if af := BuildAudioChain(p); af != "" {
		chain += "," + af
	}
	parts = append(parts, chain)
	return strings.Join(parts, ";")
}

// transitionAt 交界 i 的转场(无则 nil)。
func transitionAt(p *dedup.Params, afterSeg int) *dedup.Transition {
	for i := range p.Transitions {
		if p.Transitions[i].AfterSeg == afterSeg {
			return &p.Transitions[i]
		}
	}
	return nil
}

// transitionWindows 每段实际读取窗口:转场交界后段头部前移 frames/fps 补偿
// (xfade/acrossfade 重叠吃掉 D 秒,补偿后产物总时长与无转场逐字一致)。
// 抽参已保证后段起点 ≥ D;此处仍钳 0 防御。
func transitionWindows(p *dedup.Params) []dedup.Segment {
	wins := make([]dedup.Segment, len(p.Segments))
	copy(wins, p.Segments)
	fps, err := strconv.ParseFloat(p.FPS, 64)
	if err != nil || fps <= 0 {
		return wins
	}
	for _, t := range p.Transitions {
		d := float64(t.Frames) / fps
		w := &wins[t.AfterSeg+1]
		w.Start -= d
		if w.Start < 0 {
			w.Start = 0
		}
		w.Dur += d
	}
	return wins
}

// transitionInputs 转场模式输入:每段一个 -ss/-t(音视频同窗口,窗口含补偿)。
// 输入索引:0..N-1=各段,其后按 PNGs() 顺序排文字层 PNG。
func transitionInputs(wins []dedup.Segment, masterPath string) []string {
	var args []string
	for _, w := range wins {
		path, start, dur := w.Input(masterPath)
		args = append(args, "-ss", trimFloat(start, 3), "-t", trimFloat(dur, 3), "-i", ffpath(path))
	}
	return args
}

// transitionJoinFilters 段间转场拼接图:交界处转场走 xfade(视频)+acrossfade(音频),
// 硬切走 concat;音频并入既有定式(独立 -ss/-t 输入 + asetpts 归零 + 段间拼接 +
// BuildAudioChain 收尾),不依赖 concat demuxer 元数据。输出标签 [vjoin]/[ajoin]。
func transitionJoinFilters(p *dedup.Params) string {
	fps, _ := strconv.ParseFloat(p.FPS, 64)
	var parts []string
	for i := range p.Segments {
		// settb 不可省:concat 滤镜输出时基被固定改写为 1/1000000(AVTB),源片分段输入
		// 则是容器 tbn(实测 master 1/12800);xfade 强制两侧时基一致——纯转场链侥幸
		// 两侧同为源片 tbn,一旦"硬切+转场"混合,concat 输出喂进 xfade 主输入即整图
		// 配置失败(-22,GPU 链/nvenc/mf/x264 四档同灭)。逐段统一 AVTB 后任意混合皆稳。
		parts = append(parts, fmt.Sprintf("[%d:v]setpts=PTS-STARTPTS,settb=1/1000000[v%d]", i, i))
		parts = append(parts, fmt.Sprintf("[%d:a]asetpts=PTS-STARTPTS[a%d]", i, i))
	}
	prevV, prevA := "v0", "a0"
	cum := 0.0 // 已拼接流的累计名义时长(补偿使累计值不受转场侵蚀)
	for i := 0; i+1 < len(p.Segments); i++ {
		cum += p.Segments[i].Dur
		nextV, nextA := fmt.Sprintf("x%d", i+1), fmt.Sprintf("y%d", i+1)
		if t := transitionAt(p, i); t != nil && fps > 0 {
			d := float64(t.Frames) / fps
			parts = append(parts, fmt.Sprintf("[%s][v%d]xfade=transition=%s:duration=%s:offset=%s[%s]",
				prevV, i+1, t.Kind, trimFloat(d, 3), trimFloat(cum-d, 3), nextV))
			parts = append(parts, fmt.Sprintf("[%s][a%d]acrossfade=d=%s[%s]", prevA, i+1, trimFloat(d, 3), nextA))
		} else {
			parts = append(parts, fmt.Sprintf("[%s][v%d]concat=n=2:v=1:a=0[%s]", prevV, i+1, nextV))
			parts = append(parts, fmt.Sprintf("[%s][a%d]concat=n=2:v=0:a=1[%s]", prevA, i+1, nextA))
		}
		prevV, prevA = nextV, nextA
	}
	parts = append(parts, fmt.Sprintf("[%s]null[vjoin]", prevV))
	if af := BuildAudioChain(p); af != "" {
		parts = append(parts, fmt.Sprintf("[%s]%s[ajoin]", prevA, af))
	} else {
		parts = append(parts, fmt.Sprintf("[%s]anull[ajoin]", prevA))
	}
	return strings.Join(parts, ";")
}

// transitionSegmentsHead 段间转场模式头部:concat demuxer 表达不了重叠转场,
// 改逐段独立输入 + transitionJoinFilters 拼接,拼接后走与单链一致的 vfStr/文字层。
func transitionSegmentsHead(p *dedup.Params, vfStr, masterPath string, layers TextLayers) []string {
	n := len(p.Segments)
	fc := []string{transitionJoinFilters(p)}
	if layers.Any() {
		fc = append(fc, fmt.Sprintf("[vjoin]%s[vimg]", vfStr))
		fc = append(fc, overlayChain(p, layers, "vimg", n)...)
	} else {
		if black := blackFrameFilter(p); black != "" {
			vfStr += "," + black
		}
		fc = append(fc, fmt.Sprintf("[vjoin]%s[vout]", vfStr))
	}
	args := []string{"-y"}
	args = append(args, transitionInputs(transitionWindows(p), masterPath)...)
	for _, png := range layers.PNGs() {
		args = append(args, "-i", ffpath(png))
	}
	return append(args, "-filter_complex", strings.Join(fc, ";"), "-map", "[vout]", "-map", "[ajoin]")
}

func writeSegmentList(path, masterPath string, segments []dedup.Segment) error {
	if len(segments) == 0 {
		return fmt.Errorf("串行分段清单为空")
	}
	var b strings.Builder
	b.WriteString("ffconcat version 1.0\n")
	for _, segment := range segments {
		if segment.Dur <= 0 {
			return fmt.Errorf("串行分段时长必须大于 0")
		}
		segmentPath, start, dur := segment.Input(masterPath)
		escaped := strings.ReplaceAll(ffpath(segmentPath), `'`, `'\''`)
		b.WriteString("file '" + escaped + "'\n")
		b.WriteString("inpoint " + trimFloat(start, 3) + "\n")
		b.WriteString("outpoint " + trimFloat(start+dur, 3) + "\n")
		b.WriteString("duration " + trimFloat(dur, 3) + "\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// segmentTotalFrames 分段(-copyts)模式的进度总帧数:out_time 沿用母带原始时间轴
// (负起点+跳段)不能当进度,改按帧数 = 目标时长 × fps(fps 滤镜已把输出拉成恒定帧率)。
// 非分段或 FPS 不可解析时返回 0,保持 out_time 口径。
func segmentTotalFrames(p *dedup.Params) int64 {
	if len(p.Segments) == 0 {
		return 0
	}
	fps, err := strconv.ParseFloat(p.FPS, 64)
	if err != nil || fps <= 0 {
		return 0
	}
	return int64(float64(p.TargetDuration)*fps + 0.5)
}

func trimFloat(v float64, digits int) string {
	s := strconv.FormatFloat(v, 'f', digits, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-" {
		s = "0"
	}
	return s
}

var assetsFontsDir string

// SetFontsDir points bundled font lookup at the installed assets root instead
// of exeDir/fonts.
func SetFontsDir(dir string) { assetsFontsDir = dir }

// resolveFont 解析色带字体:fontFile 非空时取字体目录下的 <fontFile>;留空或该文件
// 不存在时走 textimg.FallbackFont(内置字体目录 → env.font → 系统雅黑),与依赖检查同一口径。
// 配置期由 validate 拒绝路径分隔符。
func resolveFont(cfg *config.Config, fontFile string, onLog func(msg string)) string {
	dir := assetsFontsDir
	if fontFile != "" {
		if dir != "" {
			p := filepath.Join(dir, fontFile)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		if onLog != nil {
			onLog(fmt.Sprintf("字体 %s 不存在，回退内置默认字体", fontFile))
		}
	}
	return textimg.FallbackFont(dir, cfg.Env.Font)
}

// bitrateKbps 解析 ffmpeg 码率串(SI 后缀:k=1e3,M=1e6,无后缀=bit/s);无法解析返回 0。
func bitrateKbps(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	mul := 1.0
	switch s[len(s)-1] {
	case 'k', 'K':
		mul, s = 1e3, s[:len(s)-1]
	case 'M', 'm':
		mul, s = 1e6, s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v * mul / 1000
}

// minimumOutputMB 体积门槛:配置值是长视频的绝对下限,短片按码率折算后取较小值。
// 门槛的意图是守住 GOP 随机化导致的体积收缩(相对量),固定 MB 只在长视频上近似成立;
// 高光允许 3–900 秒,绝对门槛会把正常短片全部判失败。折算取标称的一半,只拦大幅收缩。
// codec 须传本次真正使用的编码器(trace.codec):只有码率驱动的 NVENC/MF 才能用标称
// 视频码率预测体积;libx264 被 encodeTail 加了 -crf,CRF 覆盖 -b:v(实测),体积随内容
// 浮动——静态画面 7 秒可低到 0.125MB——此时唯一恒定下限是音频码率,视频不参与折算。
// 产物有效性另由 ffprobe 校验(engine.ValidateOutput),体积门槛不承担判废职责。
// 码率或时长缺失时退回配置的绝对下限(原行为)。
func minimumOutputMB(cfg *config.Config, codec string, durationSec float64) float64 {
	floor := float64(cfg.Spec.OutputSpec.MinimumFileSizeMB)
	if floor <= 0 || durationSec <= 0 {
		return floor
	}
	kbps := bitrateKbps(cfg.Spec.OutputSpec.AudioBitrate)
	if codec != ffmpeg.CPUCodec {
		kbps += bitrateKbps(cfg.Spec.OutputSpec.VideoTargetBitrate)
	}
	if kbps <= 0 {
		return floor
	}
	if scaled := kbps * 1000 / 8 * durationSec / 1024 / 1024 * 0.5; scaled < floor {
		return scaled
	}
	return floor
}

type outputValidatorKey struct{}

type outputValidationError struct{ err error }

func (e *outputValidationError) Error() string { return e.err.Error() }
func (e *outputValidationError) Unwrap() error { return e.err }

// WithOutputValidator validates the private, fully processed file before publication.
// The callback must not retain or publish the temporary path.
func WithOutputValidator(ctx context.Context, validate func(context.Context, string) error) context.Context {
	return context.WithValue(ctx, outputValidatorKey{}, validate)
}

// IsOutputValidationError distinguishes media validation from encoding failures.
func IsOutputValidationError(err error) bool {
	var target *outputValidationError
	return errors.As(err, &target)
}

type gpuComputeGateKey struct{}

// WithGPUComputeGate 接线运行期"GPU 算力(SM)是否闲置"判定。高光选片(llama/whisper)
// 与出片并发争用 SM 时,OpenCL 色彩链据此退避到 CPU 滤镜,把 SM 让给选片;NVENC 走独立
// 编码 ASIC,不受此门影响。未接线=恒允许 GPU 色彩,传统任务行为逐字不变。
func WithGPUComputeGate(ctx context.Context, idle func() bool) context.Context {
	return context.WithValue(ctx, gpuComputeGateKey{}, idle)
}

// gpuColorAllowed 在编码回退链允许 GPU 色彩的基础上 AND 运行期 SM 门:
// 未接线恒 true;接线后 SM 饱和(idle()==false)时该版本退避 CPU 色彩链。
func gpuColorAllowed(ctx context.Context, allowGPUColor bool) bool {
	if !allowGPUColor {
		return false
	}
	if idle, _ := ctx.Value(gpuComputeGateKey{}).(func() bool); idle != nil {
		return idle()
	}
	return true
}

// linkOutput 发布硬链接步;测试可替换以注入 ErrExist 竞态。
var linkOutput = os.Link

// publishOutput atomically exposes a complete file without replacing any target.
// A hard link fails closed on filesystems that cannot provide this guarantee.
func publishOutput(ctx context.Context, temporary, target string) error {
	if validate, _ := ctx.Value(outputValidatorKey{}).(func(context.Context, string) error); validate != nil {
		if err := validate(ctx, temporary); err != nil {
			return &outputValidationError{err: err}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return linkOutput(temporary, target)
}

// uniqueOutputTarget appends -2, -3, ... before the extension when the rendered
// name is already occupied, so a reused output directory never overwrites or
// reuses another task's file name.
func uniqueOutputTarget(target string) (string, error) {
	ext := filepath.Ext(target)
	base := strings.TrimSuffix(target, ext)
	for attempt := 1; attempt <= 1000; attempt++ {
		candidate := target
		if attempt > 1 {
			candidate = fmt.Sprintf("%s-%d%s", base, attempt, ext)
		}
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("输出文件名已用尽: %s", target)
}

// publishUnique 避让重名并原子发布;硬链接 ErrExist 竞态重试,绝不覆盖既有文件。
func publishUnique(ctx context.Context, temporary, finalOutPath string) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		target, err := uniqueOutputTarget(finalOutPath)
		if err != nil {
			return "", err
		}
		if err := publishOutput(ctx, temporary, target); err != nil {
			if !errors.Is(err, os.ErrExist) {
				return "", err
			}
			continue
		}
		return target, nil
	}
	return "", fmt.Errorf("输出文件发布冲突: %s", finalOutPath)
}

// Version 生成一个版本成片。返回已验证且不覆盖既有文件的输出路径。
// batch=批次号(任务 ID),注入命名模板 {task} 占位;headless 传 "0"。
// onLog 进运行日志;onPhase 是无进度相位(预处理中/后处理中),只上版本卡不进日志、不露操作手法。
func Version(ctx context.Context, r *ffmpeg.Runner, p *dedup.Params, seq int, prefix, batch string, cfg *config.Config, masterPath, workDir string, onLog func(msg string), onPhase func(msg string), onProgress func(pct float64)) (string, error) {
	return version(ctx, r, p, seq, prefix, batch, cfg, masterPath, workDir, onLog, onPhase, onProgress, nil)
}

func VersionWithSubtitles(ctx context.Context, r *ffmpeg.Runner, p *dedup.Params, seq int, prefix, batch string, cfg *config.Config, masterPath, workDir string, onLog func(msg string), onPhase func(msg string), onProgress func(pct float64), processor *subtitleproc.Processor, sourceCues []subtitlecue.Cue) (string, error) {
	if cfg.Subtitle.Processing.Mode == "" || cfg.Subtitle.Processing.Mode == "off" {
		return Version(ctx, r, p, seq, prefix, batch, cfg, masterPath, workDir, onLog, onPhase, onProgress)
	}
	if processor == nil {
		return "", fmt.Errorf("字幕处理器为空")
	}
	return version(ctx, r, p, seq, prefix, batch, cfg, masterPath, workDir, onLog, onPhase, onProgress, &subtitleSources{processor: processor, sourceCues: sourceCues})
}

func version(ctx context.Context, r *ffmpeg.Runner, p *dedup.Params, seq int, prefix, batch string, cfg *config.Config, masterPath, workDir string, onLog func(msg string), onPhase func(msg string), onProgress func(pct float64), sources *subtitleSources) (string, error) {
	name, err := config.RenderOutName(cfg.OutName, prefix, batch, seq)
	if err != nil {
		return "", err
	}
	outDir := cfg.OutDir
	if outDir == "" {
		return "", fmt.Errorf("未设置输出目录,请先在项目页选择素材目录")
	}
	if !filepath.IsAbs(outDir) {
		// 相对路径以素材目录为根(用户规则:输出目录默认在输入目录下)
		outDir = filepath.Join(cfg.SrcDir, outDir)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	finalOutPath := filepath.Join(outDir, name)
	// Keep the container extension so FFmpeg can infer the output muxer.
	temporary, err := os.CreateTemp(outDir, ".compose-*"+filepath.Ext(name))
	if err != nil {
		return "", err
	}
	outPath := temporary.Name()
	defer os.Remove(outPath)
	if err := temporary.Close(); err != nil {
		return "", err
	}

	// 预处理段(文字渲染/色偏分析等):只报统一相位,不露具体手法
	if onPhase != nil {
		onPhase("预处理中…")
	}

	finish, err := prepareFinishPlan(ctx, r, cfg, seq, masterPath, outPath)
	if err != nil {
		return "", err
	}
	encodeProgress := onProgress
	if finish != nil && onProgress != nil {
		encodeProgress = func(pct float64) { onProgress(pct * 0.7) }
	}

	// 文字渲染:四条独立文字层(上标题/上滚动/下滚动/下标题),开关关闭时对应文案已抽为空串直接跳过;
	// 单层渲染失败只降级该层(其余层不受影响)。
	// 样式按类共享:标题类(上/下标题)用 TopFont*,滚动类(上/下滚动)用 ScrollFont*。
	layers := TextLayers{}
	renderTitle := func(text, colorHex, png, label string) TextLayer {
		if text == "" {
			return TextLayer{}
		}
		fontPath := resolveFont(cfg, p.TopFontFile, onLog)
		_, h, err := textimg.Render(text, p.TopFontSize, textimg.ParseColor(colorHex), fontPath, png, p.TopFontBold, p.TopFontStroke)
		if err != nil {
			if onLog != nil {
				onLog(fmt.Sprintf("%s文字渲染失败(%v)，本版本不叠加%s", label, err, label))
			}
			return TextLayer{}
		}
		return TextLayer{PNG: png, Height: h}
	}
	renderScroll := func(text, colorHex, png, label string) TextLayer {
		if text == "" {
			return TextLayer{}
		}
		fontPath := resolveFont(cfg, p.ScrollFontFile, onLog)
		_, h, err := textimg.Render(text, p.ScrollFontSize, textimg.ParseColor(colorHex), fontPath, png, p.ScrollFontBold, p.ScrollFontStroke)
		if err != nil {
			if onLog != nil {
				onLog(fmt.Sprintf("%s文字渲染失败(%v)，本版本不叠加%s", label, err, label))
			}
			return TextLayer{}
		}
		return TextLayer{PNG: png, Height: h}
	}
	layers.TopTitle = renderTitle(p.TopText, p.TopFontColor, filepath.Join(workDir, fmt.Sprintf("text_toptitle_%d.png", seq)), "上标题")
	layers.TopScroll = renderScroll(p.TopScrollText, p.TopScrollColor, filepath.Join(workDir, fmt.Sprintf("text_topscroll_%d.png", seq)), "上滚动")
	layers.BottomScroll = renderScroll(p.ScrollText, p.ScrollFontColor, filepath.Join(workDir, fmt.Sprintf("text_botscroll_%d.png", seq)), "下滚动")
	layers.BottomTitle = renderTitle(p.BottomTitleText, p.BottomTitleColor, filepath.Join(workDir, fmt.Sprintf("text_bottitle_%d.png", seq)), "下标题")

	if sources != nil {
		p, masterPath, err = sources.prepare(ctx, r, p, seq, cfg, masterPath, workDir, finish, layers)
		if err != nil {
			return "", err
		}
	}

	// 逐源色彩平衡:分析母带平均色×本版本强度,注入 p 供滤镜链使用(失败则跳过)
	if p.ColorbalanceStrength > 0 {
		if rgb, err := colorstat.Cached(ctx, r, masterPath); err == nil {
			p.CBR, p.CBG, p.CBB = rgb.Compensation(p.ColorbalanceStrength)
		} else if onLog != nil {
			onLog(fmt.Sprintf("源色偏分析失败(%v)，跳过色彩平衡", err))
		}
	}

	// 流程痕迹在色彩平衡注入之后起算:colorbalance 滤镜是否入链取决于刚注入的 CBR/CBG/CBB。
	trace := &stageTrace{
		clipMode:                  cfg.Master.Cropping.Mode,
		traditionalEditingSkipped: traditionalEditingSkipped(ctx),
		videoParts:                len(buildVideoParts(p)),
		audioParts:                len(buildAudioParts(p)),
		videoChain:                BuildVideoChain(p),
		audioChain:                BuildAudioChain(p),
		textRendered:              len(layers.PNGs()),
	}
	for _, text := range []string{p.TopText, p.TopScrollText, p.ScrollText, p.BottomTitleText} {
		if text != "" {
			trace.textRequested++
		}
	}
	if finish != nil {
		trace.bookendIntro = finish.intro != nil
		trace.bookendOutro = finish.outro != nil
		trace.template = finish.template != ""
	}

	inputPath := masterPath
	if len(p.Segments) > 0 {
		inputPath = filepath.Join(workDir, fmt.Sprintf("segments_%d.ffconcat", seq))
		if err := writeSegmentList(inputPath, masterPath, p.Segments); err != nil {
			return "", err
		}
		defer os.Remove(inputPath)
	}

	// 参数组装走闭包:编码器回退与 OpenCL 色彩链回退均按当前状态重组。
	// SM 门(仅高光选片并发时接线)在每次重组时实时判定:SM 饱和则该版本退避 CPU 色彩。
	build := func(codec, preset string, allowGPUColor bool) []string {
		args, gpuColor := buildArgsWithGPU(p, cfg, codec, preset, masterPath, inputPath, outPath, workDir, layers, gpuColorAllowed(ctx, allowGPUColor))
		// 回退梯子每次重组都覆盖:留下的是最终成功那次的编码器与色彩路径。
		trace.codec, trace.gpuColor = codec, gpuColor
		return args
	}
	// CPU 软编分段并行(仅完整视频模式;分段剪辑模式的 concat 清单输入无法 -ss 截段)。
	// 分段链固定走 CPU 滤镜:OpenCL kernel 每段重写同名片会互踩,且段进程并发时
	// GPU 色彩卸载收益有限。
	var chunkBuild ffmpeg.ChunkBuild
	if len(p.Segments) == 0 {
		chunkBuild = func(codec, preset string, i, n int, totalSec float64, chunkOut string) []string {
			// 只有 RunEncode 真决定分段才会调用本闭包,据此记录事实而非"可以分段"。
			trace.chunked, trace.chunks = true, n
			return buildChunkArgs(p, cfg, codec, preset, masterPath, chunkOut, layers, i, n, totalSec)
		}
	}
	// 去敏:裁剪区间/fps/crf/文案/颜色等配置参数不进运行日志(仅作进度展示);
	// 调试细节仍可从 workdir 的 ffmpeg_last.log 反推
	timeout := cfg.Encoding.Encoder.TimeoutSec
	if timeout <= 0 {
		timeout = 1800
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	stderrFile := filepath.Join(workDir, "ffmpeg_last.log")
	// RunEncode 先在 GPU 色彩路径失败时关闭 OpenCL 链原编码器重试，再走硬编降级；失败仍清产物。
	if err := r.RunEncode(tctx, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, build, chunkBuild,
		p.Duration(), segmentTotalFrames(p), encodeProgress, stderrFile, outPath, onLog); err != nil {
		os.Remove(outPath)
		return "", err
	}
	if finish != nil {
		if onPhase != nil {
			onPhase("融合与首尾拼接中…")
		}
		finishProgress := func(pct float64) {
			if onProgress != nil {
				onProgress(0.7 + pct*0.3)
			}
		}
		if err := finish.apply(tctx, r, p, cfg, outPath, workDir, onLog, finishProgress); err != nil {
			os.Remove(outPath)
			return "", err
		}
	}
	st, err := os.Stat(outPath)
	if err != nil {
		return "", fmt.Errorf("产物缺失: %v", err)
	}
	sizeMB := float64(st.Size()) / 1024 / 1024
	if minMB := minimumOutputMB(cfg, trace.codec, p.Duration()); sizeMB < minMB {
		os.Remove(outPath)
		return "", fmt.Errorf("产物过小 (%.1fMB < %.1fMB)", sizeMB, minMB)
	}
	// 容器元数据伪装(R5.4):encoder 标签被 muxer 强制写成 Lavf 版本串,
	// 出产后等长二进制替换;失败视同版本失败:删除产物,不把未伪装的视频遗留在输出目录。
	// 与下方声明时长改写操作不同 box(tags vs mvhd/tkhd/mdhd),互不冲突(R5.6)。
	if p.MetadataJitter && p.MetaEncoder != "" {
		if err := mediadur.PatchEncoder(outPath, p.MetaEncoder); err != nil {
			os.Remove(outPath)
			return "", fmt.Errorf("encoder 标签改写失败: %v", err)
		}
		trace.metaJitter = true
	}
	// 容器声明时长改写(去重):每版本在 [下限,上限] 内独立随机;
	// 改写失败视同版本失败:删除产物,不把未伪装时长的视频遗留在输出目录;
	// 具体秒数不进日志(去敏,声明时长属配置参数)
	if d := cfg.Dedup.ContainerDuration.DeclaredDurationSec; d.Min > 0 {
		sec, err := mediadur.ChooseSeconds(int64(d.Min), int64(d.Max))
		if err != nil {
			os.Remove(outPath)
			return "", fmt.Errorf("声明时长区间无效: %v", err)
		}
		if onPhase != nil {
			onPhase("后处理中…")
		}
		if _, err := mediadur.PatchFile(outPath, sec); err != nil {
			os.Remove(outPath)
			return "", fmt.Errorf("声明时长改写失败: %v", err)
		}
		trace.declaredDur = true
	}
	// Apply after every encode/mux (including fusion and bookends), so the muxer
	// cannot reset the movie/track display matrices. Off leaves headers untouched.
	if cfg.Dedup.DisplayMatrix.ZeroKeyValues {
		if onPhase != nil {
			onPhase("后处理中…")
		}
		if err := mediadur.ZeroMatrixKeys(outPath); err != nil {
			os.Remove(outPath)
			return "", fmt.Errorf("显示矩阵关键值改写失败: %v", err)
		}
		trace.displayMatrix = true
	}
	trace.sizeMB = sizeMB
	published := ""
	if sources != nil && sources.prepared != nil && sources.prepared.Request.Config.Mode != subtitleproc.ModeOff {
		published, err = finishSubtitleVersion(ctx, sources.processor, sources.prepared, outPath, finalOutPath)
		if err != nil {
			return "", err
		}
	} else {
		published, err = publishUnique(ctx, outPath, finalOutPath)
		if err != nil {
			return "", err
		}
	}
	if onLog != nil {
		onLog(trace.Summary())
		onLog(fmt.Sprintf("%s done (%.1fMB)", filepath.Base(published), sizeMB))
	}
	for _, line := range trace.Details() {
		stageDebug(ctx, line)
	}
	return published, nil
}
