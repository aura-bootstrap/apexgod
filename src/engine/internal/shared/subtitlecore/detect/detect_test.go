package detect

import (
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecore/mask"
)

func TestDefaultsAndValidation(t *testing.T) {
	for _, tc := range []struct{ h, char, stroke int }{{240, 12, 2}, {720, 29, 3}, {1080, 43, 4}, {10000, 96, 10}} {
		p := DefaultParams(tc.h)
		if p.CharH != tc.char || p.Stroke != tc.stroke {
			t.Errorf("DefaultParams(%d)=%+v", tc.h, p)
		}
		bandH := tc.h / 3
		if bandH < 20 {
			bandH = 20
		}
		if err := p.Validate(640, bandH); err != nil {
			t.Errorf("height %d: %v", tc.h, err)
		}
	}
	p := DefaultParams(720)
	bad := []Params{}
	for _, mutate := range []func(*Params){
		func(p *Params) { p.CharH = 0 }, func(p *Params) { p.Stroke = -1 },
		func(p *Params) { p.MinLineW = 0 }, func(p *Params) { p.MinLineComp = 0 },
		func(p *Params) { p.MaskDilate = -1 }, func(p *Params) { p.MinContrast = 0 },
		func(p *Params) { p.MinGray = 256 }, func(p *Params) { p.CenterTol = 0.6 },
	} {
		q := p
		mutate(&q)
		bad = append(bad, q)
	}
	for i, q := range bad {
		if q.Validate(320, 100) == nil {
			t.Errorf("invalid params %d accepted", i)
		}
	}
}

// syntheticSubtitle creates bright block glyphs with dark outlines. gt contains
// exactly the bright stroke cores; it is intentionally independent of Detect.
func syntheticSubtitle(w, h int, inverse bool) ([]uint8, []uint8) {
	gray := make([]uint8, w*h)
	gt := make([]uint8, w*h)
	for i := range gray {
		gray[i] = 45
	}
	if inverse {
		for i := range gray {
			gray[i] = 220
		}
	}
	for glyph := 0; glyph < 7; glyph++ {
		x0 := 93 + glyph*20
		for y := 47; y < 75; y++ {
			for x := x0 - 2; x < x0+14; x++ {
				if !inverse && x >= 0 && x < w && y >= 0 && y < h {
					gray[y*w+x] = 10
				}
			}
		}
		for y := 49; y < 73; y++ {
			for x := x0; x < x0+12; x++ {
				// Connected H-shaped thin strokes are removed by opening and
				// therefore produce a genuine white top-hat response.
				stroke := x < x0+3 || x >= x0+9 || y >= 58 && y < 62
				if !stroke {
					continue
				}
				v := uint8(240)
				if inverse {
					v = 20
				} else {
					gt[y*w+x] = 1
				}
				gray[y*w+x] = v
			}
		}
	}
	return gray, gt
}

func TestTopHatStrokeAndLineGatesWithGT(t *testing.T) {
	const w, h = 320, 120
	gray, gt := syntheticSubtitle(w, h, false)
	p := DefaultParams(720)
	p.FrameH, p.MaskDilate = 720, 2
	res := Detect(gray, w, h, p)
	if len(res.Boxes) != 1 {
		t.Fatalf("boxes=%+v comps=%d", res.Boxes, res.Comps)
	}
	gtMask, gotMask := mask.Encode(gt, w, h), mask.Encode(res.Raw, w, h)
	intersection := 0
	for i := range gt {
		if gt[i] != 0 && res.Raw[i] != 0 {
			intersection++
		}
	}
	recall := float64(intersection) / float64(gtMask.Area())
	falsePositive := gotMask.Area() - intersection
	if recall < 0.90 {
		t.Fatalf("GT recall %.3f < .90 (raw=%d gt=%d)", recall, gotMask.Area(), gtMask.Area())
	}
	if falsePositive > gtMask.Area()/20 {
		t.Fatalf("false positives=%d, gt=%d", falsePositive, gtMask.Area())
	}
	for i, v := range res.Mask {
		if gt[i] != 0 && v == 0 {
			t.Fatal("dilated mask lost GT stroke")
			break
		}
	}
}

func TestRejectsInverseAndNonSubtitleComponents(t *testing.T) {
	const w, h = 320, 120
	inverse, _ := syntheticSubtitle(w, h, true)
	p := DefaultParams(720)
	if got := Detect(inverse, w, h, p); len(got.Boxes) != 0 {
		t.Fatalf("inverse text accepted: %+v", got.Boxes)
	}
	gray := make([]uint8, w*h)
	for i := range gray {
		gray[i] = 35
	}
	// One centered bright object cannot form a subtitle line.
	for y := 50; y < 75; y++ {
		for x := 145; x < 175; x++ {
			gray[y*w+x] = 245
		}
	}
	if got := Detect(gray, w, h, p); len(got.Boxes) != 0 {
		t.Fatalf("single prop accepted: %+v", got.Boxes)
	}
	// Two isolated bright objects beyond one-character gap are not assembled.
	for y := 50; y < 75; y++ {
		for x := 5; x < 25; x++ {
			gray[y*w+x] = 245
		}
		for x := 290; x < 310; x++ {
			gray[y*w+x] = 245
		}
	}
	if got := Detect(gray, w, h, p); len(got.Boxes) != 0 {
		t.Fatalf("off-center props accepted: %+v", got.Boxes)
	}
}
