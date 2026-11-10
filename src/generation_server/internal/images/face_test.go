package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"os"
	"testing"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/facehaar"
)

type recordedDetector struct {
	kind  facehaar.Kind
	err   error
	calls int
}

func (d *recordedDetector) DetectImage(context.Context, image.Image) (facehaar.Result, error) {
	d.calls++
	return facehaar.Result{Kind: d.kind}, d.err
}

func TestOpenCVFaceValidatorContract(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    facehaar.Kind
		err     error
		code    contracts.ErrorCode
		message string
	}{
		{name: "正脸", kind: facehaar.Frontal},
		{name: "侧脸", kind: facehaar.Profile, code: contracts.CodeImageNotFrontal, message: "no sufficiently frontal face was detected"},
		{name: "无人脸", kind: facehaar.NoFace, code: contracts.CodeImageNoFace, message: "no face was detected"},
		{name: "检测失败", err: errors.New("private detector details"), code: contracts.CodeImageFaceDetection, message: "local OpenCV face detection failed"},
		{name: "取消", err: context.Canceled, code: contracts.CodeImageFaceDetection, message: "local OpenCV face detection failed"},
		{name: "未知结果拒绝", kind: "unknown", code: contracts.CodeImageFaceDetection, message: "local OpenCV face detection failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &recordedDetector{kind: tc.kind, err: tc.err}
			v := &OpenCVFaceValidator{detector: d}
			err := v.ValidateFace(context.Background(), testImageBytes(t, "png", 64, 64))
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var e *contracts.Error
				if !errors.As(err, &e) || e.Code != tc.code || e.Message != tc.message || e.Retryable != (tc.code == contracts.CodeImageFaceDetection) {
					t.Fatalf("unexpected error: %#v", e)
				}
			}
			if d.calls != 1 {
				t.Fatal(d.calls)
			}
		})
	}
}
func TestOpenCVFaceValidatorRejectsInvalidInput(t *testing.T) {
	v, err := NewOpenCVFaceValidator()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, []byte("not-an-image")} {
		assertImageErrorCode(t, v.ValidateFace(context.Background(), data), contracts.CodeImageInvalid)
	}
	var unavailable *OpenCVFaceValidator
	assertImageErrorCode(t, unavailable.ValidateFace(context.Background(), testImageBytes(t, "png", 64, 64)), contracts.CodeImageFaceDetection)
}
func TestOpenCVFaceValidatorRealModel(t *testing.T) {
	v, err := NewOpenCVFaceValidator()
	if err != nil {
		t.Fatal(err)
	}
	if s := v.FaceDetectionStatus(); !s.Ready || s.Engine != OpenCVHaarEngine {
		t.Fatal(s)
	}
	data, err := os.ReadFile("testdata/messi5.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.ValidateFace(context.Background(), data); err != nil {
		t.Fatalf("real photographic fixture rejected: %v", err)
	}
	assertImageErrorCode(t, v.ValidateFace(context.Background(), testImageBytes(t, "png", 128, 128)), contracts.CodeImageNoFace)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assertImageErrorCode(t, v.ValidateFace(ctx, data), contracts.CodeImageFaceDetection)
}
func TestEmbeddedXMLUnchanged(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		path string
	}{{frontalFaceModel, "models/haarcascade_frontalface_default.xml"}, {profileFaceModel, "models/haarcascade_profileface.xml"}} {
		disk, err := os.ReadFile(tc.path)
		if err != nil || !bytes.Equal(disk, tc.data) {
			t.Fatalf("embedded XML mismatch: %s %v", tc.path, err)
		}
	}
	// Freeze original bytes independently of both the embed and disk copy.
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{frontalFaceModel, "0f7d4527844eb514d4a4948e822da90fbb16a34a0bbbbc6adc6498747a5aafb0"},
		{profileFaceModel, "b39a4a3be45539db146a7fc1d3e761a292c196eb88421185e6a615b3055e612d"},
	} {
		if got := fmt.Sprintf("%x", sha256.Sum256(tc.data)); got != tc.want {
			t.Fatalf("XML SHA256=%s want %s", got, tc.want)
		}
	}
}
func TestLocalPrecheckCannotReplaceServerValidation(t *testing.T) {
	f := newImageServiceFixture(t, imageError(contracts.CodeImageNoFace, "no face was detected"))
	content := testImageBytes(t, "png", 64, 64)
	upload := f.create(t, content, "principal-a", testConfigRef())
	f.write(t, upload, content)
	assertImageErrorCode(t, completeError(f.service, upload.Validation.ImageID, "principal-a"), contracts.CodeImageNoFace)
	if f.faces.calls != 1 {
		t.Fatal("server face validator was bypassed")
	}
	if _, err := f.service.ValidatedForJob(context.Background(), upload.Validation.ImageID, "principal-a", testConfigRef(), upload.Validation.SHA256); err == nil {
		t.Fatal("rejected image admitted to job")
	}
}
