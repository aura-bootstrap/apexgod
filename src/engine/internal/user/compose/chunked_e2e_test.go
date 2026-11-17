package compose

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/config/configfixture"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

const chunkE2EBin = `W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`

func chunkE2ERunner(t *testing.T) *ffmpeg.Runner {
	t.Helper()
	if _, err := os.Stat(filepath.Join(chunkE2EBin, "ffmpeg.exe")); err != nil {
		t.Skip("内置 ffmpeg 不存在,跳过 e2e")
	}
	return ffmpeg.NewRunner(chunkE2EBin)
}

// 合成 20s 母带:testsrc2 视频 + 440Hz 正弦音频。
func chunkE2EMaster(t *testing.T, r *ffmpeg.Runner, dir string) string {
	t.Helper()
	master := filepath.Join(dir, "master.mp4")
	cmd := exec.Command(r.FFmpeg, "-y", "-v", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=25:duration=20",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=20",
		"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", master)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("合成母带失败: %v\n%s", err, out)
	}
	return master
}

func chunkE2EParams() *dedup.Params {
	return &dedup.Params{
		PixelShift: 2, ScaleFactor: 1.0015, FPS: "25",
		Saturation: 1.01, Gamma: 1.02,
		// 曝光漂移 sin(2πt/5):分段相位连续性的探测探针
		Brightness: 0, ExposureDrift: 0.2, DriftPeriod: 5,
		Atempo: 1.0005, CRF: 27,
		FullDuration: 20, // full 模式:从头读到 EOF
	}
}

// frameYAVG 经 signalstats 抽每帧平均亮度:frame 序号 → YAVG。
func frameYAVG(t *testing.T, r *ffmpeg.Runner, file string) map[int]float64 {
	t.Helper()
	cmd := exec.Command(r.FFmpeg, "-v", "error", "-i", file,
		"-vf", "signalstats,metadata=print:key=lavfi.signalstats.YAVG:file=-",
		"-f", "null", os.DevNull)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("signalstats 失败: %v", err)
	}
	res := map[int]float64{}
	frame := -1
	for _, ln := range strings.Split(string(out), "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "frame:") {
			f, _ := strconv.Atoi(strings.TrimPrefix(strings.Fields(ln)[0], "frame:"))
			frame = f
			continue
		}
		if strings.HasPrefix(ln, "lavfi.signalstats.YAVG=") && frame >= 0 {
			v, _ := strconv.ParseFloat(strings.TrimPrefix(ln, "lavfi.signalstats.YAVG="), 64)
			res[frame] = v
		}
	}
	if len(res) == 0 {
		t.Fatalf("未解析到任何帧亮度: %.200s", out)
	}
	return res
}

// TestChunkedEncodeE2E 真 ffmpeg:20s 母带强制 CPU 分段并行(阈值降到 5s),
// 与整段软编产物对比——时长/流结构一致,段边界帧亮度连续(相位补偿正确),
// 帧数差 ≤1(帧格对齐不吞/不重帧)。
func TestChunkedEncodeE2E(t *testing.T) {
	r := chunkE2ERunner(t)
	dir := t.TempDir()
	master := chunkE2EMaster(t, r, dir)
	p := chunkE2EParams()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	// 分段链固定走 CPU 滤镜(见 buildChunkArgs),对照组必须同链:强制关 GPU 色彩,
	// 否则 dev 端配置默认全开时串行组走 program_opencl,两实现渲染结果天然有差
	cfg.Encoding.GPUColorPipeline.Enabled = false

	encode := func(out string, chunked bool) {
		build := func(codec, preset string, _ bool) []string {
			args, _ := buildArgsWithGPU(p, cfg, codec, preset, master, master, out, dir, TextLayers{}, false)
			return args
		}
		var cb ffmpeg.ChunkBuild
		if chunked {
			defer ffmpeg.SetChunkThresholdsForTest(5)()
			cb = func(codec, preset string, i, n int, totalSec float64, chunkOut string) []string {
				return buildChunkArgs(p, cfg, codec, preset, master, chunkOut, TextLayers{}, i, n, totalSec)
			}
		}
		if err := r.RunEncode(context.Background(), "libx264", "veryfast", build, cb,
			p.Duration(), 0, nil, filepath.Join(dir, filepath.Base(out)+".log"), out,
			func(m string) { t.Logf("[%s] %s", filepath.Base(out), m) }); err != nil {
			t.Fatalf("编码失败(chunked=%v): %v", chunked, err)
		}
	}

	serialOut := filepath.Join(dir, "serial.mp4")
	chunkedOut := filepath.Join(dir, "chunked.mp4")
	encode(serialOut, false)
	encode(chunkedOut, true)

	// 分段残骸必须清干净
	if matches, _ := filepath.Glob(chunkedOut + ".chunk*"); len(matches) > 0 {
		t.Fatalf("分段残骸未清理: %v", matches)
	}
	// 分段确真发生(段日志留存):≥2 段日志 + 合并日志,否则本测试两段都是整段在空转
	chunkLogs, _ := filepath.Glob(chunkedOut + ".log.chunk*")
	if len(chunkLogs) < 2 {
		t.Fatalf("分段未触发(段日志 %v)", chunkLogs)
	}
	if _, err := os.Stat(chunkedOut + ".log.merge"); err != nil {
		entries, _ := filepath.Glob(filepath.Join(dir, "*"))
		t.Fatalf("合并日志缺失: %v; 目录内容: %v", err, entries)
	}

	durOf := func(f string) float64 {
		d, err := r.ProbeDuration(context.Background(), f)
		if err != nil {
			t.Fatalf("时长探测失败: %v", err)
		}
		return d
	}
	if d := durOf(chunkedOut); math.Abs(d-durOf(serialOut)) > 0.1 {
		t.Fatalf("分段产物时长 %.3f 与整段 %.3f 偏差过大", d, durOf(serialOut))
	}

	ya := frameYAVG(t, r, serialOut)
	yb := frameYAVG(t, r, chunkedOut)
	if diff := len(yb) - len(ya); diff < -1 || diff > 1 {
		t.Fatalf("帧数差 %d 超 ±1(串行 %d 分段 %d)", diff, len(ya), len(yb))
	}
	// 段边界(6.68s=帧167)前后各 3 帧:相位补偿正确时两产物亮度逐帧贴合;
	// 偏移失效则分段产物在边界处相位归零,亮度差 ~0.17×255≈43
	for shift := -1; shift <= 1; shift++ {
		worst := 0.0
		for f := 164; f <= 170; f++ {
			a, oka := ya[f]
			b, okb := yb[f+shift]
			if !oka || !okb {
				continue
			}
			if d := math.Abs(a - b); d > worst {
				worst = d
			}
		}
		if worst < 3 {
			return
		}
	}
	var detail strings.Builder
	for f := 164; f <= 170; f++ {
		fmt.Fprintf(&detail, " f%d: serial=%.1f chunked=%.1f", f, ya[f], yb[f])
	}
	t.Fatalf("段边界亮度不连续(相位补偿失效):%s", detail.String())
}
