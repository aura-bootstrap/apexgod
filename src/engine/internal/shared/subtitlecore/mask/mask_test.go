package mask

import (
	"context"
	"image"
	"math/rand"
	"path/filepath"
	"reflect"
	"testing"
)

func randomRuns(rng *rand.Rand, w, h int) ([]uint8, Frame) {
	bits := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		for n := rng.Intn(5); n >= 0; n-- {
			x0, x1 := rng.Intn(w), rng.Intn(w)
			if x0 > x1 {
				x0, x1 = x1, x0
			}
			for x := x0; x <= x1; x++ {
				bits[y*w+x] = 1
			}
		}
	}
	return bits, Encode(bits, w, h)
}

func TestRLEPropertyRoundTripUnionClipArea(t *testing.T) {
	rng := rand.New(rand.NewSource(19))
	const w, h = 67, 31
	for iter := 0; iter < 300; iter++ {
		aBits, a := randomRuns(rng, w, h)
		bBits, b := randomRuns(rng, w, h)
		if err := a.Validate(w, h); err != nil {
			t.Fatal(err)
		}
		got := make([]uint8, w*h)
		for i := range got {
			got[i] = 9
		}
		a.Decode(got, w)
		for i := range got {
			if (got[i] != 0) != (aBits[i] != 0) {
				t.Fatalf("roundtrip iter=%d pixel=%d", iter, i)
			}
		}
		if a.Area() != count(aBits) {
			t.Fatalf("area=%d want %d", a.Area(), count(aBits))
		}
		u := a.Union(b)
		if err := u.Validate(w, h); err != nil {
			t.Fatal(err)
		}
		u.Decode(got, w)
		for i := range got {
			want := aBits[i] != 0 || bBits[i] != 0
			if (got[i] != 0) != want {
				t.Fatalf("union iter=%d pixel=%d", iter, i)
			}
		}
		r := image.Rect(3, 4, 51, 27)
		clipped := a.Clip(r)
		clipped.Decode(got, w)
		for i := range got {
			x, y := i%w, i/w
			want := aBits[i] != 0 && x >= r.Min.X && x < r.Max.X && y >= r.Min.Y && y < r.Max.Y
			if (got[i] != 0) != want {
				t.Fatalf("clip iter=%d pixel=%d", iter, i)
			}
		}
		rows := a.ClipRows(7, 19)
		if want := a.Clip(image.Rect(0, 7, w, 19)); !reflect.DeepEqual(rows, want) {
			t.Fatal("ClipRows differs from Clip")
		}
	}
}

func count(bits []uint8) int {
	n := 0
	for _, b := range bits {
		if b != 0 {
			n++
		}
	}
	return n
}

func TestRLEUint16BoundaryAndPNG(t *testing.T) {
	bits := make([]uint8, 65536)
	bits[65534], bits[65535] = 1, 1
	f := Encode(bits, 65536, 1)
	if got := f.Union(Frame{}).Area(); got != 2 {
		t.Fatalf("uint16 boundary area=%d", got)
	}
	small := Encode([]uint8{1, 0, 1, 0, 0, 1, 0, 1, 0}, 3, 3)
	path := filepath.Join(t.TempDir(), "mask.png")
	if err := WritePNG(context.Background(), path, small, 3, 3); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPNG(context.Background(), path, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, small) {
		t.Fatalf("PNG roundtrip=%v want %v", got, small)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReadPNG(ctx, path, 3, 3); err == nil {
		t.Fatal("canceled PNG read succeeded")
	}
}
