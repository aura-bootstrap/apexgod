package compose

// gpuchain.go GPU 色彩流水线:把去重的逐像素变换合成一个 OpenCL kernel,一次运算完成。
//
// 动机(真机实测,i9-14900T + RTX 4060 Ti,720x1280 竖屏母带):
// CPU 滤镜链里 colorbalance 单项 19.6s、colortemperature 与 vibrance 各 9.0s、
// curves 5.5s,而纯裁剪缩放基线只有 2.2s——四个 RGB 域滤镜占了整条链的绝大部分,
// 且每个滤镜都要完整遍历一遍帧(反复的 yuv↔rgb 转换与内存往返)。
// 合成单个 kernel 后单路 18.3s → 5.0s(快 3.7 倍),12 路并发下 40 秒/条,
// CPU 73%、GPU 64%,把色彩运算搬到空闲的 GPU 上,CPU 留给解码与编码调度。
//
// 等价性:GPU 版相对原图的改动强度与 CPU 版一致(实测 PSNR 20.49 vs 20.19dB),
// 两版互差 30.3dB——远小于去重扰动本身的量级。去重要的是"每版本不同的随机扰动",
// 不要求特定数值,故业务上等效。
//
// 等价性例外登记(阶段1,2026-09-14 拍板):时变几何漂移(亚像素漂移+时变缩放)
// 仅在 GPU kernel 内实现;CPU 兜底链关闭本项——zoompan 只能整数步进(任务 1.5
// 实测判死),亚像素漂移在 CPU 滤镜体系无等价物。该例外经批准,验收口径为
// 运动轨迹统计分布一致(diag 光流幅度/ORB 匹配率),非逐帧一致。
//
// 等价性例外登记(阶段5,任务 1.6 实测拍板):时变局部扰动(block_glitch)GPU 走
// kernel 烘焙定长 16 槽 __constant 数组;CPU 链走尾部嵌图(split→crop→手法→
// overlay+enable='between(t,T0,T1)')。两条路径机制不同但统计等价(如 mosaic
// 取原始帧格心经同一几何反变换,与 CPU pixelize 等价),已实测 enable 时间窗可靠。
//
// 等价性例外登记(阶段8,任务 1.7 实测拍板):时变色彩漂移 GPU 在 kernel 内逐帧
// 求值正弦;CPU 链走 eq/hue 滤镜的时间轴表达式并依赖 eval=frame 逐帧重算。
// 两条路径的逐帧色彩统计同量级(YAVG 标准差同档显著增大),非逐样本一致。

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
)

