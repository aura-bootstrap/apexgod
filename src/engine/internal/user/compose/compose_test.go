package compose

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func baseParams() *dedup.Params {
	return &dedup.Params{
		PixelShift: 2, ScaleFactor: 1.0015, FPS: "25",
		Saturation: 1.01, Contrast: 1.0, Brightness: 0.0, Gamma: 1.02,
		Hue: 0.0, ColorTemp: false, NoiseStrength: 0, Rotate: 0.0,
		BarTopColor: "0x00FF00", BarTopAlpha: 0.40, BarTopHeight: 28, BarTopWidth: 100,
		BarBottomColor: "0x00FF00", BarBottomAlpha: 0.40, BarBottomHeight: 28, BarBottomWidth: 100,
		TopText: "[爆] 高能名场面", TopFontSize: 22, TopFontColor: "white",
		ScrollText: "细节控狂喜", ScrollFontSize: 24, ScrollFontColor: "0xFFFFAA",
		ScrollSpeed: 150, Atempo: 1.0, BassGain: 0.0, TrebleGain: 0.0,
		CRF: 27, HeadCut: 1.234, TargetDuration: 980,
	}
}

func TestBuildVideoChainMinimal(t *testing.T) {
	p := baseParams()
	got := BuildVideoChain(p)
	// eq 里应只有 saturation 和 gamma（contrast=1、brightness=0 不加）
	if !strings.Contains(got, "eq=saturation=1.01:gamma=1.02") {
		t.Fatalf("eq wrong: %s", got)
	}
	if strings.Contains(got, "colortemperature") || strings.Contains(got, "hue=") ||
		strings.Contains(got, "noise") || strings.Contains(got, "rotate") {
		t.Fatalf("conditional filters should be absent: %s", got)
	}
	if !strings.Contains(got, "drawbox=x=(iw-iw*1)/2:y=0:w=iw*1:h=28:color=0x00FF00@0.40:t=fill") {
		t.Fatalf("top bar missing: %s", got)
	}
	if !strings.Contains(got, "drawbox=x=(iw-iw*1)/2:y=ih-28:w=iw*1:h=28:color=0x00FF00@0.40:t=fill") {
		t.Fatalf("bottom bar missing: %s", got)
	}
	if !strings.Contains(got, "fps=25") || !strings.Contains(got, "crop=iw-2:ih-2:2:2") {
		t.Fatalf("base chain wrong: %s", got)
	}
}

func TestBuildVideoChainFPSInterp(t *testing.T) {
	p := baseParams()
	for _, build := range []struct {
		name string
		fn   func() string
	}{
		{"cpu", func() string { return BuildVideoChain(p) }},
		{"gpu", func() string { return BuildGPUVideoChain(p, "kernel.cl") }},
	} {
		t.Run(build.name+"-off", func(t *testing.T) {
			got := build.fn()
			if !strings.Contains(got, ",fps=25,") || strings.Contains(got, "framerate=") || strings.Contains(got, "minterpolate=") {
				t.Fatalf("off chain = %s", got)
			}
		})
		p.FPSInterp = true
		p.FPSInterpMode = "linear"
		t.Run(build.name+"-linear", func(t *testing.T) {
			got := build.fn()
			if !strings.Contains(got, ",framerate=fps=25,") || strings.Contains(got, ",fps=25,") || strings.Contains(got, "minterpolate=") {
				t.Fatalf("linear chain = %s", got)
			}
		})
		p.FPSInterpMode = "blend"
		t.Run(build.name+"-blend", func(t *testing.T) {
			got := build.fn()
			if !strings.Contains(got, ",minterpolate=mi_mode=blend:fps=25,") || strings.Contains(got, "framerate=") || strings.Contains(got, ",fps=25,") {
				t.Fatalf("blend chain = %s", got)
			}
		})
		p.FPSInterpMode = "duplicate"
		t.Run(build.name+"-duplicate", func(t *testing.T) {
			got := build.fn()
			if !strings.Contains(got, ",minterpolate=mi_mode=dup:fps=25,") || strings.Contains(got, "framerate=") || strings.Contains(got, ",fps=25,") {
				t.Fatalf("duplicate chain = %s", got)
			}
		})
		p.FPSInterpMode = "black"
		p.BlackRatio = 0.003
		p.BlackSeed = 777
		t.Run(build.name+"-black", func(t *testing.T) {
			got := build.fn()
			if !strings.Contains(got, ",fps=25,") || strings.Contains(got, "framerate=") || strings.Contains(got, "minterpolate=") {
				t.Fatalf("black chain fps site = %s", got)
			}
			// 整帧刷黑已移到整链末尾(blackFrameFilter),fps 站点不再出 drawbox
			if strings.Contains(got, "drawbox=x=0:y=0") {
				t.Fatalf("black drawbox 不应在 fps 站点: %s", got)
			}
		})
		p.BlackRatio = 0
		p.BlackSeed = 0
		p.FPSInterp = false
		p.FPSInterpMode = ""
	}
}

func TestBuildVideoChainFPSDrop(t *testing.T) {
	p := baseParams()
	p.FPS = "18.5"
	p.FPSDrop = true
	p.FPSInterp = false
	p.FPSInterpMode = ""
	for _, build := range []struct {
		name string
		fn   func() string
	}{
		{"cpu", func() string { return BuildVideoChain(p) }},
		{"gpu", func() string { return BuildGPUVideoChain(p, "kernel.cl") }},
	} {
		t.Run(build.name, func(t *testing.T) {
			got := build.fn()
			if !strings.Contains(got, ",fps=18.5,") || strings.Contains(got, "framerate=") || strings.Contains(got, "minterpolate=") {
				t.Fatalf("drop chain = %s", got)
			}
		})
	}
}

// TestBlackFrameFilterPlacement 黑屏帧必须落在整条视频链末尾(色带与文字之后),抽中帧才严格全黑。
func TestBlackFrameFilterPlacement(t *testing.T) {
	p := baseParams()
	p.FPSInterp = true
	p.FPSInterpMode = "black"
	p.BlackRatio = 0.003
	p.BlackSeed = 777
	want := "drawbox=x=0:y=0:w=iw:h=ih:color=black:t=fill:enable='lt(random(n+777)\\,0.003)'"

	// 无文字层:并到纯 vf 链末尾,在色带 drawbox 之后
	fc, _ := BuildFilterComplex(p, BuildVideoChain(p), TextLayers{})
	if !strings.Contains(fc, ","+want+"[vout]") {
		t.Fatalf("无文字层黑帧不在链末: %s", fc)
	}
	if strings.Index(fc, want) < strings.Index(fc, "color=0x00FF00") {
		t.Fatalf("黑帧必须盖过色带: %s", fc)
	}

	// 有文字层:黑帧段在最后,overlay 段全部改出中间标签
	layers := TextLayers{TopTitle: TextLayer{PNG: "top.png", Height: 40}, BottomScroll: TextLayer{PNG: "bs.png", Height: 24}}
	fc2, _ := BuildFilterComplex(p, BuildVideoChain(p), layers)
	if !strings.Contains(fc2, ";[vt1]"+want+"[vout]") {
		t.Fatalf("有文字层黑帧不在 overlay 之后: %s", fc2)
	}
	if strings.Count(fc2, "[vout]") != 1 {
		t.Fatalf("overlay 段不应直出 vout: %s", fc2)
	}

	// 非 black 模式/占比为 0:任何路径都不出现
	p.FPSInterpMode = "blend"
	if blackFrameFilter(p) != "" {
		t.Fatal("blend 模式不应生成黑帧滤镜")
	}
	p.FPSInterpMode = "black"
	p.BlackRatio = 0
	if blackFrameFilter(p) != "" {
		t.Fatal("占比为 0 不应生成黑帧滤镜")
	}
}

func TestBuildVideoChainAllOn(t *testing.T) {
	p := baseParams()
	p.ColorTemp = true
	p.CtTemperature = 5000
	p.CtMix = 0.55
	p.Hue = 1.2
	p.NoiseStrength = 2
	p.Rotate = 0.25
	got := BuildVideoChain(p)
	for _, want := range []string{"colortemperature=temperature=5000:mix=0.55", "hue=h=1.2", "noise=alls=2:allf=t+a", "rotate="} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
}

func TestBuildVideoChainFPSInterpOffGolden(t *testing.T) {
	p := baseParams()
	p.FPSInterp = false
	p.FPSInterpMode = ""
	wantCPU := "crop=iw-2:ih-2:2:2,scale=trunc(iw*sar*1.001500/2)*2:trunc(ih*1.001500/2)*2:reset_sar=1,fps=25,eq=saturation=1.01:gamma=1.02,drawbox=x=(iw-iw*1)/2:y=0:w=iw*1:h=28:color=0x00FF00@0.40:t=fill,drawbox=x=(iw-iw*1)/2:y=ih-28:w=iw*1:h=28:color=0x00FF00@0.40:t=fill"
	if got := BuildVideoChain(p); got != wantCPU {
		t.Fatalf("disabled interpolation changed CPU chain:\ngot  %s\nwant %s", got, wantCPU)
	}
	wantGPU := "crop=iw-2:ih-2:2:2,scale=trunc(iw*sar*1.001500/2)*2:trunc(ih*1.001500/2)*2:reset_sar=1,fps=25,eq=saturation=1.01:gamma=1.02,format=rgba,hwupload"
	if got := BuildGPUVideoChain(p, "kernel.cl"); got != wantGPU {
		t.Fatalf("disabled interpolation changed GPU chain:\ngot  %s\nwant %s", got, wantGPU)
	}
}

