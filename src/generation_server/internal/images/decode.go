package images

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"

	"fengshen-slicer/generation_server/contracts"
)

const DefaultMaxImageBytes int64 = 15 << 20

type Limits struct {
	MaxBytes     int64
	MaxPixels    int64
	MaxDimension int
}

func DefaultLimits() Limits {
	return Limits{MaxBytes: DefaultMaxImageBytes, MaxPixels: 40_000_000, MaxDimension: 16384}
}

func (l Limits) validate() error {
	if l.MaxBytes <= 0 || l.MaxBytes > DefaultMaxImageBytes || l.MaxPixels <= 0 ||
		l.MaxDimension <= 0 || l.MaxDimension > 16384 {
		return errors.New("image limits are invalid")
	}
	return nil
}

func imageError(code contracts.ErrorCode, message string) *contracts.Error {
	return &contracts.Error{Code: code, Message: message}
}

func ValidateImageBytes(data []byte, limits Limits) error {
	if err := limits.validate(); err != nil {
		return err
	}
	if len(data) == 0 {
		return imageError(contracts.CodeImageInvalid, "image is empty")
	}
	if int64(len(data)) > limits.MaxBytes {
		return imageError(contracts.CodeImageTooLarge, "image exceeds the byte limit")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || !validDimensions(config.Width, config.Height, limits) {
		return imageError(contracts.CodeImageInvalid, "image must be a bounded PNG or JPEG")
	}
	decoded, decodedFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil || decodedFormat != format {
		return imageError(contracts.CodeImageInvalid, "image cannot be decoded")
	}
	bounds := decoded.Bounds()
	if !validDimensions(bounds.Dx(), bounds.Dy(), limits) || bounds.Dx() != config.Width || bounds.Dy() != config.Height {
		return imageError(contracts.CodeImageInvalid, "decoded image dimensions are invalid")
	}
	return nil
}

func validDimensions(width, height int, limits Limits) bool {
	return width > 0 && height > 0 && width <= limits.MaxDimension && height <= limits.MaxDimension &&
		int64(width)*int64(height) <= limits.MaxPixels
}
