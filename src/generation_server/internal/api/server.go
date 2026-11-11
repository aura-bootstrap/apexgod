package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/images"
	"fengshen-slicer/generation_server/internal/jobs"
)

const maxCreateBodyBytes = 1 << 20

var idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)

type Dispatcher interface {
	Dispatch(context.Context, string) error
}

type Server struct {
	generationDisabled bool
	repository  jobs.Repository
	authorizer  Authorizer
	artifacts   artifacts.Store
	images      *images.Service
	dispatcher  Dispatcher
	now         func() time.Time
	random      io.Reader
	downloadTTL time.Duration
	logger      *log.Logger
}

func NewServer(repository jobs.Repository, authorizer Authorizer, store artifacts.Store, imageService *images.Service, dispatcher Dispatcher) (*Server, error) {
	if repository == nil || authorizer == nil || store == nil || imageService == nil {
		return nil, errors.New("repository, authorizer, artifact store and image service are required")
	}
	return &Server{
		repository: repository, authorizer: authorizer, artifacts: store, images: imageService, dispatcher: dispatcher,
		now: time.Now, random: rand.Reader, downloadTTL: 5 * time.Minute, logger: log.Default(),
	}, nil
}

// SetClockAndRandom is intended for deterministic tests; production retains
// crypto/rand.Reader and time.Now.
func (s *Server) SetClockAndRandom(now func() time.Time, random io.Reader) {
	if now != nil {
		s.now = now
	}
	if random != nil {
		s.random = random
	}
}

func (s *Server) SetLogger(logger *log.Logger) { s.logger = logger }

type createJobRequest struct {
	IdempotencyKey      string                       `json:"idempotency_key"`
	JobID               string                       `json:"job_id"`
	JobAccessToken      string                       `json:"job_access_token"`
	Input               contracts.PortraitVideoInput `json:"input"`
	SignedEnvelope      json.RawMessage              `json:"signed_envelope"`
	ConfigRef           contracts.ConfigRef          `json:"config_ref"`
	ClientVersion       string                       `json:"client_version"`
	DevelopmentTemplate *contracts.TextTemplate      `json:"development_template,omitempty"`
}

type createImageUploadRequest struct {
	SignedEnvelope json.RawMessage     `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef `json:"config_ref"`
	ClientVersion  string              `json:"client_version"`
	Size           int64               `json:"size"`
	SHA256         string              `json:"sha256"`
}

type completeImageUploadRequest struct {
	SignedEnvelope json.RawMessage     `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef `json:"config_ref"`
	ClientVersion  string              `json:"client_version"`
}

type imageUploadResponse struct {
	ImageID         string            `json:"image_id"`
	UploadURL       string            `json:"upload_url"`
	RequiredHeaders map[string]string `json:"required_headers"`
	ExpiresAt       time.Time         `json:"expires_at"`
}

type imageValidationResponse struct {
	ImageID   string                          `json:"image_id"`
	Status    contracts.ImageValidationStatus `json:"status"`
	SHA256    string                          `json:"sha256"`
	ExpiresAt time.Time                       `json:"expires_at"`
}

type errorEnvelope struct {
	Error *contracts.Error `json:"error"`
}