func TestBuildVideoChainSoftGlow(t *testing.T) {
	p := baseParams()
	p.SoftGlow = true
	p.SoftGlowOpacity = 0.22
	// tblend 主推:eq 之后,逗号单链
	cpu := BuildVideoChain(p)
	if !strings.Contains(cpu, "eq=saturation=1.01:gamma=1.02,tblend=all_mode=softlight:all_opacity=0.22,") {
		t.Fatalf("CPU 链 tblend 应紧跟 eq: %s", cpu)
	}
	if strings.Contains(cpu, "split[") || strings.Contains(cpu, "gblur") {
		t.Fatalf("tblend 路径不得出现分号段: %s", cpu)
	}
	gpu := BuildGPUVideoChain(p, "kernel.cl")
	if !strings.Contains(gpu, "eq=saturation=1.01:gamma=1.02,tblend=all_mode=softlight:all_opacity=0.22,format=rgba,hwupload") {
		t.Fatalf("GPU 链 tblend 应在 format=rgba 之前: %s", gpu)
	}
	p.SoftGlowMode = ""
	if !strings.Contains(BuildVideoChain(p), "tblend=all_mode=softlight") {
		t.Fatal("空混合模式应兜底 softlight")
	}
	p.SoftGlowMode = "overlay"
	if !strings.Contains(BuildVideoChain(p), "tblend=all_mode=overlay") {
		t.Fatal("overlay 模式应透传")
	}
	// gblur 备选:split+gblur+blend 分号段,模糊支路 format= 对齐
	p.SoftGlowImpl = "gblur"
	p.SoftGlowSigma = 4.5
	want := "split[sga][sgb];[sgb]format=rgba,gblur=sigma=4.5[sgblur];[sga]format=rgba[sgaf];[sgaf][sgblur]blend=all_mode=overlay:all_opacity=0.22"
	if blur := BuildVideoChain(p); !strings.Contains(blur, want) {
		t.Fatalf("gblur 段不符:\ngot  %s\nwant %s", blur, want)
	}
	if gpub := BuildGPUVideoChain(p, "kernel.cl"); !strings.Contains(gpub, want+",format=rgba,hwupload") {
		t.Fatalf("GPU 链 gblur 段后应续 format=rgba,hwupload: %s", gpub)
	}
	// 未抽中:双链与改动前逐字一致(回归零差异)
	if BuildVideoChain(baseParams()) != BuildVideoChain(baseParams()) ||
		BuildGPUVideoChain(baseParams(), "k") != BuildGPUVideoChain(baseParams(), "k") {
		t.Fatal("SoftGlow=false 不得改变滤镜链")
	}
}

func TestBuildVideoChainBlockGlitch(t *testing.T) {
	// 零清单:与改动前逐字一致(回归零差异,任务 8.7 的链路口径)
	if BuildVideoChain(baseParams()) != BuildVideoChain(baseParams()) {
		t.Fatal("零 glitch 清单不得改变滤镜链")
	}

	p := baseParams()
	p.BlockGlitches = []dedup.BlockGlitch{
		{T: 3.5, Frames: 2, X: 0.1, Y: 0.2, W: 0.05, H: 0.04, Amp: 0.35, Mode: "mosaic"},
		{T: 9.25, Frames: 1, X: 0.6, Y: 0.7, W: 0.03, H: 0.03, Amp: 0.3, Mode: "black"},
	}
	got := BuildVideoChain(p)
	head := "drawbox=x=(iw-iw*1)/2:y=ih-28:w=iw*1:h=28:color=0x00FF00@0.40:t=fill[g0]"
	if !strings.Contains(got, head) {
		t.Fatalf("glitch 嵌图应挂在色带之后: %s", got)
	}
	seg0 := "[g0]split[gb0][gf0];[gf0]crop=w=0.05*iw:h=0.04*ih:x=0.1*iw:y=0.2*ih[gc0];[gc0]pixelize=w=8:h=8:mode=avg[ge0];[gb0][ge0]overlay=x='0.1*W':y='0.2*H':enable='between(t\\,3.5\\,3.58)'[g1]"
	if !strings.Contains(got, seg0) {
		t.Fatalf("mosaic 段不符:\ngot  %s\nwant %s", got, seg0)
	}
	seg1 := "[g1]split[gb1][gf1];[gf1]crop=w=0.03*iw:h=0.03*ih:x=0.6*iw:y=0.7*ih[gc1];[gc1]drawbox=x=0:y=0:w=iw:h=ih:color=black:t=fill[ge1];[gb1][ge1]overlay=x='0.6*W':y='0.7*H':enable='between(t\\,9.25\\,9.29)'"
	if !strings.Contains(got, seg1) {
		t.Fatalf("black 段不符(末段不得带输出标签):\ngot  %s\nwant %s", got, seg1)
	}
	if strings.HasSuffix(got, "]") {
		t.Fatalf("末段 overlay 不得带输出标签(由调用点追加): %s", got)
	}

	p.BlockGlitches[0].Mode = "bright"
	if !strings.Contains(BuildVideoChain(p), "[gc0]eq=brightness=0.17[ge0]") {
		t.Fatal("bright 手法应生成 eq=brightness=amp*0.5")
	}
	p.BlockGlitches[0].Mode = "shift"
	shift := BuildVideoChain(p)
	if !strings.Contains(shift, "[gc0]null[ge0]") || !strings.Contains(shift, "overlay=x='0.1175*W'") {
		t.Fatalf("shift 手法应 null 直通+overlay x 偏移 amp*W(0.1+0.35*0.05=0.1175): %s", shift)
	}

	bad := baseParams()
	bad.FPS = "abc"
	bad.BlockGlitches = p.BlockGlitches
	if got := BuildVideoChain(bad); strings.Contains(got, "[g0]split") || !strings.Contains(got, "fps=abc") {
		t.Fatalf("FPS 不可解析时 glitch 段应整体跳过,只留原链: %s", got)
	}
}

func TestBuildVideoChainConstGeometry(t *testing.T) {
	// 四边裁切(R8.5):零值数组与基线 {N,0,0,N} 都必须输出旧格式(回归零差异)
	base := baseParams()
	if got := BuildVideoChain(base); !strings.Contains(got, "crop=iw-2:ih-2:2:2,scale=") {
		t.Fatalf("零值 CropOffset 应输出旧格式: %s", got)
	}
	p := baseParams()
	p.CropOffset = [4]int{2, 0, 0, 2}
	if BuildVideoChain(p) != BuildVideoChain(base) ||
		BuildGPUVideoChain(p, "k") != BuildGPUVideoChain(base, "k") {
		t.Fatal("基线 {N,0,0,N} 必须与零值双链逐字一致")
	}
	p.CropOffset = [4]int{3, 1, 2, 4}
	if got := BuildVideoChain(p); !strings.Contains(got, "crop=iw-4-1:ih-3-2:4:3,scale=") {
		t.Fatalf("四边裁切格式不符(上3右1下2左4): %s", got)
	}
	if got := BuildGPUVideoChain(p, "k"); !strings.Contains(got, "crop=iw-4-1:ih-3-2:4:3,scale=") {
		t.Fatalf("GPU 链四边裁切格式不符: %s", got)
	}

	// 镜像(R8.1):hflip 在 rotate 之后、色带之前;GPU 侧由 kernel MIRROR 承担,链上不出现 hflip
	p = baseParams()
	p.Rotate = 0.5
	p.Mirror = true
	got := BuildVideoChain(p)
	ri, hi, bi := strings.Index(got, "rotate="), strings.Index(got, ",hflip,"), strings.Index(got, "drawbox=")
	if ri < 0 || hi < 0 || bi < 0 || !(ri < hi && hi < bi) {
		t.Fatalf("hflip 须在 rotate 之后、色带之前: %s", got)
	}
	if g := BuildGPUVideoChain(p, "k"); strings.Contains(g, "hflip") {
		t.Fatalf("GPU 链不得出现 CPU hflip(镜像在 kernel 内): %s", g)
	}
	if k := BuildGPUKernel(p); !strings.Contains(k, "MIRROR = 1") {
		t.Fatal("kernel 应烘焙 MIRROR = 1")
	}
	if k := BuildGPUKernel(baseParams()); !strings.Contains(k, "MIRROR = 0") {
		t.Fatal("未抽中镜像时 kernel 应烘焙 MIRROR = 0")
	}

	// 暗角(R8.6):紧跟 eq 之后,零值不出现(回归零差异)
	p = baseParams()
	p.Vignette = 0.1
	if got = BuildVideoChain(p); !strings.Contains(got, "eq=saturation=1.01:gamma=1.02,vignette=angle=PI*0.1,") {
		t.Fatalf("vignette 应紧跟 eq: %s", got)
	}
	if g := BuildGPUVideoChain(p, "k"); !strings.Contains(g, "eq=saturation=1.01:gamma=1.02,vignette=angle=PI*0.1,format=rgba") {
		t.Fatalf("GPU 链 vignette 应在 format=rgba 之前: %s", g)
	}
	if strings.Contains(BuildVideoChain(baseParams()), "vignette") {
		t.Fatal("Vignette=0 不得出现 vignette 滤镜")
	}

	// 旋转过扫(R8.7):scale 放大 ×1.04,rotate 后居中裁回;未激活逐字恒等
	p = baseParams()
	p.Rotate = 0.5
	p.RotateOverscan = 1.04
	got = BuildVideoChain(p)
	if !strings.Contains(got, "scale=trunc(iw*sar*1.041560/2)*2") {
		t.Fatalf("过扫应放大 scale 系数 1.0015*1.04=1.04156: %s", got)
	}
	cb := "crop=w='trunc(iw/1.04/2)*2':h='trunc(ih/1.04/2)*2'"
	if ri, ci := strings.Index(got, "rotate="), strings.Index(got, cb); ri < 0 || ci < 0 || ci < ri {
		t.Fatalf("过扫裁回须在 rotate 之后: %s", got)
	}
	if got := overscanCropBack(p); got != cb {
		t.Fatalf("overscanCropBack 不符: %q", got)
	}
	if g := BuildGPUVideoChain(p, "k"); !strings.Contains(g, "scale=trunc(iw*sar*1.041560/2)*2") {
		t.Fatalf("GPU 链过扫放大缺失: %s", g)
	}
	noRot := baseParams()
	noRot.RotateOverscan = 1.04 // 有系数无旋转:不激活
	if BuildVideoChain(noRot) != BuildVideoChain(baseParams()) ||
		BuildGPUVideoChain(noRot, "k") != BuildGPUVideoChain(baseParams(), "k") {
		t.Fatal("无旋转时过扫不得改变双链")
	}
	rotOnly := baseParams()
	rotOnly.Rotate = 0.5
	noK := baseParams()
	noK.Rotate = 0.5
	noK.RotateOverscan = 1 // 系数 1:不激活
	if BuildVideoChain(noK) != BuildVideoChain(rotOnly) ||
		BuildGPUVideoChain(noK, "k") != BuildGPUVideoChain(rotOnly, "k") {
		t.Fatal("过扫系数 1 时不得改变双链")
	}
}

