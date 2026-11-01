package images

import (
	"bytes"
	"context"
	_ "embed"
	"image"
	_ "image/jpeg"
	_ "image/png"

	"fengshen-slicer/generation_server/contracts"
)

const OpenCVHaarEngine = "opencv_haar"

var (
	//go:embed models/haarcascade_frontalface_default.xml
	frontalFaceModel []byte
	//go:embed models/haarcascade_profileface.xml
	profileFaceModel []byte
)

type FaceDetectionStatus struct {
	Ready  bool   `json:"ready"`
	Engine string `json:"engine"`
}

type FaceValidator interface {
	ValidateFace(context.Context, []byte) error
}

type FaceValidatorFunc func(context.Context, []byte) error

func (f FaceValidatorFunc) ValidateFace(ctx context.Context, data []byte) error {
	return f(ctx, data)
}

type faceCascade interface {
	detect(context.Context, *image.Gray) (bool, error)
}

type OpenCVFaceValidator struct {
	frontal faceCascade
	profile faceCascade
}

func NewOpenCVFaceValidator() (*OpenCVFaceValidator, error) {
	frontal, err := parseHaarCascade(frontalFaceModel)
	if err != nil {
		return nil, err
	}
	profile, err := parseHaarCascade(profileFaceModel)
	if err != nil {
		return nil, err
	}
	return &OpenCVFaceValidator{frontal: frontal, profile: profile}, nil
}

func (v *OpenCVFaceValidator) FaceDetectionStatus() FaceDetectionStatus {
	return FaceDetectionStatus{
		Ready:  v != nil && v.frontal != nil && v.profile != nil,
		Engine: OpenCVHaarEngine,
	}
}

func (v *OpenCVFaceValidator) ValidateFace(ctx context.Context, data []byte) error {
	if len(data) == 0 {
		return imageError(contracts.CodeImageInvalid, "image is empty")
	}
	if v == nil || v.frontal == nil || v.profile == nil {
		return faceDetectionError()
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return imageError(contracts.CodeImageInvalid, "image cannot be decoded")
	}
	gray := detectionGray(decoded)
	frontal, err := v.frontal.detect(ctx, gray)
	if err != nil {
		return faceDetectionError()
	}
	if frontal {
		return nil
	}
	profile, err := v.profile.detect(ctx, gray)
	if err != nil {
		return faceDetectionError()
	}
	if !profile {
		flipped := flipGray(gray)
		profile, err = v.profile.detect(ctx, flipped)
		if err != nil {
			return faceDetectionError()
		}
	}
	if profile {
		return imageError(contracts.CodeImageNotFrontal, "no sufficiently frontal face was detected")
	}
	return imageError(contracts.CodeImageNoFace, "no face was detected")
}

func faceDetectionError() *contracts.Error {
	return &contracts.Error{Code: contracts.CodeImageFaceDetection, Message: "local OpenCV face detection failed", Retryable: true}
}
