package engine

import "testing"

// vramSessionCap 按显存余量封顶 NVENC 会话:余量充足不压制(>=12),
// 余量极紧至少留 1 路(排队/CPU 辅助而非零产出),恒 >=1。
func TestVRAMSessionCap(t *testing.T) {
	cases := []struct {
		name     string
		headroom int64
		want     int
	}{
		{"Phase B 实测余量 5644MB 不压制 12 路", 5644, 17},
		{"空 16GB 余量充足", 16380, 71},
		{"余量恰等于保留量→1 路", vramReserveMB, 1},
		{"余量略高于保留量一路", vramReserveMB + vramPerSessionMB, 1},
		{"余量两路", vramReserveMB + 2*vramPerSessionMB, 2},
		{"余量低于保留量→1 路兜底", 1000, 1},
		{"4GB 余量→10 路", 4096, 10},
	}
	for _, c := range cases {
		got := vramSessionCap(c.headroom)
		if got != c.want {
			t.Fatalf("%s: vramSessionCap(%d)=%d want %d", c.name, c.headroom, got, c.want)
		}
		if got < 1 {
			t.Fatalf("%s: 封顶恒 >=1, got %d", c.name, got)
		}
	}
}