package timbre

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// sidecar 目录契约(沙盒形态):<exeDir>/sidecar/
//
//	venv/Scripts/python.exe  (windows) 或 venv/bin/python (posix)
//	run_demucs.py --model M --device D --in IN --outdir DIR
//	    产物归一化为 DIR/vocals.wav 与 DIR/accompaniment.wav(屏蔽 demucs 内部目录布局)
//	run_seedvc.py --source SRC --target REF --out OUT [--pitch SEMITONES]
//	    产物为 OUT(与输入同时长,采样率允许不同,混音步 aresample 归一)
type sidecar struct {
	dir    string
	python string
}

func locateSidecar(exeDir string) (*sidecar, error) {
	dir := filepath.Join(exeDir, "sidecar")
	py := filepath.Join(dir, "venv", "bin", "python")
	if runtime.GOOS == "windows" {
		py = filepath.Join(dir, "venv", "Scripts", "python.exe")
	}
	if _, err := os.Stat(py); err != nil {
		return nil, fmt.Errorf("sidecar python 不存在: %s", py)
	}
	return &sidecar{dir: dir, python: py}, nil
}

// SidecarInstalled 报告 sidecar 负载是否在场。sidecar 自 2026-11-10 起停止分发,
// 缺席属产品形态(内置 DSP),不是缺陷;在场才需要自检。
func SidecarInstalled(exeDir string) bool {
	_, err := locateSidecar(exeDir)
	return err == nil
}

// sidecarTimeout 超时推导:基数 120s + 输入时长×系数(CPU 回落也兜得住)。
func sidecarTimeout(inputDurSec, factor float64) time.Duration {
	if inputDurSec <= 0 {
		inputDurSec = 600
	}
	return time.Duration((120 + inputDurSec*factor) * float64(time.Second))
}

// run 执行 sidecar 脚本;超时或非零退出返回带脚本名的 error,日志尾部截断保留。
func (s *sidecar) run(ctx context.Context, script string, args []string, timeout time.Duration) error {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	full := append([]string{filepath.Join(s.dir, script)}, args...)
	out, err := ffmpeg.HiddenCommand(tctx, s.python, full...).CombinedOutput()
	if tctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s 超时(%s)", script, timeout)
	}
	if err != nil {
		tail := string(out)
		if len(tail) > 400 {
			tail = tail[len(tail)-400:]
		}
		return fmt.Errorf("%s 异常退出: %v: %s", script, err, tail)
	}
	return nil
}

// probeWAV 读取音频文件的时长与采样率(时长校验的唯一事实源)。
func probeWAV(ctx context.Context, ffprobe, file string) (dur float64, sampleRate int, err error) {
	out, err := ffmpeg.HiddenCommand(ctx, ffprobe,
		"-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream=sample_rate,duration", "-of", "json", file).Output()
	if err != nil {
		return 0, 0, err
	}
	dur, sampleRate, err = parseAudioStreamJSON(out)
	return
}

// parseAudioStreamJSON 纯解析(可测):ffprobe stream=json → 时长/采样率。
func parseAudioStreamJSON(data []byte) (float64, int, error) {
	var res struct {
		Streams []struct {
			Duration   string `json:"duration"`
			SampleRate string `json:"sample_rate"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return 0, 0, err
	}
	if len(res.Streams) == 0 {
		return 0, 0, fmt.Errorf("无音频流")
	}
	dur, err := strconv.ParseFloat(res.Streams[0].Duration, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("时长解析失败: %q", res.Streams[0].Duration)
	}
	sr, _ := strconv.Atoi(res.Streams[0].SampleRate)
	return dur, sr, nil
}

// extractArgs 母带音频抽取(48kHz/立体声/16bit 统一基准)。
func extractArgs(masterPath, outWAV string) []string {
	return []string{"-y", "-i", masterPath, "-vn", "-ac", "2", "-ar", "48000", "-c:a", "pcm_s16le", outWAV}
}

// muxArgs 封装回母带:视频流 copy 零改动,音频替换为处理后 WAV 转 AAC;
// -af atrim 钉到母带容器时长(抽取重采样会垫 ~20ms 尾巴,透传到终片破坏音画差红线);
// 不带 -shortest(时长已由混音校验保证,交给 ValidateMaster 终判)。
func muxArgs(masterPath, mixedWAV, outPath, audioBitrate string, dur float64) []string {
	if audioBitrate == "" {
		audioBitrate = "128k"
	}
	return []string{"-y", "-i", masterPath, "-i", mixedWAV,
		"-map", "0:v", "-map", "1:a", "-c:v", "copy",
		"-af", "atrim=0:" + trimFloat(dur), "-c:a", "aac", "-b:a", audioBitrate, outPath}
}
