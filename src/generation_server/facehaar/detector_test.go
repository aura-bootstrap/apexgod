package facehaar

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func models(t *testing.T) ([]byte, []byte) {
	t.Helper()
	f, err := os.ReadFile("../internal/images/models/haarcascade_frontalface_default.xml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := os.ReadFile("../internal/images/models/haarcascade_profileface.xml")
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}
func picture(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestBoundModelsAndRealFixture(t *testing.T) {
	f, p := models(t)
	d, err := New(f, p)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../internal/images/testdata/messi5.jpg")
	if err != nil {
		t.Fatal(err)
	}
	result, err := d.Detect(context.Background(), data)
	if err != nil || result.Kind != Frontal {
		t.Fatalf("fixture = %+v, %v", result, err)
	}
	result, err = d.Detect(context.Background(), picture(t, 64, 64))
	if err != nil || result.Kind != NoFace {
		t.Fatalf("blank = %+v, %v", result, err)
	}
	for _, pair := range [][2][]byte{{nil, p}, {f, nil}, {[]byte("bad"), p}} {
		if _, err := New(pair[0], pair[1]); err == nil {
			t.Fatal("invalid model accepted")
		}
	}
}
func TestInputBoundsAndCancellation(t *testing.T) {
	f, p := models(t)
	d, err := New(f, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"empty", nil, ErrInvalidImage}, {"corrupt", []byte("bad"), ErrInvalidImage},
		{"oversize", make([]byte, MaxImageBytes+1), ErrImageTooLarge},
		{"wide", picture(t, 4097, 1), ErrInvalidImage}, {"tall", picture(t, 1, 4097), ErrInvalidImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, e := d.Detect(context.Background(), tc.data)
			if !errors.Is(e, tc.want) || r.Kind != "" {
				t.Fatalf("result=%+v error=%v", r, e)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := d.Detect(ctx, picture(t, 1, 1)); !errors.Is(e, context.Canceled) || r.Kind != "" {
		t.Fatalf("cancel = %+v, %v", r, e)
	}
	var unavailable *Detector
	if _, err := unavailable.Detect(context.Background(), picture(t, 1, 1)); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

type recordedCascade struct {
	matches []bool
	err     error
	calls   int
}

func (c *recordedCascade) detect(context.Context, *image.Gray) (bool, error) {
	i := c.calls
	c.calls++
	if c.err != nil {
		return false, c.err
	}
	return i < len(c.matches) && c.matches[i], nil
}
func TestAcceptedBoundariesAndTruncation(t *testing.T) {
	f, p := models(t)
	d, err := New(f, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{1, 1}, {4096, 1}, {1, 4096}} {
		data := picture(t, size[0], size[1])
		r, err := d.Detect(context.Background(), data)
		if err != nil || r.Kind != NoFace {
			t.Fatalf("boundary %v: %+v %v", size, r, err)
		}
	}
	data := picture(t, 64, 64)
	if _, err := d.Detect(context.Background(), data[:len(data)/2]); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("truncated: %v", err)
	}
	// The byte cap is inclusive: trailing bytes do not change PNG pixels.
	data = append(data, make([]byte, MaxImageBytes-len(data))...)
	if _, err := d.Detect(context.Background(), data); err != nil {
		t.Fatalf("exact byte cap: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := groupHaarCandidates(ctx, []haarCandidate{{width: 24, height: 24}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("group cancellation: %v", err)
	}
}

type cancellingImage struct {
	image.Image
	cancel context.CancelFunc
}

func (i cancellingImage) At(x, y int) color.Color { i.cancel(); return i.Image.At(x, y) }
func TestCancellationDuringPreparation(t *testing.T) {
	f, p := models(t)
	d, err := New(f, p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := cancellingImage{Image: image.NewGray(image.Rect(0, 0, 64, 64)), cancel: cancel}
	if r, err := d.DetectImage(ctx, source); !errors.Is(err, context.Canceled) || r.Kind != "" {
		t.Fatalf("cancelled preparation: %+v %v", r, err)
	}
}

func TestClassificationOrder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		f, p  []bool
		want  Kind
		calls int
	}{
		{"frontal", []bool{true}, nil, Frontal, 0}, {"profile", nil, []bool{true}, Profile, 1}, {"mirrored", nil, []bool{false, true}, Profile, 2}, {"none", nil, nil, NoFace, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &recordedCascade{matches: tc.f}
			p := &recordedCascade{matches: tc.p}
			d := &Detector{frontal: f, profile: p}
			r, e := d.DetectImage(context.Background(), image.NewGray(image.Rect(0, 0, 64, 64)))
			if e != nil || r.Kind != tc.want || p.calls != tc.calls {
				t.Fatalf("%+v %v calls=%d", r, e, p.calls)
			}
		})
	}
	for _, profile := range []bool{false, true} {
		f, p := &recordedCascade{}, &recordedCascade{}
		if profile {
			p.err = context.Canceled
		} else {
			f.err = context.Canceled
		}
		d := &Detector{frontal: f, profile: p}
		if r, e := d.DetectImage(context.Background(), image.NewGray(image.Rect(0, 0, 64, 64))); !errors.Is(e, context.Canceled) || r.Kind != "" {
			t.Fatalf("%+v %v", r, e)
		}
	}
}
