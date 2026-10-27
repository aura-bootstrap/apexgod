package images

import (
	"context"
	"errors"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

var (
	ErrImageNotFound = errors.New("image validation not found")
	ErrImageConflict = errors.New("image validation conflict")
	ErrImageExpired  = errors.New("image validation expired")
)

type Repository interface {
	Create(context.Context, *contracts.ImageValidation) error
	Get(context.Context, string) (*contracts.ImageValidation, error)
	Save(context.Context, int64, *contracts.ImageValidation) error
	Consume(context.Context, string, string, contracts.ConfigRef, string, string, time.Time, time.Time) (*contracts.ImageValidation, error)
}

type MemoryRepository struct {
	mu      sync.Mutex
	records map[string]contracts.ImageValidation
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{records: make(map[string]contracts.ImageValidation)}
}

func cloneValidation(record *contracts.ImageValidation) *contracts.ImageValidation {
	if record == nil {
		return nil
	}
	clone := *record
	return &clone
}

func (r *MemoryRepository) Create(_ context.Context, record *contracts.ImageValidation) error {
	if record == nil || record.Status != contracts.ImageUploaded || record.Version != 1 || record.Validate() != nil {
		return ErrImageConflict
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.records[record.ImageID]; exists {
		return ErrImageConflict
	}
	r.records[record.ImageID] = *cloneValidation(record)
	return nil
}

func (r *MemoryRepository) Get(_ context.Context, imageID string) (*contracts.ImageValidation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, exists := r.records[imageID]
	if !exists {
		return nil, ErrImageNotFound
	}
	return cloneValidation(&record), nil
}

func (r *MemoryRepository) Save(_ context.Context, expectedVersion int64, next *contracts.ImageValidation) error {
	if next == nil {
		return ErrImageConflict
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	old, exists := r.records[next.ImageID]
	if !exists {
		return ErrImageNotFound
	}
	if old.Version != expectedVersion || contracts.ValidateImageTransition(&old, next) != nil {
		return ErrImageConflict
	}
	r.records[next.ImageID] = *cloneValidation(next)
	return nil
}

func (r *MemoryRepository) Consume(
	_ context.Context,
	imageID, principal string,
	ref contracts.ConfigRef,
	sha256, jobID string,
	now, retainUntil time.Time,
) (*contracts.ImageValidation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, exists := r.records[imageID]
	if !exists {
		return nil, ErrImageNotFound
	}
	if old.Status != contracts.ImageValidated || old.Principal != principal || old.ConfigRef != ref || old.SHA256 != sha256 ||
		!contracts.ValidIdentifier(jobID) || retainUntil.Before(now) {
		return nil, ErrImageConflict
	}
	if !now.Before(old.ExpiresAt) {
		return nil, ErrImageExpired
	}
	next := *cloneValidation(&old)
	next.Status = contracts.ImageConsumed
	next.JobID = jobID
	next.ExpiresAt = retainUntil.UTC()
	next.UpdatedAt = now.UTC()
	next.Version = old.Version + 1
	if contracts.ValidateImageTransition(&old, &next) != nil {
		return nil, ErrImageConflict
	}
	r.records[imageID] = next
	return cloneValidation(&next), nil
}