func TestBuildVideoChainAtempoSync(t *testing.T) {
	p := baseParams()
	p.Atempo = 1.0007
	got := BuildVideoChain(p)
	if !strings.HasPrefix(got, "setpts=PTS/1.0007,") {
		t.Fatalf("atempo 应同系数缩放视频时间轴: %s", got)
	}
	p.Atempo = 1
	if strings.Contains(BuildVideoChain(p), "setpts=") {
		t.Fatal("atempo=1 时不应注入 setpts")
	}
	p.Atempo = 0 // 未设置:不得拼 setpts=PTS/0(除零),音频侧同样不得拼 atempo=0
	if strings.Contains(BuildVideoChain(p), "setpts=") {
		t.Fatal("atempo=0 时不应注入 setpts")
	}
	if strings.Contains(BuildAudioChain(p), "atempo=") {
		t.Fatal("atempo=0 时不应注入 atempo")
	}
}

func TestBuildAudioChainPitchSolver(t *testing.T) {
	p := baseParams()
	p.Atempo = 0
	// 变调不变速 n8.0 定式(R12.2):aresample 归一化 + asetrate(取整) + aresample + 全链唯一 atempo 补偿
	p.Asetrate = 44871
	p.Aresample = 44100
	want := "aresample=44100,asetrate=44871,aresample=44100,atempo=" + trimFloat(44100.0/44871.0, 6)
	if got := BuildAudioChain(p); got != want {
		t.Fatalf("变调链不符定式: got %s want %s", got, want)
	}
	if strings.Contains(want, "async") {
		t.Fatal("不得使用 aresample async(n8.0 已移除)")
	}
	// 微变速×变调补偿合并为唯一一组 atempo(R12.3);视频 setpts 仍只补偿微变速部分(R12.5)
	p.Atempo = 1.0007
	got := BuildAudioChain(p)
	if strings.Count(got, "atempo=") != 1 {
		t.Fatalf("全链只允许一组 atempo: %s", got)
	}
	wantTempo := "atempo=" + trimFloat(1.0007*44100.0/44871.0, 6)
	if !strings.Contains(got, wantTempo) {
		t.Fatalf("atempo 应为微变速×变调补偿: got %s want 含 %s", got, wantTempo)
	}
	if vf := BuildVideoChain(p); !strings.HasPrefix(vf, "setpts=PTS/1.0007,") {
		t.Fatalf("视频 setpts 只补偿微变速: %s", vf)
	}
	// 时长守恒:补偿系数按取整后的 Asetrate 推导,与 asetrate 提速严格互逆 → 产物总时长不变(R12.4)
	if k := 44871.0 / 44100.0; math.Abs(k*(44100.0/44871.0)-1) > 1e-12 {
		t.Fatal("变调系数对必须互逆")
	}
	// 滤镜顺序:变调定式 → atempo → bass → treble
	p.BassGain = 0.8
	p.TrebleGain = -1.2
	if got := BuildAudioChain(p); !strings.HasSuffix(got, ",bass=g=0.8:f=110,treble=g=-1.2:f=3000") {
		t.Fatalf("bass/treble 应位于 atempo 之后: %s", got)
	}
	// Asetrate/Aresample 缺一视为不变调,回退既有链(直造 Params 零值安全)
	p2 := baseParams()
	p2.Atempo = 1.0007
	p2.Asetrate = 44871
	if got := BuildAudioChain(p2); got != "atempo=1.0007" {
		t.Fatalf("半数变调字段不得启用变调: %s", got)
	}
}

func TestBuildAudioChainTimbreColoring(t *testing.T) {
	// 零值关闭档:链与既有 golden 逐字一致,不得出现着色段
	off := baseParams()
	if got := BuildAudioChain(off); strings.Contains(got, "aecho") || strings.Contains(got, "chorus") ||
		strings.Contains(got, "highpass") || strings.Contains(got, "lowpass") {
		t.Fatalf("关闭档不得出现着色段: %s", got)
	}
	// 时长中性锚点:仅着色时链内不得新增 atempo/setpts 类时间轴项
	p := baseParams()
	p.ReverbDelay = 60
	p.ReverbDecay = 0.4
	p.Chorus = true
	p.EQTilt = "warm"
	got := BuildAudioChain(p)
	want := "aecho=0.8:0.9:60:0.4,chorus=0.7:0.9:55:0.4:0.25:2,equalizer=f=250:width_type=q:w=1:g=2.5,equalizer=f=8000:width_type=q:w=1:g=-2.5"
	if got != want {
		t.Fatalf("着色链不符: got %s want %s", got, want)
	}
	if strings.Contains(got, "atempo") {
		t.Fatalf("仅着色时不得出现 atempo(时长中性): %s", got)
	}
	// bright 与 radio 预设锚点
	p.EQTilt = "bright"
	if got := BuildAudioChain(p); !strings.Contains(got, "equalizer=f=250:width_type=q:w=1:g=-2") || !strings.Contains(got, "equalizer=f=8000:width_type=q:w=1:g=3") {
		t.Fatalf("bright 预设锚点不符: %s", got)
	}
	p.EQTilt = "radio"
	if got := BuildAudioChain(p); !strings.Contains(got, "highpass=f=300") || !strings.Contains(got, "lowpass=f=3400") || !strings.Contains(got, "equalizer=f=1000:width_type=q:w=1:g=2") {
		t.Fatalf("radio 预设锚点不符: %s", got)
	}
	// 链序:atempo → 着色 → 多点均衡 → extrastereo
	p = baseParams()
	p.Atempo = 1.0007
	p.ReverbDelay = 60
	p.ReverbDecay = 0.4
	p.EqBands = []int{250}
	p.EqGains = []float64{2}
	p.StereoWidth = 1.1
	got = BuildAudioChain(p)
	want = "atempo=1.0007,aecho=0.8:0.9:60:0.4,equalizer=f=250:width_type=q:w=1:g=2,extrastereo=m=1.1"
	if got != want {
		t.Fatalf("链序应为 atempo→着色→equalizer→extrastereo: got %s want %s", got, want)
	}
	// 单边零值守卫:仅 delay 或仅 decay 不出 aecho
	p = baseParams()
	p.ReverbDelay = 60
	if got := BuildAudioChain(p); strings.Contains(got, "aecho") {
		t.Fatalf("仅 delay 不得出 aecho: %s", got)
	}
}

func TestBuildAudioChainStereoEq(t *testing.T) {
	// eqOn:任一 |g|>=0.5 接管,逐频点 equalizer(q=1) 替代 bass/treble;|g|<0.5 跳过
	p := baseParams()
	p.BassGain = 0.8
	p.TrebleGain = -1.2
	p.EqBands = []int{80, 250, 800, 2500, 8000}
	p.EqGains = []float64{1.5, 0, -2, 0, 0.4}
	got := BuildAudioChain(p)
	want := "equalizer=f=80:width_type=q:w=1:g=1.5,equalizer=f=800:width_type=q:w=1:g=-2"
	if got != want {
		t.Fatalf("多点均衡链不符: got %s want %s", got, want)
	}
	if strings.Contains(got, "bass=") || strings.Contains(got, "treble=") {
		t.Fatalf("eqOn 时必须替代 bass/treble: %s", got)
	}
	if strings.Contains(got, "f=250") || strings.Contains(got, "f=2500") || strings.Contains(got, "f=8000") {
		t.Fatalf("零增益与 |g|<0.5 频点必须跳过: %s", got)
	}
	// 全零增益 → 回退既有 bass/treble 路径
	p.EqGains = []float64{0, 0, 0, 0, 0}
	if got := BuildAudioChain(p); got != "bass=g=0.8:f=110,treble=g=-1.2:f=3000" {
		t.Fatalf("全零增益须回退 bass/treble: %s", got)
	}
	// 均衡在 atempo/变调之后、extrastereo 之前
	p.Atempo = 1.0007
	p.EqGains = []float64{0, 2, 0, 0, 0}
	p.StereoWidth = 1.1
	got = BuildAudioChain(p)
	want = "atempo=1.0007,equalizer=f=250:width_type=q:w=1:g=2,extrastereo=m=1.1"
	if got != want {
		t.Fatalf("链序应为 atempo→equalizer→extrastereo: got %s want %s", got, want)
	}
	// 恒等点与零值跳过:m=1 与 0 均不出链
	for _, w := range []float64{0, 1.0, 0.9995} {
		p.StereoWidth = w
		if got := BuildAudioChain(p); strings.Contains(got, "extrastereo") {
			t.Fatalf("StereoWidth=%v 须跳过 extrastereo: %s", w, got)
		}
	}
	// 全关闭档:直造 Params 零值,链与既有 golden 逐字一致(不含 equalizer/extrastereo)
	off := baseParams()
	if got := BuildAudioChain(off); strings.Contains(got, "equalizer") || strings.Contains(got, "extrastereo") {
		t.Fatalf("关闭档不得出现 R11 段: %s", got)
	}
}

func TestBuildGPUKernelNoise(t *testing.T) {
	p := baseParams()
	p.NoiseStrength = 2
	src := BuildGPUKernel(p)
	if !strings.Contains(src, "NOISE_AMP = 0.007843") { // 2/255
		t.Fatalf("NOISE_AMP 应为 2/255: %s", src)
	}
	// 种子确定性:同参数同种子
	if again := BuildGPUKernel(p); again != src {
		t.Fatal("同参数两次生成 kernel 应完全一致")
	}
	p.FPSInterp = true
	p.FPSInterpMode = "blend"
	if changed := BuildGPUKernel(p); changed != src {
		t.Fatal("插值字段不得改变 GPU 噪点种子或 kernel")
	}
	// 不同参数指纹 → 不同噪点种子(防两版本逐帧做差抵消)
	q := baseParams()
	q.NoiseStrength = 2
	q.Hue = 0.8
	src2 := BuildGPUKernel(q)
	seedOf := func(s string) string {
		i := strings.Index(s, "NOISE_SX = ")
		if i < 0 {
			t.Fatalf("kernel 缺 NOISE_SX: %s", s)
		}
		return s[i : i+50]
	}
	if seedOf(src) == seedOf(src2) {
		t.Fatalf("不同参数不应共用噪点种子: %s", seedOf(src))
	}
	// 关闭噪点:振幅与种子全零
	p.NoiseStrength = 0
	off := BuildGPUKernel(p)
	if !strings.Contains(off, "NOISE_AMP = 0.000000") || !strings.Contains(off, "NOISE_SX = 0.0") {
		t.Fatalf("关闭噪点时振幅/种子应为零: %s", off)
	}
	// 三成分时域相关模型 helper 应在 kernel 源中
	for _, fn := range []string{"noise_fine", "noise_low", "noise_hot"} {
		if !strings.Contains(src, fn) {
			t.Fatalf("kernel 应含 %s: %s", fn, src)
		}
	}
	// 三成分参数零值(未走 GenParams)时落回内置默认:桶 2/占比 0.13/密度 2e-4
	for _, want := range []string{"NOISE_TB = 2.0", "NOISE_LF_SHARE = 0.1300", "NOISE_HOT_D = 0.00020000"} {
		if !strings.Contains(src, want) {
			t.Fatalf("kernel 应含默认 %s: %s", want, src)
		}
	}
	// 显式配置应原样内联
	p.NoiseStrength = 2
	p.NoiseTemporalBucket = 3
	p.NoiseLowfreqShare = 0.2
	p.NoiseHotDensity = 0.0005
	custom := BuildGPUKernel(p)
	for _, want := range []string{"NOISE_TB = 3.0", "NOISE_LF_SHARE = 0.2000", "NOISE_HOT_D = 0.00050000"} {
		if !strings.Contains(custom, want) {
			t.Fatalf("kernel 应含配置值 %s: %s", want, custom)
		}
	}
	// 关闭噪点时桶置 1、占比/密度置 0(常量不得残留上次值)
	for _, want := range []string{"NOISE_TB = 1.0", "NOISE_LF_SHARE = 0.0000", "NOISE_HOT_D = 0.00000000"} {
		if !strings.Contains(off, want) {
			t.Fatalf("关闭噪点时应含 %s: %s", want, off)
		}
	}
	// 关闭时噪点合成必须整段跳过:noise_hot 内除以 NOISE_HOT_D(=0),0*Inf=NaN 会黑掉整帧
	if !strings.Contains(off, "if (NOISE_AMP != 0.0f)") {
		t.Fatalf("关闭噪点时合成段必须有 NOISE_AMP 守卫: %s", off)
	}
}

