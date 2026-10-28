package jobs

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

var (
	ErrNotFound            = errors.New("job not found")
	ErrVersionConflict     = errors.New("job version conflict")
	ErrIdempotencyConflict = errors.New("idempotency key already used for a different request")
	ErrQuotaExceeded       = errors.New("active quota limit exceeded")
	ErrLeaseLost           = errors.New("worker lease lost")
	ErrInvalidTransition   = errors.New("invalid job state transition")
	ErrImageNotFound       = errors.New("image validation not found")
	ErrImageConflict       = errors.New("image validation conflict")
	ErrImageExpired        = errors.New("image validation expired")
)

func validateCreate(job *contracts.Job, record *contracts.IdempotencyRecord, image *contracts.ImageValidation) error {
	invalid := func(reason string) error {
		return fmt.Errorf("%w: %s", ErrInvalidTransition, reason)
	}
	if job == nil || record == nil {
		return invalid("job and idempotency record are required")
	}
	if !contracts.ValidIdentifier(job.ID) || !contracts.ValidIdentifier(job.QuotaReservation.ID) ||
		job.Principal == "" || len(job.Principal) > 512 || job.IdempotencyKey == "" || len(job.IdempotencyKey) > 128 || job.RequestHash == "" {
		return invalid("invalid job, principal, idempotency or reservation identity")
	}
	if record.Principal != job.Principal || record.IdempotencyKey != job.IdempotencyKey ||
		record.RequestHash != job.RequestHash || record.JobID != job.ID || !record.CreatedAt.Equal(job.CreatedAt) {
		return invalid("idempotency record does not match job")
	}
	if job.Version != 1 || job.Status != contracts.JobQueued || job.SubmissionState != contracts.SubmissionNone ||
		job.QuotaReservation.State != contracts.QuotaReserved || job.Refinement != nil || job.RefinementAttempts != 0 ||
		job.ProviderRef != "" || job.SubmitAttempts != 0 || job.PollAttempts != 0 ||
		job.LeaseID != "" || !job.LeaseUntil.IsZero() || job.CancelRequestedAt != nil || job.LastError != nil || len(job.Artifacts) != 0 {
		return invalid("job is not in its initial queued state")
	}
	if job.CreatedAt.IsZero() || !job.UpdatedAt.Equal(job.CreatedAt) || job.NextPollAt.IsZero() || !job.RetainUntil.After(job.CreatedAt) {
		return invalid("invalid creation, schedule or retention timestamp")
	}
	reservation := job.QuotaReservation
	if reservation.Principal != job.Principal || reservation.JobID != job.ID || !reservation.CreatedAt.Equal(job.CreatedAt) ||
		!reservation.UpdatedAt.Equal(job.CreatedAt) || reservation.Units != job.PolicySnapshot.QuotaUnits ||
		reservation.Limit != job.PolicySnapshot.MaxActiveQuotaUnits || reservation.Units <= 0 || reservation.Units > reservation.Limit {
		return invalid("quota reservation does not match job policy")
	}
	if err := job.ConfigRef.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTransition, err)
	}
	if err := job.PolicySnapshot.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTransition, err)
	}
	if err := job.ExecutionSnapshot.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTransition, err)
	}
	var input contracts.PortraitVideoInput
	decoder := json.NewDecoder(bytes.NewReader(job.Input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return invalid("job input is not a portrait video request")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return invalid("job input has trailing JSON")
	}
	if err := input.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTransition, err)
	}
	if input.TemplateID != job.ExecutionSnapshot.Template.ID || input.TemplateVersion != job.ExecutionSnapshot.Template.Version {
		return invalid("job input template does not match its execution snapshot")
	}
	if int64(input.DurationSeconds)*1000 > job.PolicySnapshot.MaxOutputDurationMS {
		return invalid("job output duration exceeds server policy")
	}
	if image == nil || image.Validate() != nil || image.Status != contracts.ImageValidated ||
		image.ImageID != input.Image.ImageID || image.SHA256 != input.Image.SHA256 ||
		image.Principal != job.Principal || image.ConfigRef != job.ConfigRef {
		return ErrImageConflict
	}
	if !image.ExpiresAt.After(job.CreatedAt) {
		return ErrImageExpired
	}
	tokenHash, err := hex.DecodeString(job.AccessTokenHash)
	if err != nil || len(tokenHash) != 32 {
		return invalid("access token hash is not SHA-256")
	}
	return nil
}

type ImageStore interface {
	CreateImage(context.Context, *contracts.ImageValidation) error
	GetImage(context.Context, string) (*contracts.ImageValidation, error)
	SaveImage(context.Context, int64, *contracts.ImageValidation) error
}

// Repository abstracts the atomic job/idempotency/image/quota transaction. Save
// uses optimistic job versioning and persists reservation settlement atomically.
type Repository interface {
	ImageStore
	Create(context.Context, *contracts.Job, *contracts.IdempotencyRecord, *contracts.ImageValidation) (job *contracts.Job, created bool, err error)
	Get(context.Context, string) (*contracts.Job, error)
	Save(context.Context, int64, *contracts.Job) error
	Due(context.Context, time.Time, int) ([]*contracts.Job, error)
}

func consumeImage(image *contracts.ImageValidation, job *contracts.Job) (*contracts.ImageValidation, error) {
	next := *image
	next.Status = contracts.ImageConsumed
	next.JobID = job.ID
	next.UpdatedAt = job.UpdatedAt
	next.Version = image.Version + 1
	if job.RetainUntil.After(next.ExpiresAt) {
		next.ExpiresAt = job.RetainUntil
	}
	if err := contracts.ValidateImageTransition(image, &next); err != nil {
		return nil, ErrImageConflict
	}
	return &next, nil
}

func cloneSlice[T any](values []T) []T {
	if values == nil {
		return nil
	}
	clone := make([]T, len(values))
	copy(clone, values)
	return clone
}

func CloneJob(job *contracts.Job) *contracts.Job {
	if job == nil {
		return nil
	}
	clone := *job
	// Preserve the distinction between nil and an allocated empty slice. DynamoDB
	// JSON round-trips retain that distinction, and immutable-field checks must not
	// mistake a deep copy for a client-visible materials/artifacts mutation.
	clone.Input = cloneSlice(job.Input)
	clone.Materials = cloneSlice(job.Materials)
	clone.Artifacts = cloneSlice(job.Artifacts)
	clone.PolicySnapshot.AllowedArtifactKinds = cloneSlice(job.PolicySnapshot.AllowedArtifactKinds)
	if job.LastError != nil {
		lastError := *job.LastError
		clone.LastError = &lastError
	}
	if job.CancelRequestedAt != nil {
		requestedAt := *job.CancelRequestedAt
		clone.CancelRequestedAt = &requestedAt
	}
	if job.Refinement != nil {
		refinement := *job.Refinement
		clone.Refinement = &refinement
	}
	return &clone
}
