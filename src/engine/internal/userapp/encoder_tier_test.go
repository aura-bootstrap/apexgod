package userapp

import "testing"

// 上报给服务端的编码器档位映射:服务端据此定版本并发上限。
// 映射错了会导致软编机器被派高并发(多路 libx264 抢 CPU),或硬编机器被低估。
func TestEncoderTierFor(t *testing.T) {
	cases := []struct {
		actual string
		want   string
	}{
		{"", ""}, // 未判定:服务端回退 GPU 型号表
		{"h264_nvenc", "nvenc"},
		{"hevc_nvenc", "nvenc"},
		{"h264_qsv", "nvenc"}, // 其他硬编按硬编档处理
		{"h264_amf", "nvenc"},
		{"h264_mf", "mf"},
		{"libx264", "cpu"},
		{"libx265", "cpu"},
	}
	for _, c := range cases {
		if got := encoderTierFor(c.actual); got != c.want {
			t.Fatalf("encoderTierFor(%q) = %q, want %q", c.actual, got, c.want)
		}
	}
}
