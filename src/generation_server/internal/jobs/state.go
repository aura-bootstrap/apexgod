package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

var allowedTransitions = map[contracts.JobStatus]map[contracts.JobStatus]bool{
	contracts.JobQueued: {
		contracts.JobQueued: true, contracts.JobRefining: true, contracts.JobCancelRequested: true,
	},
	contracts.JobRefining: {
		contracts.JobRefining: true, contracts.JobSubmitting: true, contracts.JobFailed: true,
		contracts.JobCancelRequested: true,
	},
	contracts.JobSubmitting: {
		contracts.JobSubmitting: true, contracts.JobRunning: true,
		contracts.JobSucceeded: true, contracts.JobFailed: true, contracts.JobNeedsReview: true,
		contracts.JobCancelRequested: true,
	},
	contracts.JobRunning: {
		contracts.JobRunning: true, contracts.JobSucceeded: true,
		contracts.JobFailed: true, contracts.JobCancelRequested: true,
	},
	contracts.JobCancelRequested: {
		contracts.JobCancelRequested: true, contracts.JobCancelled: true,
		contracts.JobSucceeded: true, contracts.JobFailed: true, contracts.JobNeedsReview: true,
	},
	contracts.JobNeedsReview: {},
	contracts.JobSucceeded:   {},
	contracts.JobFailed:      {},
	contracts.JobCancelled:   {},
}

func ValidateTransition(old, next *contracts.Job) error {
	if old == nil || next == nil || !old.Status.Valid() || !next.Status.Valid() {
		return ErrInvalidTransition
	}
	if !allowedTransitions[old.Status][next.Status] {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, old.Status, next.Status)
	}
	if old.Status == next.Status && (old.Status.Terminal() || old.Status == contracts.JobNeedsReview) {
		return fmt.Errorf("%w: terminal/review job is immutable", ErrInvalidTransition)
	}
	if old.ProviderRef != "" && next.ProviderRef != old.ProviderRef {
		return fmt.Errorf("%w: provider_ref is immutable once accepted", ErrInvalidTransition)
	}
	if old.Refinement != nil && !reflect.DeepEqual(old.Refinement, next.Refinement) {
		return fmt.Errorf("%w: persisted refinement is immutable", ErrInvalidTransition)
	}
	if next.Refinement != nil {
		if err := next.Refinement.ValidateForTemplate(next.ExecutionSnapshot.Template); err != nil {
			return fmt.Errorf("%w: invalid refinement: %v", ErrInvalidTransition, err)
		}
		if old.Refinement == nil && (old.Status != contracts.JobRefining || next.Status != contracts.JobRefining) {
			return fmt.Errorf("%w: refinement must first persist while refining", ErrInvalidTransition)
		}
	}
	if old.Status == contracts.JobRefining && next.Status == contracts.JobSubmitting && next.Refinement == nil {
		return fmt.Errorf("%w: submitting requires a persisted refinement", ErrInvalidTransition)
	}
	if next.RefinementAttempts < old.RefinementAttempts || next.RefinementAttempts > old.RefinementAttempts+1 ||
		next.RefinementAttempts > old.RefinementAttempts &&
			(next.Status != contracts.JobRefining || old.Status != contracts.JobQueued && old.Status != contracts.JobRefining) {
		return fmt.Errorf("%w: invalid refinement attempt transition", ErrInvalidTransition)
	}
	if old.Refinement != nil && next.RefinementAttempts != old.RefinementAttempts {
		return fmt.Errorf("%w: refinement attempts are settled", ErrInvalidTransition)
	}
	switch next.Status {
	case contracts.JobSucceeded:
		if next.QuotaReservation.State != contracts.QuotaConsumed {
			return fmt.Errorf("%w: success must consume quota", ErrInvalidTransition)
		}
		for _, artifact := range next.Artifacts {
			if !next.PolicySnapshot.AllowsArtifact(artifact.Kind) {
				return fmt.Errorf("%w: successful artifact kind is outside policy", ErrInvalidTransition)
			}
		}
	case contracts.JobFailed, contracts.JobCancelled:
		if next.QuotaReservation.State != contracts.QuotaReleased {
			return fmt.Errorf("%w: failure/cancel must release quota", ErrInvalidTransition)
		}
	default:
		if next.QuotaReservation.State != contracts.QuotaReserved {
			return fmt.Errorf("%w: active/review job must retain quota", ErrInvalidTransition)
		}
	}
	if old.QuotaReservation.State != contracts.QuotaReserved && next.QuotaReservation.State != old.QuotaReservation.State {
		return fmt.Errorf("%w: settled quota cannot change", ErrInvalidTransition)
	}
	return nil
}

