// Package v3engine orchestrates generic V3 generation jobs. It deliberately has
// no dependency on the V2 engine, master/dedup/compose, or provider-native DTOs.
package v3engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/generationapi"
	"fengshen-slicer/internal/v3store"
)

type Guard interface {
	FetchV3(context.Context, string) (*cardkey.V3Config, *cardkey.V3ConfigRef, error)
	GenerationEnvelope(context.Context, string, *cardkey.V3ConfigRef) (json.RawMessage, error)
}

type Event struct {
	Type  string              `json:"type"`
	JobID string              `json:"job_id"`
	Job   *v3store.Job        `json:"job,omitempty"`
	Error *contracts.JobError `json:"error,omitempty"`
}

type Engine struct {
	Store         *v3store.Store
	API           *generationapi.Client
	Guard         Guard
	ClientVersion string
	Renderer      PlanRenderer
	PollInterval  time.Duration
	Sleep         func(context.Context, time.Duration) error
	OnEvent       func(Event)
}

type CreateRequest struct {
	Name         string
	Input        json.RawMessage
	Materials    []v3store.LocalMaterial
	OutputDir    string
	RunRequested bool
}

func (e *Engine) emit(jobID, eventType string, jobError *contracts.JobError) {
	if e.OnEvent == nil {
		return
	}
	job, err := e.Store.Get(context.Background(), jobID)
	if err != nil {
		return
	}
	e.OnEvent(Event{Type: eventType, JobID: jobID, Job: job, Error: jobError})
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (e *Engine) sleep(ctx context.Context) error {
	duration := e.PollInterval
	if duration <= 0 {
		duration = time.Second
	}
	if e.Sleep != nil {
		return e.Sleep(ctx, duration)
	}
	return sleepContext(ctx, duration)
}

func genericMaterials(materials []v3store.LocalMaterial) []contracts.Material {
	result := make([]contracts.Material, 0, len(materials))
	for _, material := range materials {
		result = append(result, contracts.Material{ID: material.ID, DurationMS: material.DurationMS})
	}
	return result
}

// Create fetches and validates the V3 client projection before persisting a new
// independent idempotency record. Run performs the actual generation request.
func (e *Engine) Create(ctx context.Context, request CreateRequest) (*v3store.Job, error) {
	if e.Store == nil || e.Guard == nil {
		return nil, errors.New("V3 engine is not configured")
	}
	config, ref, err := e.Guard.FetchV3(ctx, e.ClientVersion)
	if err != nil {
		return nil, err
	}
	if config == nil || ref == nil {
		return nil, errors.New("V3 configuration or reference is missing")
	}
	for _, material := range request.Materials {
		info, err := os.Stat(material.Path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("V3 material %q is not a readable regular file", material.ID)
		}
	}
	configRef := contracts.ConfigRef{Track: ref.Track, ParamVersion: ref.ParamVersion, ContractVersion: ref.ContractVersion}
	validated, err := generationapi.ValidateCreateParams(generationapi.CreateParams{
		IdempotencyKey: "pending", Input: request.Input, Materials: genericMaterials(request.Materials),
		ConfigRef: configRef, ClientVersion: e.ClientVersion,
	})
	if err != nil {
		return nil, err
	}
	job, err := e.Store.CreateJob(ctx, v3store.CreateParams{
		Name: request.Name, Input: validated.Input, Materials: request.Materials,
		OutputDir: request.OutputDir, ConfigRef: configRef, RunRequested: request.RunRequested,
		AutoDownload: config.Client.UI.AutoDownload,
	})
	if err != nil {
		return nil, err
	}
	e.emit(job.ID, "job", nil)
	return job, nil
}

func jobError(err error, fallback contracts.ErrorCode) *contracts.JobError {
	rawCode := ""
	var apiError *generationapi.Error
	if errors.As(err, &apiError) {
		rawCode = string(apiError.Code)
	}
	code, message := generationapi.NormalizePublicError(rawCode, fallback)
	return &contracts.JobError{Code: string(code), Message: message}
}

func (e *Engine) createRemote(ctx context.Context, job *v3store.Job) error {
	if e.API == nil || e.Guard == nil {
		return errors.New("V3 generation API or authorization is not configured")
	}
	allowed, err := e.Store.BeginCreate(ctx, job.ID)
	if err != nil || !allowed {
		return err
	}
	key, err := e.Store.IdempotencyKey(ctx, job.ID)
	if err != nil {
		return err
	}
	remoteID, token, err := e.Store.PrepareRemote(ctx, job.ID)
	if err != nil {
		return err
	}
	defer clear(token)
	refreshed := false
	for {
		ref := contracts.ConfigRef{Track: job.ConfigRef.Track, ParamVersion: job.ConfigRef.ParamVersion, ContractVersion: job.ConfigRef.ContractVersion}
		response, err := e.API.Create(ctx, generationapi.CreateParams{
			IdempotencyKey: key, JobID: remoteID, JobAccessToken: string(token),
			Input: job.Input, Materials: genericMaterials(job.Materials),
			ConfigRef: job.ConfigRef, ClientVersion: e.ClientVersion,
		}, func(ctx context.Context) (json.RawMessage, error) {
			return e.Guard.GenerationEnvelope(ctx, e.ClientVersion, &cardkey.V3ConfigRef{
				Track: ref.Track, ParamVersion: ref.ParamVersion, ContractVersion: ref.ContractVersion,
			})
		})
		var apiError *generationapi.Error
		if errors.As(err, &apiError) && apiError.Code == contracts.CodeConfigStale && !apiError.Unknown && !apiError.Retryable && !refreshed {
			_, nextRef, fetchErr := e.Guard.FetchV3(ctx, e.ClientVersion)
			if fetchErr != nil {
				return fetchErr
			}
			if nextRef == nil {
				return errors.New("V3 configuration reference is missing")
			}
			next := contracts.ConfigRef{Track: nextRef.Track, ParamVersion: nextRef.ParamVersion, ContractVersion: nextRef.ContractVersion}
			if err := next.Validate(); err != nil {
				return err
			}
			if next != job.ConfigRef {
				updated, refreshErr := e.Store.RefreshConfigRef(ctx, job.ID, job.ConfigRef, next)
				if refreshErr != nil {
					return refreshErr
				}
				job = updated
				refreshed = true
				continue
			}
		}
		if err != nil {
			if errors.As(err, &apiError) && apiError.Unknown {
				if markErr := e.Store.MarkCreateUnknown(ctx, job.ID, jobError(err, contracts.CodeSubmitUnknown)); markErr != nil {
					return markErr
				}
				e.emit(job.ID, "job", jobError(err, contracts.CodeSubmitUnknown))
				return nil
			}
			if errors.As(err, &apiError) && apiError.Retryable {
				return err
			}
			if markErr := e.Store.MarkFailed(ctx, job.ID, jobError(err, contracts.CodeAuthorizationFailed)); markErr != nil {
				return markErr
			}
			e.emit(job.ID, "job", jobError(err, contracts.CodeAuthorizationFailed))
			return nil
		}
		response.JobAccessToken = ""
		if err := e.Store.AttachRemote(ctx, job.ID, remoteID, token, response.Status, response.CreatedAt); err != nil {
			if markErr := e.Store.MarkCreateUnknown(ctx, job.ID, jobError(err, contracts.CodeSubmitUnknown)); markErr != nil {
				return markErr
			}
			e.emit(job.ID, "job", jobError(err, contracts.CodeSubmitUnknown))
			return nil
		}
		e.emit(job.ID, "job", nil)
		return nil
	}
}

func clear(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

func (e *Engine) withToken(ctx context.Context, job *v3store.Job, operation func([]byte) error) error {
	token, err := e.Store.AccessToken(ctx, job.ID, job.RemoteID)
	if err != nil {
		return err
	}
	defer clear(token)
	return operation(token)
}

// Cancel is ownership-checked locally and authenticated remotely with only the
// job access token. A remote success is never rewritten as a local cancellation.
func (e *Engine) Cancel(ctx context.Context, localID string) (*v3store.Job, error) {
	job, err := e.Store.RequestCancel(ctx, localID)
	if err != nil {
		return nil, err
	}
	e.emit(job.ID, "job", nil)
	if job.RemoteID == "" || job.Status == contracts.JobCancelled {
		return job, nil
	}
	var view *contracts.JobView
	err = e.withToken(ctx, job, func(token []byte) error {
		var err error
		view, err = e.API.Cancel(ctx, job.RemoteID, token, job.ConfigRef)
		return err
	})
	if err != nil {
		return job, err
	}
	if err := e.Store.ApplyRemote(ctx, job.ID, view); err != nil {
		return job, err
	}
	e.emit(job.ID, "job", nil)
	return e.Store.Get(ctx, job.ID)
}

func (e *Engine) query(ctx context.Context, job *v3store.Job) (*contracts.JobView, error) {
	var view *contracts.JobView
	err := e.withToken(ctx, job, func(token []byte) error {
		var err error
		view, err = e.API.Get(ctx, job.RemoteID, token, job.ConfigRef)
		return err
	})
	return view, err
}

func (e *Engine) cancelRemote(ctx context.Context, job *v3store.Job) (*contracts.JobView, error) {
	var view *contracts.JobView
	err := e.withToken(ctx, job, func(token []byte) error {
		var err error
		view, err = e.API.Cancel(ctx, job.RemoteID, token, job.ConfigRef)
		return err
	})
	return view, err
}

func retryable(err error) bool {
	var apiError *generationapi.Error
	return errors.As(err, &apiError) && apiError.Retryable
}

// Run is restart-safe. An unknown create is retried only with the same persisted
// idempotency key and canonical request; an existing needs_review job is never
// recreated or resubmitted.
func (e *Engine) Run(ctx context.Context, localID string) error {
	cancelSent := false
	for {
		job, err := e.Store.Get(ctx, localID)
		if err != nil {
			return err
		}
		if !job.RunRequested {
			return nil
		}
		if job.RemoteID == "" {
			if job.Status == contracts.JobCancelled || job.Status == contracts.JobFailed || job.Status == contracts.JobSucceeded ||
				job.Status == contracts.JobNeedsReview && !job.CreateUnknown {
				return nil
			}
			if err := e.createRemote(ctx, job); err != nil {
				return err
			}
			updated, err := e.Store.Get(ctx, job.ID)
			if err != nil {
				return err
			}
			if updated.CreateUnknown {
				return nil
			}
			continue
		}
		if job.Status == contracts.JobSucceeded || job.Status == contracts.JobFailed || job.Status == contracts.JobCancelled ||
			job.Status == contracts.JobNeedsReview {
			return nil
		}
		if job.Status == contracts.JobCancelRequested && !cancelSent && !job.RemoteStatus.Terminal() {
			view, err := e.cancelRemote(ctx, job)
			if err != nil {
				if retryable(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return err
				}
				_ = e.Store.MarkNeedsReview(ctx, job.ID, jobError(err, contracts.CodeInternal))
				e.emit(job.ID, "job", jobError(err, contracts.CodeInternal))
				return nil
			}
			cancelSent = true
			if err := e.Store.ApplyRemote(ctx, job.ID, view); err != nil {
				return err
			}
			e.emit(job.ID, "job", nil)
			continue
		}
		if job.RemoteStatus == contracts.JobSucceeded && len(job.Artifacts) > 0 {
			if !job.AutoDownload && !job.DownloadRequested {
				paused, err := e.Store.SuspendAutomaticDownload(ctx, job.ID)
				if err != nil {
					return err
				}
				if paused {
					e.emit(job.ID, "job", nil)
					return nil
				}
				continue
			}
			if err := e.deliverAll(ctx, job.ID); err != nil {
				var terminal *terminalDeliveryError
				if errors.As(err, &terminal) {
					e.emit(job.ID, "job", jobError(terminal.err, contracts.CodeArtifactInvalid))
					return nil
				}
				return err
			}
			e.emit(job.ID, "job", nil)
			return nil
		}
		view, err := e.query(ctx, job)
		if err != nil {
			if retryable(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			_ = e.Store.MarkNeedsReview(ctx, job.ID, jobError(err, contracts.CodeInternal))
			e.emit(job.ID, "job", jobError(err, contracts.CodeInternal))
			return nil
		}
		if err := e.Store.ApplyRemote(ctx, job.ID, view); err != nil {
			_ = e.Store.MarkNeedsReview(ctx, job.ID, jobError(err, contracts.CodeInternal))
			e.emit(job.ID, "job", jobError(err, contracts.CodeInternal))
			return nil
		}
		e.emit(job.ID, "job", nil)
		if view.Status == contracts.JobSucceeded || view.Status.Terminal() || view.Status == contracts.JobNeedsReview {
			continue
		}
		if err := e.sleep(ctx); err != nil {
			return err
		}
	}
}
