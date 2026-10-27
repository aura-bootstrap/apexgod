package images

import (
	"context"
	"errors"
	"math"

	"fengshen-slicer/generation_server/contracts"

	"github.com/aws/aws-sdk-go-v2/service/rekognition"
	"github.com/aws/aws-sdk-go-v2/service/rekognition/types"
)

const (
	minimumFaceConfidence = 90.0
	maximumYaw            = 30.0
	maximumPitch          = 25.0
	maximumRoll           = 20.0
)

type FaceValidator interface {
	ValidateFace(context.Context, []byte) error
}

type FaceValidatorFunc func(context.Context, []byte) error

func (f FaceValidatorFunc) ValidateFace(ctx context.Context, data []byte) error {
	return f(ctx, data)
}

type RekognitionAPI interface {
	DetectFaces(context.Context, *rekognition.DetectFacesInput, ...func(*rekognition.Options)) (*rekognition.DetectFacesOutput, error)
}

type RekognitionFaceValidator struct {
	client RekognitionAPI
}

func NewRekognitionFaceValidator(client RekognitionAPI) (*RekognitionFaceValidator, error) {
	if client == nil {
		return nil, errors.New("Rekognition client is required")
	}
	return &RekognitionFaceValidator{client: client}, nil
}

func (v *RekognitionFaceValidator) ValidateFace(ctx context.Context, data []byte) error {
	if len(data) == 0 {
		return imageError(contracts.CodeImageInvalid, "image is empty")
	}
	output, err := v.client.DetectFaces(ctx, &rekognition.DetectFacesInput{
		Image: &types.Image{Bytes: data}, Attributes: []types.Attribute{types.AttributeDefault},
	})
	if err != nil {
		return &contracts.Error{Code: contracts.CodeImageFaceDetection, Message: "face detection failed", Retryable: true}
	}
	if output == nil || len(output.FaceDetails) == 0 {
		return imageError(contracts.CodeImageNoFace, "no face was detected")
	}
	for _, face := range output.FaceDetails {
		if frontalFace(face) {
			return nil
		}
	}
	return imageError(contracts.CodeImageNotFrontal, "no sufficiently frontal face was detected")
}

func frontalFace(face types.FaceDetail) bool {
	if face.Confidence == nil || face.Pose == nil || !finite(*face.Confidence) || *face.Confidence < minimumFaceConfidence {
		return false
	}
	pose := face.Pose
	if pose.Yaw == nil || pose.Pitch == nil || pose.Roll == nil ||
		!finite(*pose.Yaw) || !finite(*pose.Pitch) || !finite(*pose.Roll) {
		return false
	}
	return math.Abs(float64(*pose.Yaw)) <= maximumYaw &&
		math.Abs(float64(*pose.Pitch)) <= maximumPitch && math.Abs(float64(*pose.Roll)) <= maximumRoll
}

func finite(value float32) bool {
	return !float32IsNaN(value) && !float32IsInf(value)
}

func float32IsNaN(value float32) bool { return value != value }

func float32IsInf(value float32) bool {
	return value > math.MaxFloat32 || value < -math.MaxFloat32
}
