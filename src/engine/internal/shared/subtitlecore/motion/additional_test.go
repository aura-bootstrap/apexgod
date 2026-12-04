package motion

import (
	"math"
	"testing"
)

func TestCornersExcludeSubtitleMask(t *testing.T) {
	gray := grayAt(func(x, y float64) float64 { return tex(x, y) })
	bits := make([]uint8, tw*th)
	for y := 0; y < th; y++ {
		for x := 0; x < tw/2; x++ {
			bits[y*tw+x] = 1
		}
	}
	pts := Corners(gray, tw, th, bits, 24, 400, 120)
	if len(pts) < 10 {
		t.Fatalf("too few unmasked corners: %d", len(pts))
	}
	for _, p := range pts {
		if p.X < tw/2 {
			t.Fatalf("corner inside subtitle mask: %+v", p)
		}
	}
	for i := range bits {
		bits[i] = 1
	}
	if pts = Corners(gray, tw, th, bits, 24, 400, 120); len(pts) != 0 {
		t.Fatalf("fully masked image returned %d corners", len(pts))
	}
}

func TestRANSACRefitAndErrorGate(t *testing.T) {
	var src, dst []Pt
	ok := make([]bool, 0, 44)
	for y := 20; y < 200; y += 35 {
		for x := 20; x < 300; x += 45 {
			src = append(src, Pt{float64(x), float64(y)})
			dst = append(dst, Pt{float64(x) + 2.25, float64(y) - 1.5})
			ok = append(ok, true)
		}
	}
	// A minority of gross correspondences must not drag the inlier refit.
	for i := 0; i < len(src); i += 11 {
		dst[i].X += 35
		dst[i].Y -= 28
	}
	h, inliers, fit := FitHomography(src, dst, ok, 2)
	if !fit || inliers < len(src)*3/4 {
		t.Fatalf("RANSAC fit=%v inliers=%d/%d", fit, inliers, len(src))
	}
	x, y := Apply(h, 130, 90)
	if math.Hypot(x-132.25, y-88.5) > 0.4 {
		t.Fatalf("outliers biased refit: (%0.2f,%0.2f)", x, y)
	}
	for i := range dst {
		dst[i] = Pt{math.Mod(float64(i*73), 320), math.Mod(float64(i*131), 240)}
	}
	if _, _, fit := FitHomography(src, dst, ok, 1); fit {
		t.Fatal("unrelated correspondences passed error gate")
	}
}