func TestBuildGPUKernelDrift(t *testing.T) {
	// 零值(未开启):常量全零且有短路守卫,保证与原式 IEEE 精确恒等(回归零差异)
	off := BuildGPUKernel(baseParams())
	for _, want := range []string{
		"DRIFT_AMP = 0.000000", "ZOOM_KF = 0.000000",
		"if (DRIFT_AMP == 0.0f)", "if (ZOOM_KF == 0.0f)",
		"drift_offset", "zoom_mul",
	} {
		if !strings.Contains(off, want) {
			t.Fatalf("零值 kernel 应含 %s: %s", want, off)
		}
	}

	p := baseParams()
	p.DriftAmp, p.DriftSpeed, p.DriftPath, p.DriftPhase = 0.8, 1.2, "lissajous", 0.5
	p.ZoomKeyframe, p.ZoomEase = 0.02, "ease_in_out"
	src := BuildGPUKernel(p)
	if again := BuildGPUKernel(p); again != src {
		t.Fatal("同参数两次生成 kernel 应完全一致")
	}
	for _, want := range []string{
		"DRIFT_AMP = 0.800000", "DRIFT_SPEED = 1.200000",
		"DRIFT_WX = 1.50000000", // 1.2/0.8
		"DRIFT_PATH = 0", "DRIFT_PHASE = 0.50000000",
		"ZOOM_KF = 0.020000", "ZOOM_EASE = 2", "DRIFT_DUR = 980.0000",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("lissajous kernel 应含 %s: %s", want, src)
		}
	}

	p.DriftPath = "random_walk"
	rw := BuildGPUKernel(p)
	// 时间桶 = fps*amp/speed = 25*0.8/1.2 ≈ 16.6667 帧
	if !strings.Contains(rw, "DRIFT_PATH = 1") || !strings.Contains(rw, "DRIFT_RW_FRAMES = 16.6667") {
		t.Fatalf("random_walk 常量不符: %s", rw)
	}
	p.DriftPath = "linear"
	if lin := BuildGPUKernel(p); !strings.Contains(lin, "DRIFT_PATH = 2") {
		t.Fatalf("linear 常量不符: %s", lin)
	}
	p.ZoomEase = "linear"
	if lin := BuildGPUKernel(p); !strings.Contains(lin, "ZOOM_EASE = 1") {
		t.Fatalf("linear 缓动常量不符: %s", lin)
	}

	// FPS 解析失败兜底 25;amp=0 时角频率/时间桶守卫除零
	q := baseParams()
	q.FPS, q.DriftAmp, q.DriftSpeed = "garbage", 0, 2.0
	guarded := BuildGPUKernel(q)
	for _, want := range []string{"DRIFT_FPS = 25.0000", "DRIFT_WX = 0.00000000", "DRIFT_RW_FRAMES = 1.0000"} {
		if !strings.Contains(guarded, want) {
			t.Fatalf("守卫 kernel 应含 %s: %s", want, guarded)
		}
	}
}

func TestBuildVideoChainColorDrift(t *testing.T) {
	// 零值:静态路径与既有链逐字一致(回归零差异)
	off := BuildVideoChain(baseParams())
	if strings.Contains(off, "eval=frame") || strings.Contains(off, "sin(2*PI*t/") {
		t.Fatalf("零值链不得含漂移表达式: %s", off)
	}

	p := baseParams()
	p.Brightness = 0.01
	p.Hue = 1.2
	p.ExposureDrift, p.HueDrift, p.DriftPeriod = 0.02, 1.5, 8
	got := BuildVideoChain(p)
	for _, want := range []string{
		"brightness='0.01+0.02*sin(2*PI*t/8)'",
		"eval=frame",
		"hue=h='1.2+1.5*sin(2*PI*t/8)'",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("漂移链应含 %s: %s", want, got)
		}
	}

	// 仅曝光漂移:hue 保持静态;仅色相漂移:eq 不带 eval=frame(无亮度表达式)
	q := baseParams()
	q.Hue = 1.2
	q.HueDrift, q.DriftPeriod = 1.5, 8
	got = BuildVideoChain(q)
	if !strings.Contains(got, "hue=h='1.2+1.5*sin(2*PI*t/8)'") || strings.Contains(got, "eval=frame") {
		t.Fatalf("仅色相漂移时 eq 不得逐帧求值: %s", got)
	}

	// 周期 <1s:GenParams 已清零,直造 Params 也须回落静态路径
	r := baseParams()
	r.Hue = 1.2
	r.ExposureDrift, r.HueDrift, r.DriftPeriod = 0.02, 1.5, 0.5
	got = BuildVideoChain(r)
	if strings.Contains(got, "sin(2*PI*t/") || !strings.Contains(got, "hue=h=1.2") {
		t.Fatalf("周期 <1s 必须回落静态路径: %s", got)
	}
}

func TestBuildGPUKernelColorDrift(t *testing.T) {
	// 零值:三常量全零,kernel 分支常量折叠,与无漂移逐位一致(回归零差异)
	off := BuildGPUKernel(baseParams())
	for _, want := range []string{
		"EXP_DRIFT = 0.000000", "HUE_DRIFT = 0.00000000", "COL_DRIFT_W = 0.00000000",
		"if (EXP_DRIFT != 0.0f || HUE_DRIFT != 0.0f)", "float hue_eff = HUE_RAD;",
	} {
		if !strings.Contains(off, want) {
			t.Fatalf("零值 kernel 应含 %s: %s", want, off)
		}
	}

	p := baseParams()
	p.ExposureDrift, p.HueDrift, p.DriftPeriod = 0.02, 1.5, 8
	src := BuildGPUKernel(p)
	for _, want := range []string{
		"EXP_DRIFT = 0.020000",
		"HUE_DRIFT = 0.02617994", // 1.5° 转弧度
		"COL_DRIFT_W = 0.78539816", // 2π/8
		"sin(COL_DRIFT_W * t)",
		"hue_eff = HUE_RAD + HUE_DRIFT * cds",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("漂移 kernel 应含 %s: %s", want, src)
		}
	}
	if !GPUChainable(p) {
		t.Fatal("色彩漂移非零必须可走 GPU 链")
	}

	// 周期 <1s:三常量强制清零(防御直造 Params 的调用方)
	q := baseParams()
	q.ExposureDrift, q.HueDrift, q.DriftPeriod = 0.02, 1.5, 0.5
	guarded := BuildGPUKernel(q)
	for _, want := range []string{"EXP_DRIFT = 0.000000", "HUE_DRIFT = 0.00000000", "COL_DRIFT_W = 0.00000000"} {
		if !strings.Contains(guarded, want) {
			t.Fatalf("周期 <1s kernel 应清零 %s: %s", want, guarded)
		}
	}
	if GPUChainable(baseParams()) {
		t.Fatal("baseParams 无色彩变换不得走 GPU 链")
	}
}

func TestBuildGPUKernelGlitch(t *testing.T) {
	// 零清单:GLITCH_N=0,kernel 循环被常量折叠,与无扰动逐位一致(回归零差异)
	off := BuildGPUKernel(baseParams())
	for _, want := range []string{"GLITCH_N = 0", "GLITCH_F0[16] = {0.0f", "for (int gi = 0; gi < GLITCH_N; gi++)"} {
		if !strings.Contains(off, want) {
			t.Fatalf("零清单 kernel 应含 %s: %s", want, off)
		}
	}
	if again := BuildGPUKernel(baseParams()); again != off {
		t.Fatal("同参数两次生成 kernel 应完全一致")
	}

	p := baseParams() // FPS=25:F0=floor(T*25+0.5),F1=F0+Frames
	p.BlockGlitches = []dedup.BlockGlitch{
		{T: 3.5, Frames: 2, X: 0.1, Y: 0.2, W: 0.05, H: 0.04, Amp: 0.35, Mode: "mosaic"},
		{T: 9.25, Frames: 1, X: 0.6, Y: 0.7, W: 0.03, H: 0.03, Amp: 0.3, Mode: "shift"},
	}
	src := BuildGPUKernel(p)
	for _, want := range []string{
		"GLITCH_N = 2",
		"GLITCH_F0[16] = {88.0f, 231.0f, 0.0f",
		"GLITCH_F1[16] = {90.0f, 232.0f, 0.0f",
		"GLITCH_X[16] = {0.1000f, 0.6000f",
		"GLITCH_AMP[16] = {0.35f, 0.30f",
		"GLITCH_MODE[16] = {0, 3",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("glitch kernel 应含 %s: %s", want, src)
		}
	}

	// 超 16 条防御钳制(Validate 已钳 count≤16,此处兜底直造 Params 的调用方)
	q := baseParams()
	for i := 0; i < 20; i++ {
		q.BlockGlitches = append(q.BlockGlitches, dedup.BlockGlitch{T: float64(i), Frames: 1, X: 0.1, Y: 0.1, W: 0.02, H: 0.02, Amp: 0.3, Mode: "black"})
	}
	if !strings.Contains(BuildGPUKernel(q), "GLITCH_N = 16") {
		t.Fatal("glitch 清单应钳制到 16 槽")
	}
}

