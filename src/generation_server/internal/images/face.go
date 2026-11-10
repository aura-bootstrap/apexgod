package images

import (
	"bytes"
	"context"
	_ "embed"
	"image"
	_ "image/jpeg"
	_ "image/png"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/facehaar"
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

type faceDetector interface {
	DetectImage(context.Context, image.Image) (facehaar.Result, error)
}

type OpenCVFaceValidator struct {
	detector faceDetector
}

func NewOpenCVFaceValidator() (*OpenCVFaceValidator, error) {
	detector, err := facehaar.New(frontalFaceModel, profileFaceModel)
	if err != nil {
		return nil, err
	}
	return &OpenCVFaceValidator{detector: detector}, nil
}

func (v *OpenCVFaceValidator) FaceDetectionStatus() FaceDetectionStatus {
	return FaceDetectionStatus{
		Ready:  v != nil && v.detector != nil,
		Engine: OpenCVHaarEngine,
	}
}

func (v *OpenCVFaceValidator) ValidateFace(ctx context.Context, data []byte) error {
	if len(data) == 0 {
		return imageError(contracts.CodeImageInvalid, "image is empty")
	}
	if v == nil || v.detector == nil {
		return faceDetectionError()
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return imageError(contracts.CodeImageInvalid, "image cannot be decoded")
	}
	result, err := v.detector.DetectImage(ctx, decoded)
	if err != nil {
		return faceDetectionError()
	}
	switch result.Kind {
	case facehaar.Frontal:
		return nil
	case facehaar.Profile:
		return imageError(contracts.CodeImageNotFrontal, "no sufficiently frontal face was detected")
	case facehaar.NoFace:
		return imageError(contracts.CodeImageNoFace, "no face was detected")
	default:
		return faceDetectionError()
	}
}

func faceDetectionError() *contracts.Error {
	return &contracts.Error{Code: contracts.CodeImageFaceDetection, Message: "local OpenCV face detection failed", Retryable: true}
}
