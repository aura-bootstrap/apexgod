package contracts

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type ImageValidationStatus string

const (
	ImageUploaded  ImageValidationStatus = "uploaded"
	ImageValidated ImageValidationStatus = "validated"
	ImageRejected  ImageValidationStatus = "rejected"
	ImageConsumed  ImageValidationStatus = "consumed"
)

type ImageValidation struct {
	ImageID       string                `json:"image_id"`
	Principal     string                `json:"principal"`
	StorageKey    string                `json:"storage_key"`
	SHA256        string                `json:"sha256"`
	Size          int64                 `json:"size"`
	Status        ImageValidationStatus `json:"status"`
	ConfigRef     ConfigRef             `json:"config_ref"`
	JobID         string                `json:"job_id,omitempty"`
	RejectionCode string                `json:"rejection_code,omitempty"`
	ExpiresAt     time.Time             `json:"expires_at"`
	CreatedAt     time.Time             `json:"created_at"`
	UpdatedAt     time.Time             `json:"updated_at"`
	Version       int64                 `json:"version"`
}

func (v ImageValidation) Validate() error {
	if !ValidIdentifier(v.ImageID) || v.Principal == "" || len(v.Principal) > 256 ||
		!utf8.ValidString(v.Principal) || strings.ContainsAny(v.Principal, "\r\n\x00") {
		return errors.New("image identity or principal is invalid")
	}
	if v.StorageKey != "images/"+v.ImageID+"/source" || !sha256Pattern.MatchString(v.SHA256) || v.Size <= 0 {
		return errors.New("image storage identity is invalid")
	}
	if err := v.ConfigRef.Validate(); err != nil {
		return err
	}
	if v.ExpiresAt.IsZero() || v.CreatedAt.IsZero() || v.UpdatedAt.IsZero() || v.Version < 1 {
		return errors.New("image lifecycle timestamps or version are invalid")
	}
	switch v.Status {
	case ImageUploaded, ImageValidated:
		if v.JobID != "" || v.RejectionCode != "" {
			return errors.New("unconsumed image cannot have a job or rejection")
		}
	case ImageRejected:
		if v.JobID != "" || v.RejectionCode == "" {
			return errors.New("rejected image requires only a rejection code")
		}
	case ImageConsumed:
		if !ValidIdentifier(v.JobID) || v.RejectionCode != "" {
			return errors.New("consumed image requires only a valid job")
		}
	default:
		return errors.New("image validation status is invalid")
	}
	return nil
}

func ValidateImageTransition(old, next *ImageValidation) error {
	if old == nil || next == nil || old.Validate() != nil || next.Validate() != nil {
		return errors.New("invalid image validation")
	}
	if old.ImageID != next.ImageID || old.Principal != next.Principal ||
		old.StorageKey != next.StorageKey || old.SHA256 != next.SHA256 || old.Size != next.Size ||
		old.ConfigRef != next.ConfigRef || !old.CreatedAt.Equal(next.CreatedAt) {
		return errors.New("image identity is immutable")
	}
	if next.Version != old.Version+1 || next.UpdatedAt.Before(old.UpdatedAt) {
		return errors.New("image version or update time is invalid")
	}
	if old.Status == next.Status || !old.ExpiresAt.Equal(next.ExpiresAt) && old.Status != ImageValidated {
		return errors.New("image status or expiry transition is invalid")
	}
	switch {
	case old.Status == ImageUploaded && (next.Status == ImageValidated || next.Status == ImageRejected):
		if !old.ExpiresAt.Equal(next.ExpiresAt) || old.JobID != next.JobID {
			return errors.New("image validation changed storage lifecycle")
		}
	case old.Status == ImageValidated && next.Status == ImageConsumed:
		if next.ExpiresAt.Before(old.ExpiresAt) {
			return errors.New("consumed image retention cannot be shortened")
		}
	default:
		return fmt.Errorf("invalid image transition %s -> %s", old.Status, next.Status)
	}
	return nil
}