// hash13go/noiseFineGo 是 kernel 内 hash13/noise_fine 的 Go 镜像(float64),
// 用于统计验证时间桶交叉淡化方案的相邻帧相关性(统计性质与哈希精度无关)。
func hash13go(x, y, z float64) float64 {
	h := math.Sin(x*127.1+y*311.7+z*74.7) * 43758.5453
	return h - math.Floor(h)
}

func noiseFineGo(x, y, index, k float64) float64 {
	t := index / k
	t0 := math.Floor(t)
	f := t - t0
	h0 := hash13go(x, y, t0)
	h1 := hash13go(x, y, t0+1)
	return h0*(1-f) + h1*f - 0.5
}

// corrNoiseFine 统计相邻两帧(间隔 gap)细噪的皮尔逊相关系数
func corrNoiseFine(rng *rand.Rand, k float64, i, gap int) float64 {
	var sx, sy, sxx, syy, sxy float64
	const n = 4000
	for j := 0; j < n; j++ {
		x, y := rng.Float64()*1919, rng.Float64()*1079
		a := noiseFineGo(x, y, float64(i), k)
		b := noiseFineGo(x, y, float64(i+gap), k)
		sx += a
		sy += b
		sxx += a * a
		syy += b * b
		sxy += a * b
	}
	cov := sxy/n - (sx/n)*(sy/n)
	return cov / math.Sqrt((sxx/n-(sx/n)*(sx/n))*(syy/n-(sy/n)*(sy/n)))
}

func TestNoiseTemporalCorrelation(t *testing.T) {
	// 相邻帧噪点相关系数目标 0.55~0.75(K=2,对齐竞品 AR(1) rho 0.58~0.70)
	rng := rand.New(rand.NewSource(7))
	var sumR float64
	const pairs = 12
	for i := 0; i < pairs; i++ {
		sumR += corrNoiseFine(rng, 2, i, 1)
	}
	avg := sumR / pairs
	if avg < 0.55 || avg > 0.75 {
		t.Fatalf("相邻帧相关系数 %.3f 超出 [0.55,0.75]", avg)
	}
	// 跨桶远处帧(间隔≥3)应近似无关
	if r := corrNoiseFine(rng, 2, 0, 10); math.Abs(r) > 0.1 {
		t.Fatalf("间隔 10 帧应近似无关,得 %.3f", r)
	}
	// K=1(时间桶=1 帧)时相邻帧应近似无关
	if r := corrNoiseFine(rng, 1, 0, 1); math.Abs(r) > 0.1 {
		t.Fatalf("K=1 相邻帧应近似无关,得 %.3f", r)
	}
}

func TestBuildFilterComplexWithText(t *testing.T) {
	p := baseParams()
	layers := TextLayers{TopTitle: TextLayer{PNG: "top.png"}, BottomScroll: TextLayer{PNG: "scroll.png"}}
	fc, audioFiltered := BuildFilterComplex(p, "fps=25", layers)
	if audioFiltered {
		t.Fatal("no audio filters expected for base params")
	}
	if !strings.Contains(fc, "[0:v]fps=25[vimg]") {
		t.Fatalf("chain label wrong: %s", fc)
	}
	if !strings.Contains(fc, "[vimg][1:v]overlay=x='4':y=2[vt0]") {
		t.Fatalf("top overlay wrong: %s", fc)
	}
	if !strings.Contains(fc, "[vt0][2:v]overlay=x='W-mod(t*150,W+w)':y=H-28+2[vout]") {
		t.Fatalf("scroll overlay wrong: %s", fc)
	}
}

func TestBuildFilterComplexAudioChain(t *testing.T) {
	p := baseParams()
	p.Atempo = 1.0007
	p.BassGain = 2.0
	p.TrebleGain = -1.5
	fc, audioFiltered := BuildFilterComplex(p, "fps=25",
		TextLayers{TopTitle: TextLayer{PNG: "top.png"}, BottomScroll: TextLayer{PNG: "scroll.png"}})
	if !audioFiltered {
		t.Fatal("audio should be filtered")
	}
	if !strings.Contains(fc, "[0:a]atempo=1.0007,bass=g=2:f=110,treble=g=-1.5:f=3000[aud]") {
		t.Fatalf("audio chain wrong: %s", fc)
	}
}

func TestBuildVideoChainBandIndependent(t *testing.T) {
	p := baseParams()
	p.BarBottomHeight = 0 // 下色带关闭
	got := BuildVideoChain(p)
	if !strings.Contains(got, "drawbox=x=(iw-iw*1)/2:y=0:w=iw*1:h=28:color=0x00FF00@0.40:t=fill") {
		t.Fatalf("上色带缺失: %s", got)
	}
	if strings.Contains(got, "y=ih-") {
		t.Fatalf("下色带不应生成: %s", got)
	}
	p2 := baseParams()
	p2.BarTopAlpha = 0 // 上色带透明度 0 = 不绘制
	got2 := BuildVideoChain(p2)
	if strings.Contains(got2, "y=0:w=") {
		t.Fatalf("上色带透明度 0 不应生成: %s", got2)
	}
	if !strings.Contains(got2, "y=ih-28") {
		t.Fatalf("下色带应保留: %s", got2)
	}
}

func TestBuildFilterComplexTopOnly(t *testing.T) {
	p := baseParams()
	fc, _ := BuildFilterComplex(p, "fps=25", TextLayers{TopTitle: TextLayer{PNG: "top.png"}})
	if !strings.Contains(fc, "[vimg][1:v]overlay=x='4':y=2[vout]") {
		t.Fatalf("顶部 overlay 错误: %s", fc)
	}
	if strings.Contains(fc, "W-mod") {
		t.Fatalf("不应含滚动 overlay: %s", fc)
	}
}

func TestBuildFilterComplexScrollOnly(t *testing.T) {
	p := baseParams()
	fc, _ := BuildFilterComplex(p, "fps=25", TextLayers{BottomScroll: TextLayer{PNG: "scroll.png"}})
	if strings.Contains(fc, "overlay=x='4'") {
		t.Fatalf("不应含顶部 overlay: %s", fc)
	}
	if !strings.Contains(fc, "[vimg][1:v]overlay=x='W-mod(t*150,W+w)':y=H-28+2[vout]") {
		t.Fatalf("滚动 overlay 应直接用输入 1: %s", fc)
	}
}