func (s *Server) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	if request.URL.Path == "/v1/health" {
		if request.Method != http.MethodGet {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.writeJSON(response, http.StatusOK, map[string]images.FaceDetectionStatus{
			"face_detection": s.images.FaceDetectionStatus(),
		})
		return
	}
	parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
	if s.generationDisabled {
		readOnly := request.Method == http.MethodGet && len(parts) >= 3 && parts[0] == "v1" && parts[1] == "jobs"
		if !readOnly {
			s.writeGenerationDisabled(response)
			return
		}
	}
	if len(parts) == 2 && parts[0] == "v1" && parts[1] == "jobs" && request.URL.Path == "/v1/jobs" {
		if request.Method != http.MethodPost {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.create(response, request)
		return
	}
	if len(parts) == 2 && parts[0] == "v1" && parts[1] == "image-uploads" && request.URL.Path == "/v1/image-uploads" {
		if request.Method != http.MethodPost {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.createImageUpload(response, request)
		return
	}
	if len(parts) == 4 && parts[0] == "v1" && parts[1] == "image-uploads" && contracts.ValidIdentifier(parts[2]) && parts[3] == "complete" {
		if request.Method != http.MethodPost {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.completeImageUpload(response, request, parts[2])
		return
	}
	if len(parts) == 3 && parts[0] == "v1" && parts[1] == "jobs" && contracts.ValidIdentifier(parts[2]) {
		if request.Method != http.MethodGet {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.getJob(response, request, parts[2])
		return
	}
	if len(parts) == 4 && parts[0] == "v1" && parts[1] == "jobs" && contracts.ValidIdentifier(parts[2]) && parts[3] == "cancel" {
		if request.Method != http.MethodPost {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.cancel(response, request, parts[2])
		return
	}
	if len(parts) == 6 && parts[0] == "v1" && parts[1] == "jobs" && contracts.ValidIdentifier(parts[2]) &&
		parts[3] == "artifacts" && contracts.ValidIdentifier(parts[4]) && parts[5] == "download" {
		if request.Method != http.MethodGet {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.download(response, request, parts[2], parts[4])
		return
	}
	s.writeError(response, http.StatusNotFound, contracts.CodeNotFound, "route not found")
}

func decodeOne(reader io.Reader, destination any) error {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func requestHash(input json.RawMessage, ref contracts.ConfigRef, developmentTemplate *contracts.TextTemplate) (string, error) {
	canonical, err := json.Marshal(struct {
		Input               json.RawMessage         `json:"input"`
		ConfigRef           contracts.ConfigRef     `json:"config_ref"`
		DevelopmentTemplate *contracts.TextTemplate `json:"development_template,omitempty"`
	}{Input: input, ConfigRef: ref, DevelopmentTemplate: developmentTemplate})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func validAuthorizationFields(envelope json.RawMessage, clientVersion string) bool {
	return len(envelope) > 0 && len(envelope) <= 256<<10 && json.Valid(envelope) &&
		clientVersion != "" && len(clientVersion) <= 64 && utf8.ValidString(clientVersion)
}

func requestSourceIP(request *http.Request) string {
	if host, _, err := net.SplitHostPort(request.RemoteAddr); err == nil {
		return host
	}
	return request.RemoteAddr
}

func (s *Server) writeAuthorizationFailure(response http.ResponseWriter, err error) {
	normalized := contracts.NormalizeError(err)
	if normalized.Code == contracts.CodeConfigStale {
		s.writeError(response, http.StatusConflict, contracts.CodeConfigStale, "generation config is stale")
		return
	}
	status := http.StatusServiceUnavailable
	if normalized.Code == contracts.CodeForbidden || normalized.Code == contracts.CodeUnauthorized {
		status = http.StatusForbidden
	}
	s.writeError(response, status, contracts.CodeAuthorizationFailed, "new generation consumption was not authorized")
}

func (s *Server) authorizeImageUpload(request *http.Request, envelope json.RawMessage, ref contracts.ConfigRef, clientVersion string) (AuthorizationResult, error) {
	return s.authorizer.AuthorizeGeneration(request.Context(), AuthorizationRequest{
		SignedEnvelope: envelope, SourceIP: requestSourceIP(request), ConfigRef: ref,
		ClientVersion: clientVersion, Purpose: AuthorizationImageUpload,
	})
}

func (s *Server) createImageUpload(response http.ResponseWriter, request *http.Request) {
	var input createImageUploadRequest
	if err := decodeOne(http.MaxBytesReader(response, request.Body, maxCreateBodyBytes), &input); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid image upload JSON")
		return
	}
	digest, digestErr := hex.DecodeString(input.SHA256)
	if !validAuthorizationFields(input.SignedEnvelope, input.ClientVersion) || input.ConfigRef.Validate() != nil ||
		digestErr != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != input.SHA256 {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid image upload authorization, size or checksum")
		return
	}
	authorized, err := s.authorizeImageUpload(request, input.SignedEnvelope, input.ConfigRef, input.ClientVersion)
	if err != nil {
		s.writeAuthorizationFailure(response, err)
		return
	}
	authorizationRequest := AuthorizationRequest{ConfigRef: input.ConfigRef, ClientVersion: input.ClientVersion, Purpose: AuthorizationImageUpload}
	if err := authorized.Validate(authorizationRequest, s.now().UTC()); err != nil {
		s.writeError(response, http.StatusForbidden, contracts.CodeAuthorizationFailed, "authorization result is invalid or expired")
		return
	}
	upload, err := s.images.CreateUpload(request.Context(), authorized.Principal, authorized.ConfigRef, input.Size, input.SHA256)
	if err != nil {
		s.writeImageError(response, err)
		return
	}
	s.writeJSON(response, http.StatusCreated, imageUploadResponse{
		ImageID: upload.Validation.ImageID, UploadURL: upload.Authorization.URL,
		RequiredHeaders: upload.Authorization.RequiredHeaders, ExpiresAt: upload.Authorization.ExpiresAt,
	})
}

func (s *Server) completeImageUpload(response http.ResponseWriter, request *http.Request, imageID string) {
	var input completeImageUploadRequest
	if err := decodeOne(http.MaxBytesReader(response, request.Body, maxCreateBodyBytes), &input); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid image completion JSON")
		return
	}
	if !validAuthorizationFields(input.SignedEnvelope, input.ClientVersion) || input.ConfigRef.Validate() != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid image completion authorization")
		return
	}
	authorized, err := s.authorizeImageUpload(request, input.SignedEnvelope, input.ConfigRef, input.ClientVersion)
	if err != nil {
		s.writeAuthorizationFailure(response, err)
		return
	}
	authorizationRequest := AuthorizationRequest{ConfigRef: input.ConfigRef, ClientVersion: input.ClientVersion, Purpose: AuthorizationImageUpload}
	if err := authorized.Validate(authorizationRequest, s.now().UTC()); err != nil {
		s.writeError(response, http.StatusForbidden, contracts.CodeAuthorizationFailed, "authorization result is invalid or expired")
		return
	}
	validated, err := s.images.Complete(request.Context(), imageID, authorized.Principal, authorized.ConfigRef)
	if err != nil {
		s.writeImageError(response, err)
		return
	}
	s.writeJSON(response, http.StatusOK, imageValidationResponse{
		ImageID: validated.ImageID, Status: validated.Status, SHA256: validated.SHA256, ExpiresAt: validated.ExpiresAt,
	})
}

func (s *Server) create(response http.ResponseWriter, request *http.Request) {
	var input createJobRequest
	if err := decodeOne(http.MaxBytesReader(response, request.Body, maxCreateBodyBytes), &input); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid create job JSON")
		return
	}
	if !idempotencyPattern.MatchString(input.IdempotencyKey) || !validAuthorizationFields(input.SignedEnvelope, input.ClientVersion) {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid idempotency key, envelope or client version")
		return
	}
	if err := input.ConfigRef.Validate(); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, err.Error())
		return
	}
	if err := input.Input.Validate(); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, err.Error())
		return
	}
	if input.DevelopmentTemplate != nil {
		if err := input.DevelopmentTemplate.Validate(); err != nil {
			s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid development template")
			return
		}
		if input.DevelopmentTemplate.ID != input.Input.TemplateID || input.DevelopmentTemplate.Version != input.Input.TemplateVersion {
			s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "development template does not match input")
			return
		}
	}
	canonicalInput, err := json.Marshal(input.Input)
	if err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "cannot encode generation input")
		return
	}
	hash, err := requestHash(canonicalInput, input.ConfigRef, input.DevelopmentTemplate)
	if err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "cannot hash request")
		return
	}
	if !contracts.ValidIdentifier(input.JobID) {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid job identity")
		return
	}
	tokenBytes, err := base64.RawURLEncoding.DecodeString(input.JobAccessToken)
	if err != nil || len(tokenBytes) != 32 || base64.RawURLEncoding.EncodeToString(tokenBytes) != input.JobAccessToken {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "job access token must encode 256 bits")
		return
	}
	tokenHash := sha256.Sum256(tokenBytes)
	if s.replayExisting(request.Context(), response, input, hash, tokenHash) {
		return
	}
	now := s.now().UTC()
	authorizationRequest := AuthorizationRequest{
		SignedEnvelope: input.SignedEnvelope, SourceIP: requestSourceIP(request),
		ConfigRef: input.ConfigRef, ClientVersion: input.ClientVersion, Purpose: AuthorizationCreateJob,
		TemplateID: input.Input.TemplateID, TemplateVersion: input.Input.TemplateVersion,
		Resolution: input.Input.Resolution, DurationSeconds: input.Input.DurationSeconds, Ratio: input.Input.Ratio,
		DevelopmentTemplate: input.DevelopmentTemplate,
	}
	authorized, err := s.authorizer.AuthorizeGeneration(request.Context(), authorizationRequest)
	if err != nil {
		s.writeAuthorizationFailure(response, err)
		return
	}
	if err := authorized.Validate(authorizationRequest, now); err != nil {
		s.writeError(response, http.StatusForbidden, contracts.CodeAuthorizationFailed, "authorization result is invalid or expired")
		return
	}
	if int64(len(canonicalInput)) > authorized.Policy.MaxInputBytes {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "input exceeds server policy")
		return
	}
	validatedImage, err := s.images.ValidatedForJob(
		request.Context(), input.Input.Image.ImageID, authorized.Principal, authorized.ConfigRef, input.Input.Image.SHA256,
	)
	if err != nil {
		if !s.replayExisting(request.Context(), response, input, hash, tokenHash) {
			s.writeImageError(response, err)
		}
		return
	}
	reservationID, err := s.randomID(16)
	if err != nil {
		s.writeError(response, http.StatusInternalServerError, contracts.CodeInternal, "cannot allocate reservation id")
		return
	}
	reservation := contracts.QuotaReservation{
		ID: reservationID, Principal: authorized.Principal, JobID: input.JobID,
		Units: authorized.Policy.QuotaUnits, Limit: authorized.Policy.MaxActiveQuotaUnits,
		State: contracts.QuotaReserved, CreatedAt: now, UpdatedAt: now,
	}
	job := &contracts.Job{
		ID: input.JobID, Principal: authorized.Principal, IdempotencyKey: input.IdempotencyKey,
		RequestHash: hash, Status: contracts.JobQueued, Input: canonicalInput,
		ConfigRef: input.ConfigRef, PolicySnapshot: authorized.Policy, ExecutionSnapshot: authorized.Execution,
		SubmissionState: contracts.SubmissionNone, QuotaReservation: reservation, NextPollAt: now, Artifacts: []contracts.Artifact{},
		AccessTokenHash: hex.EncodeToString(tokenHash[:]), RetainUntil: now.Add(time.Duration(authorized.Policy.ArtifactRetentionSeconds) * time.Second),
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	record := &contracts.IdempotencyRecord{
		Principal: authorized.Principal, IdempotencyKey: input.IdempotencyKey,
		RequestHash: hash, JobID: input.JobID, CreatedAt: now,
	}
	// Removing the unused-upload expiry before the transaction can leave a
	// longer-lived orphan on failure, but can never expire an accepted Job image.
	if err := s.artifacts.RetainImageForJob(request.Context(), validatedImage.StorageKey); err != nil {
		s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "image retention could not be bound to the job")
		return
	}
	createdJob, created, err := s.repository.Create(request.Context(), job, record, validatedImage)
	if err != nil {
		switch {
		case errors.Is(err, jobs.ErrIdempotencyConflict):
			s.writeError(response, http.StatusConflict, contracts.CodeIdempotencyConflict, "idempotency key belongs to a different request")
		case errors.Is(err, jobs.ErrQuotaExceeded):
			s.writeError(response, http.StatusTooManyRequests, contracts.CodeQuotaExceeded, "active generation quota exceeded")
		case errors.Is(err, jobs.ErrImageNotFound), errors.Is(err, jobs.ErrImageConflict), errors.Is(err, jobs.ErrImageExpired):
			s.writeImageError(response, err)
		default:
			s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "job transaction failed")
		}
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
		s.dispatch(createdJob.ID)
	}
	s.writeJSON(response, status, contracts.CreateJobResponse{
		JobID: createdJob.ID, Status: createdJob.Status, CreatedAt: createdJob.CreatedAt,
		JobAccessToken: input.JobAccessToken,
	})
}

