package contracts

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

type ProviderDescriptor struct {
	Name           string         `json:"name"`
	Capabilities   []ArtifactKind `json:"capabilities"`
	MaxInputBytes  int64          `json:"max_input_bytes"`
	MaxMaterials   int            `json:"max_materials"`
	SupportsCancel bool           `json:"supports_cancel"`
}

type SubmitRequest struct {
	JobID          string          `json:"job_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	Attempt        int             `json:"attempt"`
	Input          json.RawMessage `json:"input"`
	Materials      []Material      `json:"materials,omitempty"`
	Policy         PolicySnapshot  `json:"policy"`
}

type SubmitOutcome string

const (
	SubmitPending   SubmitOutcome = "pending"
	SubmitSucceeded SubmitOutcome = "succeeded"
)

type SubmitResult struct {
	Outcome     SubmitOutcome    `json:"outcome"`
	ProviderRef string           `json:"provider_ref,omitempty"`
	Artifacts   []ArtifactSource `json:"-"`
}

type StatusOutcome string

const (
	StatusPending   StatusOutcome = "pending"
	StatusSucceeded StatusOutcome = "succeeded"
	StatusFailed    StatusOutcome = "failed"
	StatusCancelled StatusOutcome = "cancelled"
)

type StatusResult struct {
	Outcome   StatusOutcome    `json:"outcome"`
	Artifacts []ArtifactSource `json:"-"`
	Usage     *ProviderUsage   `json:"usage,omitempty"`
	Error     *Error           `json:"error,omitempty"`
}

type CancelResult struct {
	Supported bool `json:"supported"`
	Cancelled bool `json:"cancelled"`
}

// ArtifactSource is an adapter-owned stream plus declared integrity metadata.
// The worker bounds, hashes, validates and privately persists it before publishing.
type ArtifactSource struct {
	SourceID      string
	Kind          ArtifactKind
	SchemaVersion int
	Size          int64
	SHA256        string
	Content       io.ReadCloser
	OpenedAt      time.Time
}

// MaterialProbeRequest contains identifiers only. In particular, client-declared
// duration_ms values are deliberately absent from the trusted probing boundary.
type MaterialProbeRequest struct {
	JobID       string
	ProviderRef string
	MaterialIDs []string
}

// MaterialDurationProber is implemented only by server-controlled providers that
// can establish actual source-media durations from their own trusted boundary.
// Slice-plan workers must not fall back to SubmitRequest.Materials.DurationMS.
type MaterialDurationProber interface {
	ProbeMaterialDurations(context.Context, MaterialProbeRequest) (map[string]int64, error)
}

// Provider hides all upstream raw DTOs, credentials and endpoint details.
type Provider interface {
	Descriptor(context.Context) (ProviderDescriptor, error)
	Submit(context.Context, SubmitRequest) (SubmitResult, error)
	Status(context.Context, string) (StatusResult, error)
	Cancel(context.Context, string) (CancelResult, error)
}