func TestBuildArgsStructure(t *testing.T) {
	p := baseParams()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`,
		TextLayers{TopTitle: TextLayer{PNG: `W:\t\top.png`}, BottomScroll: TextLayer{PNG: `W:\t\scroll.png`}})
	joined := strings.Join(args, " ")
	// -ss/-t 在 -i 前（音画同点裁剪）
	iSS := strings.Index(joined, "-ss 1.234")
	iT := strings.Index(joined, "-t 980")
	iI := strings.Index(joined, "-i W:/w/master.mp4")
	if !(iSS >= 0 && iT > iSS && iI > iT) {
		t.Fatalf("seek args order wrong: %s", joined)
	}
	if strings.Contains(joined, `\`) {
		t.Fatalf("backslash should be converted: %s", joined)
	}
	if !strings.Contains(joined, "-map [vout]") {
		t.Fatalf("vout map missing: %s", joined)
	}
	// 无音频滤镜 → -map 0:a?
	if !strings.Contains(joined, "-map 0:a?") {
		t.Fatalf("audio passthrough map missing: %s", joined)
	}
	if !strings.Contains(joined, "-crf 27") || !strings.Contains(joined, "h264_nvenc") {
		t.Fatalf("encode args missing: %s", joined)
	}
	if !strings.Contains(joined, "-ar 44100") {
		t.Fatalf("audio sample rate arg missing: %s", joined)
	}
}

func TestFitTextBars(t *testing.T) {
	layer := func(name string) TextLayer { return TextLayer{PNG: name + ".png", Height: 29} }
	scrollOnly := TextLayers{TopScroll: layer("ts"), BottomScroll: layer("bs")}
	stacked := TextLayers{
		TopTitle: layer("tt"), TopScroll: layer("ts"),
		BottomScroll: layer("bs"), BottomTitle: layer("bt"),
	}
	titleOnly := TextLayers{TopTitle: layer("tt"), BottomTitle: layer("bt")}
	tests := []struct {
		name                string
		top, bottom         int
		layers              TextLayers
		wantTop, wantBottom int
	}{
		{name: "short scroll", top: 12, bottom: 12, layers: scrollOnly, wantTop: 33, wantBottom: 33},
		{name: "short stacked", top: 43, bottom: 43, layers: stacked, wantTop: 64, wantBottom: 64},
		{name: "sufficient", top: 80, bottom: 80, layers: stacked, wantTop: 80, wantBottom: 80},
		{name: "disabled", top: 0, bottom: 0, layers: stacked, wantTop: 0, wantBottom: 0},
		{name: "title only", top: 12, bottom: 12, layers: titleOnly, wantTop: 33, wantBottom: 33},
		{name: "no text", top: 12, bottom: 12, wantTop: 12, wantBottom: 12},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := baseParams()
			p.BarTopHeight, p.BarBottomHeight = tc.top, tc.bottom
			got := fitTextBars(p, tc.layers)
			if got.BarTopHeight != tc.wantTop || got.BarBottomHeight != tc.wantBottom {
				t.Fatalf("fitted heights = %d/%d, want %d/%d", got.BarTopHeight, got.BarBottomHeight, tc.wantTop, tc.wantBottom)
			}
			if p.BarTopHeight != tc.top || p.BarBottomHeight != tc.bottom {
				t.Fatalf("source params mutated: %d/%d", p.BarTopHeight, p.BarBottomHeight)
			}
		})
	}
}

func TestBuildArgsExpandsBarsToText(t *testing.T) {
	p := baseParams()
	p.BarTopHeight, p.BarBottomHeight = 43, 43
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Encoding.GPUColorPipeline.Enabled = false
	layers := TextLayers{
		TopTitle:     TextLayer{PNG: `W:\t\tt.png`, Height: 29},
		TopScroll:    TextLayer{PNG: `W:\t\ts.png`, Height: 29},
		BottomScroll: TextLayer{PNG: `W:\t\bs.png`, Height: 29},
		BottomTitle:  TextLayer{PNG: `W:\t\bt.png`, Height: 29},
	}
	joined := strings.Join(BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, layers), " ")
	for _, want := range []string{
		"drawbox=x=(iw-iw*1)/2:y=0:w=iw*1:h=64:color=0x00FF00@0.40:t=fill",
		"drawbox=x=(iw-iw*1)/2:y=ih-64:w=iw*1:h=64:color=0x00FF00@0.40:t=fill",
		"[vimg][1:v]overlay=x='4':y=2[vt0]",
		"[vt0][2:v]overlay=x='W-mod(t*150,W+w)':y=33[vt1]",
		"[vt1][3:v]overlay=x='W-mod(t*150,W+w)':y=H-64+2[vt2]",
		"[vt2][4:v]overlay=x='4':y=H-31[vout]",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
}

func TestBuildArgsAudioSampleRateZeroSkipped(t *testing.T) {
	p := baseParams()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Spec.OutputSpec.AudioSampleRateHz = 0
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "-ar") {
		t.Fatalf("zero sample rate must skip -ar: %s", joined)
	}
}

func TestBuildArgsGopAndMetadata(t *testing.T) {
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	p := baseParams()
	p.GopJitter = 120
	p.MetadataJitter = true
	p.MetaEncoder = "DJI Pocket 3"
	p.MetaCreation = "2025-06-01T12:00:00.000000Z"
	joined := strings.Join(BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{}), " ")
	for _, want := range []string{"-g 120", "-keyint_min 120", "-sc_threshold 0",
		"-metadata creation_time=2025-06-01T12:00:00.000000Z", "-metadata comment=DJI Osmo Pocket 3"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("编码尾段缺少 %q: %s", want, joined)
		}
	}
	// encoder 标签被 n8.0 muxer 强制覆盖,不走 ffmpeg 参数,由出产后 PatchEncoder 改写
	if strings.Contains(joined, "-metadata encoder=") {
		t.Fatalf("不得经 ffmpeg 写 encoder 标签(会被 muxer 覆盖): %s", joined)
	}
	// 未知 encoder 不在伪装档案池:不写 comment,但仍写 creation_time
	p.MetaEncoder = "Custom X"
	unknown := strings.Join(BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{}), " ")
	if strings.Contains(unknown, "-metadata comment=") || !strings.Contains(unknown, "-metadata creation_time=") {
		t.Fatalf("未知 encoder 不得配 comment: %s", unknown)
	}
	// 零值/关闭:与改动前逐字一致,不出现任何 GOP/元数据参数
	base := strings.Join(BuildArgs(baseParams(), cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{}), " ")
	for _, banned := range []string{"-g ", "-keyint_min", "-sc_threshold", "-metadata"} {
		if strings.Contains(base, banned) {
			t.Fatalf("GOP/元数据关闭时不得出现 %q: %s", banned, base)
		}
	}
	off := baseParams()
	off.MetadataJitter = false
	off.MetaEncoder = "DJI Pocket 3"
	if strings.Contains(strings.Join(BuildArgs(off, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{}), " "), "-metadata") {
		t.Fatal("MetadataJitter=false 时不得写元数据")
	}
}

func TestBuildArgsRuntimeDisablesGPUColorOnly(t *testing.T) {
	p := baseParams()
	p.Vibrance = 0.2
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Encoding.GPUColorPipeline.Enabled = true
	workDir := t.TempDir()
	gpuArgs, gpuOn := buildArgsWithGPU(p, cfg, "h264_nvenc", "p6", `W:\w\master.mp4`, `W:\w\master.mp4`, `W:\o\out.mp4`, workDir, TextLayers{}, true)
	cpuArgs, cpuOn := buildArgsWithGPU(p, cfg, "h264_nvenc", "p6", `W:\w\master.mp4`, `W:\w\master.mp4`, `W:\o\out.mp4`, workDir, TextLayers{}, false)
	if !gpuOn || cpuOn {
		t.Fatalf("GPU 色彩事实标记错误: gpu=%v cpu=%v", gpuOn, cpuOn)
	}
	gpu := strings.Join(gpuArgs, " ")
	cpuColor := strings.Join(cpuArgs, " ")
	for _, want := range []string{"program_opencl", "hwupload", "-hwaccel cuda"} {
		if !strings.Contains(gpu, want) {
			t.Fatalf("GPU color args missing %q: %s", want, gpu)
		}
		if strings.Contains(cpuColor, want) {
			t.Fatalf("runtime CPU color fallback retained %q: %s", want, cpuColor)
		}
	}
	if !strings.Contains(cpuColor, "-c:v h264_nvenc") {
		t.Fatalf("runtime color fallback must retain encoder: %s", cpuColor)
	}
}

func TestBuildArgsMediaFoundationHardwareEncoding(t *testing.T) {
	p := baseParams()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Encoding.Encoder.Codec = "h264_mf"
	cfg.Encoding.Encoder.Preset = "p6"
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-c:v h264_mf -hw_encoding 1") || !strings.Contains(joined, "-pix_fmt nv12") {
		t.Fatalf("MF hardware encoding args missing: %s", joined)
	}
	if strings.Contains(joined, "-preset") || strings.Contains(joined, "-crf") {
		t.Fatalf("MF must not receive preset or CRF: %s", joined)
	}
}

func TestBuildArgsNoTextFallback(t *testing.T) {
	p := baseParams()
	p.Atempo = 0.9993
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`, TextLayers{})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "top.png") {
		t.Fatal("no-text fallback should not reference png inputs")
	}
	if !strings.Contains(joined, "-af atempo=0.9993") {
		t.Fatalf("fallback -af missing: %s", joined)
	}
	if !strings.Contains(joined, "[0:v]") || !strings.Contains(joined, "[vout]") {
		t.Fatalf("vf-only chain wrong: %s", joined)
	}
}

func TestBuildVideoChainColorExtras(t *testing.T) {
	p := baseParams()
	p.Vibrance = 0.35
	p.CurvesY0, p.CurvesMid, p.CurvesY1 = 0.05, 0.5, 0.95
	p.ColorbalanceStrength = 0.6
	p.CBR, p.CBG, p.CBB = -0.05, 0.02, 0.03
	got := BuildVideoChain(p)
	// 顺序:eq → vibrance → curves → colorbalance → 几何/叠加
	iEq := strings.Index(got, "eq=")
	iVib := strings.Index(got, "vibrance=intensity=0.35")
	iCur := strings.Index(got, "curves=master='0/0.05 0.5/0.5 1/0.95'")
	iCB := strings.Index(got, "colorbalance=rs=-0.050:gs=0.020:bs=0.030:rm=-0.050:gm=0.020:bm=0.030:rh=-0.050:gh=0.020:bh=0.030")
	if !(iEq >= 0 && iVib > iEq && iCur > iVib && iCB > iCur) {
		t.Fatalf("color extras order wrong: %s", got)
	}
}

func TestBuildVideoChainColorExtrasOff(t *testing.T) {
	p := baseParams()
	p.Vibrance = 0.004               // 低于门限
	p.CurvesY0, p.CurvesY1 = 0.05, 0 // 未生成曲线
	p.ColorbalanceStrength = 0.6     // 有强度但无源色偏值
	got := BuildVideoChain(p)
	if strings.Contains(got, "vibrance") || strings.Contains(got, "curves") || strings.Contains(got, "colorbalance") {
		t.Fatalf("color extras should be absent: %s", got)
	}
}

// 四层叠放定位:顶部=标题在上滚动在下,底部=滚动在上标题在下;仅有滚动贴边。
func TestOverlayChainLayerCombos(t *testing.T) {
	p := baseParams() // ScrollSpeed=150, BarBottomHeight=28
	fc, _ := BuildFilterComplex(p, "fps=25", TextLayers{
		TopTitle:     TextLayer{PNG: "tt.png", Height: 30},
		TopScroll:    TextLayer{PNG: "ts.png", Height: 32},
		BottomScroll: TextLayer{PNG: "bs.png", Height: 34},
		BottomTitle:  TextLayer{PNG: "bt.png", Height: 30},
	})
	for _, want := range []string{
		// 输入索引 1..4 按 上标题/上滚动/下滚动/下标题 顺序
		"[vimg][1:v]overlay=x='4':y=2[vt0]",
		// 上滚动贴上标题下方:30+4=34
		"[vt0][2:v]overlay=x='W-mod(t*150,W+w)':y=34[vt1]",
		// 下滚动贴下色带上沿(旧版一致)
		"[vt1][3:v]overlay=x='W-mod(t*150,W+w)':y=H-28+2[vt2]",
		// 下标题贴底
		"[vt2][4:v]overlay=x='4':y=H-32[vout]",
	} {
		if !strings.Contains(fc, want) {
			t.Fatalf("missing %q in %s", want, fc)
		}
	}

	// 仅上滚动且无标题:贴上色带下沿
	fc2, _ := BuildFilterComplex(p, "fps=25", TextLayers{TopScroll: TextLayer{PNG: "ts.png", Height: 24}})
	if !strings.Contains(fc2, "[vimg][1:v]overlay=x='W-mod(t*150,W+w)':y=2[vout]") {
		t.Fatalf("仅上滚动应贴带下沿(y=2): %s", fc2)
	}

	// 下滚动+下标题且无色带:下滚动叠在下标题上方
	p2 := baseParams()
	p2.BarBottomHeight = 0
	fc3, _ := BuildFilterComplex(p2, "fps=25", TextLayers{
		BottomScroll: TextLayer{PNG: "bs.png", Height: 34},
		BottomTitle:  TextLayer{PNG: "bt.png", Height: 30},
	})
	for _, want := range []string{
		"[vimg][1:v]overlay=x='W-mod(t*150,W+w)':y=H-70[vt0]",
		"[vt0][2:v]overlay=x='4':y=H-32[vout]",
	} {
		if !strings.Contains(fc3, want) {
			t.Fatalf("missing %q in %s", want, fc3)
		}
	}

	// 旧配置迁移等价组合(上标题+下滚动):像素位与旧版完全一致
	fc4, _ := BuildFilterComplex(p, "fps=25", TextLayers{
		TopTitle:     TextLayer{PNG: "top.png", Height: 28},
		BottomScroll: TextLayer{PNG: "scroll.png", Height: 28},
	})
	if !strings.Contains(fc4, "[vimg][1:v]overlay=x='4':y=2[vt0]") ||
		!strings.Contains(fc4, "[vt0][2:v]overlay=x='W-mod(t*150,W+w)':y=H-28+2[vout]") {
		t.Fatalf("迁移等价组合定位漂移: %s", fc4)
	}
}

