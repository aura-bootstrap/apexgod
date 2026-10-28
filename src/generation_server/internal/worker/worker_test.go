package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/fake"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/provider"
	"fengshen-slicer/generation_server/sliceplan"
)

func workerPolicy() contracts.PolicySnapshot {
	return contracts.PolicySnapshot{
		Provider: "fake", AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxJobsPerPrincipal: 10, QuotaUnits: 3, MaxActiveQuotaUnits: 9, MaxInputBytes: 4096,
		MaxOutputDurationMS: 10000, MaxWidth: 128, MaxHeight: 128, MaxFPS: 30,
		MaxArtifacts: 3, MaxArtifactBytes: 1 << 20, MaxRefinementAttempts: 2, RefineLeaseMS: 50,
		MaxSubmitAttempts: 2, SubmitLeaseMS: 50, PollInitialMS: 10, PollMaxMS: 40, PollLeaseMS: 50,
		MaxPolls: 3, ArtifactRetentionSeconds: 3600,
	}
}

func workerExecutionSnapshot() contracts.ExecutionSnapshot {
	return contracts.ExecutionSnapshot{
		Template: contracts.TemplateSnapshot{
			ID: "template-1", Version: 1, Name: "正脸模板",
			VisualRequirement: "原始画面", CameraRequirement: "原始运镜", DialogueText: "原始台词",
		},
		DeepSeek: contracts.ProviderExecutionConfig{
			URL: "https://deepseek.example/v1/chat/completions", Model: contracts.DeepSeekModel,
			SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek",
		},
		MiniMax: contracts.ProviderExecutionConfig{
			URL: "https://minimax.example/v2", Model: contracts.MiniMaxModel,
			SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax",
		},
	}
}

type workerRefiner struct {
	mu       sync.Mutex
	calls    int
	requests []contracts.RefineRequest
	results  []contracts.RefineResult
	errors   []*contracts.Error
	onCall   func(int)
}

func (r *workerRefiner) Refine(_ context.Context, request contracts.RefineRequest) (contracts.RefineResult, error) {
	r.mu.Lock()
	r.calls++
	call := r.calls
	r.requests = append(r.requests, request)
	var result contracts.RefineResult
	if call <= len(r.results) {
		result = r.results[call-1]
	}
	var err *contracts.Error
	if call <= len(r.errors) {
		err = r.errors[call-1]
	}
	onCall := r.onCall
	r.mu.Unlock()
	if onCall != nil {
		onCall(call)
	}
	if err != nil {
		return contracts.RefineResult{}, err
	}
	if result.RefinedVisual == "" {
		result = contracts.RefineResult{RefinedVisual: "微调画面", RefinedDialogue: "微调台词", UpstreamRequestID: "refine-request-1"}
	}
	return result, nil
}

func (r *workerRefiner) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

type workerFixture struct {
	repository *jobs.MemoryRepository
	store      artifacts.Store
	memory     *artifacts.MemoryStore
	refiner    *workerRefiner
	engine     *Worker
	jobID      string
	now        time.Time
}

