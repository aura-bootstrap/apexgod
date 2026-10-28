package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/provider"
)

type RefinerFactory func(contracts.ExecutionSnapshot) (contracts.TextRefiner, error)

type Worker struct {
	repository     jobs.Repository
	registry       *provider.Registry
	refinerFactory RefinerFactory
	artifacts      artifacts.Store
	now            func() time.Time
	random         io.Reader
	OnNeedsReview  func(string)
}

func New(repository jobs.Repository, registry *provider.Registry, store artifacts.Store, refinerFactory RefinerFactory) (*Worker, error) {
	if repository == nil || registry == nil || store == nil || refinerFactory == nil {
		return nil, errors.New("worker repository, provider registry, artifact store and refiner factory are required")
	}
	return &Worker{
		repository: repository, registry: registry, artifacts: store, refinerFactory: refinerFactory,
		now: time.Now, random: rand.Reader,
	}, nil
}

func (w *Worker) SetClockAndRandom(now func() time.Time, random io.Reader) {
	if now != nil {
		w.now = now
	}
	if random != nil {
		w.random = random
	}
}

func (w *Worker) Process(ctx context.Context, jobID string) error {
	job, err := w.repository.Get(ctx, jobID)
	if errors.Is(err, jobs.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	now := w.now().UTC()
	if !job.Status.Active() || job.NextPollAt.IsZero() || job.NextPollAt.After(now) {
		return nil
	}
	if job.LeaseID != "" && job.LeaseUntil.After(now) {
		return nil
	}
	switch job.Status {
	case contracts.JobQueued, contracts.JobRefining:
		return w.refine(ctx, job)
	case contracts.JobSubmitting:
		if job.SubmissionState == contracts.SubmissionNotAccepted {
			return w.submit(ctx, job)
		}
		// An expired in-flight lease cannot prove whether MiniMax accepted the request.
		return w.finish(ctx, job.ID, job.LeaseID, contracts.JobNeedsReview, contracts.SubmissionUnknown, "", nil,
			&contracts.JobError{Code: string(contracts.CodeSubmitUnknown), Message: "submit outcome unknown after lease expiry"})
	case contracts.JobRunning, contracts.JobCancelRequested:
		return w.pollOrCancel(ctx, job)
	default:
		return nil
	}
}

func (w *Worker) leaseID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := io.ReadFull(w.random, buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func Backoff(policy contracts.PolicySnapshot, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := policy.PollInitialMS
	for index := 1; index < attempt && delay < policy.PollMaxMS; index++ {
		if delay > policy.PollMaxMS/2 {
			delay = policy.PollMaxMS
			break
		}
		delay *= 2
	}
	if delay > policy.PollMaxMS {
		delay = policy.PollMaxMS
	}
	return time.Duration(delay) * time.Millisecond
}

func clearLease(job *contracts.Job) {
	job.LeaseID = ""
	job.LeaseUntil = time.Time{}
}

func (w *Worker) updateOwned(ctx context.Context, jobID, leaseID string, fn func(*contracts.Job) error) (*contracts.Job, error) {
	return jobs.Mutate(ctx, w.repository, jobID, w.now().UTC(), func(job *contracts.Job) error {
		if job.LeaseID != leaseID {
			return jobs.ErrLeaseLost
		}
		return fn(job)
	})
}

func (w *Worker) finish(ctx context.Context, jobID, leaseID string, status contracts.JobStatus, submission contracts.SubmissionState,
	providerRef string, artifactList []contracts.Artifact, jobError *contracts.JobError) error {
	updated, err := w.updateOwned(ctx, jobID, leaseID, func(job *contracts.Job) error {
		if status == contracts.JobSucceeded && len(artifactList) == 0 {
			return errors.New("successful job requires at least one verified artifact")
		}
		if providerRef != "" {
			if job.ProviderRef != "" && job.ProviderRef != providerRef {
				return jobs.ErrInvalidTransition
			}
			job.ProviderRef = providerRef
		}
		if submission != "" {
			job.SubmissionState = submission
		}
		job.Status = status
		job.Artifacts = artifactList
		job.LastError = jobError
		clearLease(job)
		switch status {
		case contracts.JobSucceeded:
			job.QuotaReservation.State = contracts.QuotaConsumed
		case contracts.JobFailed, contracts.JobCancelled:
			job.QuotaReservation.State = contracts.QuotaReleased
		case contracts.JobNeedsReview:
			job.QuotaReservation.State = contracts.QuotaReserved
		}
		return nil
	})
	if err == nil && status == contracts.JobNeedsReview && w.OnNeedsReview != nil {
		w.OnNeedsReview(updated.ID)
	}
	return err
}

func (w *Worker) deferJob(ctx context.Context, jobID, leaseID string, status contracts.JobStatus, submission contracts.SubmissionState,
	providerRef string, next time.Time, jobError *contracts.JobError) error {
	_, err := w.updateOwned(ctx, jobID, leaseID, func(job *contracts.Job) error {
		if providerRef != "" {
			if job.ProviderRef != "" && job.ProviderRef != providerRef {
				return jobs.ErrInvalidTransition
			}
			job.ProviderRef = providerRef
		}
		if submission != "" {
			job.SubmissionState = submission
		}
		// Cancellation may commit while the provider call is in flight. Never
		// overwrite it with a stale running/queued decision.
		if job.Status == contracts.JobCancelRequested {
			if submission == contracts.SubmissionNotAccepted {
				job.Status = contracts.JobCancelled
				job.QuotaReservation.State = contracts.QuotaReleased
				job.NextPollAt = time.Time{}
			} else {
				job.Status = contracts.JobCancelRequested
				job.NextPollAt = w.now().UTC()
			}
		} else {
			job.Status = status
			job.NextPollAt = next.UTC()
		}
		job.LastError = jobError
		clearLease(job)
		return nil
	})
	return err
}

func normalizedJobError(err error, fallback contracts.ErrorCode) *contracts.JobError {
	normalized := contracts.NormalizeError(err)
	code := normalized.Code
	if code == "" || code == contracts.CodeInternal {
		code = fallback
	}
	message := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r < 0x20 {
			return -1
		}
		return r
	}, normalized.Message)
	if len(message) > 256 {
		message = message[:256]
	}
	if message == "" {
		message = "normalized provider operation failed"
	}
	return &contracts.JobError{Code: string(code), Message: message}
}