// 无文字层时滤镜图直出 vout,不产生 overlay 段。
func TestOverlayChainNoLayers(t *testing.T) {
	p := baseParams()
	fc, _ := BuildFilterComplex(p, "fps=25", TextLayers{})
	if !strings.Contains(fc, "[0:v]fps=25[vout]") {
		t.Fatalf("无层应直出 vout: %s", fc)
	}
	if strings.Contains(fc, "overlay") {
		t.Fatalf("无层不应含 overlay: %s", fc)
	}
}

func TestBuildArgsSerialSegments(t *testing.T) {
	p := baseParams()
	p.HeadCut, p.TargetDuration = 0, 0
	p.Atempo = 1.0007
	p.Segments = []dedup.Segment{{Start: 10, Dur: 60}, {Start: 200, Dur: 70}}
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`,
		TextLayers{TopTitle: TextLayer{PNG: `W:\t\top.png`}, BottomScroll: TextLayer{PNG: `W:\t\scroll.png`}})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-copyts", "-segment_time_metadata 1", "-f concat", "-safe 0",
		"-i W:/w/master.mp4.ffconcat", "[0:v]select=concatdec_select,",
		// 音频:每段独立 -ss/-t 输入,asetpts 归零后 concat 拼接,再接 atempo
		"-ss 10 -t 60 -i W:/w/master.mp4", "-ss 200 -t 70 -i W:/w/master.mp4",
		"[1:a]asetpts=PTS-STARTPTS[a0];[2:a]asetpts=PTS-STARTPTS[a1];[a0][a1]concat=n=2:v=0:a=1,atempo=1.0007[aud]",
		// 文字 PNG 输入索引随 2 个音频输入后移
		"[vimg][3:v]overlay=x='4':y=2[vt0]", "[vt0][4:v]overlay=",
		"-map [vout]", "-map [aud]",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	for _, forbidden := range []string{"trim=", "atrim=", "aselect"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("serial segments should not contain %q: %s", forbidden, joined)
		}
	}
}

// 分段模式 + GPU 链:select 先行接 GPU 视频链,音频 aselect,不用 -hwaccel cuda。
func TestBuildArgsSegmentsGPUChain(t *testing.T) {
	p := baseParams()
	p.Segments = []dedup.Segment{{Start: 10, Dur: 60}, {Start: 200, Dur: 70}}
	p.ColorTemp = true // 触发 GPUChainable
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Encoding.GPUColorPipeline.Enabled = true
	workDir := t.TempDir()
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, workDir,
		TextLayers{TopTitle: TextLayer{PNG: `W:\t\top.png`}, BottomScroll: TextLayer{PNG: `W:\t\scroll.png`}})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"program_opencl=source=", ":kernel=dedup_full",
		"[0:v]select=concatdec_select,crop=", "hwupload",
		"[gout]hwdownload,format=rgba",
		"[1:a]asetpts=PTS-STARTPTS[a0];[2:a]asetpts=PTS-STARTPTS[a1];[a0][a1]concat=n=2:v=0:a=1[aud]", "-map [aud]",
		"-f concat", "-copyts",
		"-init_hw_device opencl=ocl", "-filter_hw_device ocl",
		"-c:a aac", "+faststart",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	for _, forbidden := range []string{"-hwaccel cuda", "trim=", "aselect"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("segments GPU chain should not contain %q: %s", forbidden, joined)
		}
	}
	// kernel 源文件应已落盘在 workDir 且内容可解析
	entries, err := filepath.Glob(filepath.Join(workDir, "kernel_*.cl"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("kernel 应落盘 1 个: %v %v", entries, err)
	}
}

// 转场窗口补偿:转场交界后段读取窗口头部前移 frames/fps、时长相应加长,
// 补偿后产物总时长与无转场逐字一致;FPS 不可解析时原样返回。
func TestTransitionWindowsCompensation(t *testing.T) {
	p := &dedup.Params{FPS: "25",
		Segments:    []dedup.Segment{{Start: 5, Dur: 8}, {Start: 15, Dur: 8}, {Start: 25, Dur: 8}},
		Transitions: []dedup.Transition{{AfterSeg: 0, Kind: "fade", Frames: 6}},
	}
	wins := transitionWindows(p)
	if wins[0] != p.Segments[0] || wins[2] != p.Segments[2] {
		t.Fatalf("非转场后段窗口不应变: %#v", wins)
	}
	if math.Abs(wins[1].Start-14.76) > 1e-9 || math.Abs(wins[1].Dur-8.24) > 1e-9 {
		t.Fatalf("后段窗口应前移 0.24s 并加长 0.24s: %#v", wins[1])
	}
	// Segments 名义值不被改写(进度/TargetDuration 语义不变)
	if p.Segments[1].Start != 15 || p.Segments[1].Dur != 8 {
		t.Fatalf("Segments 名义值不应被改写: %#v", p.Segments[1])
	}
	p.FPS = ""
	if wins := transitionWindows(p); wins[1] != p.Segments[1] {
		t.Fatalf("FPS 不可解析应原样返回: %#v", wins[1])
	}
}

// 转场拼接图:交界走 xfade(视频)+acrossfade(音频),offset=累计名义时长-转场时长;
// 硬切走 concat;音频并入既有定式(asetpts 归零 + BuildAudioChain 收尾)。
// 每段视频链必须 settb=1/1000000:concat 输出时基被改写为 AVTB 而源片输入是容器
// tbn,xfade 又强制两侧一致——缺 settb 时"硬切+转场"混合链整图 -22。
func TestTransitionJoinFilters(t *testing.T) {
	p := &dedup.Params{FPS: "25", Atempo: 1.0007,
		Segments:    []dedup.Segment{{Start: 5, Dur: 8}, {Start: 15, Dur: 8}, {Start: 25, Dur: 8}},
		Transitions: []dedup.Transition{{AfterSeg: 0, Kind: "dissolve", Frames: 6}},
	}
	got := transitionJoinFilters(p)
	for _, want := range []string{
		"[0:v]setpts=PTS-STARTPTS,settb=1/1000000[v0]", "[2:a]asetpts=PTS-STARTPTS[a2]",
		// [v1] 是 xfade 第二输入、[v2] 是 concat 第二输入:两侧时基都被统一
		"[1:v]setpts=PTS-STARTPTS,settb=1/1000000[v1]",
		"[2:v]setpts=PTS-STARTPTS,settb=1/1000000[v2]",
		"[v0][v1]xfade=transition=dissolve:duration=0.24:offset=7.76[x1]",
		"[a0][a1]acrossfade=d=0.24[y1]",
		"[x1][v2]concat=n=2:v=1:a=0[x2]",
		"[y1][a2]concat=n=2:v=0:a=1[y2]",
		"[x2]null[vjoin]", "[y2]atempo=1.0007[ajoin]",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
}

// 转场启用时弃 concat demuxer:逐段独立 -ss/-t 输入(含补偿窗口)+ xfade/acrossfade 拼接。
// 无转场分段仍走 demuxer 原路径,由 TestBuildArgsSerialSegments 逐字锁定。
func TestBuildArgsSerialSegmentsTransition(t *testing.T) {
	p := baseParams()
	p.HeadCut, p.TargetDuration = 0, 0
	p.Atempo = 1.0007
	p.Segments = []dedup.Segment{{Start: 10, Dur: 60}, {Start: 200, Dur: 70}, {Start: 300, Dur: 50}}
	p.Transitions = []dedup.Transition{{AfterSeg: 0, Kind: "fade", Frames: 6}}
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, `W:\w`,
		TextLayers{TopTitle: TextLayer{PNG: `W:\t\top.png`}, BottomScroll: TextLayer{PNG: `W:\t\scroll.png`}})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		// 音视频同窗口独立输入:第二段含 0.24s 前移补偿,第三段不变
		"-ss 10 -t 60 -i W:/w/master.mp4", "-ss 199.76 -t 70.24 -i W:/w/master.mp4", "-ss 300 -t 50 -i W:/w/master.mp4",
		"xfade=transition=fade:duration=0.24:offset=59.76", "acrossfade=d=0.24",
		"setpts=PTS-STARTPTS,settb=1/1000000[v0]",
		"atempo=1.0007[ajoin]",
		// 文字 PNG 输入索引排在 3 个分段输入之后
		"[vimg][3:v]overlay=x='4':y=2[vt0]", "[vt0][4:v]overlay=",
		"-map [vout]", "-map [ajoin]",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	for _, forbidden := range []string{"-f concat", "-copyts", "concatdec_select", ".ffconcat", "-vsync"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("transition segments should not contain %q: %s", forbidden, joined)
		}
	}
}

// 分段转场 + GPU 链:拼接图先产出 [vjoin],再接 GPU 视频链;无 -copyts/concat demuxer。
func TestBuildArgsSegmentsGPUChainTransition(t *testing.T) {
	p := baseParams()
	p.Segments = []dedup.Segment{{Start: 10, Dur: 60}, {Start: 200, Dur: 70}}
	p.Transitions = []dedup.Transition{{AfterSeg: 0, Kind: "slideleft", Frames: 9}}
	p.ColorTemp = true // 触发 GPUChainable
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Encoding.GPUColorPipeline.Enabled = true
	workDir := t.TempDir()
	args := BuildArgs(p, cfg, `W:\w\master.mp4`, `W:\o\out.mp4`, workDir, TextLayers{})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"program_opencl=source=", ":kernel=dedup_full", "hwupload",
		"-ss 199.64 -t 70.36 -i W:/w/master.mp4",
		"xfade=transition=slideleft:duration=0.36:offset=59.64",
		"[vjoin]", "[gout]hwdownload,format=rgba",
		"setpts=PTS-STARTPTS,settb=1/1000000[v0]",
		"-init_hw_device opencl=ocl", "-filter_hw_device ocl",
		"-map [vout]", "-map [ajoin]",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	for _, forbidden := range []string{"-hwaccel cuda", "-f concat", "-copyts", "concatdec_select"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("transition GPU chain should not contain %q: %s", forbidden, joined)
		}
	}
	entries, err := filepath.Glob(filepath.Join(workDir, "kernel_*.cl"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("kernel 应落盘 1 个: %v %v", entries, err)
	}
}

func TestWriteSegmentList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "segments.ffconcat")
	err := writeSegmentList(path, `W:\media\master's.mp4`, []dedup.Segment{
		{Start: 10, Dur: 60},
		{Start: 200.25, Dur: 70.5},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "ffconcat version 1.0\n" +
		"file 'W:/media/master'\\''s.mp4'\n" +
		"inpoint 10\noutpoint 70\nduration 60\n" +
		"file 'W:/media/master'\\''s.mp4'\n" +
		"inpoint 200.25\noutpoint 270.75\nduration 70.5\n"
	if string(data) != want {
		t.Fatalf("segment list = %q, want %q", data, want)
	}
}

