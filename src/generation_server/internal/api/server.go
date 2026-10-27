package api

import (
	"bytes"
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
	"fengshen-slicer/generation_server/internal/jobs"
)

const maxCreateBodyBytes = 1 << 20

var idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)

type Dispatcher interface {
	Dispatch(context.Context, string) error
}

type Server struct {
	repository  jobs.Repository
	authorizer  Authorizer
	artifacts   artifacts.Store
	dispatcher  Dispatcher
	now         func() time.Time
	random      io.Reader
	downloadTTL time.Duration
	logger      *log.Logger
}

func NewServer(repository jobs.Repository, authorizer Authorizer, store artifacts.Store, dispatcher Dispatcher) (*Server, error) {
	if repository == nil || authorizer == nil || store == nil {
		return nil, errors.New("repository, authorizer and artifact store are required")
	}
	return &Server{
		repository: repository, authorizer: authorizer, artifacts: store, dispatcher: dispatcher,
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
	IdempotencyKey string               `json:"idempotency_key"`
	JobID          string               `json:"job_id"`
	JobAccessToken string               `json:"job_access_token"`
	Input          json.RawMessage      `json:"input"`
	Materials      []contracts.Material `json:"materials,omitempty"`
	SignedEnvelope json.RawMessage      `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef  `json:"config_ref"`
	ClientVersion  string               `json:"client_version"`
}

type errorEnvelope struct {
	Error *contracts.Error `json:"error"`
}

func (s *Server) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
	if len(parts) == 2 && parts[0] == "v1" && parts[1] == "jobs" && request.URL.Path == "/v1/jobs" {
		if request.Method != http.MethodPost {
			s.writeError(response, http.StatusMethodNotAllowed, contracts.CodeInvalidRequest, "method not allowed")
			return
		}
		s.create(response, request)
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

func canonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("input must contain one JSON value")
	}
	canonical, err := json.Marshal(value)
	return canonical, err
}

func requestHash(input json.RawMessage, materials []contracts.Material, ref contracts.ConfigRef) (string, error) {
	canonical, err := json.Marshal(struct {
		Input     json.RawMessage      `json:"input"`
		Materials []contracts.Material `json:"materials"`
		ConfigRef contracts.ConfigRef  `json:"config_ref"`
	}{Input: input, Materials: materials, ConfigRef: ref})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func (s *Server) create(response http.ResponseWriter, request *http.Request) {
	var input createJobRequest
	if err := decodeOne(http.MaxBytesReader(response, request.Body, maxCreateBodyBytes), &input); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid create job JSON")
		return
	}
	if !idempotencyPattern.MatchString(input.IdempotencyKey) || len(input.SignedEnvelope) == 0 ||
		len(input.SignedEnvelope) > 256<<10 || !json.Valid(input.SignedEnvelope) ||
		input.ClientVersion == "" || len(input.ClientVersion) > 64 || !utf8.ValidString(input.ClientVersion) {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "invalid idempotency key, envelope or client version")
		return
	}
	if err := input.ConfigRef.Validate(); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, err.Error())
		return
	}
	if input.Materials == nil {
		input.Materials = []contracts.Material{}
	}
	canonicalInput, err := canonicalJSON(input.Input)
	if err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "input must be valid JSON")
		return
	}
	hash, err := requestHash(canonicalInput, input.Materials, input.ConfigRef)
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
	existing, lookupErr := s.repository.Get(request.Context(), input.JobID)
	if lookupErr == nil {
		storedHash, decodeErr := hex.DecodeString(existing.AccessTokenHash)
		if decodeErr != nil || len(storedHash) != sha256.Size || subtle.ConstantTimeCompare(tokenHash[:], storedHash) != 1 {
			s.writeError(response, http.StatusUnauthorized, contracts.CodeUnauthorized, "invalid job bearer token")
			return
		}
		if existing.IdempotencyKey != input.IdempotencyKey || existing.RequestHash != hash {
			s.writeError(response, http.StatusConflict, contracts.CodeIdempotencyConflict, "idempotency key belongs to a different request")
			return
		}
		s.writeJSON(response, http.StatusOK, contracts.CreateJobResponse{
			JobID: existing.ID, Status: existing.Status, CreatedAt: existing.CreatedAt,
			JobAccessToken: input.JobAccessToken,
		})
		return
	}
	if !errors.Is(lookupErr, jobs.ErrNotFound) {
		s.writeError(response, http.StatusServiceUnavailable, contracts.CodeTemporarilyUnavailable, "job storage unavailable")
		return
	}
	now := s.now().UTC()
	sourceIP := ""
	if host, _, err := net.SplitHostPort(request.RemoteAddr); err == nil {
		sourceIP = host
	} else {
		sourceIP = request.RemoteAddr
	}
	authorized, err := s.authorizer.AuthorizeGeneration(request.Context(), AuthorizationRequest{
		SignedEnvelope: input.SignedEnvelope, SourceIP: sourceIP,
		ConfigRef: input.ConfigRef, ClientVersion: input.ClientVersion,
	})
	if err != nil {
		normalized := contracts.NormalizeError(err)
		if normalized.Code == contracts.CodeConfigStale {
			s.writeError(response, http.StatusConflict, contracts.CodeConfigStale, "generation config is stale")
			return
		}
		status := http.StatusServiceUnavailable
		if normalized.Code == contracts.CodeForbidden || normalized.Code == contracts.CodeUnauthorized {
			status = http.StatusForbidden
		}
		s.writeError(response, status, contracts.CodeAuthorizationFailed, "new generation job was not authorized")
		return
	}
	if err := authorized.Validate(AuthorizationRequest{ConfigRef: input.ConfigRef}, now); err != nil {
		s.writeError(response, http.StatusForbidden, contracts.CodeAuthorizationFailed, "authorization result is invalid or expired")
		return
	}
	if int64(len(canonicalInput)) > authorized.Policy.MaxInputBytes {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, "input exceeds server policy")
		return
	}
	if err := contracts.ValidateMaterials(input.Materials, authorized.Policy); err != nil {
		s.writeError(response, http.StatusBadRequest, contracts.CodeInvalidRequest, err.Error())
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
		RequestHash: hash, Status: contracts.JobQueued, Input: canonicalInput, Materials: input.Materials,
		ConfigRef: input.ConfigRef, PolicySnapshot: authorized.Policy, SubmissionState: contracts.SubmissionNone,
		QuotaReservation: reservation, NextPollAt: now, Artifacts: []contracts.Artifact{},
		AccessTokenHash: hex.EncodeToString(tokenHash[:]), RetainUntil: now.Add(time.Duration(authorized.Policy.ArtifactRetentionSeconds) * time.Second),
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	record := &contracts.IdempotencyRecord{
		Principal: authorized.Principal, IdempotencyKey: input.IdempotencyKey,
		RequestHash: hash, JobID: input.JobID, CreatedAt: now,
	}
	createdJob, created, err := s.repository.Create(request.Context(), job, record)
	if err != nil {
		switch {
		case errors.Is(err, jobs.ErrIdempotencyConflict):
			s.writeError(response, http.StatusConflict, contracts.CodeIdempotencyConflict, "idempotency key belongs to a different request")
		case errors.Is(err, jobs.ErrQuotaExceeded):
			s.writeError(response, http.StatusTooManyRequests, contracts.CodeQuotaExceeded, "active generation quota exceeded")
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
