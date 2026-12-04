// Package mask stores per-frame 0/1 masks as row-run RLE so a full video's
// worth of masks stays small in memory.
package mask

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"sort"
)

type Frame struct {
	RLE []uint16 // triplets: y, x0, x1 (inclusive)
}

func Encode(bits []uint8, w, h int) Frame {
	if w <= 0 || h <= 0 || w > 65536 || h > 65536 || len(bits) < w*h {
		return Frame{}
	}
	var rle []uint16
	for y := 0; y < h; y++ {
		row := bits[y*w : (y+1)*w]
		for x := 0; x < w; {
			if row[x] == 0 {
				x++
				continue
			}
			x0 := x
			for x < w && row[x] != 0 {
				x++
			}
			rle = append(rle, uint16(y), uint16(x0), uint16(x-1))
		}
	}
	return Frame{RLE: rle}
}

func (f Frame) Empty() bool { return len(f.RLE) == 0 }

// Union merges two masks; both RLEs are sorted row-major as Encode emits
// them.
func (f Frame) Union(g Frame) Frame {
	var out []uint16
	i, j := 0, 0
	for i+2 < len(f.RLE) || j+2 < len(g.RLE) {
		var y uint16
		switch {
		case i+2 >= len(f.RLE):
			y = g.RLE[j]
		case j+2 >= len(g.RLE):
			y = f.RLE[i]
		default:
			y = min(f.RLE[i], g.RLE[j])
		}
		type run struct{ a, b uint16 }
		runs := make([]run, 0, 4)
		for i+2 < len(f.RLE) && f.RLE[i] == y {
			runs = append(runs, run{f.RLE[i+1], f.RLE[i+2]})
			i += 3
		}
		for j+2 < len(g.RLE) && g.RLE[j] == y {
			runs = append(runs, run{g.RLE[j+1], g.RLE[j+2]})
			j += 3
		}
		sort.Slice(runs, func(p, q int) bool {
			if runs[p].a != runs[q].a {
				return runs[p].a < runs[q].a
			}
			return runs[p].b < runs[q].b
		})
		cur := runs[0]
		for _, r := range runs[1:] {
			if int(r.a) <= int(cur.b)+1 {
				if r.b > cur.b {
					cur.b = r.b
				}
				continue
			}
			out = append(out, y, cur.a, cur.b)
			cur = r
		}
		out = append(out, y, cur.a, cur.b)
	}
	return Frame{RLE: out}
}

// ClipRows keeps only the runs on rows [y0,y1).
func (f Frame) ClipRows(y0, y1 int) Frame {
	var out []uint16
	for i := 0; i+2 < len(f.RLE); i += 3 {
		y := int(f.RLE[i])
		if y < y0 || y >= y1 {
			continue
		}
		out = append(out, f.RLE[i], f.RLE[i+1], f.RLE[i+2])
	}
	return Frame{RLE: out}
}

func (f Frame) Area() int {
	a := 0
	for i := 0; i+2 < len(f.RLE); i += 3 {
		a += int(f.RLE[i+2]) - int(f.RLE[i+1]) + 1
	}
	return a
}

// Decode fills dst (w*h, pre-zeroed or not) with this mask.
func (f Frame) Decode(dst []uint8, w int) {
	clear(dst)
	if w <= 0 {
		return
	}
	h := len(dst) / w
	for i := 0; i+2 < len(f.RLE); i += 3 {
		y, x0, x1 := int(f.RLE[i]), int(f.RLE[i+1]), int(f.RLE[i+2])
		if y < 0 || y >= h || x1 < x0 {
			continue
		}
		x0, x1 = max(0, x0), min(w-1, x1)
		for x := x0; x <= x1; x++ {
			dst[y*w+x] = 1
		}
	}
}

// Clip intersects runs with a half-open rectangle while preserving original
// coordinates. It is useful for band cropping and per-event spatial limits.
func (f Frame) Clip(r image.Rectangle) Frame {
	var out []uint16
	for i := 0; i+2 < len(f.RLE); i += 3 {
		y, x0, x1 := int(f.RLE[i]), int(f.RLE[i+1]), int(f.RLE[i+2])
		if y < r.Min.Y || y >= r.Max.Y {
			continue
		}
		x0, x1 = max(x0, r.Min.X), min(x1, r.Max.X-1)
		if x0 <= x1 && x0 >= 0 && x1 <= 65535 {
			out = append(out, uint16(y), uint16(x0), uint16(x1))
		}
	}
	return Frame{RLE: out}
}

// Validate checks canonical ordering, coordinates and non-overlap.
func (f Frame) Validate(w, h int) error {
	lastY, lastX := -1, -1
	for i := 0; i+2 < len(f.RLE); i += 3 {
		y, x0, x1 := int(f.RLE[i]), int(f.RLE[i+1]), int(f.RLE[i+2])
		if y < 0 || y >= h || x0 < 0 || x1 < x0 || x1 >= w {
			return fmt.Errorf("mask: invalid run at triplet %d", i/3)
		}
		if y < lastY || (y == lastY && x0 <= lastX) {
			return fmt.Errorf("mask: runs are not canonical at triplet %d", i/3)
		}
		lastY, lastX = y, x1
	}
	if len(f.RLE)%3 != 0 {
		return fmt.Errorf("mask: incomplete RLE triplet")
	}
	return nil
}

// ReadPNG decodes a grayscale/RGBA ground-truth or persisted mask. Any nonzero
// channel value denotes a selected pixel.
func ReadPNG(ctx context.Context, path string, w, h int) (Frame, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return Frame{}, err
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		return Frame{}, err
	}
	if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		return Frame{}, fmt.Errorf("mask: PNG is %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), w, h)
	}
	bits := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		for x := 0; x < w; x++ {
			r, g, b, _ := img.At(img.Bounds().Min.X+x, img.Bounds().Min.Y+y).RGBA()
			if r|g|b != 0 {
				bits[y*w+x] = 1
			}
		}
	}
	return Encode(bits, w, h), nil
}

func WritePNG(ctx context.Context, path string, f Frame, w, h int) error {
	if err := f.Validate(w, h); err != nil {
		return err
	}
	bits := make([]uint8, w*h)
	f.Decode(bits, w)
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i, v := range bits {
		if v != 0 {
			img.SetGray(i%w, i/w, color.Gray{Y: 255})
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
