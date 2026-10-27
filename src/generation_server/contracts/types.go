// Package contracts contains the platform-independent V3 generation contracts.
// It deliberately has no AWS, billing, credential, or upstream-client dependency.
package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	ContractVersionV3 = 1
	SlicePlanSchemaV1 = 1
	VideoSchemaV1     = 1
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ConfigRef identifies one immutable V3 configuration revision.
type ConfigRef struct {
	Track           string `json:"track"`
	ParamVersion    int64  `json:"param_version"`
	ContractVersion int    `json:"contract_version"`
}

func (r ConfigRef) Validate() error {
	if r.Track != "v3" {
		return errors.New("generation jobs require config track v3")
	}
	if r.ParamVersion <= 0 {
		return errors.New("param_version must be positive")
	}
	if r.ContractVersion != ContractVersionV3 {
		return fmt.Errorf("unsupported contract_version %d", r.ContractVersion)
	}
	return nil
}

// PolicySnapshot is the immutable, non-secret server policy authorized at creation.
// Secrets and provider endpoints intentionally cannot be represented by this type.
type PolicySnapshot struct {
	Provider                 string         `json:"provider"`
	AllowedArtifactKinds     []ArtifactKind `json:"allowed_artifact_kinds"`
	MaxJobsPerPrincipal      int            `json:"max_jobs_per_principal"`
	QuotaUnits               int64          `json:"quota_units"`
	MaxActiveQuotaUnits      int64          `json:"max_active_quota_units"`
	MaxInputBytes            int64          `json:"max_input_bytes"`
	MaxMaterials             int            `json:"max_materials"`
	MaxSourceDurationMS      int64          `json:"max_source_duration_ms"`
	MaxPlanSegments          int            `json:"max_plan_segments"`
	MaxOutputDurationMS      int64          `json:"max_output_duration_ms"`
	MaxWidth                 int            `json:"max_width"`
	MaxHeight                int            `json:"max_height"`
	MaxFPS                   int            `json:"max_fps"`
	MaxArtifacts             int            `json:"max_artifacts"`
	MaxArtifactBytes         int64          `json:"max_artifact_bytes"`
	MaxSubmitAttempts        int            `json:"max_submit_attempts"`
	SubmitLeaseMS            int64          `json:"submit_lease_ms"`
	PollInitialMS            int64          `json:"poll_initial_ms"`
	PollMaxMS                int64          `json:"poll_max_ms"`
	PollLeaseMS              int64          `json:"poll_lease_ms"`
	MaxPolls                 int            `json:"max_polls"`
	ArtifactRetentionSeconds int64          `json:"artifact_retention_seconds"`
}

