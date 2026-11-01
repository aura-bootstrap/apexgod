package images

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/artifacts"
)

type Upload struct {
	Validation    contracts.ImageValidation
	Authorization artifacts.UploadAuthorization
}

type Service struct {
	store      artifacts.Store
	repository Repository
	faces      FaceValidator
	limits     Limits
	now        func() time.Time
	uploadTTL  time.Duration
	unusedTTL  time.Duration
}

func NewService(store artifacts.Store, repository Repository, faces FaceValidator, limits Limits) (*Service, error) {
	if store == nil || repository == nil || faces == nil || limits.validate() != nil {
		return nil, errors.New("image store, repository, face validator and valid limits are required")
	}
	return &Service{
		store: store, repository: repository, faces: faces, limits: limits,
		now: time.Now, uploadTTL: 10 * time.Minute, unusedTTL: 24 * time.Hour,
	}, nil
}

func (s *Service) CreateUpload(ctx context.Context, principal string, ref contracts.ConfigRef, size int64, sha256 string) (*Upload, error) {
	if size <= 0 {
		return nil, imageError(contracts.CodeImageInvalid, "declared image size must be positive")
	}
	if size > s.limits.MaxBytes {
		return nil, imageError(contracts.CodeImageTooLarge, "declared image size exceeds the limit")
	}
	identity := make([]byte, 16)
	if _, err := rand.Read(identity); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	imageID := hex.EncodeToString(identity)
	record := contracts.ImageValidation{
		ImageID: imageID, Principal: principal, StorageKey: "images/" + imageID + "/source",
		SHA256: sha256, Size: size, Status: contracts.ImageUploaded, ConfigRef: ref,
		ExpiresAt: now.Add(s.unusedTTL), CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	if err := record.Validate(); err != nil {
		return nil, imageError(contracts.CodeImageInvalid, "image upload identity is invalid")
	}
	authorization, err := s.store.PresignPut(ctx, record.StorageKey, size, sha256, s.uploadTTL)
	if err != nil {
		return nil, err
	}
	if err := s.repository.Create(ctx, &record); err != nil {
		return nil, repositoryError(err)
	}
	return &Upload{Validation: record, Authorization: authorization}, nil
}

func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

func (s *Service) FaceDetectionStatus() FaceDetectionStatus {
	if provider, ok := s.faces.(interface{ FaceDetectionStatus() FaceDetectionStatus }); ok {
		return provider.FaceDetectionStatus()
	}
	return FaceDetectionStatus{Ready: true, Engine: "test"}
}

func (s *Service) Complete(ctx context.Context, imageID, principal string, ref contracts.ConfigRef) (*contracts.ImageValidation, error) {
	record, err := s.repository.Get(ctx, imageID)
	if err != nil {
		return nil, repositoryError(err)
	}
	if record.Principal != principal || record.ConfigRef != ref {
		return nil, imageError(contracts.CodeImageValidationConflict, "image belongs to another principal or configuration")
	}
	now := s.now().UTC()
	if !now.Before(record.ExpiresAt) {
		return nil, imageError(contracts.CodeImageUploadExpired, "image upload has expired")
	}
	switch record.Status {
	case contracts.ImageValidated:
		return record, nil
	case contracts.ImageConsumed:
		return nil, imageError(contracts.CodeImageValidationConflict, "image is already consumed")
	case contracts.ImageRejected:
		return nil, imageError(contracts.ErrorCode(record.RejectionCode), "image validation was rejected")
	}
	data, metadata, err := s.store.ReadObject(ctx, record.StorageKey, s.limits.MaxBytes)
	if err != nil {
		return nil, imageError(contracts.CodeImageInvalid, "uploaded image object is unavailable or too large")
	}
	if metadata.Size != record.Size || metadata.SHA256 != record.SHA256 {
		return nil, s.reject(ctx, record, now, imageError(contracts.CodeImageChecksumMismatch, "uploaded image checksum does not match"))
	}
	if err := ValidateImageBytes(data, s.limits); err != nil {
		return nil, s.reject(ctx, record, now, err)
	}
	if err := s.faces.ValidateFace(ctx, data); err != nil {
		var normalized *contracts.Error
		if errors.As(err, &normalized) && normalized.Retryable {
			return nil, err
		}
		return nil, s.reject(ctx, record, now, err)
	}
	next := *record
	next.Status = contracts.ImageValidated
	next.UpdatedAt = now
	next.Version = record.Version + 1
	if err := s.repository.Save(ctx, record.Version, &next); err != nil {
		if errors.Is(err, ErrImageConflict) {
			current, getErr := s.repository.Get(ctx, imageID)
			if getErr == nil && current.Status == contracts.ImageValidated && current.Principal == principal {
				return current, nil
			}
		}
		return nil, repositoryError(err)
	}
	return &next, nil
}

func (s *Service) reject(ctx context.Context, record *contracts.ImageValidation, now time.Time, validationErr error) error {
	var normalized *contracts.Error
	if !errors.As(validationErr, &normalized) {
		return validationErr
	}
	next := *record
	next.Status = contracts.ImageRejected
	next.RejectionCode = string(normalized.Code)
	next.UpdatedAt = now
	next.Version = record.Version + 1
	if err := s.repository.Save(ctx, record.Version, &next); err != nil {
		return repositoryError(err)
	}
	return normalized
}

func (s *Service) ValidatedForJob(
	ctx context.Context,
	imageID, principal string,
	ref contracts.ConfigRef,
	sha256 string,
) (*contracts.ImageValidation, error) {
	record, err := s.repository.Get(ctx, imageID)
	if err != nil {
		return nil, repositoryError(err)
	}
	if record.Status != contracts.ImageValidated || record.Principal != principal || record.ConfigRef != ref || record.SHA256 != sha256 {
		return nil, imageError(contracts.CodeImageValidationConflict, "validated image does not match the job")
	}
	if !s.now().UTC().Before(record.ExpiresAt) {
		return nil, imageError(contracts.CodeImageUploadExpired, "image upload has expired")
	}
	return record, nil
}

func repositoryError(err error) error {
	switch {
	case errors.Is(err, ErrImageNotFound):
		return imageError(contracts.CodeNotFound, "image validation was not found")
	case errors.Is(err, ErrImageExpired):
		return imageError(contracts.CodeImageUploadExpired, "image upload has expired")
	case errors.Is(err, ErrImageConflict):
		return imageError(contracts.CodeImageValidationConflict, "image validation state conflicts with the request")
	default:
		return err
	}
}