func (w *Worker) refine(ctx context.Context, snapshot *contracts.Job) error {
	if snapshot.Refinement == nil && snapshot.RefinementAttempts >= snapshot.PolicySnapshot.MaxRefinementAttempts {
		return w.finish(ctx, snapshot.ID, snapshot.LeaseID, contracts.JobFailed, "", "", nil,
			&contracts.JobError{Code: "REFINE_RETRY_EXHAUSTED", Message: "bounded text refinement attempts exhausted"})
	}
	lease, err := w.leaseID()
	if err != nil {
		return err
	}
	now := w.now().UTC()
	acquired, err := jobs.Mutate(ctx, w.repository, snapshot.ID, now, func(job *contracts.Job) error {
		if (job.Status != contracts.JobQueued && job.Status != contracts.JobRefining) ||
			job.NextPollAt.After(now) || (job.LeaseID != "" && job.LeaseUntil.After(now)) {
			return jobs.ErrLeaseLost
		}
		job.Status = contracts.JobRefining
		job.LeaseID = lease
		job.LeaseUntil = now.Add(time.Duration(job.PolicySnapshot.RefineLeaseMS) * time.Millisecond)
		job.NextPollAt = job.LeaseUntil
		if job.Refinement == nil {
			job.RefinementAttempts++
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, jobs.ErrLeaseLost) {
			return nil
		}
		return err
	}
	refinement := acquired.Refinement
	if refinement == nil {
		implementation, factoryErr := w.refinerFactory(acquired.ExecutionSnapshot)
		if factoryErr != nil {
			return w.handleRefineError(ctx, acquired, lease, &contracts.Error{
				Code: contracts.CodeProviderUnavailable, Message: "text refiner unavailable before refinement", Retryable: true,
			})
		}
		template := acquired.ExecutionSnapshot.Template
		result, refineErr := implementation.Refine(ctx, contracts.RefineRequest{
			JobID: acquired.ID, Model: contracts.DeepSeekModel,
			VisualRequirement: template.VisualRequirement, DialogueText: template.DialogueText,
		})
		if refineErr != nil {
			return w.handleRefineError(ctx, acquired, lease, refineErr)
		}
		candidate, candidateErr := contracts.NewRefinementResult(template, result, w.now().UTC())
		if candidateErr != nil {
			return w.handleRefineError(ctx, acquired, lease, &contracts.Error{
				Code: contracts.CodeProviderFailure, Message: "text refinement result is invalid",
			})
		}
		refinement = &candidate
	}
	if err := refinement.ValidateForTemplate(acquired.ExecutionSnapshot.Template); err != nil {
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, "", "", nil,
			&contracts.JobError{Code: "REFINEMENT_INVALID", Message: "persisted text refinement does not match the template snapshot"})
	}
	persisted, err := w.updateOwned(ctx, acquired.ID, lease, func(job *contracts.Job) error {
		if job.Status == contracts.JobCancelRequested {
			job.Status = contracts.JobCancelled
			job.QuotaReservation.State = contracts.QuotaReleased
			job.NextPollAt = time.Time{}
			job.LastError = nil
			clearLease(job)
			return nil
		}
		if job.Status != contracts.JobRefining {
			return jobs.ErrLeaseLost
		}
		if job.Refinement == nil {
			candidate := *refinement
			job.Refinement = &candidate
		}
		job.NextPollAt = w.now().UTC()
		job.LastError = nil
		clearLease(job)
		return nil
	})
	if err != nil || persisted.Status == contracts.JobCancelled {
		return err
	}
	return w.submit(ctx, persisted)
}

