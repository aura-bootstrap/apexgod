package repair

import (
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecore/mask"
)

func TestTemporalMedianDiffusionAndMaskProtection(t *testing.T) {
	const w, h, n = 9, 7, 7
	ring := make([]ringSlot, n)
	shot := make([]int, n)
	for f := 0; f < n; f++ {
		ring[f].raw = make([]byte, w*h*3)
		ring[f].bits = make([]uint8, w*h)
		for p := 0; p < w*h; p++ {
			v := uint8(20 + f)
			if p == 3*w+4 {
				v = uint8(80 + 10*(f%3))
			}
			for c := 0; c < 3; c++ {
				ring[f].raw[p*3+c] = v
			}
		}
	}
	cur := make([]uint8, w*h)
	p := 3*w + 4
	cur[p] = 1
	fill := append([]byte(nil), ring[3].raw...)
	before := append([]byte(nil), fill...)
	fallback, real := temporalFill(fill, ring, n, 3, 3, n, shot, cur, w*h, nil)
	if real != 1 || len(fallback) != 0 || fill[p*3] != 90 {
		t.Fatalf("median fill real=%d fallback=%v value=%d", real, fallback, fill[p*3])
	}
	for q := 0; q < w*h; q++ {
		if q != p && fill[q*3] != before[q*3] {
			t.Fatalf("outside mask changed at %d", q)
		}
	}
	shot[4] = 1
	_, real = temporalFill(fill, ring, n, 3, 3, n, shot, cur, w*h, nil)
	if real != 1 {
		t.Fatal("valid same-shot donors were lost")
	} // frames 0,1,2,5,6 still suffice
	// Diffusion must converge towards the fixed surround and leave it intact.
	for i := 0; i < w*h; i++ {
		for c := 0; c < 3; c++ {
			fill[i*3+c] = 100
		}
	}
	for c := 0; c < 3; c++ {
		fill[p*3+c] = 250
	}
	diffuse(fill, w, h, []int32{int32(p)}, 200)
	if fill[p*3] > 101 {
		t.Fatalf("diffusion did not converge: %d", fill[p*3])
	}
	for q := 0; q < w*h; q++ {
		if q != p && fill[q*3] != 100 {
			t.Fatalf("diffusion changed boundary pixel %d", q)
		}
	}
}

func TestRegionMatchesSuppressesStaticFlicker(t *testing.T) {
	const w, h = 24, 16
	a := make([]byte, w*h*3)
	b := make([]byte, w*h*3)
	for i := range a {
		a[i], b[i] = 100, 100
	}
	bits := make([]uint8, w*h)
	if !regionMatches(a, b, bits, bits, w, 2, 2, 22, 14) {
		t.Fatal("identical static region rejected")
	}
	// Fewer than one percent changed pixels is tolerated as codec flicker.
	b[(5*w+5)*3] = 130
	if !regionMatches(a, b, bits, bits, w, 2, 2, 22, 14) {
		t.Fatal("isolated flicker triggered moving-shot fallback")
	}
	for p := 5*w + 5; p < 8*w+15; p++ {
		b[p*3] = 180
	}
	if regionMatches(a, b, bits, bits, w, 2, 2, 22, 14) {
		t.Fatal("substantial motion treated as static")
	}
}

func TestCrossShotRejectsWrongBackground(t *testing.T) {
	const w, h = 24, 16
	fill := make([]byte, w*h*3)
	donor := make([]byte, w*h*3)
	for i := range fill {
		fill[i] = 100
	}
	for i := range donor {
		donor[i] = 210
	}
	p := 8*w + 12
	bits := make([]uint8, w*h)
	bits[p] = 1
	xs := &xshotCache{w: w, hb: h, shots: []int{0, 1}, mids: map[int]int{0: 0, 1: 1}, frames: map[int][]byte{1: donor}}
	xs.o.Masks = make([]mask.Frame, 2)
	idx := []int32{int32(p)}
	left, real := xs.fill(fill, 0, bits, idx, w, h)
	if real != 0 || len(left) != 1 || fill[p*3] != 100 {
		t.Fatalf("wrong background accepted: real=%d left=%v value=%d", real, left, fill[p*3])
	}
	for i := range donor {
		donor[i] = 100
	}
	donor[p*3], donor[p*3+1], donor[p*3+2] = 125, 126, 127
	left, real = xs.fill(fill, 0, bits, idx, w, h)
	if real != 1 || len(left) != 0 || fill[p*3] != 125 {
		t.Fatalf("matching donor rejected: real=%d left=%v value=%d", real, left, fill[p*3])
	}
}
