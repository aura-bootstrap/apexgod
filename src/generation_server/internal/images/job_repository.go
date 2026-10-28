package images

import (
	"context"
	"errors"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/jobs"
)

type JobRepository struct {
	store jobs.ImageStore
}

func NewJobRepository(store jobs.ImageStore) *JobRepository {
	return &JobRepository{store: store}
}

func (r *JobRepository) Create(ctx context.Context, record *contracts.ImageValidation) error {
	return jobRepositoryError(r.store.CreateImage(ctx, record))
}

func (r *JobRepository) Get(ctx context.Context, imageID string) (*contracts.ImageValidation, error) {
	record, err := r.store.GetImage(ctx, imageID)
	return record, jobRepositoryError(err)
}

func (r *JobRepository) Save(ctx context.Context, expectedVersion int64, next *contracts.ImageValidation) error {
	return jobRepositoryError(r.store.SaveImage(ctx, expectedVersion, next))
}

func jobRepositoryError(err error) error {
	switch {
	case errors.Is(err, jobs.ErrImageNotFound):
		return ErrImageNotFound
	case errors.Is(err, jobs.ErrImageExpired):
		return ErrImageExpired
	case errors.Is(err, jobs.ErrImageConflict):
		return ErrImageConflict
	default:
		return err
	}
}

var _ Repository = (*JobRepository)(nil)