func (w *Worker) handleRefineError(ctx context.Context, acquired *contracts.Job, lease string, err error) error {
	normalized := contracts.NormalizeError(err)
	jobError := normalizedJobError(normalized, contracts.CodeProviderFailure)
	current, getErr := w.repository.Get(ctx, acquired.ID)
	if getErr != nil {
		return getErr
	}
	if current.Status == contracts.JobCancelRequested {
		return w.finish(ctx, acquired.ID, lease, contracts.JobCancelled, "", "", nil, jobError)
	}
	if normalized.Retryable && acquired.RefinementAttempts < acquired.PolicySnapshot.MaxRefinementAttempts {
		next := w.now().UTC().Add(Backoff(acquired.PolicySnapshot, acquired.RefinementAttempts))
		return w.deferJob(ctx, acquired.ID, lease, contracts.JobRefining, "", "", next, jobError)
	}
	return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, "", "", nil, jobError)
}

func videoGenerationInput(job *contracts.Job) ([]byte, error) {
	if job.Refinement == nil {
		return nil, errors.New("video submission requires a persisted refinement")
	}
	if err := job.Refinement.ValidateForTemplate(job.ExecutionSnapshot.Template); err != nil {
		return nil, errors.New("video submission refinement is invalid")
	}
	var input contracts.PortraitVideoInput
	decoder := json.NewDecoder(bytes.NewReader(job.Input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, errors.New("job input is not a portrait video request")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("job input has trailing JSON")
	}
	if err := input.Validate(); err != nil || input.TemplateID != job.ExecutionSnapshot.Template.ID ||
		input.TemplateVersion != job.ExecutionSnapshot.Template.Version {
		return nil, errors.New("job input does not match its execution snapshot")
	}
	return json.Marshal(contracts.VideoGenerationInput{
		Image: input.Image, FinalPrompt: job.Refinement.FinalPrompt,
		Resolution: input.Resolution, DurationSeconds: input.DurationSeconds, Ratio: input.Ratio,
	})
}

func (w *Worker) submit(ctx context.Context, snapshot *contracts.Job) error {
	input, err := videoGenerationInput(snapshot)
	if err != nil {
		return w.finish(ctx, snapshot.ID, snapshot.LeaseID, contracts.JobFailed, "", "", nil,
			&contracts.JobError{Code: "REFINEMENT_REQUIRED", Message: "video submission requires a valid persisted refinement"})
	}
	if snapshot.ProviderRef != "" ||
		snapshot.SubmissionState != contracts.SubmissionNone && snapshot.SubmissionState != contracts.SubmissionNotAccepted {
		// Never turn an accepted/unknown upstream submission into another Submit.
		return fmt.Errorf("job %s has unsafe submission state %s", snapshot.ID, snapshot.SubmissionState)
	}
	lease, err := w.leaseID()
	if err != nil {
		return err
	}
	now := w.now().UTC()
	acquired, err := jobs.Mutate(ctx, w.repository, snapshot.ID, now, func(job *contracts.Job) error {
		fromRefining := job.Status == contracts.JobRefining && job.Refinement != nil && job.SubmissionState == contracts.SubmissionNone
		fromSafeRetry := job.Status == contracts.JobSubmitting && job.Refinement != nil && job.SubmissionState == contracts.SubmissionNotAccepted
		if (!fromRefining && !fromSafeRetry) || job.NextPollAt.After(now) || (job.LeaseID != "" && job.LeaseUntil.After(now)) {
			return jobs.ErrLeaseLost
		}
		job.Status = contracts.JobSubmitting
		job.LeaseID = lease
		job.LeaseUntil = now.Add(time.Duration(job.PolicySnapshot.SubmitLeaseMS) * time.Millisecond)
		job.NextPollAt = job.LeaseUntil
		if job.SubmitAttempts < job.PolicySnapshot.MaxSubmitAttempts {
			job.SubmitAttempts++
			job.SubmissionState = contracts.SubmissionInFlight
		} else {
			job.SubmissionState = contracts.SubmissionNotAccepted
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, jobs.ErrLeaseLost) {
			return nil
		}
		return err
	}
	if acquired.SubmitAttempts > acquired.PolicySnapshot.MaxSubmitAttempts ||
		(acquired.SubmissionState == contracts.SubmissionNotAccepted && acquired.SubmitAttempts >= acquired.PolicySnapshot.MaxSubmitAttempts) {
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionNotAccepted, "", nil,
			&contracts.JobError{Code: "SUBMIT_RETRY_EXHAUSTED", Message: "bounded submit attempts exhausted before upstream acceptance"})
	}
	implementation, err := w.registry.ResolveExecution(acquired.PolicySnapshot.Provider, acquired.ExecutionSnapshot)
	if err != nil {
		return w.handleSubmitError(ctx, acquired, lease, &contracts.Error{
			Code: contracts.CodeProviderUnavailable, Message: "provider adapter unavailable before submission", NotSubmitted: true,
		})
	}
	result, err := implementation.Submit(ctx, contracts.SubmitRequest{
		JobID: acquired.ID, IdempotencyKey: acquired.ID, Attempt: acquired.SubmitAttempts,
		Input: input, Materials: acquired.Materials, Policy: acquired.PolicySnapshot,
	})
	if err != nil {
		return w.handleSubmitError(ctx, acquired, lease, err)
	}
	switch result.Outcome {
	case contracts.SubmitPending:
		if result.ProviderRef == "" {
			return w.finish(ctx, acquired.ID, lease, contracts.JobNeedsReview, contracts.SubmissionUnknown, "", nil,
				&contracts.JobError{Code: string(contracts.CodeSubmitUnknown), Message: "pending submission returned no upstream reference"})
		}
		now = w.now().UTC()
		current, err := w.repository.Get(ctx, acquired.ID)
		if err != nil {
			return err
		}
		status := contracts.JobRunning
		next := now.Add(Backoff(acquired.PolicySnapshot, 1))
		if current.Status == contracts.JobCancelRequested {
			status = contracts.JobCancelRequested
			next = now
		}
		return w.deferJob(ctx, acquired.ID, lease, status, contracts.SubmissionAccepted, result.ProviderRef, next, nil)
	case contracts.SubmitSucceeded:
		return w.completeArtifacts(ctx, acquired, lease, result.ProviderRef, result.Artifacts, true)
	default:
		return w.finish(ctx, acquired.ID, lease, contracts.JobNeedsReview, contracts.SubmissionUnknown, result.ProviderRef, nil,
			&contracts.JobError{Code: string(contracts.CodeSubmitUnknown), Message: "provider returned an invalid submit outcome"})
	}
}

func (w *Worker) handleSubmitError(ctx context.Context, acquired *contracts.Job, lease string, err error) error {
	normalized := contracts.NormalizeError(err)
	jobError := normalizedJobError(normalized, contracts.CodeProviderFailure)
	if normalized.SubmissionUnknown || !normalized.NotSubmitted {
		jobError.Code = string(contracts.CodeSubmitUnknown)
		return w.finish(ctx, acquired.ID, lease, contracts.JobNeedsReview, contracts.SubmissionUnknown, "", nil, jobError)
	}
	current, getErr := w.repository.Get(ctx, acquired.ID)
	if getErr != nil {
		return getErr
	}
	if current.Status == contracts.JobCancelRequested {
		return w.finish(ctx, acquired.ID, lease, contracts.JobCancelled, contracts.SubmissionNotAccepted, "", nil, jobError)
	}
	if normalized.Retryable && acquired.SubmitAttempts < acquired.PolicySnapshot.MaxSubmitAttempts {
		next := w.now().UTC().Add(Backoff(acquired.PolicySnapshot, acquired.SubmitAttempts))
		return w.deferJob(ctx, acquired.ID, lease, contracts.JobSubmitting, contracts.SubmissionNotAccepted, "", next, jobError)
	}
	return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionNotAccepted, "", nil, jobError)
}

