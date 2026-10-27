package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

type quotaAccount struct {
	ReservedUnits int64
	ActiveJobs    int
}

// MemoryRepository is a fully transactional (single mutex), deep-copying store
// for unit tests and offline development. It is not a stub: idempotency, quota,
// CAS, scheduling and retention semantics match the DynamoDB repository.
type MemoryRepository struct {
	mu           sync.Mutex
	jobs         map[string]*contracts.Job
	idempotency  map[string]contracts.IdempotencyRecord
	reservations map[string]contracts.QuotaReservation
	accounts     map[string]*quotaAccount
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		jobs: make(map[string]*contracts.Job), idempotency: make(map[string]contracts.IdempotencyRecord),
		reservations: make(map[string]contracts.QuotaReservation), accounts: make(map[string]*quotaAccount),
	}
}

func idempotencyMapKey(principal, key string) string {
	digest := sha256.Sum256([]byte(principal + "\x00" + key))
	return hex.EncodeToString(digest[:])
}

func (r *MemoryRepository) Create(_ context.Context, job *contracts.Job, record *contracts.IdempotencyRecord) (*contracts.Job, bool, error) {
	if err := validateCreate(job, record); err != nil {
		return nil, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := idempotencyMapKey(record.Principal, record.IdempotencyKey)
	if existing, ok := r.idempotency[key]; ok {
		if existing.RequestHash != record.RequestHash || existing.JobID != record.JobID {
			return nil, false, ErrIdempotencyConflict
		}
		existingJob := r.jobs[existing.JobID]
		if existingJob == nil {
			// A persistent idempotency tombstone must never become a fresh submit
			// merely because the settled job expired from storage.
			return nil, false, ErrNotFound
		}
		if existingJob.AccessTokenHash != job.AccessTokenHash || existingJob.RequestHash != job.RequestHash ||
			existingJob.IdempotencyKey != job.IdempotencyKey || existingJob.Principal != job.Principal {
			return nil, false, ErrIdempotencyConflict
		}
		return CloneJob(existingJob), false, nil
	}
	if r.jobs[job.ID] != nil {
		return nil, false, ErrVersionConflict
	}
	account := r.accounts[job.Principal]
	if account == nil {
		account = &quotaAccount{}
		r.accounts[job.Principal] = account
	}
	if job.QuotaReservation.Units <= 0 || job.QuotaReservation.Units > job.QuotaReservation.Limit-account.ReservedUnits ||
		account.ActiveJobs >= job.PolicySnapshot.MaxJobsPerPrincipal {
		return nil, false, ErrQuotaExceeded
	}
	account.ReservedUnits += job.QuotaReservation.Units
	account.ActiveJobs++
	r.jobs[job.ID] = CloneJob(job)
	r.idempotency[key] = *record
	r.reservations[job.ID] = job.QuotaReservation
	return CloneJob(job), true, nil
}

func (r *MemoryRepository) Get(_ context.Context, jobID string) (*contracts.Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.jobs[jobID]
	if job == nil {
		return nil, ErrNotFound
	}
	return CloneJob(job), nil
}

func (r *MemoryRepository) Save(_ context.Context, expectedVersion int64, job *contracts.Job) error {
	if job == nil {
		return ErrInvalidTransition
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.jobs[job.ID]
	if old == nil {
		return ErrNotFound
	}
	if old.Version != expectedVersion || job.Version != expectedVersion+1 {
		return ErrVersionConflict
	}
	if !validateImmutable(old, job) {
		return ErrInvalidTransition
	}
	if err := ValidateTransition(old, job); err != nil {
		return err
	}
	reservation := r.reservations[job.ID]
	if old.QuotaReservation.State == contracts.QuotaReserved && job.QuotaReservation.State != contracts.QuotaReserved {
		account := r.accounts[job.Principal]
		if account == nil || account.ReservedUnits < job.QuotaReservation.Units || account.ActiveJobs < 1 {
			return ErrVersionConflict
		}
		account.ReservedUnits -= job.QuotaReservation.Units
		account.ActiveJobs--
	}
	reservation = job.QuotaReservation
	r.reservations[job.ID] = reservation
	r.jobs[job.ID] = CloneJob(job)
	return nil
}

func (r *MemoryRepository) Due(_ context.Context, now time.Time, limit int) ([]*contracts.Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 {
		return []*contracts.Job{}, nil
	}
	if limit > 1000 {
		limit = 1000
	}
	due := make([]*contracts.Job, 0)
	for _, job := range r.jobs {
		if job.Status.Active() && !job.NextPollAt.IsZero() && !job.NextPollAt.After(now) {
			due = append(due, CloneJob(job))
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].NextPollAt.Equal(due[j].NextPollAt) {
			return due[i].ID < due[j].ID
		}
		return due[i].NextPollAt.Before(due[j].NextPollAt)
	})
	if len(due) > limit {
		due = due[:limit]
	}
	return due, nil
}

func (r *MemoryRepository) ReservedUnits(principal string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if account := r.accounts[principal]; account != nil {
		return account.ReservedUnits
	}
	return 0
}

func (r *MemoryRepository) ActiveJobs(principal string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if account := r.accounts[principal]; account != nil {
		return account.ActiveJobs
	}
	return 0
}

var _ Repository = (*MemoryRepository)(nil)
