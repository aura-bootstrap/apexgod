package engine

import (
	"testing"

	"fengshen-slicer/engine/internal/dev/autoconc"
)

// 本地自动并发用的编码器档位映射:映射错了会导致软编机器被派高并发
// (多路 libx264 抢 CPU),或硬编机器被低估。
func TestEncoderLabel(t *testing.T) {
	cases := []struct {
		tier string
		want string
	}{
		{autoconc.EncoderNVENC, "GPU 硬编"},
		{autoconc.EncoderMF, "兼容 GPU 硬编"},
		{autoconc.EncoderCPU, "CPU 软编"},
		{"", "未判定(按显卡型号)"},
	}
	for _, c := range cases {
		if got := encoderLabel(c.tier); got != c.want {
			t.Fatalf("encoderLabel(%q) = %q, want %q", c.tier, got, c.want)
		}
	}
}