func validateImmutable(old, next *contracts.Job) bool {
	return old.ID == next.ID && old.Principal == next.Principal &&
		old.IdempotencyKey == next.IdempotencyKey && old.RequestHash == next.RequestHash &&
		bytes.Equal(old.Input, next.Input) && reflect.DeepEqual(old.Materials, next.Materials) &&
		old.ConfigRef == next.ConfigRef && reflect.DeepEqual(old.PolicySnapshot, next.PolicySnapshot) &&
		old.ExecutionSnapshot == next.ExecutionSnapshot &&
		old.AccessTokenHash == next.AccessTokenHash && old.CreatedAt.Equal(next.CreatedAt) &&
		old.RetainUntil.Equal(next.RetainUntil) &&
		old.QuotaReservation.ID == next.QuotaReservation.ID &&
		old.QuotaReservation.Principal == next.QuotaReservation.Principal &&
		old.QuotaReservation.JobID == next.QuotaReservation.JobID &&
		old.QuotaReservation.Units == next.QuotaReservation.Units &&
		old.QuotaReservation.Limit == next.QuotaReservation.Limit &&
		old.QuotaReservation.CreatedAt.Equal(next.QuotaReservation.CreatedAt)
}

// Mutate retries only optimistic CAS conflicts; provider/network calls must never
// occur inside fn. This keeps API cancellation and worker completion merge-safe.
func Mutate(ctx context.Context, repository Repository, jobID string, now time.Time, fn func(*contracts.Job) error) (*contracts.Job, error) {
	for attempt := 0; attempt < 8; attempt++ {
		old, err := repository.Get(ctx, jobID)
		if err != nil {
			return nil, err
		}
		next := CloneJob(old)
		if err := fn(next); err != nil {
			return nil, err
		}
		if reflect.DeepEqual(old, next) {
			return old, nil
		}
		if !validateImmutable(old, next) {
			return nil, fmt.Errorf("%w: immutable job field changed", ErrInvalidTransition)
		}
		if err := ValidateTransition(old, next); err != nil {
			return nil, err
		}
		next.Version = old.Version + 1
		next.UpdatedAt = now.UTC()
		if next.QuotaReservation.State != old.QuotaReservation.State {
			next.QuotaReservation.UpdatedAt = now.UTC()
		}
		if next.Status.Terminal() || next.Status == contracts.JobNeedsReview {
			next.NextPollAt = time.Time{}
			next.LeaseID = ""
			next.LeaseUntil = time.Time{}
		}
		if err := repository.Save(ctx, old.Version, next); err != nil {
			if errors.Is(err, ErrVersionConflict) {
				continue
			}
			return nil, err
		}
		return next, nil
	}
	return nil, ErrVersionConflict
}

func RequestCancel(ctx context.Context, repository Repository, jobID string, now time.Time) (*contracts.Job, error) {
	return Mutate(ctx, repository, jobID, now, func(job *contracts.Job) error {
		if job.Status.Terminal() || job.Status == contracts.JobCancelRequested {
			return nil
		}
		if job.Status == contracts.JobNeedsReview {
			return fmt.Errorf("%w: needs_review requires manual reconciliation", ErrInvalidTransition)
		}
		job.Status = contracts.JobCancelRequested
		requestedAt := now.UTC()
		job.CancelRequestedAt = &requestedAt
		job.NextPollAt = requestedAt
		return nil
	})
}