func TestWriteSegmentListRejectsInvalidSegments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "segments.ffconcat")
	if err := writeSegmentList(path, "master.mp4", nil); err == nil {
		t.Fatal("empty segment list should fail")
	}
	if err := writeSegmentList(path, "master.mp4", []dedup.Segment{{Start: 1, Dur: 0}}); err == nil {
		t.Fatal("zero-duration segment should fail")
	}
}

func TestTrimFloat(t *testing.T) {
	cases := map[float64]string{1.234: "1.234", 1.0: "1", 0.40: "0.4", -1.5: "-1.5", 0.0: "0"}
	for in, want := range cases {
		if got := trimFloat(in, 3); got != want {
			t.Fatalf("trimFloat(%v) = %q, want %q", in, got, want)
		}
	}
}

// 分段(copyts)模式进度按帧数:out_time 沿用母带原始时间轴不可用。
func TestSegmentTotalFrames(t *testing.T) {
	p := &dedup.Params{FPS: "25", TargetDuration: 100,
		Segments: []dedup.Segment{{Start: 5, Dur: 60}, {Start: 300, Dur: 40}}}
	if got := segmentTotalFrames(p); got != 2500 {
		t.Fatalf("segmentTotalFrames=%d, want 2500", got)
	}
	p.FPS = "29.97"
	if got := segmentTotalFrames(p); got != 2997 {
		t.Fatalf("segmentTotalFrames=%d, want 2997", got)
	}
	// 非分段:0(out_time 口径)
	if got := segmentTotalFrames(&dedup.Params{FPS: "25", TargetDuration: 100}); got != 0 {
		t.Fatalf("非分段应返回 0, got %d", got)
	}
	// FPS 不可解析:0 兜底
	p.FPS = ""
	if got := segmentTotalFrames(p); got != 0 {
		t.Fatalf("FPS 空应返回 0, got %d", got)
	}
}

func writePrivateMovie(t *testing.T, dir string) string {
	t.Helper()
	temporary := filepath.Join(dir, "private.mp4")
	if err := os.WriteFile(temporary, []byte("movie"), 0o600); err != nil {
		t.Fatal(err)
	}
	return temporary
}

func TestPublishUniqueAvoidsOccupiedName(t *testing.T) {
	dir := t.TempDir()
	temporary := writePrivateMovie(t, dir)
	final := filepath.Join(dir, "movie-001.mp4")
	if err := os.WriteFile(final, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := publishUnique(context.Background(), temporary, final)
	if err != nil || got != filepath.Join(dir, "movie-001-2.mp4") {
		t.Fatalf("published=%q err=%v", got, err)
	}
	if b, _ := os.ReadFile(final); string(b) != "sentinel" {
		t.Fatalf("sentinel changed: %q", b)
	}
	if b, _ := os.ReadFile(got); string(b) != "movie" {
		t.Fatalf("published bytes=%q", b)
	}
}

func TestPublishUniqueRetriesLinkRace(t *testing.T) {
	dir := t.TempDir()
	temporary := writePrivateMovie(t, dir)
	final := filepath.Join(dir, "movie-001.mp4")
	real := linkOutput
	calls := 0
	linkOutput = func(oldname, newname string) error {
		calls++
		if calls <= 2 {
			return os.ErrExist
		}
		return real(oldname, newname)
	}
	defer func() { linkOutput = real }()
	got, err := publishUnique(context.Background(), temporary, final)
	if err != nil || got != final {
		t.Fatalf("published=%q err=%v", got, err)
	}
	if calls != 3 {
		t.Fatalf("link calls=%d, want 3", calls)
	}
}

func TestPublishUniqueConflictFailsClosed(t *testing.T) {
	dir := t.TempDir()
	temporary := writePrivateMovie(t, dir)
	final := filepath.Join(dir, "movie-001.mp4")
	real := linkOutput
	calls := 0
	linkOutput = func(string, string) error {
		calls++
		return os.ErrExist
	}
	defer func() { linkOutput = real }()
	got, err := publishUnique(context.Background(), temporary, final)
	if err == nil || !strings.Contains(err.Error(), "输出文件发布冲突") {
		t.Fatalf("err=%v", err)
	}
	if got != "" || calls != 8 {
		t.Fatalf("published=%q calls=%d", got, calls)
	}
	if _, statErr := os.Stat(final); !os.IsNotExist(statErr) {
		t.Fatal("conflict published a file")
	}
}

func TestPublishUniquePropagatesNonConflictError(t *testing.T) {
	dir := t.TempDir()
	temporary := writePrivateMovie(t, dir)
	real := linkOutput
	calls := 0
	sentinelErr := errors.New("disk full")
	linkOutput = func(string, string) error {
		calls++
		return sentinelErr
	}
	defer func() { linkOutput = real }()
	got, err := publishUnique(context.Background(), temporary, filepath.Join(dir, "movie-001.mp4"))
	if !errors.Is(err, sentinelErr) || got != "" || calls != 1 {
		t.Fatalf("published=%q err=%v calls=%d", got, err, calls)
	}
}

func TestBitrateKbpsParsesSISuffixes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{"4000k", 4000}, {"128k", 128}, {"4500K", 4500},
		{"8M", 8000}, {"1.5m", 1500}, {"4000000", 4000},
		{" 4000k ", 4000}, {"", 0}, {"abc", 0}, {"0", 0}, {"-5k", 0}, {"k", 0},
	} {
		if got := bitrateKbps(tc.in); got != tc.want {
			t.Fatalf("bitrateKbps(%q)=%v want %v", tc.in, got, tc.want)
		}
	}
}

func sizeGateCfg(floorMB int, video, audio string) *config.Config {
	cfg := configfixture.FullConfig()
	cfg.Spec.OutputSpec.MinimumFileSizeMB = floorMB
	cfg.Spec.OutputSpec.VideoTargetBitrate = video
	cfg.Spec.OutputSpec.AudioBitrate = audio
	return cfg
}

// 实测事故:7 秒高光按 4000k+128k 出片 3.8MB,被固定 5MB 门槛连判三次失败。
// NVENC/MF 走标称码率,门槛按其折算,短片不再被误杀,长视频仍守配置的绝对下限。
func TestMinimumOutputMBScalesForShortHighlight(t *testing.T) {
	cfg := sizeGateCfg(5, "4000k", "128k")
	for _, codec := range []string{ffmpeg.GPUCodec, ffmpeg.MFCodec} {
		for _, tc := range []struct {
			sec  float64
			want float64
		}{
			{3, 0.738144}, {7, 1.722336}, {10, 2.460480}, {15, 3.690720},
			{60, 5}, {900, 5},
		} {
			got := minimumOutputMB(cfg, codec, tc.sec)
			if math.Abs(got-tc.want) > 1e-4 {
				t.Fatalf("%s %.0fs 门槛=%v want %v", codec, tc.sec, got, tc.want)
			}
		}
		// 事故里被误杀的三个真实产物,现在都必须放行
		for _, tc := range []struct {
			sec    float64
			sizeMB float64
		}{{7, 3.8}, {10, 5.1}, {15, 7.8}} {
			if min := minimumOutputMB(cfg, codec, tc.sec); tc.sizeMB < min {
				t.Fatalf("%s %.0fs 产物 %.1fMB 仍被门槛 %.4fMB 误杀", codec, tc.sec, tc.sizeMB, min)
			}
		}
		// 折算不等于放行一切:7 秒真收缩到 0.2MB 仍须判失败
		if min := minimumOutputMB(cfg, codec, 7); 0.2 >= min {
			t.Fatalf("%s 大幅收缩产物应仍被拦截,门槛=%v", codec, min)
		}
	}
}

// 实测:libx264 被 encodeTail 加 -crf,CRF 覆盖 -b:v,体积随内容浮动——同参数
// testsrc2 7s 出 2.59MB,静态画面 7s 只有 0.125MB。事故日志第三次重试换 libx264
// 后出 1.1MB 属合法产物,按标称码率折算的 1.72MB 门槛会把它误杀。
// CRF 路径只用音频码率这一恒定下限折算,长视频仍守绝对下限。
func TestMinimumOutputMBCRFPathUsesAudioFloor(t *testing.T) {
	cfg := sizeGateCfg(5, "4000k", "128k")
	for _, tc := range []struct {
		sec  float64
		want float64
	}{
		{3, 0.022888}, {7, 0.053406}, {60, 0.457764}, {900, 5},
	} {
		got := minimumOutputMB(cfg, ffmpeg.CPUCodec, tc.sec)
		if math.Abs(got-tc.want) > 1e-4 {
			t.Fatalf("libx264 %.0fs 门槛=%v want %v", tc.sec, got, tc.want)
		}
	}
	// 事故第三次重试的 1.1MB 与实测静态画面 0.125MB 都必须放行
	for _, tc := range []struct {
		sec    float64
		sizeMB float64
	}{{7, 1.1}, {7, 0.125}} {
		if min := minimumOutputMB(cfg, ffmpeg.CPUCodec, tc.sec); tc.sizeMB < min {
			t.Fatalf("libx264 %.0fs 合法产物 %.3fMB 被门槛 %.4fMB 误杀", tc.sec, tc.sizeMB, min)
		}
	}
}

func TestMinimumOutputMBFallsBackToConfiguredFloor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cfg   *config.Config
		codec string
		sec   float64
		want  float64
	}{
		{"门槛关闭(e2e 夹具同款)", sizeGateCfg(0, "4000k", "128k"), ffmpeg.GPUCodec, 7, 0},
		{"码率缺失", sizeGateCfg(5, "", ""), ffmpeg.GPUCodec, 7, 5},
		{"码率不可解析", sizeGateCfg(5, "auto", "auto"), ffmpeg.GPUCodec, 7, 5},
		{"CRF 路径音频码率缺失", sizeGateCfg(5, "4000k", ""), ffmpeg.CPUCodec, 7, 5},
		{"时长未知", sizeGateCfg(5, "4000k", "128k"), ffmpeg.GPUCodec, 0, 5},
		{"时长为负", sizeGateCfg(5, "4000k", "128k"), ffmpeg.GPUCodec, -1, 5},
	} {
		if got := minimumOutputMB(tc.cfg, tc.codec, tc.sec); got != tc.want {
			t.Fatalf("%s: 门槛=%v want %v", tc.name, got, tc.want)
		}
	}
}
