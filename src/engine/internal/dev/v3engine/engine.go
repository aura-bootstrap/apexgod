// Package v3engine orchestrates generic V3 generation jobs. It deliberately has
// no dependency on the V2 engine, master/dedup/compose, or provider-native DTOs.
package v3engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"fengshen-slicer/engine/contracts"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/generationapi"
	"fengshen-slicer/engine/internal/dev/v3store"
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

type TemplateCatalog interface {
	Summaries(context.Context, string, *cardkey.V3Config, *cardkey.V3ConfigRef) ([]cardkey.V3TemplateSummary, error)
}

type VideoConverter interface {
	Convert(context.Context, string, string, string) error
}

type DevelopmentSnapshot struct {
	Template     contracts.TextTemplate
	Config       json.RawMessage
	AutoDownload bool
}

type DevelopmentCatalog interface {
	Snapshot(string, int64) (DevelopmentSnapshot, error)
}

type Engine struct {
	Store         *v3store.Store
	API           *generationapi.Client
	Guard         Guard
	Templates     TemplateCatalog
	Development   DevelopmentCatalog
	Converter     VideoConverter
	ClientVersion string
	PollInterval  time.Duration
	Sleep         func(context.Context, time.Duration) error
	OnEvent       func(Event)
}

type PortraitVideoDraft struct {
	Name             string `json:"name"`
	LocalImagePath   string `json:"local_image_path"`
	ImageSHA256      string `json:"image_sha256"`
	TemplateID       string `json:"template_id"`
	TemplateVersion  int64  `json:"template_version"`
	Resolution       string `json:"resolution"`
	DurationSeconds  int    `json:"duration_seconds"`
	Ratio            string `json:"ratio"`
	OutputDir        string `json:"output_dir"`
	OutputResolution string `json:"output_resolution"`
	RunNow           *bool  `json:"run_now"`
}

const maxPortraitImageBytes = 15 << 20

var errImagePreparationRequired = errors.New("image validation is required for the refreshed configuration")
var errImageReplacementRequired = errors.New("image upload must be replaced before generation")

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

func selectTemplate(config *cardkey.V3Config, summaries []cardkey.V3TemplateSummary, id string, version int64) (contracts.TextTemplate, error) {
	if config != nil && version > 0 {
		for _, candidateID := range config.Templates {
			if candidateID != id {
				continue
			}
			for _, summary := range summaries {
				if summary.ID == id && summary.Version == version {
					return contracts.TextTemplate{ID: id, Version: version}, nil
				}
			}
		}
	}
	return contracts.TextTemplate{}, fmt.Errorf("V3 template %q version %d is not available", id, version)
}

func (e *Engine) selectTemplate(ctx context.Context, config *cardkey.V3Config, ref *cardkey.V3ConfigRef, id string, version int64) (contracts.TextTemplate, error) {
	if e.Templates == nil {
		return contracts.TextTemplate{}, errors.New("V3 template catalog is not configured")
	}
	summaries, err := e.Templates.Summaries(ctx, e.ClientVersion, config, ref)
	if err != nil {
		return contracts.TextTemplate{}, err
	}
	return selectTemplate(config, summaries, id, version)
}