func (s *Server) replayExisting(
	ctx context.Context, response http.ResponseWriter, input createJobRequest, hash string, tokenHash [sha256.Size]byte,
) bool {
	existing, err := s.repository.Get(ctx, input.JobID)
	if errors.Is(err, jobs.ErrNotFound) {
		return false
	}
	if err != nil {
		s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "job storage unavailable")
		return true
	}
	storedHash, decodeErr := hex.DecodeString(existing.AccessTokenHash)
	if decodeErr != nil || len(storedHash) != sha256.Size || subtle.ConstantTimeCompare(tokenHash[:], storedHash) != 1 {
		s.writeError(response, http.StatusUnauthorized, contracts.CodeUnauthorized, "invalid job bearer token")
		return true
	}
	if existing.IdempotencyKey != input.IdempotencyKey || existing.RequestHash != hash {
		s.writeError(response, http.StatusConflict, contracts.CodeIdempotencyConflict, "idempotency key belongs to a different request")
		return true
	}
	s.writeJSON(response, http.StatusOK, contracts.CreateJobResponse{
		JobID: existing.ID, Status: existing.Status, CreatedAt: existing.CreatedAt,
		JobAccessToken: input.JobAccessToken,
	})
	return true
}

func (s *Server) randomID(byteCount int) (string, error) {
	buffer := make([]byte, byteCount)
	if _, err := io.ReadFull(s.random, buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func (s *Server) dispatch(jobID string) {
	if s.dispatcher == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.dispatcher.Dispatch(ctx, jobID); err != nil && s.logger != nil {
		// The durable NextPollAt remains due; Scheduler recovery will redispatch.
		s.logger.Printf("generation dispatch deferred job_id=%s", jobID)
	}
}

func (s *Server) authorizedJob(request *http.Request, jobID string) (*contracts.Job, error) {
	job, err := s.repository.Get(request.Context(), jobID)
	if err != nil {
		return nil, err
	}
	header := request.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || len(header) <= len("Bearer ") {
		return nil, contracts.NewError(contracts.CodeUnauthorized, "job bearer token required")
	}
	token, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(header, "Bearer "))
	if err != nil || len(token) != 32 {
		return nil, contracts.NewError(contracts.CodeUnauthorized, "invalid job bearer token")
	}
	presented := sha256.Sum256(token)
	stored, err := hex.DecodeString(job.AccessTokenHash)
	if err != nil || len(stored) != sha256.Size || subtle.ConstantTimeCompare(presented[:], stored) != 1 {
		return nil, contracts.NewError(contracts.CodeUnauthorized, "invalid job bearer token")
	}
	return job, nil
}

func (s *Server) getJob(response http.ResponseWriter, request *http.Request, jobID string) {
	job, err := s.authorizedJob(request, jobID)
	if err != nil {
		s.writeJobError(response, err)
		return
	}
	s.writeJSON(response, http.StatusOK, job.View())
}

func (s *Server) cancel(response http.ResponseWriter, request *http.Request, jobID string) {
	if _, err := s.authorizedJob(request, jobID); err != nil {
		s.writeJobError(response, err)
		return
	}
	updated, err := jobs.RequestCancel(request.Context(), s.repository, jobID, s.now().UTC())
	if err != nil {
		s.writeJobError(response, err)
		return
	}
	status := http.StatusAccepted
	if updated.Status.Terminal() {
		status = http.StatusOK
	} else {
		s.dispatch(updated.ID)
	}
	s.writeJSON(response, status, updated.View())
}

func (s *Server) download(response http.ResponseWriter, request *http.Request, jobID, artifactID string) {
	job, err := s.authorizedJob(request, jobID)
	if err != nil {
		s.writeJobError(response, err)
		return
	}
	var found *contracts.Artifact
	for index := range job.Artifacts {
		if job.Artifacts[index].ID == artifactID {
			found = &job.Artifacts[index]
			break
		}
	}
	if found == nil || job.Status != contracts.JobSucceeded {
		s.writeError(response, http.StatusNotFound, contracts.CodeNotFound, "artifact not found")
		return
	}
	if !job.PolicySnapshot.AllowsArtifact(found.Kind) {
		s.writeError(response, http.StatusNotFound, contracts.CodeNotFound, "artifact not found")
		return
	}
	now := s.now().UTC()
	expectedKey := "jobs/" + job.ID + "/" + found.ID
	digest, digestErr := hex.DecodeString(found.SHA256)
	expiresAt := found.ExpiresAt
	if job.RetainUntil.Before(expiresAt) {
		expiresAt = job.RetainUntil
	}
	if found.StorageKey != expectedKey || found.Size <= 0 || digestErr != nil || len(digest) != sha256.Size || !now.Before(expiresAt) {
		s.writeError(response, http.StatusGone, contracts.CodeNotFound, "artifact retention expired or metadata invalid")
		return
	}
	ttl := s.downloadTTL
	if remaining := expiresAt.Sub(now); remaining < ttl {
		ttl = remaining
	}
	url, err := s.artifacts.PresignGet(request.Context(), found.StorageKey, ttl)
	if err != nil {
		s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "download authorization failed")
		return
	}
	view := job.View()
	var artifactView contracts.ArtifactView
	for _, candidate := range view.Artifacts {
		if candidate.ID == artifactID {
			artifactView = candidate
			break
		}
	}
	s.writeJSON(response, http.StatusOK, contracts.DownloadAuthorization{URL: url, ExpiresAt: now.Add(ttl), Artifact: artifactView})
}

