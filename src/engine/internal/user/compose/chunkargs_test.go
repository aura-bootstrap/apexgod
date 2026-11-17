package compose

import (
	"math"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
)

func TestChunkTilingFrameGridAligned(t *testing.T) {
	// 帧格对齐:100s/3 段 @30fps → L=1000/30,末段吃余量,三段无缝铺满
	s0, d0 := chunkTiling(0, 3, 100, 30)
	s1, d1 := chunkTiling(1, 3, 100, 30)
	s2, d2 := chunkTiling(2, 3, 100, 30)
	approx := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if s0 != 0 || !approx(d0, 1000.0/30) {
		t.Errorf("段0 [%v,%v)", s0, d0)
	}
	if !approx(s1, 1000.0/30) || !approx(d1, 1000.0/30) {
		t.Errorf("段1 [%v,%v)", s1, d1)
	}
	if !approx(s2, 2000.0/30) || !approx(d2, 100-2000.0/30) {
		t.Errorf("段2 [%v,%v)", s2, d2)
	}
	if !approx(s0+d0, s1) || !approx(s1+d1, s2) || !approx(s2+d2, 100) {
		t.Error("三段未无缝铺满")
	}
	// fps 不可解析时退化为均分
	s1u, _ := chunkTiling(1, 4, 100, 0)
	if s1u != 25 {
		t.Errorf("无帧率均分起点 %v ≠ 25", s1u)
	}
}

func TestBuildChunkArgsWindowMode(t *testing.T) {
	p := baseParams() // HeadCut=1.234 TargetDuration=980 Atempo=1 FPS=25
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := buildChunkArgs(p, cfg, "libx264", "veryfast", `W:\w\master.mp4`, `W:\o\out.chunk01.mp4`,
		TextLayers{}, 1, 4, 980)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		// 输入截取:段1输出起点 245s × Atempo1 + HeadCut 1.234
		"-ss 246.234 -t 245 -i W:/w/master.mp4",
		// 头部时间轴偏移(相位连续) + 落盘前归一
		"setpts=PTS+245/TB,",
		",setpts=PTS-STARTPTS[vout]",
		"-map [vout]", "-map 0:a?", "-af asetpts=PTS-STARTPTS",
		"-c:v libx264", "-preset veryfast", "+faststart",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	if strings.Contains(joined, "random(n+") {
		t.Fatalf("未开黑帧插帧不应含 random: %s", joined)
	}
}

func TestBuildChunkArgsAtempoOffset(t *testing.T) {
	p := baseParams()
	p.Atempo = 1.0005 // 视频链首部出现 setpts=PTS/1.0005;偏移须加在其前
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := buildChunkArgs(p, cfg, "libx264", "veryfast", `W:\w\master.mp4`, `W:\o\c.mp4`,
		TextLayers{}, 1, 4, 980)
	joined := strings.Join(args, " ")
	// 245×1.0005=245.1225;输入截取同步 ×Atempo
	if !strings.Contains(joined, "setpts=PTS+245.1225/TB,setpts=PTS/1.0005") {
		t.Fatalf("偏移须先于 Atempo 缩放: %s", joined)
	}
	if !strings.Contains(joined, "-ss 246.356 -t 245.122 ") {
		t.Fatalf("输入截取未按 Atempo 折算: %s", joined)
	}
	if !strings.Contains(joined, "-af atempo=1.0005,asetpts=PTS-STARTPTS") {
		t.Fatalf("音频链未归一: %s", joined)
	}
}

func TestBuildChunkArgsLastChunkPadsTail(t *testing.T) {
	p := baseParams()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := buildChunkArgs(p, cfg, "libx264", "veryfast", `W:\w\master.mp4`, `W:\o\c.mp4`,
		TextLayers{}, 3, 4, 980)
	if !strings.Contains(strings.Join(args, " "), "-t 245.5 ") {
		t.Fatalf("末段应放宽 0.5s 防舍入截尾: %s", strings.Join(args, " "))
	}
}

func TestBuildChunkArgsBlackSeedOffset(t *testing.T) {
	p := baseParams()
	p.FPSInterp, p.FPSInterpMode, p.BlackRatio, p.BlackSeed = true, "black", 0.2, 1000
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	args := buildChunkArgs(p, cfg, "libx264", "veryfast", `W:\w\master.mp4`, `W:\o\c.mp4`,
		TextLayers{}, 1, 4, 980)
	joined := strings.Join(args, " ")
	// 段起始帧号=round(245×25)=6125,seed 1000+6125=7125:黑帧落点与整段逐帧一致
	if !strings.Contains(joined, "random(n+7125)") {
		t.Fatalf("黑帧 seed 未加段起始帧号: %s", joined)
	}
}

func TestBuildChunkArgsLayersNormalizeAfterOverlay(t *testing.T) {
	p := baseParams()
	p.Atempo = 1.0005
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	layers := TextLayers{
		TopTitle:     TextLayer{PNG: `W:\t\top.png`, Height: 28},
		BottomScroll: TextLayer{PNG: `W:\t\scroll.png`, Height: 28},
	}
	args := buildChunkArgs(p, cfg, "libx264", "veryfast", `W:\w\master.mp4`, `W:\o\c.mp4`,
		layers, 1, 4, 980)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-i W:/t/top.png", "-i W:/t/scroll.png",
		"drawbox=x=(iw-iw*1)/2:y=0:w=iw*1:h=32:color=0x00FF00@0.40:t=fill",
		"drawbox=x=(iw-iw*1)/2:y=ih-32:w=iw*1:h=32:color=0x00FF00@0.40:t=fill",
		"[vimg][1:v]overlay=x='4':y=2[vt0]",
		// 滚动字幕 mod(t) 必须在归一化之前看到连续时间轴
		"[vt0][2:v]overlay=x='W-mod(t*150,W+w)':y=H-32+2[vpre];[vpre]setpts=PTS-STARTPTS[vout]",
		"[0:a]atempo=1.0005,asetpts=PTS-STARTPTS[aud]",
		"-map [vout]", "-map [aud]",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	if strings.Contains(joined, "[vpre]setpts") && strings.Contains(joined, "mod(t*150,W+w)'[vout]") {
		t.Fatalf("归一化先于 overlay,t 相位断裂: %s", joined)
	}
}
