package images

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"fengshen-slicer/generation_server/contracts"
)

func testImageBytes(t *testing.T, format string, width, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	picture.Set(0, 0, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	var encoded bytes.Buffer
	var err error
	if format == "png" {
		err = png.Encode(&encoded, picture)
	} else {
		err = jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: 90})
	}
	if err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestValidateImageBytesPNGAndJPEG(t *testing.T) {
	for _, format := range []string{"png", "jpeg"} {
		t.Run(format, func(t *testing.T) {
			if err := ValidateImageBytes(testImageBytes(t, format, 3, 2), DefaultLimits()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestValidateImageBytesRejectsCorruptionAndResourceBounds(t *testing.T) {
	valid := testImageBytes(t, "png", 3, 2)
	for _, test := range []struct {
		name   string
		data   []byte
		limits Limits
		code   contracts.ErrorCode
	}{
		{name: "empty", data: nil, limits: DefaultLimits(), code: contracts.CodeImageInvalid},
		{name: "corrupt", data: []byte("not-an-image"), limits: DefaultLimits(), code: contracts.CodeImageInvalid},
		{name: "truncated", data: valid[:len(valid)/2], limits: DefaultLimits(), code: contracts.CodeImageInvalid},
		{name: "unsupported", data: []byte("GIF89a"), limits: DefaultLimits(), code: contracts.CodeImageInvalid},
		{name: "bytes", data: valid, limits: Limits{MaxBytes: int64(len(valid) - 1), MaxPixels: 100, MaxDimension: 100}, code: contracts.CodeImageTooLarge},
		{name: "pixels", data: valid, limits: Limits{MaxBytes: 1024, MaxPixels: 5, MaxDimension: 100}, code: contracts.CodeImageInvalid},
		{name: "dimension", data: valid, limits: Limits{MaxBytes: 1024, MaxPixels: 100, MaxDimension: 2}, code: contracts.CodeImageInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateImageBytes(test.data, test.limits)
			var normalized *contracts.Error
			if !errors.As(err, &normalized) || normalized.Code != test.code {
				t.Fatalf("validation error = %#v, want %s", err, test.code)
			}
		})
	}
}