func newWorkerFixture(t *testing.T, implementation contracts.Provider, store artifacts.Store, changes ...func(*contracts.PolicySnapshot)) *workerFixture {
	t.Helper()
	policy := workerPolicy()
	for _, change := range changes {
		change(&policy)
	}
	repository := jobs.NewMemoryRepository()
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	input, err := json.Marshal(contracts.PortraitVideoInput{
		Image:      contracts.ImageRef{ImageID: "image-worker", SHA256: strings.Repeat("a", 64)},
		TemplateID: "template-1", TemplateVersion: 1, Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	})
	if err != nil {
		t.Fatal(err)
	}
	job := &contracts.Job{
		ID: "job-1", Principal: "principal", IdempotencyKey: "idempotency", RequestHash: "request-hash",
		Status: contracts.JobQueued, Input: input,
		Materials: []contracts.Material{},
		ConfigRef: contracts.ConfigRef{Track: "v3", ParamVersion: 1, ContractVersion: 2}, PolicySnapshot: policy,
		ExecutionSnapshot: workerExecutionSnapshot(),
		SubmissionState:   contracts.SubmissionNone, NextPollAt: now,
		QuotaReservation: contracts.QuotaReservation{
			ID: "reservation-1", Principal: "principal", JobID: "job-1", Units: policy.QuotaUnits,
			Limit: policy.MaxActiveQuotaUnits, State: contracts.QuotaReserved, CreatedAt: now, UpdatedAt: now,
		},
		Artifacts: []contracts.Artifact{}, AccessTokenHash: strings.Repeat("ab", 32),
		RetainUntil: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	record := &contracts.IdempotencyRecord{Principal: job.Principal, IdempotencyKey: job.IdempotencyKey, RequestHash: job.RequestHash, JobID: job.ID, CreatedAt: now}
	image := &contracts.ImageValidation{
		ImageID: "image-worker", Principal: job.Principal, StorageKey: "images/image-worker/source",
		SHA256: strings.Repeat("a", 64), Size: 1, Status: contracts.ImageUploaded, ConfigRef: job.ConfigRef,
		ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute), Version: 1,
	}
	if err := repository.CreateImage(context.Background(), image); err != nil {
		t.Fatal(err)
	}
	validated := *image
	validated.Status = contracts.ImageValidated
	validated.Version = 2
	if err := repository.SaveImage(context.Background(), 1, &validated); err != nil {
		t.Fatal(err)
	}
	if _, created, err := repository.Create(context.Background(), job, record, &validated); err != nil || !created {
		t.Fatalf("create fixture: created=%v err=%v", created, err)
	}
	registry := provider.NewRegistry()
	if err := registry.Register("fake", implementation); err != nil {
		t.Fatal(err)
	}
	memory := artifacts.NewMemoryStore()
	if store == nil {
		store = memory
	}
	refiner := &workerRefiner{}
	engine, err := New(repository, registry, store, func(contracts.ExecutionSnapshot) (contracts.TextRefiner, error) {
		return refiner, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture := &workerFixture{repository: repository, store: store, memory: memory, refiner: refiner, engine: engine, jobID: job.ID, now: now}
	engine.SetClockAndRandom(func() time.Time { return fixture.now }, nil)
	return fixture
}

func (f *workerFixture) run() error                     { return f.engine.Process(context.Background(), f.jobID) }
func (f *workerFixture) advance(duration time.Duration) { f.now = f.now.Add(duration) }

func persistWorkerRefinement(t *testing.T, fixture *workerFixture) *contracts.RefinementResult {
	t.Helper()
	job := fixture.job(t)
	refinementValue, err := contracts.NewRefinementResult(job.ExecutionSnapshot.Template, contracts.RefineResult{
		RefinedVisual: "已持久化画面", RefinedDialogue: "已持久化台词", UpstreamRequestID: "persisted-refine",
	}, fixture.now)
	if err != nil {
		t.Fatal(err)
	}
	refinement := &refinementValue
	if _, err := jobs.Mutate(context.Background(), fixture.repository, fixture.jobID, fixture.now, func(job *contracts.Job) error {
		job.Status = contracts.JobRefining
		job.RefinementAttempts = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Mutate(context.Background(), fixture.repository, fixture.jobID, fixture.now, func(job *contracts.Job) error {
		job.Refinement = refinement
		job.NextPollAt = fixture.now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return refinement
}

func (f *workerFixture) job(t *testing.T) *contracts.Job {
	t.Helper()
	job, err := f.repository.Get(context.Background(), f.jobID)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

type refinementSaveFailureRepository struct {
	jobs.Repository
	beforeCommit bool
	afterCommit  bool
	failures     int
}

func (r *refinementSaveFailureRepository) Save(ctx context.Context, expectedVersion int64, job *contracts.Job) error {
	if job.Status != contracts.JobRefining || job.Refinement == nil || r.failures == 0 {
		return r.Repository.Save(ctx, expectedVersion, job)
	}
	r.failures--
	if r.beforeCommit {
		return errors.New("refinement database write failed")
	}
	if err := r.Repository.Save(ctx, expectedVersion, job); err != nil {
		return err
	}
	if r.afterCommit {
		return errors.New("refinement database acknowledgement lost")
	}
	return nil
}

func TestRefinementPersistenceFailureBlocksMiniMaxAndRecovers(t *testing.T) {
	for _, test := range []struct {
		name              string
		beforeCommit      bool
		afterCommit       bool
		expectPersisted   bool
		expectedRefineRun int
	}{
		{name: "write rejected", beforeCommit: true, expectedRefineRun: 2},
		{name: "acknowledgement lost", afterCommit: true, expectPersisted: true, expectedRefineRun: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			implementation := fake.NewVideoImmediate([]byte("video"))
			fixture := newWorkerFixture(t, implementation, nil)
			repository := &refinementSaveFailureRepository{
				Repository: fixture.repository, beforeCommit: test.beforeCommit, afterCommit: test.afterCommit, failures: 1,
			}
			fixture.engine.repository = repository
			if err := fixture.run(); err == nil {
				t.Fatal("refinement persistence failure was not returned")
			}
			job := fixture.job(t)
			if job.Status != contracts.JobRefining || (job.Refinement != nil) != test.expectPersisted || job.RefinementAttempts != 1 {
				t.Fatalf("refinement persistence failure state = %#v", job)
			}
			if implementation.Stats().SubmitCalls != 0 {
				t.Fatal("MiniMax was called before the refinement database result was known")
			}
			if !test.expectPersisted {
				fixture.advance(51 * time.Millisecond)
			}
			if err := fixture.run(); err != nil {
				t.Fatal(err)
			}
			job = fixture.job(t)
			if job.Status != contracts.JobSucceeded || job.Refinement == nil {
				t.Fatalf("refinement recovery did not complete: %#v", job)
			}
			if fixture.refiner.Calls() != test.expectedRefineRun || implementation.Stats().SubmitCalls != 1 {
				t.Fatalf("recovery calls: refine=%d submit=%d", fixture.refiner.Calls(), implementation.Stats().SubmitCalls)
			}
		})
	}
}

func TestRefinementRetryBoundsAndPermanentFailure(t *testing.T) {
	temporary := func() *contracts.Error {
		return &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "temporary DeepSeek failure", Retryable: true}
	}
	t.Run("temporary error retries then succeeds", func(t *testing.T) {
		implementation := fake.NewVideoImmediate([]byte("video"))
		fixture := newWorkerFixture(t, implementation, nil)
		fixture.refiner.errors = []*contracts.Error{temporary(), nil}
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobRefining || job.RefinementAttempts != 1 || job.LastError == nil {
			t.Fatalf("temporary refinement retry = %#v", job)
		}
		if implementation.Stats().SubmitCalls != 0 {
			t.Fatal("failed DeepSeek attempt reached MiniMax")
		}
		fixture.advance(40 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobSucceeded || job.RefinementAttempts != 2 {
			t.Fatalf("refinement retry did not succeed: %#v", job)
		}
		if fixture.refiner.Calls() != 2 || implementation.Stats().SubmitCalls != 1 {
			t.Fatal("successful refinement retry made an unexpected upstream call")
		}
	})
	t.Run("temporary retry bound releases quota", func(t *testing.T) {
		implementation := fake.NewVideoImmediate([]byte("video"))
		fixture := newWorkerFixture(t, implementation, nil)
		fixture.refiner.errors = []*contracts.Error{temporary(), temporary()}
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		fixture.advance(40 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		job := fixture.job(t)
		if job.Status != contracts.JobFailed || job.RefinementAttempts != 2 || job.QuotaReservation.State != contracts.QuotaReleased {
			t.Fatalf("exhausted refinement retries = %#v", job)
		}
		if fixture.refiner.Calls() != 2 || implementation.Stats().SubmitCalls != 0 || fixture.repository.ReservedUnits("principal") != 0 {
			t.Fatal("DeepSeek retry bound or MiniMax zero-call guarantee failed")
		}
		fixture.advance(time.Hour)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if fixture.refiner.Calls() != 2 || implementation.Stats().SubmitCalls != 0 {
			t.Fatal("terminal refinement failure retried an upstream call")
		}
	})
	t.Run("permanent failure does not retry", func(t *testing.T) {
		implementation := fake.NewVideoImmediate([]byte("video"))
		fixture := newWorkerFixture(t, implementation, nil)
		fixture.refiner.errors = []*contracts.Error{{Code: contracts.CodeProviderFailure, Message: "invalid DeepSeek response"}}
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		job := fixture.job(t)
		if job.Status != contracts.JobFailed || job.RefinementAttempts != 1 || job.QuotaReservation.State != contracts.QuotaReleased {
			t.Fatalf("permanent refinement failure = %#v", job)
		}
		if fixture.refiner.Calls() != 1 || implementation.Stats().SubmitCalls != 0 {
			t.Fatal("permanent DeepSeek failure reached MiniMax or retried")
		}
	})
}

func TestCancellationDuringRefinementNeverSubmits(t *testing.T) {
	implementation := fake.NewVideoImmediate([]byte("video"))
	fixture := newWorkerFixture(t, implementation, nil)
	fixture.refiner.onCall = func(int) {
		if _, err := jobs.RequestCancel(context.Background(), fixture.repository, fixture.jobID, fixture.now); err != nil {
			t.Fatal(err)
		}
	}
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobCancelled || job.Refinement != nil || job.QuotaReservation.State != contracts.QuotaReleased {
		t.Fatalf("cancellation during refinement = %#v", job)
	}
	if implementation.Stats().SubmitCalls != 0 {
		t.Fatal("cancellation during DeepSeek refinement reached MiniMax")
	}
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if fixture.refiner.Calls() != 1 {
		t.Fatal("cancelled refinement was delivered to DeepSeek again")
	}
}

func TestRefinementLeaseLossDoesNotOverwriteOrSubmit(t *testing.T) {
	implementation := fake.NewVideoImmediate([]byte("video"))
	fixture := newWorkerFixture(t, implementation, nil)
	fixture.refiner.onCall = func(int) {
		if _, err := jobs.Mutate(context.Background(), fixture.repository, fixture.jobID, fixture.now, func(job *contracts.Job) error {
			job.LeaseID = "other-worker"
			job.LeaseUntil = fixture.now.Add(time.Hour)
			job.NextPollAt = job.LeaseUntil
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fixture.run(); !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("refinement lease loss error = %v", err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobRefining || job.LeaseID != "other-worker" || job.Refinement != nil {
		t.Fatalf("stale worker overwrote refinement state: %#v", job)
	}
	if implementation.Stats().SubmitCalls != 0 {
		t.Fatal("stale refining worker called MiniMax")
	}
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if fixture.refiner.Calls() != 1 {
		t.Fatal("active replacement lease did not suppress duplicate DeepSeek work")
	}
}

func TestPersistedRefinementSurvivesWorkerRestartAndDuplicateDelivery(t *testing.T) {
	implementation := fake.New(fake.Config{SubmitPending: true})
	fixture := newWorkerFixture(t, implementation, nil)
	persisted := persistWorkerRefinement(t, fixture)
	registry := provider.NewRegistry()
	if err := registry.Register("fake", implementation); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(fixture.repository, registry, fixture.store, func(contracts.ExecutionSnapshot) (contracts.TextRefiner, error) {
		return fixture.refiner, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetClockAndRandom(func() time.Time { return fixture.now }, nil)
	fixture.engine = restarted
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobRunning || job.Refinement == nil || *job.Refinement != *persisted || job.RefinementAttempts != 1 {
		t.Fatalf("worker restart did not reuse refinement: %#v", job)
	}
	if fixture.refiner.Calls() != 0 || implementation.Stats().SubmitCalls != 1 {
		t.Fatal("worker restart repeated DeepSeek or MiniMax submission")
	}
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if implementation.Stats().StatusCalls != 0 {
		t.Fatal("duplicate queue delivery polled before its schedule")
	}
	fixture.advance(10 * time.Millisecond)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobSucceeded {
		t.Fatalf("accepted provider reference did not recover through polling: %#v", job)
	}
	stats := implementation.Stats()
	if stats.SubmitCalls != 1 || stats.StatusCalls != 1 || stats.RemoteCount != 1 || fixture.refiner.Calls() != 0 {
		t.Fatalf("duplicate delivery repeated upstream work: stats=%#v refine=%d", stats, fixture.refiner.Calls())
	}
}

func TestImmediateVideoAndDuplicateQueueDelivery(t *testing.T) {
	content := []byte("immediate-private-video")
	implementation := fake.NewVideoImmediate(content)
	fixture := newWorkerFixture(t, implementation, nil)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 || job.QuotaReservation.State != contracts.QuotaConsumed {
		t.Fatalf("immediate result = %#v", job)
	}
	artifact := job.Artifacts[0]
	digest := sha256.Sum256(content)
	if artifact.Kind != contracts.ArtifactVideo || artifact.Size != int64(len(content)) || artifact.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("artifact metadata = %#v", artifact)
	}
	authorized, err := fixture.memory.PresignGet(context.Background(), artifact.StorageKey, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := fixture.memory.OpenURL(authorized)
	if err != nil || !bytes.Equal(opened, content) {
		t.Fatalf("private artifact content = %q, %v", opened, err)
	}
	for index := 0; index < 3; index++ {
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
	}
	stats := implementation.Stats()
	if stats.SubmitCalls != 1 || stats.RemoteCount != 1 {
		t.Fatalf("duplicate delivery resubmitted: %#v", stats)
	}
	if reserved := fixture.repository.ReservedUnits("principal"); reserved != 0 {
		t.Fatalf("successful quota still reserved: %d", reserved)
	}
}

func TestPendingVideoBoundedPollingAndReferenceDedup(t *testing.T) {
	implementation := fake.NewVideoPending([]byte("pending-video"), 1)
	fixture := newWorkerFixture(t, implementation, nil)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobRunning || job.ProviderRef == "" || job.SubmissionState != contracts.SubmissionAccepted {
		t.Fatalf("pending submit = %#v", job)
	}
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if implementation.Stats().StatusCalls != 0 {
		t.Fatal("poll happened before NextPollAt")
	}
	fixture.advance(10 * time.Millisecond)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobRunning || job.PollAttempts != 1 {
		t.Fatalf("first pending poll = %#v", job)
	}
	fixture.advance(10 * time.Millisecond)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
		t.Fatalf("successful recovery poll = %#v", job)
	}
	stats := implementation.Stats()
	if stats.SubmitCalls != 1 || stats.StatusCalls != 2 || stats.RemoteCount != 1 {
		t.Fatalf("upstream reference dedup failed: %#v", stats)
	}
}

func validSlicePlanBytes(t *testing.T) []byte {
	t.Helper()
	plan := sliceplan.Plan{
		SchemaVersion: sliceplan.SchemaVersion, Materials: []sliceplan.Material{{ID: "source"}},
		Operations: []sliceplan.Operation{{Type: sliceplan.OperationTrim, MaterialID: "source", StartMS: 100, EndMS: 1100}},
		Output:     sliceplan.Output{Width: 64, Height: 64, FPS: 10, Format: "mp4"},
	}
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSlicePlanArtifactsRejectedBeforeValidation(t *testing.T) {
	for _, test := range []struct {
		name string
		plan []byte
	}{
		{"valid plan", validSlicePlanBytes(t)},
		{"unknown operation", bytes.Replace(validSlicePlanBytes(t), []byte(`"operation":"trim"`), []byte(`"operation":"exec"`), 1)},
		{"path field", append(bytes.TrimSuffix(validSlicePlanBytes(t), []byte("}")), []byte(`,"path":"/tmp/evil"}`)...)},
		{"shell field", append(bytes.TrimSuffix(validSlicePlanBytes(t), []byte("}")), []byte(`,"shell":"rm -rf"}`)...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			implementation := fake.NewSlicePlanImmediate(test.plan)
			fixture := newWorkerFixture(t, implementation, nil)
			if err := fixture.run(); err != nil {
				t.Fatal(err)
			}
			job := fixture.job(t)
			if job.Status != contracts.JobFailed || len(job.Artifacts) != 0 || job.LastError == nil || job.LastError.Code != string(contracts.CodeArtifactInvalid) {
				t.Fatalf("slice plan was not rejected by the video-only policy: %#v", job)
			}
			if job.QuotaReservation.State != contracts.QuotaReleased || fixture.repository.ReservedUnits("principal") != 0 {
				t.Fatal("forbidden artifact retained quota")
			}
			if stats := implementation.Stats(); stats.ProbeCalls != 0 {
				t.Fatalf("forbidden artifact reached trusted duration probing: %#v", stats)
			}
		})
	}
}

func TestArtifactIntegrityMismatchNeverSucceeds(t *testing.T) {
	for _, test := range []struct {
		name   string
		config fake.Config
	}{
		{"sha256", fake.Config{ArtifactData: []byte("actual"), ArtifactSHA256: strings.Repeat("0", 64)}},
		{"size", fake.Config{ArtifactData: []byte("actual"), ArtifactSize: 999}},
	} {
		t.Run(test.name, func(t *testing.T) {
			implementation := fake.New(test.config)
			fixture := newWorkerFixture(t, implementation, nil)
			if err := fixture.run(); err != nil {
				t.Fatal(err)
			}
			job := fixture.job(t)
			if job.Status != contracts.JobFailed || len(job.Artifacts) != 0 || job.LastError.Code != string(contracts.CodeArtifactInvalid) {
				t.Fatalf("integrity mismatch result = %#v", job)
			}
			if err := fixture.run(); err != nil {
				t.Fatal(err)
			}
			if implementation.Stats().SubmitCalls != 1 {
				t.Fatal("terminal integrity failure was resubmitted")
			}
		})
	}
}

type closeTrackingStream struct {
	reader *bytes.Reader
	reads  int
	closes int
}

func (s *closeTrackingStream) Read(buffer []byte) (int, error) {
	s.reads++
	return s.reader.Read(buffer)
}
func (s *closeTrackingStream) Close() error {
	s.closes++
	return nil
}

func trackedVideoSource(data []byte) (contracts.ArtifactSource, *closeTrackingStream) {
	digest := sha256.Sum256(data)
	stream := &closeTrackingStream{reader: bytes.NewReader(data)}
	return contracts.ArtifactSource{
		Kind: contracts.ArtifactVideo, SchemaVersion: contracts.VideoSchemaV1,
		Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), Content: stream,
	}, stream
}

func TestArtifactStreamsCloseExactlyOnceOnEveryFailure(t *testing.T) {
	t.Run("excessive artifact count", func(t *testing.T) {
		fixture := newWorkerFixture(t, fake.NewVideoImmediate([]byte("video")), nil)
		job := fixture.job(t)
		sources := make([]contracts.ArtifactSource, 0, job.PolicySnapshot.MaxArtifacts+1)
		streams := make([]*closeTrackingStream, 0, cap(sources))
		for index := 0; index < cap(sources); index++ {
			source, stream := trackedVideoSource([]byte("video"))
			sources = append(sources, source)
			streams = append(streams, stream)
		}
		_, invalid, err := fixture.engine.privatize(context.Background(), job, sources)
		if err == nil || !invalid {
			t.Fatalf("excessive artifact result: invalid=%v err=%v", invalid, err)
		}
		for index, stream := range streams {
			if stream.closes != 1 {
				t.Fatalf("stream %d close count = %d, want 1", index, stream.closes)
			}
		}
	})
	t.Run("failure after an earlier put", func(t *testing.T) {
		fixture := newWorkerFixture(t, fake.NewVideoImmediate([]byte("video")), nil)
		job := fixture.job(t)
		first, firstStream := trackedVideoSource([]byte("first"))
		second, secondStream := trackedVideoSource([]byte("second"))
		second.SHA256 = "not-a-digest"
		_, invalid, err := fixture.engine.privatize(context.Background(), job, []contracts.ArtifactSource{first, second})
		if err == nil || !invalid {
			t.Fatalf("invalid artifact result: invalid=%v err=%v", invalid, err)
		}
		if firstStream.closes != 1 || secondStream.closes != 1 {
			t.Fatalf("close counts = %d, %d; want exactly one each", firstStream.closes, secondStream.closes)
		}
	})
}

type putCountingStore struct {
	artifacts.Store
	puts int
}

func (s *putCountingStore) Put(ctx context.Context, key string, reader io.Reader) (artifacts.ObjectMetadata, error) {
	s.puts++
	return s.Store.Put(ctx, key, reader)
}

func TestArtifactKindPolicyPreflightsAllSources(t *testing.T) {
	store := &putCountingStore{Store: artifacts.NewMemoryStore()}
	fixture := newWorkerFixture(t, fake.NewVideoImmediate([]byte("video")), store, func(policy *contracts.PolicySnapshot) {
		policy.AllowedArtifactKinds = []contracts.ArtifactKind{contracts.ArtifactVideo}
	})
	job := fixture.job(t)
	first, firstStream := trackedVideoSource([]byte("first"))
	second, secondStream := trackedVideoSource([]byte("second"))
	second.Kind = contracts.ArtifactSlicePlan
	second.SchemaVersion = contracts.SlicePlanSchemaV1
	_, invalid, err := fixture.engine.privatize(context.Background(), job, []contracts.ArtifactSource{first, second})
	if err == nil || !invalid {
		t.Fatalf("forbidden artifact kind result: invalid=%v err=%v", invalid, err)
	}
	if firstStream.reads != 0 || secondStream.reads != 0 {
		t.Fatalf("artifact preflight read streams: %d, %d", firstStream.reads, secondStream.reads)
	}
	if firstStream.closes != 1 || secondStream.closes != 1 {
		t.Fatalf("artifact preflight close counts = %d, %d", firstStream.closes, secondStream.closes)
	}
	if store.puts != 0 {
		t.Fatalf("artifact preflight persisted %d objects", store.puts)
	}
}

func TestForbiddenArtifactKindFailsWithoutPersistence(t *testing.T) {
	store := &putCountingStore{Store: artifacts.NewMemoryStore()}
	implementation := fake.NewSlicePlanImmediate(validSlicePlanBytes(t))
	fixture := newWorkerFixture(t, implementation, store, func(policy *contracts.PolicySnapshot) {
		policy.AllowedArtifactKinds = []contracts.ArtifactKind{contracts.ArtifactVideo}
	})
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobFailed || len(job.Artifacts) != 0 || job.LastError == nil || job.LastError.Code != string(contracts.CodeArtifactInvalid) {
		t.Fatalf("forbidden artifact kind reached success: %#v", job)
	}
	if store.puts != 0 {
		t.Fatalf("forbidden artifact kind persisted %d objects", store.puts)
	}
}

func TestUnknownSubmissionNeedsReviewAndNeverResubmits(t *testing.T) {
	implementation := fake.New(fake.Config{SubmitErrors: []*contracts.Error{{
		Code: contracts.CodeTimeout, Message: "timeout after upstream receive", Retryable: true, SubmissionUnknown: true,
	}}})
	fixture := newWorkerFixture(t, implementation, nil)
	reviewCalls := 0
	fixture.engine.OnNeedsReview = func(string) { reviewCalls++ }
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobNeedsReview || job.SubmissionState != contracts.SubmissionUnknown || !job.NextPollAt.IsZero() {
		t.Fatalf("unknown submission = %#v", job)
	}
	if job.QuotaReservation.State != contracts.QuotaReserved || fixture.repository.ReservedUnits("principal") != 3 {
		t.Fatal("needs_review did not retain quota")
	}
	for index := 0; index < 3; index++ {
		fixture.advance(time.Hour)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
	}
	if implementation.Stats().SubmitCalls != 1 || reviewCalls != 1 {
		t.Fatalf("needs_review auto-retried: stats=%#v reviewCalls=%d", implementation.Stats(), reviewCalls)
	}
}

func TestSubmitRetryRequiresExplicitNotSubmitted(t *testing.T) {
	t.Run("bounded safe retry then success", func(t *testing.T) {
		implementation := fake.New(fake.Config{SubmitErrors: []*contracts.Error{{
			Code: contracts.CodeRateLimited, Message: "rate limited before acceptance", Retryable: true, NotSubmitted: true,
		}}})
		fixture := newWorkerFixture(t, implementation, nil)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobSubmitting || job.SubmissionState != contracts.SubmissionNotAccepted {
			t.Fatalf("safe submit retry = %#v", job)
		}
		fixture.advance(40 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobSucceeded {
			t.Fatalf("retry did not succeed: %#v", job)
		}
		if stats := implementation.Stats(); stats.SubmitCalls != 2 || stats.RemoteCount != 1 {
			t.Fatalf("safe retry stats = %#v", stats)
		}
	})
	t.Run("retry bound", func(t *testing.T) {
		rateLimit := &contracts.Error{Code: contracts.CodeRateLimited, Retryable: true, NotSubmitted: true}
		implementation := fake.New(fake.Config{SubmitErrors: []*contracts.Error{rateLimit, rateLimit}})
		fixture := newWorkerFixture(t, implementation, nil)
		_ = fixture.run()
		fixture.advance(40 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobFailed || job.QuotaReservation.State != contracts.QuotaReleased {
			t.Fatalf("exhausted submit retries = %#v", job)
		}
		fixture.advance(time.Hour)
		_ = fixture.run()
		if implementation.Stats().SubmitCalls != 2 {
			t.Fatal("submit retry bound was exceeded")
		}
	})
}

func TestExpiredSubmittingLeaseNeedsReviewWithoutProviderCall(t *testing.T) {
	implementation := fake.NewVideoImmediate([]byte("video"))
	fixture := newWorkerFixture(t, implementation, nil)
	persistWorkerRefinement(t, fixture)
	if _, err := jobs.Mutate(context.Background(), fixture.repository, fixture.jobID, fixture.now, func(job *contracts.Job) error {
		job.Status = contracts.JobSubmitting
		job.SubmissionState = contracts.SubmissionInFlight
		job.SubmitAttempts = 1
		job.LeaseID = "crashed-worker"
		job.LeaseUntil = fixture.now.Add(50 * time.Millisecond)
		job.NextPollAt = job.LeaseUntil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fixture.advance(51 * time.Millisecond)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobNeedsReview || job.QuotaReservation.State != contracts.QuotaReserved {
		t.Fatalf("expired submit lease = %#v", job)
	}
	if implementation.Stats().SubmitCalls != 0 {
		t.Fatal("recovery called Submit for an in-flight lease")
	}
}

func TestCancellationPaths(t *testing.T) {
	t.Run("queued cancel never submits", func(t *testing.T) {
		implementation := fake.NewVideoImmediate([]byte("video"))
		fixture := newWorkerFixture(t, implementation, nil)
		if _, err := jobs.RequestCancel(context.Background(), fixture.repository, fixture.jobID, fixture.now); err != nil {
			t.Fatal(err)
		}
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobCancelled || job.QuotaReservation.State != contracts.QuotaReleased {
			t.Fatalf("queued cancellation = %#v", job)
		}
		if implementation.Stats().SubmitCalls != 0 {
			t.Fatal("queued cancelled job was submitted")
		}
	})
	t.Run("supported upstream cancel", func(t *testing.T) {
		implementation := fake.New(fake.Config{PendingPolls: 5, CancelSupported: true})
		fixture := newWorkerFixture(t, implementation, nil)
		_ = fixture.run()
		if _, err := jobs.RequestCancel(context.Background(), fixture.repository, fixture.jobID, fixture.now); err != nil {
			t.Fatal(err)
		}
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobCancelled {
			t.Fatalf("supported cancellation = %#v", job)
		}
		if stats := implementation.Stats(); stats.CancelCalls != 1 || stats.SubmitCalls != 1 {
			t.Fatalf("cancel stats = %#v", stats)
		}
	})
	t.Run("unsupported cancel follows upstream terminal status", func(t *testing.T) {
		implementation := fake.New(fake.Config{PendingPolls: 1, CancelSupported: false})
		fixture := newWorkerFixture(t, implementation, nil)
		_ = fixture.run()
		_, _ = jobs.RequestCancel(context.Background(), fixture.repository, fixture.jobID, fixture.now)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobCancelRequested || job.QuotaReservation.State != contracts.QuotaReserved {
			t.Fatalf("unsupported cancellation = %#v", job)
		}
		fixture.advance(40 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobSucceeded || job.CancelRequestedAt == nil || job.QuotaReservation.State != contracts.QuotaConsumed {
			t.Fatalf("upstream terminal state after unsupported cancel = %#v", job)
		}
	})
}

func TestStatusRetryAndPollBound(t *testing.T) {
	t.Run("temporary status error", func(t *testing.T) {
		implementation := fake.New(fake.Config{SubmitPending: true, StatusErrors: []*contracts.Error{{
			Code: contracts.CodeTemporarilyUnavailable, Message: "temporary status failure", Retryable: true,
		}}})
		fixture := newWorkerFixture(t, implementation, nil)
		_ = fixture.run()
		fixture.advance(10 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobRunning || job.LastError == nil {
			t.Fatalf("temporary status retry = %#v", job)
		}
		fixture.advance(10 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobSucceeded {
			t.Fatalf("status recovery = %#v", job)
		}
		if implementation.Stats().SubmitCalls != 1 {
			t.Fatal("status retry resubmitted job")
		}
	})
	t.Run("poll bound", func(t *testing.T) {
		implementation := fake.New(fake.Config{PendingPolls: 20})
		fixture := newWorkerFixture(t, implementation, nil, func(policy *contracts.PolicySnapshot) { policy.MaxPolls = 2 })
		_ = fixture.run()
		fixture.advance(10 * time.Millisecond)
		_ = fixture.run()
		fixture.advance(10 * time.Millisecond)
		_ = fixture.run()
		fixture.advance(40 * time.Millisecond)
		if err := fixture.run(); err != nil {
			t.Fatal(err)
		}
		if job := fixture.job(t); job.Status != contracts.JobFailed || job.LastError.Code != "POLL_LIMIT_EXCEEDED" {
			t.Fatalf("poll bound = %#v", job)
		}
		if implementation.Stats().StatusCalls != 2 {
			t.Fatalf("poll count exceeded bound: %#v", implementation.Stats())
		}
	})
}

type flakyStore struct {
	artifacts.Store
	mu       sync.Mutex
	failures int
}

func (s *flakyStore) Put(ctx context.Context, key string, reader io.Reader) (artifacts.ObjectMetadata, error) {
	s.mu.Lock()
	if s.failures > 0 {
		s.failures--
		s.mu.Unlock()
		return artifacts.ObjectMetadata{}, errors.New("temporary object store failure")
	}
	s.mu.Unlock()
	return s.Store.Put(ctx, key, reader)
}

func TestArtifactStoreRecoveryNeverResubmits(t *testing.T) {
	memory := artifacts.NewMemoryStore()
	store := &flakyStore{Store: memory, failures: 1}
	implementation := fake.NewVideoImmediate([]byte("video"))
	fixture := newWorkerFixture(t, implementation, store)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobRunning || job.ProviderRef == "" {
		t.Fatalf("artifact recovery state = %#v", job)
	}
	fixture.advance(40 * time.Millisecond)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobSucceeded {
		t.Fatalf("artifact recovery did not succeed: %#v", job)
	}
	if implementation.Stats().SubmitCalls != 1 {
		t.Fatal("artifact store retry caused another Submit")
	}
}

type interruptedReadCloser struct {
	content   io.ReadCloser
	remaining int
}

func (r *interruptedReadCloser) Read(buffer []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, errors.New("temporary network stream interruption")
	}
	if len(buffer) > r.remaining {
		buffer = buffer[:r.remaining]
	}
	count, err := r.content.Read(buffer)
	r.remaining -= count
	if err != nil {
		return count, err
	}
	if count == 0 {
		return 0, errors.New("temporary network stream made no progress")
	}
	return count, nil
}

func (r *interruptedReadCloser) Close() error { return r.content.Close() }

type readInterruptingProvider struct {
	contracts.Provider
	base        *fake.Provider
	mu          sync.Mutex
	interrupted bool
}

func (p *readInterruptingProvider) interrupt(sources []contracts.ArtifactSource) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.interrupted || len(sources) == 0 || sources[0].Content == nil {
		return
	}
	p.interrupted = true
	original := sources[0].Content
	sources[0].Content = &interruptedReadCloser{content: original, remaining: 8}
}

func (p *readInterruptingProvider) Submit(ctx context.Context, request contracts.SubmitRequest) (contracts.SubmitResult, error) {
	result, err := p.Provider.Submit(ctx, request)
	if err == nil && result.Outcome == contracts.SubmitSucceeded {
		p.interrupt(result.Artifacts)
	}
	return result, err
}

func (p *readInterruptingProvider) Status(ctx context.Context, providerRef string) (contracts.StatusResult, error) {
	result, err := p.Provider.Status(ctx, providerRef)
	if err == nil && result.Outcome == contracts.StatusSucceeded {
		p.interrupt(result.Artifacts)
	}
	return result, err
}

func (p *readInterruptingProvider) ProbeMaterialDurations(ctx context.Context, request contracts.MaterialProbeRequest) (map[string]int64, error) {
	return p.base.ProbeMaterialDurations(ctx, request)
}

func newReadInterruptingProvider(data []byte) *readInterruptingProvider {
	base := fake.NewVideoImmediate(data)
	return &readInterruptingProvider{Provider: base, base: base}
}

func TestArtifactReadInterruptionRecoversWithoutResubmit(t *testing.T) {
	implementation := newReadInterruptingProvider(bytes.Repeat([]byte("video"), 4))
	fixture := newWorkerFixture(t, implementation, nil)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	job := fixture.job(t)
	if job.Status != contracts.JobRunning || job.SubmissionState != contracts.SubmissionAccepted ||
		job.QuotaReservation.State != contracts.QuotaReserved || job.LastError == nil || job.LastError.Code != string(contracts.CodeTemporarilyUnavailable) {
		t.Fatalf("interrupted read was not scheduled for recovery: %#v", job)
	}
	fixture.advance(10 * time.Millisecond)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
		t.Fatalf("read recovery did not complete: %#v", job)
	}
	if stats := implementation.base.Stats(); stats.SubmitCalls != 1 || stats.StatusCalls != 1 {
		t.Fatalf("artifact read recovery repeated Submit: %#v", stats)
	}
}

type noReferenceImmediate struct{ contracts.Provider }

func (p noReferenceImmediate) Submit(ctx context.Context, request contracts.SubmitRequest) (contracts.SubmitResult, error) {
	result, err := p.Provider.Submit(ctx, request)
	result.ProviderRef = ""
	return result, err
}

func TestImmediateStoreFailureWithoutReferenceNeedsReview(t *testing.T) {
	memory := artifacts.NewMemoryStore()
	store := &flakyStore{Store: memory, failures: 1}
	base := fake.NewVideoImmediate([]byte("video"))
	fixture := newWorkerFixture(t, noReferenceImmediate{Provider: base}, store)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobNeedsReview || job.QuotaReservation.State != contracts.QuotaReserved {
		t.Fatalf("no-reference artifact failure = %#v", job)
	}
	fixture.advance(time.Hour)
	_ = fixture.run()
	if base.Stats().SubmitCalls != 1 {
		t.Fatal("no-reference accepted result was resubmitted")
	}
}

func TestInterruptedImmediateReadWithoutReferenceNeedsReview(t *testing.T) {
	implementation := newReadInterruptingProvider(bytes.Repeat([]byte("video"), 4))
	fixture := newWorkerFixture(t, noReferenceImmediate{Provider: implementation}, nil)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if job := fixture.job(t); job.Status != contracts.JobNeedsReview || job.SubmissionState != contracts.SubmissionUnknown || job.QuotaReservation.State != contracts.QuotaReserved {
		t.Fatalf("unrecoverable immediate read did not preserve review evidence: %#v", job)
	}
	fixture.advance(24 * time.Hour)
	if err := fixture.run(); err != nil {
		t.Fatal(err)
	}
	if stats := implementation.base.Stats(); stats.SubmitCalls != 1 || stats.StatusCalls != 0 {
		t.Fatalf("unknown immediate submission was automatically retried: %#v", stats)
	}
}

func TestDispatchDueAndQueueMessageValidation(t *testing.T) {
	implementation := fake.NewVideoImmediate([]byte("video"))
	fixture := newWorkerFixture(t, implementation, nil)
	dispatcher := NewMemoryDispatcher()
	count, err := DispatchDue(context.Background(), fixture.repository, dispatcher, fixture.now, 10)
	if err != nil || count != 1 || len(dispatcher.Messages()) != 1 {
		t.Fatalf("dispatch due: count=%d messages=%#v err=%v", count, dispatcher.Messages(), err)
	}
	for _, body := range []string{`{"job_id":"valid-job"}`, `{"job_id":"../../bad"}`, `{}`, `not-json`} {
		message, err := ParseMessage(body)
		if body == `{"job_id":"valid-job"}` {
			if err != nil || message.JobID != "valid-job" {
				t.Fatalf("valid queue message rejected: %#v %v", message, err)
			}
		} else if err == nil {
			t.Fatalf("malicious queue message accepted: %s", body)
		}
	}
}