func templateDigest(template contracts.TextTemplate) (string, error) {
	canonical, err := json.Marshal(template)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func readPortraitImage(path, expectedSHA string) ([]byte, int64, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxPortraitImageBytes {
		return nil, 0, &generationapi.Error{Code: contracts.CodeImageInvalid, Message: "V3 portrait image must be a regular PNG/JPEG file no larger than 15 MiB"}
	}
	data, err := os.ReadFile(path)
	if err != nil || int64(len(data)) != info.Size() {
		return nil, 0, &generationapi.Error{Code: contracts.CodeImageInvalid, Message: "V3 portrait image could not be read consistently"}
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != expectedSHA {
		return nil, 0, &generationapi.Error{Code: contracts.CodeImageChecksumMismatch, Message: "V3 portrait image SHA-256 does not match the draft"}
	}
	return data, info.Size(), nil
}

func containsString(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func validateUpstreamSelection(config *cardkey.V3Config, resolution string, durationSeconds int, ratio string) error {
	if !containsString(config.Resolutions, resolution) {
		return fmt.Errorf("V3 resolution %q is not allowed by the current configuration", resolution)
	}
	if durationSeconds < config.DurationSeconds.Min || durationSeconds > config.DurationSeconds.Max {
		return fmt.Errorf("V3 duration %d is not allowed by the current configuration", durationSeconds)
	}
	if !containsString(config.AllowedRatios, ratio) {
		return fmt.Errorf("V3 ratio %q is not allowed by the current configuration", ratio)
	}
	return nil
}

// Create persists only a typed local draft; Run performs image validation before
// any remote generation job or quota reservation can be created.
func (e *Engine) Create(ctx context.Context, draft PortraitVideoDraft) (*v3store.Job, error) {
	if e.Store == nil || e.Guard == nil {
		return nil, errors.New("V3 engine is not configured")
	}
	if draft.OutputResolution == "" {
		draft.OutputResolution = "original"
	}
	var template contracts.TextTemplate
	var developmentTemplate *contracts.TextTemplate
	var configRef contracts.ConfigRef
	var developmentConfig json.RawMessage
	autoDownload := true
	if e.Development != nil {
		snapshot, err := e.Development.Snapshot(draft.TemplateID, draft.TemplateVersion)
		if err != nil {
			return nil, err
		}
		// 生成选择来自向导草稿,按本地 generation-config 投影校验(与用户版同构);
		// 模板快照只冻结正文与自动下载,不再覆盖任务的生成参数。
		config, _, err := e.Guard.FetchV3(ctx, e.ClientVersion)
		if err != nil {
			return nil, err
		}
		if config == nil {
			return nil, errors.New("V3 configuration is missing")
		}
		if err := validateUpstreamSelection(config, draft.Resolution, draft.DurationSeconds, draft.Ratio); err != nil {
			return nil, err
		}
		if !containsString(config.AllowedOutputResolutions, draft.OutputResolution) {
			return nil, fmt.Errorf("V3 output resolution %q is not allowed by the current configuration", draft.OutputResolution)
		}
		template = snapshot.Template
		developmentTemplate = &template
		developmentConfig = snapshot.Config
		autoDownload = snapshot.AutoDownload
	} else {
		config, ref, err := e.Guard.FetchV3(ctx, e.ClientVersion)
		if err != nil {
			return nil, err
		}
		if config == nil || ref == nil {
			return nil, errors.New("V3 configuration or reference is missing")
		}
		if err := validateUpstreamSelection(config, draft.Resolution, draft.DurationSeconds, draft.Ratio); err != nil {
			return nil, err
		}
		if !containsString(config.AllowedOutputResolutions, draft.OutputResolution) {
			return nil, fmt.Errorf("V3 output resolution %q is not allowed by the current configuration", draft.OutputResolution)
		}
		template, err = e.selectTemplate(ctx, config, ref, draft.TemplateID, draft.TemplateVersion)
		if err != nil {
			return nil, err
		}
		configRef = contracts.ConfigRef{Track: ref.Track, ParamVersion: ref.ParamVersion, ContractVersion: ref.ContractVersion}
		autoDownload = config.Client.UI.AutoDownload
	}
	templateHash, err := templateDigest(template)
	if err != nil {
		return nil, err
	}
	_, imageSize, err := readPortraitImage(draft.LocalImagePath, draft.ImageSHA256)
	if err != nil {
		return nil, err
	}
	input := contracts.PortraitVideoInput{
		Image: contracts.ImageRef{SHA256: draft.ImageSHA256}, TemplateID: draft.TemplateID,
		TemplateVersion: draft.TemplateVersion, Resolution: draft.Resolution,
		DurationSeconds: draft.DurationSeconds, Ratio: draft.Ratio,
	}
	runRequested := draft.RunNow == nil || *draft.RunNow
	job, err := e.Store.CreateJob(ctx, v3store.CreateParams{
		Name: draft.Name, Input: input, LocalImagePath: draft.LocalImagePath, ImageSize: imageSize,
		TemplateHash: templateHash, OutputDir: draft.OutputDir, OutputResolution: draft.OutputResolution, ConfigRef: configRef,
		RunRequested: runRequested, AutoDownload: autoDownload,
		DevelopmentTemplate: developmentTemplate, DevelopmentConfig: developmentConfig,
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

func (e *Engine) envelopeFactory(ref contracts.ConfigRef) generationapi.EnvelopeFactory {
	return func(ctx context.Context) (json.RawMessage, error) {
		return e.Guard.GenerationEnvelope(ctx, e.ClientVersion, &cardkey.V3ConfigRef{
			Track: ref.Track, ParamVersion: ref.ParamVersion, ContractVersion: ref.ContractVersion,
		})
	}
}

func isConfigStale(err error) bool {
	var apiError *generationapi.Error
	return errors.As(err, &apiError) && apiError.Code == contracts.CodeConfigStale && !apiError.Unknown && !apiError.Retryable
}

func (e *Engine) bindDevelopmentConfig(ctx context.Context, job *v3store.Job) error {
	if job.DevelopmentTemplate == nil || job.ConfigRef != (contracts.ConfigRef{}) {
		return nil
	}
	config, ref, err := e.Guard.FetchV3(ctx, e.ClientVersion)
	if err != nil {
		return err
	}
	if config == nil || ref == nil {
		return errors.New("V3 configuration or reference is missing")
	}
	if err := validateUpstreamSelection(config, job.Input.Resolution, job.Input.DurationSeconds, job.Input.Ratio); err != nil {
		return err
	}
	if !containsString(config.AllowedOutputResolutions, job.OutputResolution) {
		return fmt.Errorf("V3 output resolution %q is not allowed by the current configuration", job.OutputResolution)
	}
	next := contracts.ConfigRef{Track: ref.Track, ParamVersion: ref.ParamVersion, ContractVersion: ref.ContractVersion}
	if err := e.Store.BindDevelopmentConfigRef(ctx, job.ID, next); err != nil {
		return err
	}
	job.ConfigRef = next
	return nil
}

func (e *Engine) refreshStaleConfig(ctx context.Context, job *v3store.Job) (bool, error) {
	_, nextRef, err := e.Guard.FetchV3(ctx, e.ClientVersion)
	if err != nil {
		return false, err
	}
	if nextRef == nil {
		return false, errors.New("V3 configuration reference is missing")
	}
	next := contracts.ConfigRef{Track: nextRef.Track, ParamVersion: nextRef.ParamVersion, ContractVersion: nextRef.ContractVersion}
	if err := next.Validate(); err != nil {
		return false, err
	}
	if next == job.ConfigRef {
		return false, nil
	}
	return false, &generationapi.Error{Code: contracts.CodeConfigStale, Message: "created jobs keep their immutable config snapshot; create a new job for the latest config"}
}

func isImageMissing(err error) bool {
	var apiError *generationapi.Error
	return errors.As(err, &apiError) && !apiError.Unknown &&
		(apiError.Code == contracts.CodeNotFound || apiError.Code == contracts.CodeImageUploadExpired)
}

func isImageExpired(err error) bool {
	var apiError *generationapi.Error
	return errors.As(err, &apiError) && !apiError.Unknown && apiError.Code == contracts.CodeImageUploadExpired
}

func (e *Engine) prepareImage(ctx context.Context, job *v3store.Job, allowConfigRefresh, allowImageReplacement bool) error {
	if e.API == nil || e.Guard == nil {
		return errors.New("V3 generation API or authorization is not configured")
	}
	replace := func(err error) error {
		if !isImageMissing(err) || !allowImageReplacement {
			return err
		}
		if resetErr := e.Store.ResetImage(ctx, job.ID, job.Input.Image.ImageID); resetErr != nil {
			return resetErr
		}
		e.emit(job.ID, "job", nil)
		return errImageReplacementRequired
	}
	complete := func(imageID string) (*generationapi.ImageValidation, error) {
		validation, err := e.API.CompleteImageUpload(ctx, imageID, job.Input.Image.SHA256, job.ConfigRef, e.ClientVersion, e.envelopeFactory(job.ConfigRef))
		if isConfigStale(err) && allowConfigRefresh {
			refreshed, refreshErr := e.refreshStaleConfig(ctx, job)
			if refreshErr != nil {
				return nil, refreshErr
			}
			if refreshed {
				return nil, errImagePreparationRequired
			}
		}
		return validation, err
	}
	markValidated := func(validation *generationapi.ImageValidation) error {
		if err := e.Store.MarkImageValidated(ctx, job.ID, validation.ImageID, validation.ExpiresAt); err != nil {
			return err
		}
		e.emit(job.ID, "job", nil)
		return nil
	}
	if job.ImageState == v3store.ImageValidated {
		if job.ImageExpiresAt.After(time.Now().UTC()) {
			return nil
		}
		return replace(&generationapi.Error{Code: contracts.CodeImageUploadExpired})
	}
	imageID := job.Input.Image.ImageID
	if job.ImageState == v3store.ImageUploading || job.ImageState == v3store.ImageUploaded {
		validation, err := complete(imageID)
		if err != nil {
			return replace(err)
		}
		return markValidated(validation)
	}
	data, _, err := readPortraitImage(job.LocalImagePath, job.Input.Image.SHA256)
	if err != nil {
		return err
	}
	upload, err := e.API.CreateImageUpload(ctx, generationapi.ImageUploadParams{
		Size: job.ImageSize, SHA256: job.Input.Image.SHA256,
		ConfigRef: job.ConfigRef, ClientVersion: e.ClientVersion,
	}, e.envelopeFactory(job.ConfigRef))
	if isConfigStale(err) && allowConfigRefresh {
		refreshed, refreshErr := e.refreshStaleConfig(ctx, job)
		if refreshErr != nil {
			return refreshErr
		}
		if refreshed {
			return errImagePreparationRequired
		}
	}
	if err != nil {
		return err
	}
	imageID = upload.ImageID
	if err := e.Store.RecordImageUpload(ctx, job.ID, imageID); err != nil {
		return err
	}
	e.emit(job.ID, "job", nil)
	if err := e.API.UploadImage(ctx, *upload, data, job.Input.Image.SHA256); err != nil {
		return err
	}
	if err := e.Store.MarkImageUploaded(ctx, job.ID, imageID); err != nil {
		return err
	}
	e.emit(job.ID, "job", nil)
	validation, err := complete(imageID)
	if err != nil {
		return replace(err)
	}
	return markValidated(validation)
}

func (e *Engine) createRemote(ctx context.Context, job *v3store.Job, allowConfigRefresh, allowImageReplacement bool) error {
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
	response, err := e.API.Create(ctx, generationapi.CreateParams{
		IdempotencyKey: key, JobID: remoteID, JobAccessToken: string(token),
		Input: job.Input, ConfigRef: job.ConfigRef, ClientVersion: e.ClientVersion,
		DevelopmentTemplate: job.DevelopmentTemplate,
	}, e.envelopeFactory(job.ConfigRef))
	if isConfigStale(err) && allowConfigRefresh {
		refreshed, refreshErr := e.refreshStaleConfig(ctx, job)
		if refreshErr != nil {
			return refreshErr
		}
		if refreshed {
			return errImagePreparationRequired
		}
	}
	if isImageExpired(err) && allowImageReplacement {
		if resetErr := e.Store.ResetImage(ctx, job.ID, job.Input.Image.ImageID); resetErr != nil {
			return resetErr
		}
		e.emit(job.ID, "job", nil)
		return errImageReplacementRequired
	}
	if err != nil {
		var apiError *generationapi.Error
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
	configRefreshed := false
	imageReplaced := false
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
			if job.ImageState == v3store.ImageLegacy {
				return nil
			}
			if err := e.bindDevelopmentConfig(ctx, job); err != nil {
				return err
			}
			if job.ImageState != v3store.ImageValidated || !job.ImageExpiresAt.After(time.Now().UTC()) {
				if err := e.prepareImage(ctx, job, !configRefreshed, !imageReplaced); err != nil {
					if errors.Is(err, errImagePreparationRequired) {
						configRefreshed = true
						continue
					}
					if errors.Is(err, errImageReplacementRequired) {
						imageReplaced = true
						continue
					}
					var apiError *generationapi.Error
					if !errors.As(err, &apiError) || apiError.Retryable || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						return err
					}
					if markErr := e.Store.MarkFailed(ctx, job.ID, jobError(err, contracts.CodeImageInvalid)); markErr != nil {
						return markErr
					}
					e.emit(job.ID, "job", jobError(err, contracts.CodeImageInvalid))
					return nil
				}
				continue
			}
			if err := e.createRemote(ctx, job, !configRefreshed, !imageReplaced); err != nil {
				if errors.Is(err, errImagePreparationRequired) {
					configRefreshed = true
					continue
				}
				if errors.Is(err, errImageReplacementRequired) {
					imageReplaced = true
					continue
				}
				var apiError *generationapi.Error
				if errors.As(err, &apiError) && !apiError.Retryable {
					if markErr := e.Store.MarkFailed(ctx, job.ID, jobError(err, contracts.CodeAuthorizationFailed)); markErr != nil {
						return markErr
					}
					e.emit(job.ID, "job", jobError(err, contracts.CodeAuthorizationFailed))
					return nil
				}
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
