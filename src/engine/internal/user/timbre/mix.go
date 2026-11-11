package timbre

import (
	"context"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// mixStems 分轨扰动后混音。
// bgm 为空(未分离)时直通:输入即输出基准,仅转封装,不动任何参数(增益恒等在调用方保证)。
// 分离时:[0]=人声(增益),[1]=伴奏(增益+可选 EQ 倾斜+可选变速),amix 定长首输入。
// 伴奏变速走 atempo→apad→atrim 定式:方向无关,总长恒等于人声轨(时长守恒红线)。
func mixStems(ctx context.Context, r *ffmpeg.Runner, vocals, bgm, out string, vg, bg float64, tilt string, tempoPct, dur0 float64, logf func(string, ...any)) error {
	return r.Run(ctx, mixArgs(vocals, bgm, out, vg, bg, tilt, tempoPct, dur0), "")
}

func mixArgs(vocals, bgm, out string, vg, bg float64, tilt string, tempoPct, dur0 float64) []string {
	if bgm == "" {
		return []string{"-y", "-i", vocals, "-c:a", "pcm_s16le", out}
	}
	fc := "[0:a]aresample=48000,volume=" + trimFloat(vg) + "[a0];" +
		"[1:a]aresample=48000,volume=" + trimFloat(bg) + bgmTiltFilters(tilt) + bgmTempoChain(tempoPct, dur0) + "[a1];" +
		"[a0][a1]amix=inputs=2:duration=first:normalize=0[aout]"
	return []string{"-y", "-i", vocals, "-i", bgm, "-filter_complex", fc,
		"-map", "[aout]", "-ar", "48000", "-c:a", "pcm_s16le", out}
}

// bgmTiltFilters 伴奏 EQ 倾斜(仅 off|warm|bright 三种,配置校验已收口)。
func bgmTiltFilters(tilt string) string {
	switch tilt {
	case "warm":
		return ",equalizer=f=250:t=q:w=1:g=2.5,equalizer=f=8000:t=q:w=1:g=-2.5"
	case "bright":
		return ",equalizer=f=250:t=q:w=1:g=-2,equalizer=f=8000:t=q:w=1:g=3"
	default:
		return ""
	}
}

// bgmTempoChain 伴奏变速链:atempo(守卫 0.5~2.0 单实例域)+apad+atrim 钉回原长。
func bgmTempoChain(pct, dur0 float64) string {
	if pct == 0 {
		return ""
	}
	rate := 1 + pct/100
	if rate < 0.5 {
		rate = 0.5
	}
	if rate > 2 {
		rate = 2
	}
	return ",atempo=" + trimFloat(rate) + ",apad,atrim=0:" + trimFloat(dur0)
}
