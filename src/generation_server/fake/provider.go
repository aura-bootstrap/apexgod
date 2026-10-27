// Package fake is an importable, secret-free Provider implementation for local
// development and contract tests. It supports immediate/pending, video/plan,
// cancellation, normalized errors and upstream idempotency.
package fake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"

	"fengshen-slicer/generation_server/contracts"
)

type Config struct {
	Name                  string
	PendingPolls          int
	SubmitPending         bool // pending submit with no additional pending Status responses
	ArtifactKind          contracts.ArtifactKind
	ArtifactSchemaVersion int
	ArtifactData          []byte
	ArtifactSize          int64  // zero means the actual size; non-zero can test mismatches
	ArtifactSHA256        string // empty means the actual digest; non-zero can test mismatches
	SubmitErrors          []*contracts.Error
	StatusErrors          []*contracts.Error
	FinalError            *contracts.Error
	CancelSupported       bool
	CancelError           *contracts.Error
	// ActualMaterialDurations models measurements made inside the trusted fake
	// provider boundary; they are never copied from client SubmitRequest values.
	ActualMaterialDurations map[string]int64
}

type remote struct {
	ref          string
	request      contracts.SubmitRequest
	pendingPolls int
	cancelled    bool
}

type Stats struct {
	SubmitCalls int
	StatusCalls int
	CancelCalls int
	ProbeCalls  int
	RemoteCount int
}

type Provider struct {
	mu            sync.Mutex
	config        Config
	sequence      int
	byIdempotency map[string]*remote
	byRef         map[string]*remote
	submitCalls   int
	statusCalls   int
	cancelCalls   int
	probeCalls    int
}

func New(config Config) *Provider {
	if config.Name == "" {
		config.Name = "fake"
	}
	if config.ArtifactKind == "" {
		config.ArtifactKind = contracts.ArtifactVideo
	}
	if config.ArtifactSchemaVersion == 0 {
		config.ArtifactSchemaVersion = contracts.VideoSchemaV1
	}
	if config.ArtifactData == nil {
		config.ArtifactData = []byte("fake-v3-video")
	}
	if config.ArtifactSize == 0 {
		config.ArtifactSize = int64(len(config.ArtifactData))
	}
	if config.ArtifactSHA256 == "" {
		digest := sha256.Sum256(config.ArtifactData)
		config.ArtifactSHA256 = hex.EncodeToString(digest[:])
	}
	config.ArtifactData = append([]byte(nil), config.ArtifactData...)
	if config.ActualMaterialDurations != nil {
		durations := make(map[string]int64, len(config.ActualMaterialDurations))
		for id, duration := range config.ActualMaterialDurations {
			durations[id] = duration
		}
		config.ActualMaterialDurations = durations
	}
	return &Provider{
		config: config, byIdempotency: make(map[string]*remote), byRef: make(map[string]*remote),
	}
}

func NewVideoImmediate(data []byte) *Provider {
	return New(Config{ArtifactKind: contracts.ArtifactVideo, ArtifactData: data})
}

func NewVideoPending(data []byte, pendingPolls int) *Provider {
	return New(Config{ArtifactKind: contracts.ArtifactVideo, ArtifactData: data, PendingPolls: pendingPolls})
}

func NewSlicePlanImmediate(data []byte) *Provider {
	return New(Config{
		ArtifactKind: contracts.ArtifactSlicePlan, ArtifactSchemaVersion: contracts.SlicePlanSchemaV1,
		ArtifactData: data, PendingPolls: 0,
		ActualMaterialDurations: map[string]int64{"source": 5000},
	})
}

func (p *Provider) Descriptor(context.Context) (contracts.ProviderDescriptor, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return contracts.ProviderDescriptor{
		Name:          p.config.Name,
		Capabilities:  []contracts.ArtifactKind{contracts.ArtifactVideo, contracts.ArtifactSlicePlan},
		MaxInputBytes: 1 << 30, MaxMaterials: 10000, SupportsCancel: p.config.CancelSupported,
	}, nil
}

func (p *Provider) Submit(_ context.Context, request contracts.SubmitRequest) (contracts.SubmitResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.submitCalls++
	if request.JobID == "" || request.IdempotencyKey == "" {
		return contracts.SubmitResult{}, contracts.NewError(contracts.CodeInvalidRequest, "job and idempotency key are required")
	}
	if existing := p.byIdempotency[request.IdempotencyKey]; existing != nil {
		return p.resultLocked(existing)
	}
	call := p.submitCalls
	if call <= len(p.config.SubmitErrors) && p.config.SubmitErrors[call-1] != nil {
		return contracts.SubmitResult{}, cloneError(p.config.SubmitErrors[call-1])
	}
	p.sequence++
	remote := &remote{
		ref: fmt.Sprintf("fake-%08d", p.sequence), request: request,
		pendingPolls: p.config.PendingPolls,
	}
	p.byIdempotency[request.IdempotencyKey] = remote
	p.byRef[remote.ref] = remote
	return p.resultLocked(remote)
}

