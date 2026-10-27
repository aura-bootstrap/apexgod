package images

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"fengshen-slicer/generation_server/contracts"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rekognition"
	"github.com/aws/aws-sdk-go-v2/service/rekognition/types"
)

type recordedFaceAPI struct {
	output *rekognition.DetectFacesOutput
	err    error
	calls  int
	image  []byte
}

func (f *recordedFaceAPI) DetectFaces(_ context.Context, input *rekognition.DetectFacesInput, _ ...func(*rekognition.Options)) (*rekognition.DetectFacesOutput, error) {
	f.calls++
	f.image = append([]byte(nil), input.Image.Bytes...)
	return f.output, f.err
}

func recordedFace(confidence, yaw, pitch, roll float32) types.FaceDetail {
	return types.FaceDetail{
		Confidence: aws.Float32(confidence),
		Pose:       &types.Pose{Yaw: aws.Float32(yaw), Pitch: aws.Float32(pitch), Roll: aws.Float32(roll)},
	}
}

func TestRekognitionFaceValidatorRecordedContract(t *testing.T) {
	imageBytes := []byte("recorded-image-bytes")
	for _, test := range []struct {
		name  string
		faces []types.FaceDetail
		code  contracts.ErrorCode
	}{
		{name: "正脸", faces: []types.FaceDetail{recordedFace(90, 30, -25, 20)}},
		{name: "侧脸", faces: []types.FaceDetail{recordedFace(99, 31, 0, 0)}, code: contracts.CodeImageNotFrontal},
		{name: "背面", faces: []types.FaceDetail{recordedFace(99, 180, 0, 0)}, code: contracts.CodeImageNotFrontal},
		{name: "无人脸", faces: nil, code: contracts.CodeImageNoFace},
		{name: "多人脸取任一正脸", faces: []types.FaceDetail{recordedFace(99, 80, 0, 0), recordedFace(95, 0, 0, 0)}},
		{name: "低置信度", faces: []types.FaceDetail{recordedFace(89.9, 0, 0, 0)}, code: contracts.CodeImageNotFrontal},
		{name: "俯仰超限", faces: []types.FaceDetail{recordedFace(99, 0, 26, 0)}, code: contracts.CodeImageNotFrontal},
		{name: "翻滚超限", faces: []types.FaceDetail{recordedFace(99, 0, 0, -21)}, code: contracts.CodeImageNotFrontal},
		{name: "姿态缺失", faces: []types.FaceDetail{{Confidence: aws.Float32(99)}}, code: contracts.CodeImageNotFrontal},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := &recordedFaceAPI{output: &rekognition.DetectFacesOutput{FaceDetails: test.faces}}
			validator, err := NewRekognitionFaceValidator(api)
			if err != nil {
				t.Fatal(err)
			}
			err = validator.ValidateFace(context.Background(), imageBytes)
			if test.code == "" && err != nil {
				t.Fatal(err)
			}
			if test.code != "" {
				var normalized *contracts.Error
				if !errors.As(err, &normalized) || normalized.Code != test.code {
					t.Fatalf("face error = %v, want %s", err, test.code)
				}
			}
			if api.calls != 1 || !bytes.Equal(api.image, imageBytes) {
				t.Fatalf("recorded request = calls %d, image %q", api.calls, api.image)
			}
		})
	}
}

func TestRekognitionFailureNeverPasses(t *testing.T) {
	api := &recordedFaceAPI{err: errors.New("recorded upstream failure containing private details")}
	validator, err := NewRekognitionFaceValidator(api)
	if err != nil {
		t.Fatal(err)
	}
	err = validator.ValidateFace(context.Background(), []byte("image"))
	var normalized *contracts.Error
	if !errors.As(err, &normalized) || normalized.Code != contracts.CodeImageFaceDetection || !normalized.Retryable {
		t.Fatalf("detection failure = %#v", err)
	}
	if bytes.Contains([]byte(err.Error()), []byte("private details")) {
		t.Fatalf("upstream failure leaked: %v", err)
	}
}
