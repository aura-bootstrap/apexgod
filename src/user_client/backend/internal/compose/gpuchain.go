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
	"strings"

	"fengshen-slicer/internal/dedup"
)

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
	if p.Noise {
		noise = 1.0 / 255.0 // 与 CPU 侧 noise=alls=1 对齐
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
`, vib, cbR, cbG, cbB, ctMix, ctR, ctB, y0, ymid, y1, rot, noise)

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

    // 噪点(index 保证每帧不同)
    c.xyz += (hash13((float3)(p.x, p.y, (float)index)) - 0.5f) * NOISE_AMP;

    c.xyz = clamp(c.xyz, 0.0f, 1.0f);
    write_imagef(dst, p, c);
}
`)
	return b.String()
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