// parseBarColor 色带颜色 → 0..1 的 RGB。支持 0xRRGGBB/#RRGGBB 与常见英文色名。
// 解析不了返回 ok=false:调用方据此让 kernel 跳过色带,退回 CPU drawbox 兜底
// (drawbox 认识 ffmpeg 全部色名,这里只需覆盖配置里实际用到的)。
func parseBarColor(s string) (r, g, b float64, ok bool) {
	v := strings.TrimSpace(strings.ToLower(s))
	named := map[string][3]float64{
		"white": {1, 1, 1}, "black": {0, 0, 0}, "red": {1, 0, 0},
		"green": {0, 0.5, 0}, "lime": {0, 1, 0}, "blue": {0, 0, 1},
		"yellow": {1, 1, 0}, "cyan": {0, 1, 1}, "magenta": {1, 0, 1},
		"gray": {0.5, 0.5, 0.5}, "grey": {0.5, 0.5, 0.5},
	}
	if c, hit := named[v]; hit {
		return c[0], c[1], c[2], true
	}
	v = strings.TrimPrefix(strings.TrimPrefix(v, "0x"), "#")
	if len(v) != 6 {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(v, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return float64((n>>16)&0xff) / 255, float64((n>>8)&0xff) / 255,
		float64(n&0xff) / 255, true
}

// kernelFileRef program_opencl 的 source 值:只用文件名,不用绝对路径。
//
// 原因:Windows 绝对路径在 filter_complex 里无法可靠转义——盘符冒号会被当作
// 滤镜参数分隔符(报 "No option name near '/Users/...'"),而单重转义 C\: 依旧
// 失败,多层转义还随 shell 变化。真机实测两种转义都不行,只有相对文件名稳定。
//
// 代价:调用方必须把 ffmpeg 进程的工作目录设为 kernel 所在目录(见 RunEncode 的
// dir 参数),否则 program_opencl 找不到源文件。
func kernelFileRef(p string) string {
	return filepath.Base(p)
}

// GPUChainable 判断这组参数能否走 GPU 流水线。
// 需要至少一项色彩变换生效才值得上传显存(否则往返开销大于收益)。
func GPUChainable(p *dedup.Params) bool {
	return math.Abs(p.Vibrance) >= 0.005 || p.CurvesY1 > 0 ||
		(p.ColorbalanceStrength > 0 && (p.CBR != 0 || p.CBG != 0 || p.CBB != 0)) ||
		p.ColorTemp || p.DriftAmp > 0 || p.ZoomKeyframe > 0 ||
		p.ExposureDrift > 0 || p.HueDrift > 0
}

// colorTempGains 色温到 R/B 增益。ffmpeg colortemperature 以 6500K 为中性,
// 偏暖(低于 6500)提 R 降 B,偏冷反之。
func colorTempGains(kelvin int) (r, b float64) {
	if kelvin <= 0 {
		return 1, 1
	}
	d := (6500.0 - float64(kelvin)) / 6500.0
	return 1 + d*0.4, 1 - d*0.4
}

// BuildGPUKernel 按本版本的随机参数生成 OpenCL kernel 源码。
// 常量内联而非传参:kernel 每个版本重新编译一次(实测编译约 100ms,
// 相比整条链省下的十几秒可忽略),换来分支全消、寄存器常量折叠。
func BuildGPUKernel(p *dedup.Params) string {
	ctR, ctB, ctMix := 1.0, 1.0, 0.0
	if p.ColorTemp {
		ctR, ctB = colorTempGains(p.CtTemperature)
		ctMix = p.CtMix
	}
	vib := 0.0
	if math.Abs(p.Vibrance) >= 0.005 {
		vib = p.Vibrance
	}
	// curves:未启用时用恒等三点(0,0)(0.5,0.5)(1,1)
	y0, ymid, y1 := 0.0, 0.5, 1.0
	if p.CurvesY1 > 0 {
		y0, ymid, y1 = p.CurvesY0, p.CurvesMid, p.CurvesY1
	}
	cbR, cbG, cbB := 0.0, 0.0, 0.0
	if p.ColorbalanceStrength > 0 {
		cbR, cbG, cbB = p.CBR, p.CBG, p.CBB
	}
	rot := 0.0
	if math.Abs(p.Rotate) > 0.01 {
		rot = p.Rotate * math.Pi / 180
	}
	noise := 0.0
	noiseSX, noiseSY := 0.0, 0.0
	noiseTB, noiseLFShare, noiseHotD := 1.0, 0.0, 0.0
	if p.NoiseStrength > 0 {
		noise = float64(p.NoiseStrength) / 255.0 // 与 CPU 侧 noise=alls=N 对齐
		// 每版本独立噪点图案:种子独立冻结,防撞哈希扩键不得改变既有噪点图案
		seed := dedup.NoiseSeed(p)
		noiseSX = float64(seed % 7919)
		noiseSY = float64((seed / 7919) % 7919)
		// 三成分模型参数:dedup.GenParams 已按 {0,0}→默认 解析;此处再防御一层
		// (直接构造 Params 的调用方可能跳过 GenParams)
		noiseTB = float64(p.NoiseTemporalBucket)
		if noiseTB < 1 {
			noiseTB = 2
		}
		noiseLFShare = p.NoiseLowfreqShare
		if noiseLFShare <= 0 {
			noiseLFShare = 0.13
		}
		noiseHotD = p.NoiseHotDensity
		if noiseHotD <= 0 {
			noiseHotD = 2e-4
		}
	}
	// hue 与色带也并进 kernel:它们原本在 hwdownload 之后由 CPU 再遍历一遍整帧,
	// 并入后实测单路 6186→5294ms(快 14%)。
	hue := 0.0
	if math.Abs(p.Hue) > 0.2 {
		hue = p.Hue * math.Pi / 180
	}
	barTopR, barTopG, barTopB, okTop := parseBarColor(p.BarTopColor)
	barBotR, barBotG, barBotB, okBot := parseBarColor(p.BarBottomColor)
	barTopA, barBotA := p.BarTopAlpha, p.BarBottomAlpha
	if !okTop || p.BarTopHeight <= 0 {
		barTopA = 0 // 解析不了或无此色带:kernel 跳过该侧,由 CPU 侧兜底
	}
	if !okBot || p.BarBottomHeight <= 0 {
		barBotA = 0
	}
	// 色带横向范围各自独立(宽度是占画面宽的百分比,居中)
	barInsetTop := (1 - float64(p.BarTopWidth)/100) / 2
	barInsetBot := (1 - float64(p.BarBottomWidth)/100) / 2

	// 时变几何漂移:负值钳零;角频率/时间桶在 Go 侧预计算并守卫除零
	// (amp 或 speed 为 0 时轨迹无意义,kernel 内走 DRIFT_AMP==0 短路,
	// 与 ZOOM_KF==0 同为 IEEE 精确恒等,回归零差异)
	driftAmp, driftSpeed := p.DriftAmp, p.DriftSpeed
	if driftAmp < 0 {
		driftAmp = 0
	}
	if driftSpeed < 0 {
		driftSpeed = 0
	}
	driftFPS, fpsErr := strconv.ParseFloat(p.FPS, 64)
	if fpsErr != nil || driftFPS <= 0 {
		driftFPS = 25
	}
	driftWX, driftWY, driftRWFrames := 0.0, 0.0, 1.0
	if driftAmp > 0 && driftSpeed > 0 {
		driftWX = driftSpeed / driftAmp
		driftWY = driftWX * 1.31
		driftRWFrames = driftFPS * driftAmp / driftSpeed
		if driftRWFrames < 1 {
			driftRWFrames = 1
		}
	}
	driftPathID := 0
	switch p.DriftPath {
	case "random_walk":
		driftPathID = 1
	case "linear":
		driftPathID = 2
	}
	zoomKF := p.ZoomKeyframe
	if zoomKF < 0 {
		zoomKF = 0
	}
	zoomEaseID := 0
	switch p.ZoomEase {
	case "linear":
		zoomEaseID = 1
	case "ease_in_out":
		zoomEaseID = 2
	}
	mirrorID := 0
	if p.Mirror {
		mirrorID = 1
	}
	// 时变色彩漂移(R10):亮度/色相伴同一正弦相位摆动;周期<1s 视为关闭,
	// 与 GenParams 的清零规则一致(此处再防御一层直造 Params 的调用方)。
	// EXP_DRIFT/HUE_DRIFT 全零时 kernel 内常量折叠,IEEE 精确恒等。
	expDrift, hueDriftRad, colDriftW := 0.0, 0.0, 0.0
	if p.DriftPeriod >= 1 {
		expDrift = p.ExposureDrift
		if expDrift < 0 {
			expDrift = 0
		}
		hueDriftRad = p.HueDrift * math.Pi / 180
		if hueDriftRad < 0 {
			hueDriftRad = 0
		}
		if expDrift > 0 || hueDriftRad > 0 {
			colDriftW = 2 * math.Pi / p.DriftPeriod
		}
	}
	driftDur := p.Duration()
	if driftDur < 1 {
		driftDur = 1
	}

	// 时变局部扰动(R7):清单烘焙为定长 16 槽 __constant 数组,GLITCH_N=0 时 kernel 整段
	// 常量折叠短路(IEEE 精确恒等,回归零差异)。F0/F1 由 T×fps 换成帧号(半开区间)。
	glitchN := len(p.BlockGlitches)
	if glitchN > 16 {
		glitchN = 16 // Validate 已钳 count≤16,此处防御直造 Params 的调用方
	}
	var gF0, gF1, gX, gY, gW, gH, gAmp [16]float64
	var gMode [16]int
	for i := 0; i < glitchN; i++ {
		g := p.BlockGlitches[i]
		gF0[i] = math.Floor(g.T*driftFPS + 0.5)
		gF1[i] = gF0[i] + float64(g.Frames)
		gX[i], gY[i], gW[i], gH[i], gAmp[i] = g.X, g.Y, g.W, g.H, g.Amp
		switch g.Mode {
		case "black":
			gMode[i] = 1
		case "bright":
			gMode[i] = 2
		case "shift":
			gMode[i] = 3
		}
	}
	floatArr := func(a [16]float64, digits int) string {
		var sb strings.Builder
		for i, v := range a {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(strconv.FormatFloat(v, 'f', digits, 64) + "f")
		}
		return sb.String()
	}
	intArr := func(a [16]int) string {
		var sb strings.Builder
		for i, v := range a {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(strconv.Itoa(v))
		}
		return sb.String()
	}

	var b strings.Builder
	fmt.Fprintf(&b, `// 本文件由 compose.BuildGPUKernel 按版本参数生成,勿手工编辑。
__constant float VIB = %.6ff;
__constant float CB_R = %.6ff;
__constant float CB_G = %.6ff;
__constant float CB_B = %.6ff;
__constant float CT_MIX = %.6ff;
__constant float CT_R = %.6ff;
__constant float CT_B = %.6ff;
__constant float CV_Y0 = %.6ff;
__constant float CV_MID = %.6ff;
__constant float CV_Y1 = %.6ff;
__constant float ROT = %.8ff;
__constant float NOISE_AMP = %.6ff;
__constant float NOISE_SX = %.1ff;
__constant float NOISE_SY = %.1ff;
__constant float NOISE_TB = %.1ff;
__constant float NOISE_LF_SHARE = %.4ff;
__constant float NOISE_HOT_D = %.8ff;
__constant float HUE_RAD = %.8ff;
__constant float BAR_TOP_R = %.6ff;
__constant float BAR_TOP_G = %.6ff;
__constant float BAR_TOP_B = %.6ff;
__constant float BAR_TOP_A = %.4ff;
__constant int BAR_TOP_H = %d;
__constant float BAR_TOP_INSET = %.6ff;
__constant float BAR_BOT_R = %.6ff;
__constant float BAR_BOT_G = %.6ff;
__constant float BAR_BOT_B = %.6ff;
__constant float BAR_BOT_A = %.4ff;
__constant int BAR_BOT_H = %d;
__constant float BAR_BOT_INSET = %.6ff;
__constant float DRIFT_AMP = %.6ff;
__constant float DRIFT_SPEED = %.6ff;
__constant float DRIFT_WX = %.8ff;
__constant float DRIFT_WY = %.8ff;
__constant float DRIFT_PHASE = %.8ff;
__constant int DRIFT_PATH = %d;
__constant float DRIFT_RW_FRAMES = %.4ff;
__constant float ZOOM_KF = %.6ff;
__constant int ZOOM_EASE = %d;
__constant float DRIFT_FPS = %.4ff;
__constant float DRIFT_DUR = %.4ff;
__constant int GLITCH_N = %d;
__constant float GLITCH_F0[16] = {%s};
__constant float GLITCH_F1[16] = {%s};
__constant float GLITCH_X[16] = {%s};
__constant float GLITCH_Y[16] = {%s};
__constant float GLITCH_W[16] = {%s};
__constant float GLITCH_H[16] = {%s};
__constant float GLITCH_AMP[16] = {%s};
__constant int GLITCH_MODE[16] = {%s};
__constant int MIRROR = %d;
__constant float EXP_DRIFT = %.6ff;
__constant float HUE_DRIFT = %.8ff;
__constant float COL_DRIFT_W = %.8ff;
`, vib, cbR, cbG, cbB, ctMix, ctR, ctB, y0, ymid, y1, rot, noise, noiseSX, noiseSY,
		noiseTB, noiseLFShare, noiseHotD,
		hue, barTopR, barTopG, barTopB, barTopA, p.BarTopHeight, barInsetTop,
		barBotR, barBotG, barBotB, barBotA, p.BarBottomHeight, barInsetBot,
		driftAmp, driftSpeed, driftWX, driftWY, p.DriftPhase, driftPathID,
		driftRWFrames, zoomKF, zoomEaseID, driftFPS, driftDur,
		glitchN, floatArr(gF0, 1), floatArr(gF1, 1), floatArr(gX, 4), floatArr(gY, 4),
		floatArr(gW, 4), floatArr(gH, 4), floatArr(gAmp, 2), intArr(gMode), mirrorID,
		expDrift, hueDriftRad, colDriftW)

	b.WriteString(`
// 三点曲线:中点附近平滑,近似 ffmpeg curves 的样条(三点情形差异 <1/255)
static float curve3(float v) {
    float a = CV_Y0 + (CV_MID - CV_Y0) * (2.0f * v);
    float bb = CV_MID + (CV_Y1 - CV_MID) * (2.0f * v - 1.0f);
    float s = v < 0.5f ? a : bb;
    float w = 1.0f - fabs(v - 0.5f) * 2.0f;
    float lin = CV_Y0 + (CV_Y1 - CV_Y0) * v;
    return mix(s, (s + lin) * 0.5f, w * 0.25f);
}

// colorbalance 三档(shadows/midtones/highlights)权重之和;三档同值即全亮度统一偏移
static float cb_weight(float lum) {
    return ((1.0f - lum) + (1.0f - fabs(lum - 0.5f) * 2.0f) + lum) / 3.0f;
}

// 逐像素伪随机;OpenCL 的 fract 需指针出参,故用 x-floor(x)
static float hash13(float3 v) {
    float x = sin(dot(v, (float3)(127.1f, 311.7f, 74.7f))) * 43758.5453f;
    return x - floor(x);
}

// 噪点三成分(kernel 逐帧无状态,AR(1) 递推做不了,用时间量化哈希+交叉淡化近似时域相关,
// 对齐竞品深度去重模型的统计特征):
// ①细噪:NOISE_TB 帧时间桶交叉淡化(K=2 时相邻帧相关系数≈0.71,对齐 AR(1) rho 0.58~0.70)
static float noise_fine(float2 px, float index) {
    float t = index / NOISE_TB;
    float t0 = floor(t);
    float h0 = hash13((float3)(px.x, px.y, t0));
    float h1 = hash13((float3)(px.x, px.y, t0 + 1.0f));
    return mix(h0, h1, t - t0) - 0.5f;
}

// ②低频大尺度场:32px 粗网格四角哈希双线性插值,24 帧时间桶交叉淡化(相关≈0.96)
static float noise_low(float2 px, float index) {
    float2 g = px * (1.0f / 32.0f);
    float2 g0 = floor(g);
    float2 fr = g - g0;
    float t = index * (1.0f / 24.0f);
    float t0 = floor(t);
    float tf = t - t0;
    float2 g1 = g0 + 1.0f;
    float v00 = mix(hash13((float3)(g0.x, g0.y, t0)), hash13((float3)(g0.x, g0.y, t0 + 1.0f)), tf);
    float v10 = mix(hash13((float3)(g1.x, g0.y, t0)), hash13((float3)(g1.x, g0.y, t0 + 1.0f)), tf);
    float v01 = mix(hash13((float3)(g0.x, g1.y, t0)), hash13((float3)(g0.x, g1.y, t0 + 1.0f)), tf);
    float v11 = mix(hash13((float3)(g1.x, g1.y, t0)), hash13((float3)(g1.x, g1.y, t0 + 1.0f)), tf);
    return mix(mix(v00, v10, fr.x), mix(v01, v11, fr.x), fr.y) - 0.5f;
}

// ③热像素:密度 NOISE_HOT_D 的稀疏 ±1 脉冲(幅值由调用方按强度 ×1.5 缩放)
static float noise_hot(float2 px, float index) {
    float h = hash13((float3)(px.x + 900.0f, px.y, index * 7.0f + 313.0f));
    return step(1.0f - NOISE_HOT_D, h) * ((h - (1.0f - NOISE_HOT_D)) / NOISE_HOT_D - 1.0f);
}

// 时变几何漂移:输出像素反向映射的采样偏移(亚像素,由 CLK_FILTER_LINEAR 兑现)。
// DRIFT_AMP==0 短路返回精确零向量;DRIFT_PATH 为编译期常量,分支被常量折叠。
static float2 drift_offset(float t, float index) {
    if (DRIFT_AMP == 0.0f) {
        return (float2)(0.0f, 0.0f);
    }
    if (DRIFT_PATH == 1) {
        // random_walk:时间桶哈希+交叉淡化(同 noise_fine 模式),两轴独立、初相称盐
        float u = index / DRIFT_RW_FRAMES;
        float b0 = floor(u);
        float bf = u - b0;
        float x0 = hash13((float3)(DRIFT_PHASE, b0, 17.0f)) * 2.0f - 1.0f;
        float x1 = hash13((float3)(DRIFT_PHASE, b0 + 1.0f, 17.0f)) * 2.0f - 1.0f;
        float y0 = hash13((float3)(DRIFT_PHASE, b0, 43.0f)) * 2.0f - 1.0f;
        float y1 = hash13((float3)(DRIFT_PHASE, b0 + 1.0f, 43.0f)) * 2.0f - 1.0f;
        return (float2)(mix(x0, x1, bf), mix(y0, y1, bf)) * DRIFT_AMP;
    }
    if (DRIFT_PATH == 2) {
        // linear:三角波限幅 ±amp(斜率=DRIFT_SPEED px/s),方向角取自初相
        float s = t * DRIFT_SPEED;
        float period = 4.0f * DRIFT_AMP;
        float m = fmod(s, period);
        float tri = m < 2.0f * DRIFT_AMP ? m - DRIFT_AMP : 3.0f * DRIFT_AMP - m;
        return (float2)(cos(DRIFT_PHASE), sin(DRIFT_PHASE)) * tri;
    }
    // lissajous(默认):两轴异频正弦,角频率=速度/幅度(峰值速率≈DRIFT_SPEED)
    return (float2)(DRIFT_AMP * sin(DRIFT_WX * t + DRIFT_PHASE),
                    DRIFT_AMP * sin(DRIFT_WY * t + DRIFT_PHASE * 1.618f));
}

// 时变缩放:全片进度 u∈[0,1] 经缓动映射到 [1-KF, 1+KF];ZOOM_KF==0 精确返回 1.0f
static float zoom_mul(float t) {
    if (ZOOM_KF == 0.0f) {
        return 1.0f;
    }
    float u = clamp(t / DRIFT_DUR, 0.0f, 1.0f);
    float e = u; // linear
    if (ZOOM_EASE == 0) {
        e = 0.5f - 0.5f * cos(u * 3.14159265f); // sine 缓入缓出
    } else if (ZOOM_EASE == 2) {
        e = u * u * (3.0f - 2.0f * u); // ease_in_out(smoothstep)
    }
    return 1.0f - ZOOM_KF + 2.0f * ZOOM_KF * e;
}

// program_opencl 约定签名:(dst, 帧序号, src...)
__kernel void dedup_full(__write_only image2d_t dst,
                         unsigned int index,
                         __read_only  image2d_t src)
{
    // 旋转需线性采样,等价 rotate 的 bilinear
    const sampler_t smp = CLK_NORMALIZED_COORDS_FALSE | CLK_FILTER_LINEAR |
                          CLK_ADDRESS_CLAMP_TO_EDGE;
    int2 p = (int2)(get_global_id(0), get_global_id(1));
    int2 dim = get_image_dim(dst);
    float2 ctr = (float2)(dim.x, dim.y) * 0.5f;

    // 旋转+时变缩放+漂移:反向映射采样坐标(GPU 上仅一次坐标变换、一次采样)。
    // 零值恒等:ZOOM_KF=0 时 zoom_mul 返回精确 1.0f,DRIFT_AMP=0 时偏移精确为零向量。
    float t = (float)index / DRIFT_FPS;
    float2 rel = (float2)(p.x, p.y) - ctr;
    // 镜像(R8):hflip 在旋转之后,等价于把输出像素先映射到镜像像素(dim.x-1-p.x)
    // 再走同一几何反变换;MIRROR==0 常量折叠,输出与无镜像逐位一致。
    if (MIRROR != 0) {
        rel.x = -rel.x - 1.0f;
    }
    rel *= zoom_mul(t);
    float cs = cos(-ROT), sn = sin(-ROT);
    float2 sp = (float2)(rel.x * cs - rel.y * sn, rel.x * sn + rel.y * cs) + ctr
              - drift_offset(t, (float)index);

    // glitch shift(mode=3):采样阶段把块内采样坐标水平偏移,扰动流经整条色彩管线。
    // GLITCH_N==0 时循环被常量折叠,输出与无 glitch 逐位一致。
    for (int gi = 0; gi < GLITCH_N; gi++) {
        if (GLITCH_MODE[gi] != 3) continue;
        if ((float)index < GLITCH_F0[gi] || (float)index >= GLITCH_F1[gi]) continue;
        float gx0 = GLITCH_X[gi] * (float)dim.x, gy0 = GLITCH_Y[gi] * (float)dim.y;
        float gw = GLITCH_W[gi] * (float)dim.x, gh = GLITCH_H[gi] * (float)dim.y;
        if ((float)p.x >= gx0 && (float)p.x < gx0 + gw &&
            (float)p.y >= gy0 && (float)p.y < gy0 + gh) {
            sp.x += GLITCH_AMP[gi] * gw;
        }
    }
    float4 c = read_imagef(src, smp, sp);

    // 色温
    float3 ct = (float3)(c.x * CT_R, c.y, c.z * CT_B);
    c.xyz = mix(c.xyz, ct, CT_MIX);

    // 自然饱和度:低饱和像素提升更多
    float mx = fmax(c.x, fmax(c.y, c.z));
    float mn = fmin(c.x, fmin(c.y, c.z));
    float lum = 0.299f * c.x + 0.587f * c.y + 0.114f * c.z;
    c.xyz = lum + (c.xyz - lum) * (1.0f + VIB * (1.0f - (mx - mn)));

    // 三点曲线
    c.x = curve3(c.x); c.y = curve3(c.y); c.z = curve3(c.z);

    // 色彩平衡
    float w = cb_weight(0.299f * c.x + 0.587f * c.y + 0.114f * c.z);
    c.x += CB_R * w; c.y += CB_G * w; c.z += CB_B * w;

    // 噪点三成分合成(NOISE_SX/SY 保证每版本图案不同;低频场占比 NOISE_LF_SHARE,竞品区间 10~16%)
    // 关闭时必须整段跳过:noise_hot 内除以 NOISE_HOT_D(关闭=0),0*Inf=NaN 会黑掉整帧
    if (NOISE_AMP != 0.0f) {
        float2 npx = (float2)(p.x + NOISE_SX, p.y + NOISE_SY);
        float nz = noise_fine(npx, (float)index) * (1.0f - NOISE_LF_SHARE)
                 + noise_low(npx, (float)index) * NOISE_LF_SHARE;
        c.xyz += nz * NOISE_AMP + noise_hot(npx, (float)index) * NOISE_AMP * 1.5f;
    }

    // 时变色彩漂移(R10):亮度/色相伴同一正弦相位摆动,与 CPU 链
    // eq=brightness/hue=h 的正弦表达式同式;全零时整段常量折叠,
    // hue_eff=HUE_RAD 精确成立,输出与无漂移逐位一致。
    float hue_eff = HUE_RAD;
    if (EXP_DRIFT != 0.0f || HUE_DRIFT != 0.0f) {
        float cds = sin(COL_DRIFT_W * t);
        c.xyz += EXP_DRIFT * cds;
        hue_eff = HUE_RAD + HUE_DRIFT * cds;
    }

    // hue 色调旋转(YIQ 域,等价 ffmpeg hue 滤镜)
    if (hue_eff != 0.0f) {
        float lu = 0.299f * c.x + 0.587f * c.y + 0.114f * c.z;
        float ci = 0.596f * c.x - 0.274f * c.y - 0.322f * c.z;
        float cq = 0.211f * c.x - 0.523f * c.y + 0.312f * c.z;
        float hc = cos(hue_eff), hs = sin(hue_eff);
        float i2 = ci * hc - cq * hs, q2 = ci * hs + cq * hc;
        c.x = lu + 0.956f * i2 + 0.621f * q2;
        c.y = lu - 0.272f * i2 - 0.647f * q2;
        c.z = lu - 1.106f * i2 + 1.703f * q2;
    }

    // 上下色带各自独立(取代两条 CPU drawbox):各自按本侧宽度圈横向范围、本侧颜色混合;
    // 某侧 alpha=0 表示交给 CPU 侧兜底
    float tx0 = (float)dim.x * BAR_TOP_INSET, tx1 = (float)dim.x * (1.0f - BAR_TOP_INSET);
    if (BAR_TOP_A > 0.0f && p.y < BAR_TOP_H && (float)p.x >= tx0 && (float)p.x < tx1) {
        c.xyz = mix(c.xyz, (float3)(BAR_TOP_R, BAR_TOP_G, BAR_TOP_B), BAR_TOP_A);
    }
    float bx0 = (float)dim.x * BAR_BOT_INSET, bx1 = (float)dim.x * (1.0f - BAR_BOT_INSET);
    if (BAR_BOT_A > 0.0f && p.y >= dim.y - BAR_BOT_H && (float)p.x >= bx0 && (float)p.x < bx1) {
        c.xyz = mix(c.xyz, (float3)(BAR_BOT_R, BAR_BOT_G, BAR_BOT_B), BAR_BOT_A);
    }

    // glitch mosaic(0)/black(1)/bright(2):色带之后逐块扰动(与 CPU 链 glitch 段同位)。
    // mosaic 重采样取原始帧格心(CPU pixelize 作用于已处理帧),两者统计等价——
    // 本项是 ≤3 帧 × ≤8% 画面的局部扰动,平台查重只感知局部纹理突变,逐像素值无需等价。
    for (int gi = 0; gi < GLITCH_N; gi++) {
        if (GLITCH_MODE[gi] == 3) continue;
        if ((float)index < GLITCH_F0[gi] || (float)index >= GLITCH_F1[gi]) continue;
        float gx0 = GLITCH_X[gi] * (float)dim.x, gy0 = GLITCH_Y[gi] * (float)dim.y;
        float gw = GLITCH_W[gi] * (float)dim.x, gh = GLITCH_H[gi] * (float)dim.y;
        if (!((float)p.x >= gx0 && (float)p.x < gx0 + gw &&
              (float)p.y >= gy0 && (float)p.y < gy0 + gh)) continue;
        if (GLITCH_MODE[gi] == 1) {
            c.xyz = (float3)(0.0f, 0.0f, 0.0f);
        } else if (GLITCH_MODE[gi] == 2) {
            c.xyz = mix(c.xyz, (float3)(1.0f, 1.0f, 1.0f), GLITCH_AMP[gi]);
        } else {
            // mosaic:8px 格心经同一几何反变换采样,等价 pixelize 的块化观感
            float2 cellc = (float2)(gx0, gy0) +
                (floor(((float2)(p.x, p.y) - (float2)(gx0, gy0)) / 8.0f) + 0.5f) * 8.0f;
            if (MIRROR != 0) {
                cellc.x = (float)dim.x - 1.0f - cellc.x;
            }
            float2 crel = cellc - ctr;
            crel *= zoom_mul(t);
            float2 csp = (float2)(crel.x * cs - crel.y * sn, crel.x * sn + crel.y * cs) + ctr
                       - drift_offset(t, (float)index);
            c = read_imagef(src, smp, csp);
        }
    }

    c.xyz = clamp(c.xyz, 0.0f, 1.0f);
    write_imagef(dst, p, c);
}
`)
	return b.String()
}

// cpuBarFallback GPU 链的色带兜底:kernel 只画颜色可解析的一侧(否则该侧 alpha 已置 0),
// 这里只把解析不了的一侧交给 CPU drawbox,避免可解析侧被 kernel+CPU 重复绘制。
func cpuBarFallback(p *dedup.Params) []string {
	q := *p
	if _, _, _, ok := parseBarColor(p.BarTopColor); ok {
		q.BarTopAlpha, q.BarTopHeight = 0, 0
	}
	if _, _, _, ok := parseBarColor(p.BarBottomColor); ok {
		q.BarBottomAlpha, q.BarBottomHeight = 0, 0
	}
	return buildBarParts(&q)
}

// buildGPUArgs GPU 流水线版完整 ffmpeg 参数。
//
// 分工(经真机实测定型,i9-14900T + RTX 4060 Ti,981 秒竖屏母带):
//   - GPU:CUVID 解码 → 色彩/旋转/噪点(单个 kernel) → NVENC 编码
//   - CPU:crop/scale/fps 几何、eq(yuv 域轻量)、hue、色带与文字叠加
//
// 最终指标(12 路 × 2 线程):41 秒/条、CPU 45%、GPU 75%、NVENC 零失败。
//
// 当前瓶颈(12 路实测):GPU 74%,卡在显存往返带宽而非 kernel 算力——
// 残缺链(去掉色彩段)27 秒、空往返不跑 kernel 39 秒、完整 GPU 链 41 秒,
// 即往返占 12 秒而 kernel 仅占 2 秒。因此再加并发或减 kernel 负担都收益甚微。
//
// 试过但更差/不划算的六条路:
//   - scale_cuda 做几何缩放:显存往返开销大于收益(6857ms vs 4447ms)
//   - hwdownload 后转 nv12 减少下载量:CPU 反升到 82% 且色度下采样有损
//   - 16 路以上纯 NVENC:实测 4 个建会话失败,那些路悄悄降级软编,
//     导致同批产物画质与耗时不一致(12 路才是零失败上限)
//   - 混合 12 路 NVENC + 6 路 h264_mf:mf 走独立会话配额,确实能突破 NVENC
//     上限(18 路零失败),但吞吐只从 40→39 秒——瓶颈在带宽不在会话数
//   - 混合 12 路 NVENC + 6 路 libx264:52 秒反而更慢,且 CPU 冲到 99%
//     破了 80% 约束(软编吃满 CPU 会拖慢本该快的硬编路)
//   - 把 CPU 几何段(crop/scale/fps/eq)也搬上 GPU:全部收益上界仅 5%
//     (42→40 秒),而此时 CPU 只用 31%、本就不是瓶颈
//
// 未采纳但有效的一条:nv12 全平面 kernel(逐平面处理 Y 与 UV)实测 34 秒、
// 快 15%,因为往返数据量降到 3/8。代价是要在 YUV 域重写全部色彩公式,
// 上下色带对称性(UV 半高)与色度精度都需重新逐项验证;当前 40 秒已达标,
// 收益风险比不划算。若日后目标压到 30 秒以内,这是首选方向。
func buildGPUArgs(p *dedup.Params, cfg *config.Config, codec, preset,
	masterPath, outPath string, layers TextLayers, kernelPath string) []string {
	head := []string{"-y",
		// CUDA 硬解:解码也交给 GPU,是 CPU/GPU 均衡的关键一环。
		// 实测 12 路:CPU 76%→45%、GPU 60%→75%。无 CUDA 设备时自动回退软解。
		"-hwaccel", "cuda",
		"-init_hw_device", "opencl=ocl", "-filter_hw_device", "ocl"}
	head = append(head, sourceInputArgs(p, masterPath)...)
	// 输入索引:0=母带 1..=文字 PNG(只传实际启用的层,顺序与 overlayChain 一致)
	for _, png := range layers.PNGs() {
		head = append(head, "-i", ffpath(png))
	}

	// hue 与色带已并入 kernel(省掉下载后再遍历整帧,实测单路快 14%),
	// 此处不再重复;仅某一侧色带颜色解析不了时,该侧用 CPU drawbox 兜底。
	post := cpuBarFallback(p)
	if cb := overscanCropBack(p); cb != "" {
		post = append([]string{cb}, post...) // 过扫裁回在 kernel 旋转之后、色带兜底之前
	}
	postStr := ""
	if len(post) > 0 {
		postStr = "," + strings.Join(post, ",")
	}
	// 黑屏帧须在整链末尾:有文字层时由 overlayChain 收尾,无文字层时拼在这里
	if !layers.Any() {
		if black := blackFrameFilter(p); black != "" {
			postStr += "," + black
		}
	}

	afStr := BuildAudioChain(p)
	// [0:v] → CPU 前段 → 上传显存 → kernel → 下载 → CPU 余项
	gpuSeg := fmt.Sprintf("[0:v]%s[gin];[gin]program_opencl=source=%s:kernel=dedup_full[gout];"+
		"[gout]hwdownload,format=rgba%s",
		BuildGPUVideoChain(p, kernelPath), kernelFileRef(kernelPath), postStr)

	// 音频分支必须与 CPU 链一致:曾经无论有无文字都把 [0:a] 塞进 filter_complex
	// 又同时 -map 0:a?,音频流冲突导致 aac 编码器打不开、整批版本失败。
	var parts []string
	var audioArgs []string
	if layers.Any() {
		parts = append(parts, gpuSeg+"[vimg]")
		parts = append(parts, overlayChain(p, layers, "vimg", 1)...)
		if afStr != "" {
			parts = append(parts, fmt.Sprintf("[0:a]%s[aud]", afStr))
			audioArgs = []string{"-map", "[aud]"}
		} else {
			audioArgs = []string{"-map", "0:a?"}
		}
	} else {
		parts = append(parts, gpuSeg+"[vout]")
		// 无文字:音频不进滤镜图,走 -af(与 CPU 链同构)
		audioArgs = []string{"-map", "0:a?"}
		if afStr != "" {
			audioArgs = append(audioArgs, "-af", afStr)
		}
	}
	head = append(head, "-filter_complex", strings.Join(parts, ";"), "-map", "[vout]")
	head = append(head, audioArgs...)
	return append(head, encodeTail(p, cfg, codec, preset, outPath)...)
}

// buildGPUSegmentsArgs 分段模式(shuffle)的 GPU 流水线参数。
// 与 buildGPUArgs 的差异:
//   - 视频输入走 concat demuxer(-copyts + concatdec_select),且不用 -hwaccel cuda:
//     硬解的时间戳处理与 concat demuxer 的 -copyts 改写叠加,在分段边界有
//     兼容风险;分段模式解码留 CPU(色彩 kernel 才是大头,解码不是瓶颈)。
//   - 音频分支用每段独立 -ss/-t 输入 + concat 滤镜,与 serialSegmentsHead 同构
//     (aselect 在内置 ffmpeg 上失效,见 segmentsAudioInputs 注释)。
//
// 视频段:select 先行(与 CPU 链位置一致)→ 几何/eq → 上传 → kernel → 下载 → 文字叠加。
func buildGPUSegmentsArgs(p *dedup.Params, cfg *config.Config, codec, preset,
	listPath, masterPath, outPath string, layers TextLayers, kernelPath string) []string {
	if len(p.Transitions) > 0 {
		return buildGPUTransitionArgs(p, cfg, codec, preset, masterPath, outPath, layers, kernelPath)
	}
	head := []string{"-y",
		"-init_hw_device", "opencl=ocl", "-filter_hw_device", "ocl",
		"-copyts", "-vsync", "0", "-segment_time_metadata", "1",
		"-f", "concat", "-safe", "0", "-i", ffpath(listPath)}
	head = append(head, segmentsAudioInputs(p, masterPath)...)
	// 输入索引:0=分段清单 1..N=分段音频,其后是文字 PNG(只传实际启用的层)
	n := len(p.Segments)
	for _, png := range layers.PNGs() {
		head = append(head, "-i", ffpath(png))
	}

	// 色带已并入 kernel;仅某一侧颜色解析不了时该侧用 CPU drawbox 兜底(与 buildGPUArgs 同口径)
	post := cpuBarFallback(p)
	postStr := ""
	if len(post) > 0 {
		postStr = "," + strings.Join(post, ",")
	}
	// 黑屏帧须在整链末尾:有文字层时由 overlayChain 收尾,无文字层时拼在这里
	if !layers.Any() {
		if black := blackFrameFilter(p); black != "" {
			postStr += "," + black
		}
	}

	gpuSeg := fmt.Sprintf("[0:v]select=concatdec_select,%s[gin];[gin]program_opencl=source=%s:kernel=dedup_full[gout];"+
		"[gout]hwdownload,format=rgba%s",
		BuildGPUVideoChain(p, kernelPath), kernelFileRef(kernelPath), postStr)

	var parts []string
	if layers.Any() {
		parts = append(parts, gpuSeg+"[vimg]")
		parts = append(parts, overlayChain(p, layers, "vimg", n+1)...)
	} else {
		parts = append(parts, gpuSeg+"[vout]")
	}
	parts = append(parts, segmentsAudioChain(p)+"[aud]")
	head = append(head, "-filter_complex", strings.Join(parts, ";"), "-map", "[vout]", "-map", "[aud]")
	return append(head, encodeTail(p, cfg, codec, preset, outPath)...)
}

// buildGPUTransitionArgs 段间转场模式的 GPU 流水线参数:逐段独立输入(窗口含补偿)
// → transitionJoinFilters 拼接(xfade/acrossfade/concat)→ 几何/eq → 上传 kernel →
// 下载 → 文字叠加,与 buildGPUSegmentsArgs 的 kernel 段同构;音频走 transitionJoinFilters
// 内并的定式(独立 -ss/-t + asetpts + acrossfade/concat + BuildAudioChain)。
func buildGPUTransitionArgs(p *dedup.Params, cfg *config.Config, codec, preset,
	masterPath, outPath string, layers TextLayers, kernelPath string) []string {
	head := []string{"-y",
		"-init_hw_device", "opencl=ocl", "-filter_hw_device", "ocl"}
	head = append(head, transitionInputs(transitionWindows(p), masterPath)...)
	// 输入索引:0..N-1=各段(音视频同窗口),其后是文字 PNG(只传实际启用的层)
	n := len(p.Segments)
	for _, png := range layers.PNGs() {
		head = append(head, "-i", ffpath(png))
	}

	// 色带已并入 kernel;仅某一侧颜色解析不了时该侧用 CPU drawbox 兜底(与 buildGPUArgs 同口径)
	post := cpuBarFallback(p)
	if cb := overscanCropBack(p); cb != "" {
		post = append([]string{cb}, post...) // 过扫裁回在 kernel 旋转之后、色带兜底之前
	}
	postStr := ""
	if len(post) > 0 {
		postStr = "," + strings.Join(post, ",")
	}
	// 黑屏帧须在整链末尾:有文字层时由 overlayChain 收尾,无文字层时拼在这里
	if !layers.Any() {
		if black := blackFrameFilter(p); black != "" {
			postStr += "," + black
		}
	}

	gpuSeg := fmt.Sprintf("[vjoin]%s[gin];[gin]program_opencl=source=%s:kernel=dedup_full[gout];"+
		"[gout]hwdownload,format=rgba%s",
		BuildGPUVideoChain(p, kernelPath), kernelFileRef(kernelPath), postStr)

	parts := []string{transitionJoinFilters(p)}
	if layers.Any() {
		parts = append(parts, gpuSeg+"[vimg]")
		parts = append(parts, overlayChain(p, layers, "vimg", n)...)
	} else {
		parts = append(parts, gpuSeg+"[vout]")
	}
	head = append(head, "-filter_complex", strings.Join(parts, ";"), "-map", "[vout]", "-map", "[ajoin]")
	return append(head, encodeTail(p, cfg, codec, preset, outPath)...)
}

// BuildGPUVideoChain GPU 流水线版视频滤镜链。
// 分工:CPU 做解码与几何缩放(scale_cuda 实测因显存往返反而更慢),
// GPU 做色彩/旋转/噪点,编码回到 NVENC——CPU 与 GPU 各司其职形成流水线。
// kernelPath 为本版本 kernel 源文件路径(由调用方落盘)。
func BuildGPUVideoChain(p *dedup.Params, kernelPath string) string {
	var vf []string
	// Atempo 未设置时为 0,不能拼 setpts=PTS/0(除零)
	if p.Atempo > 0 && math.Abs(p.Atempo-1) >= 0.0001 {
		vf = append(vf, fmt.Sprintf("setpts=PTS/%s", trimFloat(p.Atempo, 6)))
	}
	vf = append(vf, buildCropPart(p))
	sf := p.ScaleFactor
	if overscanActive(p) {
		sf *= p.RotateOverscan // 过扫放大:kernel 旋转后 CPU 侧居中裁回(R8.7)
	}
	// 与 CPU 链同式:先换算显示宽度,再输出方形像素,避免取整产生异常 SAR。
	vf = append(vf, fmt.Sprintf("scale=trunc(iw*sar*%.6f/2)*2:trunc(ih*%.6f/2)*2:reset_sar=1", sf, sf))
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
	// eq 是 yuv 域轻量滤镜(实测仅 +0.4s),留在 CPU 比上传显存更划算
	if eq := buildEqPart(p); eq != "" {
		vf = append(vf, eq)
	}
	// 暗角在两路共用的 CPU 前段(R8.6 明确不进 kernel):上传前与 CPU 链同位
	if p.Vignette > 0 {
		vf = append(vf, "vignette=angle=PI*"+trimFloat(p.Vignette, 4))
	}
	// 柔光(tblend)同在 CPU 前段:单输入免 filter_complex 改造,gblur 段内嵌分号仍兼容
	if glow := buildSoftGlowPart(p); glow != "" {
		vf = append(vf, glow)
	}
	vf = append(vf, "format=rgba", "hwupload")
	return strings.Join(vf, ",")
}
