package jobs

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
)

func validateCreate(job *contracts.Job, record *contracts.IdempotencyRecord) error {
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
		job.QuotaReservation.State != contracts.QuotaReserved || job.ProviderRef != "" || job.SubmitAttempts != 0 || job.PollAttempts != 0 ||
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
	if err := contracts.ValidateMaterials(job.Materials, job.PolicySnapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTransition, err)
	}
	if !json.Valid(job.Input) {
		return invalid("job input is not valid JSON")
	}
	tokenHash, err := hex.DecodeString(job.AccessTokenHash)
	if err != nil || len(tokenHash) != 32 {
		return invalid("access token hash is not SHA-256")
	}
	return nil
}

// Repository abstracts the atomic job/idempotency/quota transaction. Save uses
// optimistic job versioning and persists any reservation settlement atomically.
type Repository interface {
	Create(context.Context, *contracts.Job, *contracts.IdempotencyRecord) (job *contracts.Job, created bool, err error)
	Get(context.Context, string) (*contracts.Job, error)
	Save(context.Context, int64, *contracts.Job) error
	Due(context.Context, time.Time, int) ([]*contracts.Job, error)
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
	return &clone
}