func (w *Worker) pollOrCancel(ctx context.Context, snapshot *contracts.Job) error {
	if snapshot.ProviderRef == "" {
		if snapshot.Status == contracts.JobCancelRequested {
			switch snapshot.SubmissionState {
			case contracts.SubmissionNone, contracts.SubmissionNotAccepted:
				return w.finish(ctx, snapshot.ID, snapshot.LeaseID, contracts.JobCancelled, snapshot.SubmissionState, "", nil, nil)
			case contracts.SubmissionInFlight, contracts.SubmissionUnknown:
				return w.finish(ctx, snapshot.ID, snapshot.LeaseID, contracts.JobNeedsReview, contracts.SubmissionUnknown, "", nil,
					&contracts.JobError{Code: string(contracts.CodeSubmitUnknown), Message: "cancellation cannot reconcile an unknown submission"})
			}
		}
		return errors.New("running job has no upstream reference")
	}
	if snapshot.PollAttempts >= snapshot.PolicySnapshot.MaxPolls {
		return w.finish(ctx, snapshot.ID, snapshot.LeaseID, contracts.JobFailed, contracts.SubmissionAccepted, snapshot.ProviderRef, nil,
			&contracts.JobError{Code: "POLL_LIMIT_EXCEEDED", Message: "bounded provider polling exhausted"})
	}
	lease, err := w.leaseID()
	if err != nil {
		return err
	}
	now := w.now().UTC()
	acquired, err := jobs.Mutate(ctx, w.repository, snapshot.ID, now, func(job *contracts.Job) error {
		if (job.Status != contracts.JobRunning && job.Status != contracts.JobCancelRequested) ||
			job.NextPollAt.After(now) || (job.LeaseID != "" && job.LeaseUntil.After(now)) {
			return jobs.ErrLeaseLost
		}
		job.LeaseID = lease
		job.LeaseUntil = now.Add(time.Duration(job.PolicySnapshot.PollLeaseMS) * time.Millisecond)
		job.NextPollAt = job.LeaseUntil
		job.PollAttempts++
		return nil
	})
	if err != nil {
		if errors.Is(err, jobs.ErrLeaseLost) {
			return nil
		}
		return err
	}
	implementation, err := w.registry.ResolveExecution(acquired.PolicySnapshot.Provider, acquired.ExecutionSnapshot)
	if err != nil {
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionAccepted, acquired.ProviderRef, nil,
			normalizedJobError(err, contracts.CodeProviderUnavailable))
	}
	var cancelNotice *contracts.JobError
	if acquired.Status == contracts.JobCancelRequested {
		cancelResult, cancelErr := implementation.Cancel(ctx, acquired.ProviderRef)
		if cancelErr == nil && cancelResult.Cancelled {
			return w.finish(ctx, acquired.ID, lease, contracts.JobCancelled, contracts.SubmissionAccepted, acquired.ProviderRef, nil, nil)
		}
		if cancelErr != nil {
			normalized := contracts.NormalizeError(cancelErr)
			cancelNotice = normalizedJobError(normalized, contracts.CodeProviderFailure)
			if normalized.Retryable && acquired.PollAttempts < acquired.PolicySnapshot.MaxPolls {
				next := w.now().UTC().Add(Backoff(acquired.PolicySnapshot, acquired.PollAttempts))
				return w.deferJob(ctx, acquired.ID, lease, contracts.JobCancelRequested, contracts.SubmissionAccepted, acquired.ProviderRef, next, cancelNotice)
			}
		}
		// Unsupported or failed cancellation does not fabricate upstream state:
		// continue with Status until a real terminal outcome or the poll bound.
	}
	result, err := implementation.Status(ctx, acquired.ProviderRef)
	if err != nil {
		normalized := contracts.NormalizeError(err)
		if normalized.Retryable && acquired.PollAttempts < acquired.PolicySnapshot.MaxPolls {
			next := w.now().UTC().Add(Backoff(acquired.PolicySnapshot, acquired.PollAttempts))
			return w.deferJob(ctx, acquired.ID, lease, acquired.Status, contracts.SubmissionAccepted, acquired.ProviderRef, next,
				normalizedJobError(normalized, contracts.CodeProviderFailure))
		}
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionAccepted, acquired.ProviderRef, nil,
			normalizedJobError(normalized, contracts.CodeProviderFailure))
	}
	switch result.Outcome {
	case contracts.StatusPending:
		next := w.now().UTC().Add(Backoff(acquired.PolicySnapshot, acquired.PollAttempts))
		return w.deferJob(ctx, acquired.ID, lease, acquired.Status, contracts.SubmissionAccepted, acquired.ProviderRef, next, cancelNotice)
	case contracts.StatusSucceeded:
		return w.completeArtifacts(ctx, acquired, lease, acquired.ProviderRef, result.Artifacts, false)
	case contracts.StatusFailed:
		if result.Error != nil {
			return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionAccepted, acquired.ProviderRef, nil,
				normalizedJobError(result.Error, contracts.CodeProviderFailure))
		}
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionAccepted, acquired.ProviderRef, nil,
			&contracts.JobError{Code: string(contracts.CodeProviderFailure), Message: "provider reported failure"})
	case contracts.StatusCancelled:
		return w.finish(ctx, acquired.ID, lease, contracts.JobCancelled, contracts.SubmissionAccepted, acquired.ProviderRef, nil, nil)
	default:
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionAccepted, acquired.ProviderRef, nil,
			&contracts.JobError{Code: string(contracts.CodeProviderFailure), Message: "provider returned an invalid status outcome"})
	}
}

