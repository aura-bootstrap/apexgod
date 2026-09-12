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

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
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
		p.ColorTemp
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
		// 每版本独立噪点图案:种子取自参数指纹,否则所有版本共用同一图案,
		// 两版本逐帧做差即可把噪点完全抵消
		seed, _ := strconv.ParseUint(dedup.PHash(p)[:8], 16, 32)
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
`, vib, cbR, cbG, cbB, ctMix, ctR, ctB, y0, ymid, y1, rot, noise, noiseSX, noiseSY,
		noiseTB, noiseLFShare, noiseHotD,
		hue, barTopR, barTopG, barTopB, barTopA, p.BarTopHeight, barInsetTop,
		barBotR, barBotG, barBotB, barBotA, p.BarBottomHeight, barInsetBot)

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

    // 旋转:反向映射采样坐标(GPU 上仅一次坐标变换)
    float2 rel = (float2)(p.x, p.y) - ctr;
    float cs = cos(-ROT), sn = sin(-ROT);
    float2 sp = (float2)(rel.x * cs - rel.y * sn, rel.x * sn + rel.y * cs) + ctr;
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

    // hue 色调旋转(YIQ 域,等价 ffmpeg hue 滤镜)
    if (HUE_RAD != 0.0f) {
        float lu = 0.299f * c.x + 0.587f * c.y + 0.114f * c.z;
        float ci = 0.596f * c.x - 0.274f * c.y - 0.322f * c.z;
        float cq = 0.211f * c.x - 0.523f * c.y + 0.312f * c.z;
        float hc = cos(HUE_RAD), hs = sin(HUE_RAD);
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
	masterPath, outPath, topPNG, scrollPNG string, topText, scrollText bool, kernelPath string) []string {
	head := []string{"-y",
		// CUDA 硬解:解码也交给 GPU,是 CPU/GPU 均衡的关键一环。
		// 实测 12 路:CPU 76%→45%、GPU 60%→75%。无 CUDA 设备时自动回退软解。
		"-hwaccel", "cuda",
		"-init_hw_device", "opencl=ocl", "-filter_hw_device", "ocl",
		"-ss", trimFloat(p.HeadCut, 3),
		"-t", strconv.Itoa(p.TargetDuration),
		"-i", ffpath(masterPath)}
	if topText {
		head = append(head, "-i", ffpath(topPNG))
	}
	if scrollText {
		head = append(head, "-i", ffpath(scrollPNG))
	}

	// hue 与色带已并入 kernel(省掉下载后再遍历整帧,实测单路快 14%),
	// 此处不再重复;仅某一侧色带颜色解析不了时,该侧用 CPU drawbox 兜底。
	post := cpuBarFallback(p)
	postStr := ""
	if len(post) > 0 {
		postStr = "," + strings.Join(post, ",")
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
	if topText || scrollText {
		parts = append(parts, gpuSeg+"[vimg]")
		cur, idx := "vimg", 1
		if topText {
			parts = append(parts, topOverlay(p, cur, idx, "vt"))
			cur, idx = "vt", idx+1
		}
		if scrollText {
			scrollY := fmt.Sprintf("H-%d+2", p.BarBottomHeight)
			parts = append(parts,
				fmt.Sprintf("[%s][%d:v]overlay=x='W-mod(t*%d,W+w)':y=%s[vout]", cur, idx, p.ScrollSpeed, scrollY))
		} else {
			parts = append(parts, fmt.Sprintf("[%s]null[vout]", cur))
		}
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
	listPath, masterPath, outPath, topPNG, scrollPNG string, topText, scrollText bool, kernelPath string) []string {
	head := []string{"-y",
		"-init_hw_device", "opencl=ocl", "-filter_hw_device", "ocl",
		"-copyts", "-vsync", "0", "-segment_time_metadata", "1",
		"-f", "concat", "-safe", "0", "-i", ffpath(listPath)}
	head = append(head, segmentsAudioInputs(p, masterPath)...)
	// 输入索引:0=分段清单 1..N=分段音频,其后依次是顶部、滚动文字 PNG(只传实际启用的)
	n := len(p.Segments)
	if topText {
		head = append(head, "-i", ffpath(topPNG))
	}
	if scrollText {
		head = append(head, "-i", ffpath(scrollPNG))
	}

	// 色带已并入 kernel;仅某一侧颜色解析不了时该侧用 CPU drawbox 兜底(与 buildGPUArgs 同口径)
	post := cpuBarFallback(p)
	postStr := ""
	if len(post) > 0 {
		postStr = "," + strings.Join(post, ",")
	}

	gpuSeg := fmt.Sprintf("[0:v]select=concatdec_select,%s[gin];[gin]program_opencl=source=%s:kernel=dedup_full[gout];"+
		"[gout]hwdownload,format=rgba%s",
		BuildGPUVideoChain(p, kernelPath), kernelFileRef(kernelPath), postStr)

	var parts []string
	if topText || scrollText {
		parts = append(parts, gpuSeg+"[vimg]")
		cur, idx := "vimg", n+1
		if topText {
			parts = append(parts, topOverlay(p, cur, idx, "vt"))
			cur, idx = "vt", idx+1
		}
		if scrollText {
			scrollY := fmt.Sprintf("H-%d+2", p.BarBottomHeight)
			parts = append(parts,
				fmt.Sprintf("[%s][%d:v]overlay=x='W-mod(t*%d,W+w)':y=%s[vout]", cur, idx, p.ScrollSpeed, scrollY))
		} else {
			parts = append(parts, fmt.Sprintf("[%s]null[vout]", cur))
		}
	} else {
		parts = append(parts, gpuSeg+"[vout]")
	}
	parts = append(parts, segmentsAudioChain(p)+"[aud]")
	head = append(head, "-filter_complex", strings.Join(parts, ";"), "-map", "[vout]", "-map", "[aud]")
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
	vf = append(vf, fmt.Sprintf("crop=iw-%d:ih-%d:%d:%d",
		p.PixelShift, p.PixelShift, p.PixelShift, p.PixelShift))
	vf = append(vf, fmt.Sprintf("scale=trunc(iw*%.6f/2)*2:trunc(ih*%.6f/2)*2",
		p.ScaleFactor, p.ScaleFactor))
	vf = append(vf, "fps="+p.FPS)
	// eq 是 yuv 域轻量滤镜(实测仅 +0.4s),留在 CPU 比上传显存更划算
	if eq := buildEqPart(p); eq != "" {
		vf = append(vf, eq)
	}
	vf = append(vf, "format=rgba", "hwupload")
	return strings.Join(vf, ",")
}