func (p PolicySnapshot) Validate() error {
	if !identifierPattern.MatchString(p.Provider) || strings.ToLower(p.Provider) != p.Provider {
		return errors.New("provider must be a lowercase identifier")
	}
	positive64 := map[string]int64{
		"quota_units": p.QuotaUnits, "max_active_quota_units": p.MaxActiveQuotaUnits,
		"max_input_bytes": p.MaxInputBytes, "max_source_duration_ms": p.MaxSourceDurationMS,
		"max_output_duration_ms": p.MaxOutputDurationMS, "max_artifact_bytes": p.MaxArtifactBytes,
		"submit_lease_ms": p.SubmitLeaseMS, "poll_initial_ms": p.PollInitialMS,
		"poll_max_ms": p.PollMaxMS, "poll_lease_ms": p.PollLeaseMS,
		"artifact_retention_seconds": p.ArtifactRetentionSeconds,
	}
	for name, value := range positive64 {
		if value <= 0 {
			return fmt.Errorf("%s must be positive", name)
		}
	}
	positiveInt := map[string]int{
		"max_jobs_per_principal": p.MaxJobsPerPrincipal,
		"max_materials":          p.MaxMaterials, "max_plan_segments": p.MaxPlanSegments,
		"max_width": p.MaxWidth, "max_height": p.MaxHeight, "max_fps": p.MaxFPS,
		"max_artifacts": p.MaxArtifacts, "max_submit_attempts": p.MaxSubmitAttempts,
		"max_polls": p.MaxPolls,
	}
	for name, value := range positiveInt {
		if value <= 0 {
			return fmt.Errorf("%s must be positive", name)
		}
	}
	if len(p.AllowedArtifactKinds) == 0 {
		return errors.New("allowed_artifact_kinds must not be empty")
	}
	seenKinds := make(map[ArtifactKind]struct{}, len(p.AllowedArtifactKinds))
	for _, kind := range p.AllowedArtifactKinds {
		if !kind.Valid() {
			return errors.New("allowed_artifact_kinds contains an unsupported kind")
		}
		if _, exists := seenKinds[kind]; exists {
			return errors.New("allowed_artifact_kinds contains a duplicate kind")
		}
		seenKinds[kind] = struct{}{}
	}
	if p.QuotaUnits > p.MaxActiveQuotaUnits {
		return errors.New("quota_units exceeds max_active_quota_units")
	}
	if p.PollInitialMS > p.PollMaxMS {
		return errors.New("poll_initial_ms exceeds poll_max_ms")
	}
	if p.MaxWidth > 16384 || p.MaxHeight > 16384 || p.MaxFPS > 1000 {
		return errors.New("unreasonable output resource policy")
	}
	if p.MaxPlanSegments > 100000 || p.MaxMaterials > 10000 || p.MaxArtifacts > 1000 {
		return errors.New("unreasonable collection policy")
	}
	if p.MaxInputBytes > 1<<30 || p.MaxArtifactBytes > 1<<40 {
		return errors.New("unreasonable byte limit policy")
	}
	// These server-side ceilings also keep every time.Duration conversion and
	// expiry calculation far away from integer overflow.
	if p.MaxSourceDurationMS > 7*24*60*60*1000 || p.MaxOutputDurationMS > 7*24*60*60*1000 {
		return errors.New("media duration policy exceeds seven days")
	}
	if p.SubmitLeaseMS > 24*60*60*1000 || p.PollInitialMS > 24*60*60*1000 ||
		p.PollMaxMS > 24*60*60*1000 || p.PollLeaseMS > 24*60*60*1000 {
		return errors.New("worker timing policy exceeds one day")
	}
	if p.MaxSubmitAttempts > 1000 || p.MaxPolls > 100000 {
		return errors.New("unreasonable worker attempt policy")
	}
	if p.MaxActiveQuotaUnits > 1_000_000_000_000 {
		return errors.New("unreasonable active quota policy")
	}
	if p.ArtifactRetentionSeconds > 366*24*60*60 {
		return errors.New("artifact retention exceeds one year")
	}
	return nil
}

func (p PolicySnapshot) AllowsArtifact(kind ArtifactKind) bool {
	if !kind.Valid() {
		return false
	}
	for _, allowed := range p.AllowedArtifactKinds {
		if kind == allowed {
			return true
		}
	}
	return false
}

// Material carries a client-declared duration hint used for admission input
// shaping, not proof of actual media duration. Server-side SlicePlan validation
// must use MaterialDurationProber instead. Paths and URLs stay outside the job.
type Material struct {
	ID         string `json:"id"`
	DurationMS int64  `json:"duration_ms"`
}

func ValidateMaterials(materials []Material, p PolicySnapshot) error {
	if len(materials) > p.MaxMaterials {
		return errors.New("material count exceeds policy")
	}
	seen := make(map[string]struct{}, len(materials))
	for _, material := range materials {
		if !identifierPattern.MatchString(material.ID) {
			return fmt.Errorf("invalid material id %q", material.ID)
		}
		if _, ok := seen[material.ID]; ok {
			return fmt.Errorf("duplicate material id %q", material.ID)
		}
		seen[material.ID] = struct{}{}
		if material.DurationMS <= 0 || material.DurationMS > p.MaxSourceDurationMS {
			return fmt.Errorf("material %q duration is outside policy", material.ID)
		}
	}
	return nil
}

func ValidIdentifier(value string) bool { return identifierPattern.MatchString(value) }

type JobStatus string

const (
	JobQueued          JobStatus = "queued"
	JobSubmitting      JobStatus = "submitting"
	JobRunning         JobStatus = "running"
	JobCancelRequested JobStatus = "cancel_requested"
	JobNeedsReview     JobStatus = "needs_review"
	JobSucceeded       JobStatus = "succeeded"
	JobFailed          JobStatus = "failed"
	JobCancelled       JobStatus = "cancelled"
)

func (s JobStatus) Terminal() bool {
	return s == JobSucceeded || s == JobFailed || s == JobCancelled
}

func (s JobStatus) Active() bool {
	return s == JobQueued || s == JobSubmitting || s == JobRunning || s == JobCancelRequested
}

func (s JobStatus) Valid() bool {
	return s.Active() || s.Terminal() || s == JobNeedsReview
}

type SubmissionState string

const (
	SubmissionNone        SubmissionState = "none"
	SubmissionInFlight    SubmissionState = "in_flight"
	SubmissionNotAccepted SubmissionState = "not_accepted"
	SubmissionAccepted    SubmissionState = "accepted"
	SubmissionUnknown     SubmissionState = "unknown"
)

type QuotaState string

