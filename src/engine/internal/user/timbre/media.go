package timbre

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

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