// completeArtifacts privatizes and validates all streams before atomically
// publishing metadata. immediateSubmit controls the no-reference recovery case.
func (w *Worker) completeArtifacts(ctx context.Context, acquired *contracts.Job, lease, providerRef string,
	sources []contracts.ArtifactSource, immediateSubmit bool) error {
	artifactList, invalid, err := w.privatize(ctx, acquired, sources)
	if err != nil && invalid {
		return w.finish(ctx, acquired.ID, lease, contracts.JobFailed, contracts.SubmissionAccepted, providerRef, nil,
			normalizedJobError(err, contracts.CodeArtifactInvalid))
	}
	if err != nil {
		if providerRef == "" && immediateSubmit {
			return w.finish(ctx, acquired.ID, lease, contracts.JobNeedsReview, contracts.SubmissionUnknown, "", nil,
				&contracts.JobError{Code: string(contracts.CodeSubmitUnknown), Message: "accepted immediate result has no reference for artifact recovery"})
		}
		current, getErr := w.repository.Get(ctx, acquired.ID)
		if getErr != nil {
			return getErr
		}
		status := contracts.JobRunning
		if current.Status == contracts.JobCancelRequested {
			status = contracts.JobCancelRequested
		}
		next := w.now().UTC().Add(Backoff(acquired.PolicySnapshot, acquired.PollAttempts+1))
		return w.deferJob(ctx, acquired.ID, lease, status, contracts.SubmissionAccepted, providerRef, next,
			&contracts.JobError{Code: string(contracts.CodeTemporarilyUnavailable), Message: "artifact privatization will be retried without resubmission"})
	}
	return w.finish(ctx, acquired.ID, lease, contracts.JobSucceeded, contracts.SubmissionAccepted, providerRef, artifactList, nil)
}