const (
	QuotaReserved QuotaState = "reserved"
	QuotaConsumed QuotaState = "consumed"
	QuotaReleased QuotaState = "released"
)

type QuotaReservation struct {
	ID        string     `json:"id"`
	Principal string     `json:"principal"`
	JobID     string     `json:"job_id"`
	Units     int64      `json:"units"`
	Limit     int64      `json:"limit"`
	State     QuotaState `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type IdempotencyRecord struct {
	Principal      string    `json:"principal"`
	IdempotencyKey string    `json:"idempotency_key"`
	RequestHash    string    `json:"request_hash"`
	JobID          string    `json:"job_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type ArtifactKind string

const (
	ArtifactVideo     ArtifactKind = "video"
	ArtifactSlicePlan ArtifactKind = "slice_plan"
)

func (k ArtifactKind) Valid() bool { return k == ArtifactVideo || k == ArtifactSlicePlan }

// Artifact is persisted with the private storage key. API responses use ArtifactView
// so storage keys and other server internals are never exposed.
type Artifact struct {
	ID            string       `json:"id"`
	Kind          ArtifactKind `json:"kind"`
	SchemaVersion int          `json:"schema_version"`
	Size          int64        `json:"size"`
	SHA256        string       `json:"sha256"`
	StorageKey    string       `json:"storage_key"`
	ExpiresAt     time.Time    `json:"expires_at"`
}

type JobError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Job is the server persistence model. AccessTokenHash contains a SHA-256 hash,
// never the bearer token. Use View for all external responses.
type Job struct {
	ID                string           `json:"id"`
	Principal         string           `json:"principal"`
	IdempotencyKey    string           `json:"idempotency_key"`
	RequestHash       string           `json:"request_hash"`
	Status            JobStatus        `json:"status"`
	Input             json.RawMessage  `json:"input"`
	Materials         []Material       `json:"materials"`
	ConfigRef         ConfigRef        `json:"config_ref"`
	PolicySnapshot    PolicySnapshot   `json:"policy_snapshot"`
	ProviderRef       string           `json:"provider_ref,omitempty"`
	SubmissionState   SubmissionState  `json:"submission_state"`
	QuotaReservation  QuotaReservation `json:"quota_reservation"`
	NextPollAt        time.Time        `json:"next_poll_at"`
	LeaseID           string           `json:"lease_id,omitempty"`
	LeaseUntil        time.Time        `json:"lease_until,omitempty"`
	SubmitAttempts    int              `json:"submit_attempts"`
	PollAttempts      int              `json:"poll_attempts"`
	Artifacts         []Artifact       `json:"artifacts"`
	AccessTokenHash   string           `json:"access_token_hash"`
	CancelRequestedAt *time.Time       `json:"cancel_requested_at,omitempty"`
	RetainUntil       time.Time        `json:"retain_until"`
	LastError         *JobError        `json:"last_error,omitempty"`
	Version           int64            `json:"version"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

type ArtifactView struct {
	ID            string       `json:"id"`
	Kind          ArtifactKind `json:"kind"`
	SchemaVersion int          `json:"schema_version"`
	Size          int64        `json:"size"`
	SHA256        string       `json:"sha256"`
	ExpiresAt     time.Time    `json:"expires_at"`
}

type JobView struct {
	ID              string         `json:"id"`
	Status          JobStatus      `json:"status"`
	ConfigRef       ConfigRef      `json:"config_ref"`
	Artifacts       []ArtifactView `json:"artifacts"`
	CancelRequested bool           `json:"cancel_requested"`
	LastError       *JobError      `json:"last_error,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

func (j *Job) View() JobView {
	view := JobView{
		ID: j.ID, Status: j.Status, ConfigRef: j.ConfigRef,
		CancelRequested: j.CancelRequestedAt != nil, LastError: j.LastError,
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
		Artifacts: make([]ArtifactView, 0, len(j.Artifacts)),
	}
	for _, artifact := range j.Artifacts {
		view.Artifacts = append(view.Artifacts, ArtifactView{
			ID: artifact.ID, Kind: artifact.Kind, SchemaVersion: artifact.SchemaVersion,
			Size: artifact.Size, SHA256: artifact.SHA256, ExpiresAt: artifact.ExpiresAt,
		})
	}
	return view
}

type CreateJobResponse struct {
	JobID          string    `json:"job_id"`
	Status         JobStatus `json:"status"`
	JobAccessToken string    `json:"job_access_token,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type DownloadAuthorization struct {
	URL       string       `json:"url"`
	ExpiresAt time.Time    `json:"expires_at"`
	Artifact  ArtifactView `json:"artifact"`
}
