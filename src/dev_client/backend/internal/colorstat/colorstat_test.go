package colorstat

import (
	"math"
	"testing"
)

func TestCompensation(t *testing.T) {
	// 偏红源:红色高于均值 → 红色负补偿,其余正补偿
	c := RGB{R: 0.6, G: 0.3, B: 0.3}
	r, g, b := c.Compensation(0.5)
	if math.Abs(r-(-0.1)) > 1e-9 || math.Abs(g-0.05) > 1e-9 || math.Abs(b-0.05) > 1e-9 {
		t.Fatalf("compensation = (%v,%v,%v)", r, g, b)
	}
	// 三通道守恒(补偿总和为 0,不改变整体亮度)
	if math.Abs(r+g+b) > 1e-9 {
		t.Fatalf("sum should be 0, got %v", r+g+b)
	}
	// 中性源(三通道相等) → 零补偿
	r, g, b = RGB{R: 0.5, G: 0.5, B: 0.5}.Compensation(1.0)
	if r != 0 || g != 0 || b != 0 {
		t.Fatalf("neutral source should give zero compensation, got (%v,%v,%v)", r, g, b)
	}
}

func TestFilter(t *testing.T) {
	want := "colorbalance=rs=-0.050:gs=0.020:bs=0.030:rm=-0.050:gm=0.020:bm=0.030:rh=-0.050:gh=0.020:bh=0.030"
	if got := Filter(-0.05, 0.02, 0.03); got != want {
		t.Fatalf("Filter = %q, want %q", got, want)
	}
}