func (p *Provider) Status(_ context.Context, providerRef string) (contracts.StatusResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statusCalls++
	remote := p.byRef[providerRef]
	if remote == nil {
		return contracts.StatusResult{}, contracts.NewError(contracts.CodeNotFound, "fake upstream reference not found")
	}
	call := p.statusCalls
	if call <= len(p.config.StatusErrors) && p.config.StatusErrors[call-1] != nil {
		return contracts.StatusResult{}, cloneError(p.config.StatusErrors[call-1])
	}
	if remote.cancelled {
		return contracts.StatusResult{Outcome: contracts.StatusCancelled}, nil
	}
	if remote.pendingPolls > 0 {
		remote.pendingPolls--
		return contracts.StatusResult{Outcome: contracts.StatusPending}, nil
	}
	if p.config.FinalError != nil {
		return contracts.StatusResult{Outcome: contracts.StatusFailed, Error: cloneError(p.config.FinalError)}, nil
	}
	return contracts.StatusResult{Outcome: contracts.StatusSucceeded, Artifacts: p.artifactsLocked()}, nil
}

func (p *Provider) Cancel(_ context.Context, providerRef string) (contracts.CancelResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancelCalls++
	if p.config.CancelError != nil {
		return contracts.CancelResult{}, cloneError(p.config.CancelError)
	}
	remote := p.byRef[providerRef]
	if remote == nil {
		return contracts.CancelResult{}, contracts.NewError(contracts.CodeNotFound, "fake upstream reference not found")
	}
	if !p.config.CancelSupported {
		return contracts.CancelResult{Supported: false}, nil
	}
	remote.cancelled = true
	return contracts.CancelResult{Supported: true, Cancelled: true}, nil
}

func (p *Provider) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Stats{
		SubmitCalls: p.submitCalls, StatusCalls: p.statusCalls,
		CancelCalls: p.cancelCalls, ProbeCalls: p.probeCalls, RemoteCount: len(p.byRef),
	}
}

func (p *Provider) resultLocked(remote *remote) (contracts.SubmitResult, error) {
	if remote.request.JobID == "" {
		return contracts.SubmitResult{}, errors.New("fake remote has no job")
	}
	if p.config.PendingPolls > 0 || p.config.SubmitPending {
		return contracts.SubmitResult{Outcome: contracts.SubmitPending, ProviderRef: remote.ref}, nil
	}
	return contracts.SubmitResult{Outcome: contracts.SubmitSucceeded, ProviderRef: remote.ref, Artifacts: p.artifactsLocked()}, nil
}

func (p *Provider) artifactsLocked() []contracts.ArtifactSource {
	return []contracts.ArtifactSource{{
		SourceID: "fake-artifact-1", Kind: p.config.ArtifactKind,
		SchemaVersion: p.config.ArtifactSchemaVersion, Size: p.config.ArtifactSize,
		SHA256:  p.config.ArtifactSHA256,
		Content: io.NopCloser(bytes.NewReader(append([]byte(nil), p.config.ArtifactData...))),
	}}
}

func (p *Provider) ProbeMaterialDurations(_ context.Context, request contracts.MaterialProbeRequest) (map[string]int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.probeCalls++
	remote := p.byRef[request.ProviderRef]
	if remote == nil || request.JobID == "" || remote.request.JobID != request.JobID {
		return nil, contracts.NewError(contracts.CodeNotFound, "fake probe upstream reference not found")
	}
	if len(request.MaterialIDs) == 0 {
		return nil, contracts.NewError(contracts.CodeInvalidRequest, "fake probe material ids are required")
	}
	actual := make(map[string]int64, len(request.MaterialIDs))
	for _, id := range request.MaterialIDs {
		duration, ok := p.config.ActualMaterialDurations[id]
		if !ok {
			return nil, contracts.NewError(contracts.CodeNotFound, "fake provider has no trusted duration measurement")
		}
		actual[id] = duration
	}
	return actual, nil
}

func cloneError(err *contracts.Error) *contracts.Error {
	if err == nil {
		return nil
	}
	copy := *err
	copy.Cause = nil
	return &copy
}

var _ contracts.Provider = (*Provider)(nil)
var _ contracts.MaterialDurationProber = (*Provider)(nil)
