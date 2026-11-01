package images

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	"fengshen-slicer/generation_server/contracts"
)

type recordedCascade struct {
	matches []bool
	err     error
	calls   int
}

func (c *recordedCascade) detect(context.Context, *image.Gray) (bool, error) {
	index := c.calls
	c.calls++
	if c.err != nil {
		return false, c.err
	}
	if index >= len(c.matches) {
		return false, nil
	}
	return c.matches[index], nil
}

func TestOpenCVFaceValidatorContract(t *testing.T) {
	valid := testImageBytes(t, "png", 64, 64)
	for _, test := range []struct {
		name         string
		frontal      *recordedCascade
		profile      *recordedCascade
		code         contracts.ErrorCode
		profileCalls int
	}{
		{name: "正脸", frontal: &recordedCascade{matches: []bool{true}}, profile: &recordedCascade{}},
		{name: "侧脸", frontal: &recordedCascade{}, profile: &recordedCascade{matches: []bool{true}}, code: contracts.CodeImageNotFrontal, profileCalls: 1},
		{name: "反向侧脸", frontal: &recordedCascade{}, profile: &recordedCascade{matches: []bool{false, true}}, code: contracts.CodeImageNotFrontal, profileCalls: 2},
		{name: "无人脸", frontal: &recordedCascade{}, profile: &recordedCascade{}, code: contracts.CodeImageNoFace, profileCalls: 2},
		{name: "正脸检测失败", frontal: &recordedCascade{err: errors.New("private detector details")}, profile: &recordedCascade{}, code: contracts.CodeImageFaceDetection},
		{name: "侧脸检测失败", frontal: &recordedCascade{}, profile: &recordedCascade{err: errors.New("private detector details")}, code: contracts.CodeImageFaceDetection, profileCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			validator := &OpenCVFaceValidator{frontal: test.frontal, profile: test.profile}
			err := validator.ValidateFace(context.Background(), valid)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				if test.profile.calls != 0 {
					t.Fatalf("frontal match still ran profile detector %d times", test.profile.calls)
				}
				return
			}
			var normalized *contracts.Error
			if !errors.As(err, &normalized) || normalized.Code != test.code {
				t.Fatalf("face error = %v, want %s", err, test.code)
			}
			if test.profile.calls != test.profileCalls {
				t.Fatalf("profile calls = %d, want %d", test.profile.calls, test.profileCalls)
			}
			if test.code == contracts.CodeImageFaceDetection && (!normalized.Retryable || bytes.Contains([]byte(err.Error()), []byte("private"))) {
				t.Fatalf("unsafe detection failure = %#v", normalized)
			}
		})
	}
}

func TestOpenCVFaceValidatorRejectsInvalidInput(t *testing.T) {
	validator, err := NewOpenCVFaceValidator()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, []byte("not-an-image")} {
		err := validator.ValidateFace(context.Background(), data)
		var normalized *contracts.Error
		if !errors.As(err, &normalized) || normalized.Code != contracts.CodeImageInvalid {
			t.Fatalf("invalid input error = %#v", normalized)
		}
	}
	var unavailable *OpenCVFaceValidator
	err = unavailable.ValidateFace(context.Background(), testImageBytes(t, "png", 64, 64))
	var normalized *contracts.Error
	if !errors.As(err, &normalized) || normalized.Code != contracts.CodeImageFaceDetection || !normalized.Retryable {
		t.Fatalf("unavailable detector error = %#v", normalized)
	}
}

func TestOpenCVFaceValidatorRealModel(t *testing.T) {
	validator, err := NewOpenCVFaceValidator()
	if err != nil {
		t.Fatal(err)
	}
	if status := validator.FaceDetectionStatus(); !status.Ready || status.Engine != OpenCVHaarEngine {
		t.Fatalf("unexpected detector status: %+v", status)
	}
	portrait, err := os.ReadFile("testdata/messi5.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := validator.ValidateFace(context.Background(), portrait); err != nil {
		t.Fatalf("real frontal portrait was rejected: %v", err)
	}
	blank := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			blank.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, blank); err != nil {
		t.Fatal(err)
	}
	err = validator.ValidateFace(context.Background(), encoded.Bytes())
	var normalized *contracts.Error
	if !errors.As(err, &normalized) || normalized.Code != contracts.CodeImageNoFace {
		t.Fatalf("blank image error = %#v, want %s", normalized, contracts.CodeImageNoFace)
	}
}

func TestParseHaarCascadeRejectsUnsupportedModel(t *testing.T) {
	if _, err := parseHaarCascade([]byte("<opencv_storage><cascade/></opencv_storage>")); err == nil {
		t.Fatal("empty cascade was accepted")
	}
	if _, err := parseHaarCascade([]byte("not-xml")); err == nil {
		t.Fatal("malformed cascade was accepted")
	}
}