func (w *Worker) privatize(ctx context.Context, job *contracts.Job, sources []contracts.ArtifactSource) ([]contracts.Artifact, bool, error) {
	persisted := make([]contracts.Artifact, 0, len(sources))
	keys := make([]string, 0, len(sources))
	closed := make([]bool, len(sources))
	closeSource := func(index int) error {
		if closed[index] {
			return nil
		}
		closed[index] = true
		if sources[index].Content == nil {
			return nil
		}
		return sources[index].Content.Close()
	}
	cleanup := func() {
		for index := range sources {
			_ = closeSource(index)
		}
		if len(keys) == 0 {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, key := range keys {
			if cleanupCtx.Err() != nil {
				return
			}
			_ = w.artifacts.Delete(cleanupCtx, key)
		}
	}
	fail := func(invalid bool, err error) ([]contracts.Artifact, bool, error) {
		cleanup()
		return nil, invalid, err
	}
	if len(sources) == 0 || len(sources) > job.PolicySnapshot.MaxArtifacts {
		return fail(true, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact count is outside policy"})
	}
	for _, source := range sources {
		if !job.PolicySnapshot.AllowsArtifact(source.Kind) {
			return fail(true, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact kind is outside policy"})
		}
	}
	for index, source := range sources {
		if source.Content == nil || !source.Kind.Valid() || source.Size <= 0 || source.Size > job.PolicySnapshot.MaxArtifactBytes {
			return fail(true, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact stream, kind or declared size is invalid"})
		}
		if source.Kind != contracts.ArtifactVideo || source.SchemaVersion != contracts.VideoSchemaV1 {
			return fail(true, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "unsupported V3 artifact schema"})
		}
		declaredDigest, err := hex.DecodeString(source.SHA256)
		if err != nil || len(declaredDigest) != 32 {
			return fail(true, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact SHA-256 declaration is invalid"})
		}
		artifactID, err := w.leaseID()
		if err != nil {
			return fail(false, err)
		}
		key := "jobs/" + job.ID + "/" + artifactID
		keys = append(keys, key)
		reader := io.LimitReader(source.Content, job.PolicySnapshot.MaxArtifactBytes+1)
		metadata, putErr := w.artifacts.Put(ctx, key, reader)
		closeErr := closeSource(index)
		if err != nil {
			return fail(true, err)
		}
		if putErr != nil {
			return fail(false, putErr)
		}
		if closeErr != nil {
			return fail(false, closeErr)
		}
		if metadata.Size > job.PolicySnapshot.MaxArtifactBytes || metadata.Size != source.Size ||
			!strings.EqualFold(metadata.SHA256, source.SHA256) {
			return fail(true, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact size or SHA-256 mismatch"})
		}
		persisted = append(persisted, contracts.Artifact{
			ID: artifactID, Kind: source.Kind, SchemaVersion: source.SchemaVersion,
			Size: metadata.Size, SHA256: strings.ToLower(metadata.SHA256), StorageKey: key, ExpiresAt: job.RetainUntil,
		})
	}
	return persisted, false, nil
}
