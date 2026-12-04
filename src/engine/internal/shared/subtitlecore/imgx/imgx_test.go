package imgx

import (
	"math/rand"
	"reflect"
	"testing"
)

func naiveMorph(src []uint8, w, h, kw, kh int, maxMode bool) []uint8 {
	out := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := src[y*w+x]
			for yy := max(0, y-kh/2); yy <= min(h-1, y+kh/2); yy++ {
				for xx := max(0, x-kw/2); xx <= min(w-1, x+kw/2); xx++ {
					q := src[yy*w+xx]
					if maxMode && q > v || !maxMode && q < v {
						v = q
					}
				}
			}
			out[y*w+x] = v
		}
	}
	return out
}

func TestGrayRGBAndMorphologyPixels(t *testing.T) {
	rgb := []byte{255, 0, 0, 0, 255, 0, 0, 0, 255, 255, 255, 255}
	if got, want := GrayRGB(rgb, 2, 2), []uint8{77, 149, 29, 255}; !reflect.DeepEqual(got, want) {
		t.Fatalf("GrayRGB=%v want %v", got, want)
	}
	src := []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24}
	for _, maxMode := range []bool{false, true} {
		got := make([]uint8, len(src))
		MorphRect(src, got, 5, 5, 3, 3, maxMode)
		if want := naiveMorph(src, 5, 5, 3, 3, maxMode); !reflect.DeepEqual(got, want) {
			t.Fatalf("morph(max=%v)=\n%v\nwant\n%v", maxMode, got, want)
		}
	}
}

func TestMorphologyRandomBoundaries(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for _, w := range []int{1, 2, 7, 19} {
		for _, h := range []int{1, 3, 11} {
			src := make([]uint8, w*h)
			for i := range src {
				src[i] = uint8(rng.Intn(256))
			}
			for _, kw := range []int{1, 2, 3, 8} {
				got := make([]uint8, len(src))
				MorphRect(src, got, w, h, kw, 3, true)
				if want := naiveMorph(src, w, h, kw, 3, true); !reflect.DeepEqual(got, want) {
					t.Fatalf("random morphology mismatch at %dx%d kw=%d", w, h, kw)
				}
			}
		}
	}
}

func TestOtsuAndConnectedComponents(t *testing.T) {
	var hist [256]int
	hist[20], hist[200] = 40, 60
	if got := Otsu(&hist, 100); got < 20 || got >= 200 {
		t.Fatalf("Otsu=%d", got)
	}
	if got := Otsu(&[256]int{}, 0); got != 0 {
		t.Fatalf("empty Otsu=%d", got)
	}
	labels, n := LabelBinary([]uint8{1}, 1, 1, true)
	if n != 1 || labels[0] != 1 {
		t.Fatalf("single pixel labels=%v n=%d", labels, n)
	}
	// Diagonal pixels are one 8-connected stroke and two 4-connected pieces.
	src := []uint8{1, 0, 0, 0, 1, 0, 0, 0, 1}
	if _, n = LabelBinary(src, 3, 3, true); n != 1 {
		t.Fatalf("8-connected n=%d", n)
	}
	if _, n = LabelBinary(src, 3, 3, false); n != 3 {
		t.Fatalf("4-connected n=%d", n)
	}
	src = []uint8{1, 0, 1, 0, 0, 0, 0, 0, 0}
	if labels, n = LabelBinary(src, 3, 3, true); n != 2 || labels[0] == labels[2] {
		t.Fatalf("broken stroke labels=%v n=%d", labels, n)
	}
}
