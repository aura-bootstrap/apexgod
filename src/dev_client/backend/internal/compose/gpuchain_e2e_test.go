package compose

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
)

func TestGPUChainEndToEnd(t *testing.T) {
	// 无母带即跳过:CI 环境没有测试素材,本用例只在有真实素材的机器上跑
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out_001.mp4")
	cfg := config.Default()
	cfg.Encode.GPUChain = true
	cfg.Encode.Codec = "h264_nvenc"
	cfg.Encode.Preset = "p4"
	p := &dedup.Params{
		TargetDuration: 10, HeadCut: 5,
		PixelShift: 8, ScaleFactor: 1.0, FPS: "25", CRF: 28,
		Saturation: 1.05, Contrast: 1.02, Brightness: 0.01, Gamma: 1.01,
		Vibrance: 0.2, CurvesY0: 0.02, CurvesMid: 0.52, CurvesY1: 0.98,
		ColorbalanceStrength: 0.5, CBR: 0.03, CBG: -0.02, CBB: 0.01,
		ColorTemp: true, CtTemperature: 6800, CtMix: 0.3,
		Hue: 2, Noise: true, Rotate: 0.5,
		BarWidth: 100, BarHeight: 40, BarColor: "green", BarAlpha: 0.5,
		Atempo: 1.0,
	}
	args := buildArgs(p, cfg, cfg.Encode.Codec, cfg.Encode.Preset, master, master, out, dir, "", "", false)
	joined := strings.Join(args, " ")
	for _, want := range []string{"program_opencl", "-hwaccel cuda"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("参数应含 %q: %s", want, joined)
		}
	}
	cmd := exec.Command(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin\ffmpeg.exe`, args...)
	cmd.Dir = dir
	if outp, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("出片失败: %v\n%s", err, string(outp))
	}
	st, err := os.Stat(out)
	if err != nil || st.Size() == 0 {
		t.Fatalf("产物无效: %v", err)
	}
	t.Logf("硬解+GPU色彩链出片成功: %.2fMB", float64(st.Size())/1024/1024)
}