func (s *Server) writeImageError(response http.ResponseWriter, err error) {
	if errors.Is(err, jobs.ErrImageNotFound) {
		s.writeError(response, http.StatusNotFound, contracts.CodeNotFound, "image validation was not found")
		return
	}
	if errors.Is(err, jobs.ErrImageConflict) {
		s.writeError(response, http.StatusConflict, contracts.CodeImageValidationConflict, "image validation state conflicts with the request")
		return
	}
	if errors.Is(err, jobs.ErrImageExpired) {
		s.writeError(response, http.StatusGone, contracts.CodeImageUploadExpired, "image upload has expired")
		return
	}
	normalized := contracts.NormalizeError(err)
	status := http.StatusBadRequest
	switch normalized.Code {
	case contracts.CodeImageInvalid, contracts.CodeImageChecksumMismatch:
	case contracts.CodeImageTooLarge:
		status = http.StatusRequestEntityTooLarge
	case contracts.CodeImageNoFace, contracts.CodeImageNotFrontal:
		status = http.StatusUnprocessableEntity
	case contracts.CodeImageFaceDetection:
		status = http.StatusServiceUnavailable
	case contracts.CodeImageUploadExpired:
		status = http.StatusGone
	case contracts.CodeImageValidationConflict:
		status = http.StatusConflict
	case contracts.CodeNotFound:
		status = http.StatusNotFound
	default:
		s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "image validation is temporarily unavailable")
		return
	}
	s.writeError(response, status, normalized.Code, normalized.Message)
}

func (s *Server) writeJobError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		s.writeError(response, http.StatusNotFound, contracts.CodeNotFound, "job not found")
	case errors.Is(err, jobs.ErrInvalidTransition), errors.Is(err, jobs.ErrVersionConflict):
		s.writeError(response, http.StatusConflict, contracts.CodeConflict, "job cannot be cancelled in its current state")
	default:
		var normalized *contracts.Error
		if errors.As(err, &normalized) && (normalized.Code == contracts.CodeUnauthorized || normalized.Code == contracts.CodeForbidden) {
			s.writeError(response, http.StatusUnauthorized, normalized.Code, normalized.Message)
			return
		}
		s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "job storage unavailable")
	}
}

func (s *Server) writeError(response http.ResponseWriter, status int, code contracts.ErrorCode, message string) {
	s.writeJSON(response, status, errorEnvelope{Error: &contracts.Error{Code: code, Message: message}})
}

func (s *Server) writeJSON(response http.ResponseWriter, status int, value any) {
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(value); err != nil && s.logger != nil {
		s.logger.Printf("generation response encode failed: %v", err)
	}
}

func (s *Server) String() string {
	return fmt.Sprintf("generation API (%T)", s.repository)
}
