package v3

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/fake"
)

func writeTestImage(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "portrait.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	picture := image.NewRGBA(image.Rect(0, 0, 8, 8))
	if err := png.Encode(file, picture); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func validCreateRequest(imagePath string, cfg Config) CreateJobRequest {
	template := cfg.Templates[0]
	return CreateJobRequest{
		Name: "offline portrait contract test", ImagePath: imagePath,
		TemplateID: template.ID, TemplateVersion: template.Version,
		Resolution: cfg.Generation.Resolution, DurationSeconds: cfg.Generation.DurationSeconds, Ratio: cfg.Generation.Ratio,
	}
}

type recordingProvider struct {
	*fake.Provider
	mu       sync.Mutex
	requests []contracts.SubmitRequest
}

func (p *recordingProvider) Submit(ctx context.Context, request contracts.SubmitRequest) (contracts.SubmitResult, error) {
	p.mu.Lock()
	request.Input = append(json.RawMessage(nil), request.Input...)
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	return p.Provider.Submit(ctx, request)
}

func (p *recordingProvider) lastRequest(t *testing.T) contracts.SubmitRequest {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) != 1 {
		t.Fatalf("provider received %d Submit calls, want 1", len(p.requests))
	}
	return p.requests[0]
}

type recordingRefiner struct {
	delegate contracts.TextRefiner
	requests *[]contracts.RefineRequest
}

func (r *recordingRefiner) Refine(ctx context.Context, request contracts.RefineRequest) (contracts.RefineResult, error) {
	*r.requests = append(*r.requests, request)
	return r.delegate.Refine(ctx, request)
}

type orchestratorFixture struct {
	store               *JobStore
	orch                *Orchestrator
	job                 *Job
	providers           []*recordingProvider
	factoryCalls        int
	refinerFactoryCalls int
	refineRequests      []contracts.RefineRequest
	portraitCalls       int
}

func newOrchestratorFixture(t *testing.T, cfg Config) *orchestratorFixture {
	t.Helper()
	root := t.TempDir()
	store, err := OpenJobStore(filepath.Join(root, "jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.Create(validCreateRequest(writeTestImage(t, root), cfg), cfg)
	if err != nil {
		t.Fatal(err)
	}
	manager := NewArtifactManager(filepath.Join(root, "artifacts"))
	orch := NewOrchestrator(store, manager)
	fixture := &orchestratorFixture{store: store, orch: orch, job: job}
	baseFactory := orch.Factory
	orch.Factory = func(job *Job) (contracts.Provider, error) {
		provider, err := baseFactory(job)
		if err != nil {
			return nil, err
		}
		fixture.factoryCalls++
		recording := &recordingProvider{Provider: provider.(*fake.Provider)}
		fixture.providers = append(fixture.providers, recording)
		return recording, nil
	}
	baseRefinerFactory := orch.RefinerFactory
	orch.RefinerFactory = func(job *Job) (contracts.TextRefiner, error) {
		refiner, err := baseRefinerFactory(job)
		if err != nil {
			return nil, err
		}
		fixture.refinerFactoryCalls++
		return &recordingRefiner{delegate: refiner, requests: &fixture.refineRequests}, nil
	}
	basePortraitValidator := orch.ValidatePortrait
	orch.ValidatePortrait = func(ctx context.Context, job *Job) error {
		fixture.portraitCalls++
		return basePortraitValidator(ctx, job)
	}
	return fixture
}

func (f *orchestratorFixture) wait(t *testing.T) *Job {
	t.Helper()
	select {
	case <-f.orch.Done(f.job.ID):
	case <-time.After(4 * time.Second):
		t.Fatal("V3 job did not finish within the test deadline")
	}
	job, err := f.store.Get(f.job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func waitForCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition was not met before the test deadline")
}

func TestFakeSubmitAndVideoArtifactScenarioMatrix(t *testing.T) {
	for _, submitMode := range []string{SubmitImmediate, SubmitPending} {
		t.Run(submitMode, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Fake.SubmitMode = submitMode
			cfg.Fake.PendingPolls = 2
			fixture := newOrchestratorFixture(t, cfg)
			if err := fixture.orch.Start(fixture.job.ID); err != nil {
				t.Fatal(err)
			}
			job := fixture.wait(t)
			if job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
				t.Fatalf("scenario did not deliver: status=%s error=%+v", job.Status, job.LastError)
			}
			if !job.OfflineFake || job.Phase != PhaseLocalDownload || !strings.Contains(job.Stage, "不计真实链验收") {
				t.Fatalf("offline fake result was presented as live acceptance: %+v", job)
			}
			if job.Artifacts[0].Kind != contracts.ArtifactVideo || job.Artifacts[0].SchemaVersion != contracts.VideoSchemaV1 || job.SubmitAttempts != 1 || job.SubmissionState != contracts.SubmissionAccepted {
				t.Fatalf("unexpected submission/artifact state: %+v", job)
			}
			if fixture.factoryCalls != 1 || len(fixture.providers) != 1 || fixture.refinerFactoryCalls != 1 || fixture.portraitCalls != 1 {
				t.Fatalf("job did not use exactly one validator, refiner and Provider: %+v", fixture)
			}
			stats := fixture.providers[0].Stats()
			if stats.SubmitCalls != 1 || stats.RemoteCount != 1 || stats.ProbeCalls != 0 {
				t.Fatalf("unexpected fake remote/probe stats: %+v", stats)
			}
			expectedStatus := 0
			if submitMode == SubmitPending {
				expectedStatus = 3
			}
			if stats.StatusCalls != expectedStatus {
				t.Fatalf("Status calls=%d, want %d", stats.StatusCalls, expectedStatus)
			}
			if _, err := os.Stat(job.Artifacts[0].DeliveryPath); err != nil {
				t.Fatalf("local delivery missing: %v", err)
			}
		})
	}
}

func TestFakeChainUsesSameImageRefinedTextAndOriginalCamera(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if job.Status != contracts.JobSucceeded || job.Refinement == nil {
		t.Fatalf("offline chain did not persist refinement: %+v", job)
	}
	if len(fixture.refineRequests) != 1 {
		t.Fatalf("refiner calls=%d, want 1", len(fixture.refineRequests))
	}
	refine := fixture.refineRequests[0]
	if refine.Model != contracts.DeepSeekModel || refine.VisualRequirement != job.Template.VisualRequirement || refine.DialogueText != job.Template.DialogueText {
		t.Fatalf("unexpected refiner request: %+v", refine)
	}
	if job.Refinement.FinalPrompt.CameraRequirement != job.Template.CameraRequirement {
		t.Fatal("refinement changed the original camera requirement")
	}
	request := fixture.providers[0].lastRequest(t)
	if len(request.Materials) != 0 {
		t.Fatalf("video-only submission carried V2 materials: %+v", request.Materials)
	}
	var input contracts.VideoGenerationInput
	if err := json.Unmarshal(request.Input, &input); err != nil {
		t.Fatal(err)
	}
	if err := input.Validate(); err != nil {
		t.Fatalf("invalid strong video input: %v", err)
	}
	if input.Image != job.Input.Image || input.FinalPrompt.Text != job.Refinement.FinalPrompt.Text {
		t.Fatalf("provider did not receive the same image and complete final prompt: %+v", input)
	}
	serialized, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secret_arn", "execution_snapshot", "api_key", "upload_url", "required_headers", "live_validated", "real_chain_validated"} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("offline job contains forbidden production field %q: %s", forbidden, serialized)
		}
	}
}

func TestOfflineFakeChainDoesNotPersistProviderCanaries(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
		t.Fatal("offline fake chain did not deliver its fixture artifact")
	}
	serialized, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range []string{"test-deepseek-key-not-for-production", "test-minimax-key-not-for-production"} {
		if strings.Contains(string(serialized), canary) {
			t.Fatal("offline job metadata contains a provider canary")
		}
		for _, path := range []string{fixture.store.Path(), job.Artifacts[0].DeliveryPath} {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), canary) {
				t.Fatal("offline local data contains a provider canary")
			}
		}
	}
}

func TestImageAndRefinementFailuresShortCircuitProvider(t *testing.T) {
	t.Run("portrait failure", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Fake.ImageError = FakeErrorFailure
		fixture := newOrchestratorFixture(t, cfg)
		_ = fixture.orch.Start(fixture.job.ID)
		job := fixture.wait(t)
		if job.Status != contracts.JobFailed || job.Phase != PhasePortraitValidation || job.LastError.Code != string(contracts.CodeImageNoFace) {
			t.Fatalf("unexpected portrait failure state: %+v", job)
		}
		if fixture.refinerFactoryCalls != 0 || fixture.factoryCalls != 0 || len(fixture.refineRequests) != 0 {
			t.Fatal("portrait failure reached text refinement or video submission")
		}
	})
	t.Run("refinement failure", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Fake.RefineError = FakeErrorFailure
		fixture := newOrchestratorFixture(t, cfg)
		_ = fixture.orch.Start(fixture.job.ID)
		job := fixture.wait(t)
		if job.Status != contracts.JobFailed || job.Phase != PhaseTextRefinement || job.Refinement != nil {
			t.Fatalf("unexpected refinement failure state: %+v", job)
		}
		if fixture.refinerFactoryCalls != 1 || len(fixture.refineRequests) != 1 || fixture.factoryCalls != 0 {
			t.Fatal("refinement failure reached video Provider creation")
		}
	})
	t.Run("changed local image", func(t *testing.T) {
		fixture := newOrchestratorFixture(t, DefaultConfig())
		if err := os.WriteFile(fixture.job.ImagePath, []byte("changed-not-an-image"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = fixture.orch.Start(fixture.job.ID)
		job := fixture.wait(t)
		if job.Status != contracts.JobFailed || job.Phase != PhaseImageUpload {
			t.Fatalf("changed image was not rejected: %+v", job)
		}
		if fixture.portraitCalls != 0 || fixture.refinerFactoryCalls != 0 || fixture.factoryCalls != 0 {
			t.Fatal("changed image reached portrait, refiner or Provider")
		}
	})
}

func TestSubmitFailureAndUnknownAreDistinctAndNeverRetried(t *testing.T) {
	for _, mode := range []string{FakeErrorFailure, FakeErrorUnknown} {
		t.Run(mode, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Fake.SubmitError = mode
			fixture := newOrchestratorFixture(t, cfg)
			if err := fixture.orch.Start(fixture.job.ID); err != nil {
				t.Fatal(err)
			}
			job := fixture.wait(t)
			if job.SubmitAttempts != 1 || fixture.providers[0].Stats().SubmitCalls != 1 {
				t.Fatal("submit was retried despite MaxSubmitAttempts=1")
			}
			if mode == FakeErrorUnknown {
				if job.Status != contracts.JobNeedsReview || job.SubmissionState != contracts.SubmissionUnknown || job.LastError.Code != string(contracts.CodeSubmitUnknown) {
					t.Fatalf("unknown submit was not held for review: %+v", job)
				}
			} else if job.Status != contracts.JobFailed || job.SubmissionState != contracts.SubmissionNotAccepted {
				t.Fatalf("definite submit failure was misclassified: %+v", job)
			}
			if len(job.Artifacts) != 0 {
				t.Fatal("failed submit published artifacts")
			}
		})
	}
}

func TestStatusRecoveryAsyncFailureAndBoundedPolling(t *testing.T) {
	t.Run("temporary status error recovers", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Fake.SubmitMode = SubmitPending
		cfg.Fake.PendingPolls = 2
		cfg.Fake.StatusError = FakeErrorTemporary
		fixture := newOrchestratorFixture(t, cfg)
		_ = fixture.orch.Start(fixture.job.ID)
		job := fixture.wait(t)
		if job.Status != contracts.JobSucceeded || job.PollAttempts != 4 {
			t.Fatalf("temporary Status error did not recover within bounds: %+v", job)
		}
	})
	for _, finalMode := range []string{FakeErrorFailure, FakeErrorTemporary} {
		t.Run("asynchronous "+finalMode, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Fake.SubmitMode = SubmitPending
			cfg.Fake.PendingPolls = 1
			cfg.Fake.FinalError = finalMode
			fixture := newOrchestratorFixture(t, cfg)
			_ = fixture.orch.Start(fixture.job.ID)
			job := fixture.wait(t)
			if job.Status != contracts.JobFailed || job.LastError == nil || job.PollAttempts != 2 {
				t.Fatalf("terminal async failure was retried or hidden: %+v", job)
			}
		})
	}
	t.Run("bounded pending polling", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Fake.SubmitMode = SubmitPending
		cfg.Fake.PendingPolls = 100
		cfg.Render.MaxPolls = 2
		cfg.Render.PollIntervalMS = 1
		fixture := newOrchestratorFixture(t, cfg)
		_ = fixture.orch.Start(fixture.job.ID)
		job := fixture.wait(t)
		if job.Status != contracts.JobFailed || job.PollAttempts != 2 || job.LastError.Code != string(contracts.CodeTimeout) {
			t.Fatalf("polling was not bounded by a normalized timeout: %+v", job)
		}
		if fixture.providers[0].Stats().StatusCalls != 2 {
			t.Fatal("provider received more Status calls than the policy bound")
		}
	})
}

func TestQueuedCancellationIsLocalOnly(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	job, err := fixture.orch.Cancel(fixture.job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != contracts.JobCancelled || job.CancelOutcome != "local_only" || !job.CancelRequested {
		t.Fatalf("queued job was not cancelled locally: %+v", job)
	}
	if job.SubmitAttempts != 0 || job.ProviderRef != "" || fixture.factoryCalls != 0 || fixture.refinerFactoryCalls != 0 {
		t.Fatalf("local-only cancellation reached fake submission: %+v", job)
	}
}

func TestSupportedCancellationUsesSameProvider(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Fake.SubmitMode = SubmitPending
	cfg.Fake.PendingPolls = 100
	cfg.Render.PollIntervalMS = 50
	cfg.Render.MaxPolls = 1000
	fixture := newOrchestratorFixture(t, cfg)
	_ = fixture.orch.Start(fixture.job.ID)
	waitForCondition(t, func() bool {
		job, _ := fixture.store.Get(fixture.job.ID)
		return job.ProviderRef != "" && job.PollAttempts > 0
	})
	if _, err := fixture.orch.Cancel(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if job.Status != contracts.JobCancelled || job.CancelOutcome != "cancelled" || !job.CancelRequested {
		t.Fatalf("supported cancellation was not confirmed: %+v", job)
	}
	stats := fixture.providers[0].Stats()
	if fixture.factoryCalls != 1 || stats.SubmitCalls != 1 || stats.CancelCalls != 1 || stats.RemoteCount != 1 {
		t.Fatalf("Submit/Status/Cancel did not share one fake remote: %+v", stats)
	}
}

type gatedProvider struct {
	contracts.Provider
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *gatedProvider) Status(ctx context.Context, ref string) (contracts.StatusResult, error) {
	p.once.Do(func() { close(p.started) })
	select {
	case <-p.release:
		return p.Provider.Status(ctx, ref)
	case <-ctx.Done():
		return contracts.StatusResult{}, ctx.Err()
	}
}

func TestUnsupportedAndFailedCancellationAreNotReportedAsCancelled(t *testing.T) {
	for _, mode := range []string{CancelUnsupported, CancelError} {
		t.Run(mode, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Fake.SubmitMode = SubmitPending
			cfg.Fake.PendingPolls = 0
			cfg.Fake.CancelMode = mode
			fixture := newOrchestratorFixture(t, cfg)
			gate := &gatedProvider{started: make(chan struct{}), release: make(chan struct{})}
			baseFactory := fixture.orch.Factory
			fixture.orch.Factory = func(job *Job) (contracts.Provider, error) {
				provider, err := baseFactory(job)
				if err == nil {
					gate.Provider = provider
				}
				return gate, err
			}
			_ = fixture.orch.Start(fixture.job.ID)
			select {
			case <-gate.started:
			case <-time.After(2 * time.Second):
				t.Fatal("Status did not reach the test gate")
			}
			cancelled, err := fixture.orch.Cancel(fixture.job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if cancelled.Status != contracts.JobRunning || cancelled.CancelOutcome != mode {
				t.Fatalf("cancel outcome was falsified: %+v", cancelled)
			}
			if mode == CancelError && cancelled.CancelError == nil {
				t.Fatal("cancel error was not preserved independently")
			}
			if mode == CancelUnsupported && cancelled.CancelError != nil {
				t.Fatal("unsupported cancellation was mislabeled as an error")
			}
			close(gate.release)
			job := fixture.wait(t)
			if job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
				t.Fatalf("job did not continue after non-cancellation outcome: %+v", job)
			}
			if fixture.providers[0].Stats().CancelCalls != 1 || fixture.factoryCalls != 1 {
				t.Fatal("cancellation did not use the original Provider instance")
			}
		})
	}
}

type cancellationRefiner struct {
	started chan struct{}
	ctx     context.Context
}

func (r *cancellationRefiner) Refine(ctx context.Context, _ contracts.RefineRequest) (contracts.RefineResult, error) {
	r.ctx = ctx
	close(r.started)
	<-ctx.Done()
	return contracts.RefineResult{}, ctx.Err()
}

type cancellationDelivery struct {
	started chan struct{}
	release chan struct{}
	ctx     context.Context
}

func (p *cancellationDelivery) Deliver(ctx context.Context, _ *Job, sources []contracts.ArtifactSource) (ArtifactRecord, error) {
	p.ctx = ctx
	close(p.started)
	select {
	case <-ctx.Done():
		closeDiscarded(sources)
		return ArtifactRecord{}, ctx.Err()
	case <-p.release:
		closeDiscarded(sources)
		return ArtifactRecord{}, errors.New("test delivery released without cancellation")
	}
}

func TestCancelOutcomePersistsBeforeRefinementContextCancellation(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	refiner := &cancellationRefiner{started: make(chan struct{})}
	fixture.orch.RefinerFactory = func(*Job) (contracts.TextRefiner, error) { return refiner, nil }
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-refiner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("refinement did not reach the cancellation gate")
	}
	persistCalls := 0
	var contextAtOutcomePersist error
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 2 {
			contextAtOutcomePersist = refiner.ctx.Err()
		}
		return nil
	}
	if _, err := fixture.orch.Cancel(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if contextAtOutcomePersist != nil {
		t.Fatalf("cancel outcome was persisted after context cancellation: %v", contextAtOutcomePersist)
	}
	if job.Status != contracts.JobCancelled || job.CancelOutcome != "local_only" || fixture.factoryCalls != 0 {
		t.Fatalf("refinement cancellation was misclassified: %+v", job)
	}
}

func TestCancelOutcomePersistsBeforeDeliveryContextCancellation(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	delivery := &cancellationDelivery{started: make(chan struct{}), release: make(chan struct{})}
	defer close(delivery.release)
	fixture.orch.Processor = delivery
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-delivery.started:
	case <-time.After(2 * time.Second):
		t.Fatal("delivery did not reach the cancellation gate")
	}
	persistCalls := 0
	var contextAtOutcomePersist error
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 2 {
			contextAtOutcomePersist = delivery.ctx.Err()
		}
		return nil
	}
	if _, err := fixture.orch.Cancel(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if contextAtOutcomePersist != nil {
		t.Fatalf("cancel outcome was persisted after context cancellation: %v", contextAtOutcomePersist)
	}
	if job.Status != contracts.JobCancelled || job.CancelOutcome != "cancelled" {
		t.Fatalf("delivery cancellation was misclassified: %+v", job)
	}
}

func TestRefinementPersistenceFailurePreventsProvider(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	persistCalls := 0
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 4 {
			return errors.New("injected refinement persistence failure")
		}
		return nil
	}
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if fixture.factoryCalls != 0 || len(fixture.providers) != 0 {
		t.Fatal("job reached Provider after refinement persistence failed")
	}
	if job.Refinement != nil || job.SubmitAttempts != 0 {
		t.Fatalf("failed refinement persistence mutated the stored job: %+v", job)
	}
}

func TestPersistenceFailurePreventsSubmit(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	persistCalls := 0
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 6 {
			return errors.New("injected persistence failure")
		}
		return nil
	}
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if len(fixture.providers) != 1 || fixture.providers[0].Stats().SubmitCalls != 0 {
		t.Fatal("job reached Submit after its submitting state failed to persist")
	}
	if job.SubmitAttempts != 0 || job.Refinement == nil {
		t.Fatalf("failed submitting persistence mutated the stored job: %+v", job)
	}
}

type artifactProcessorSpy struct {
	processor ArtifactProcessor
	calls     int
}

func (s *artifactProcessorSpy) Deliver(ctx context.Context, job *Job, sources []contracts.ArtifactSource) (ArtifactRecord, error) {
	s.calls++
	return s.processor.Deliver(ctx, job, sources)
}

func TestPersistenceFailurePreventsDeliveryAfterAcceptedSubmit(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	spy := &artifactProcessorSpy{processor: fixture.orch.Processor}
	fixture.orch.Processor = spy
	persistCalls := 0
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 7 {
			return errors.New("injected accepted-state persistence failure")
		}
		return nil
	}
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	if spy.calls != 0 {
		t.Fatal("artifact delivery continued after accepted submission failed to persist")
	}
	if job.Status != contracts.JobNeedsReview || job.SubmissionState != contracts.SubmissionUnknown {
		t.Fatalf("unrecorded accepted submission was not held for review: %+v", job)
	}
	if len(job.Artifacts) != 0 {
		t.Fatal("unrecorded accepted submission published an artifact")
	}
}

func TestPersistenceFailureSuppressesArtifactPublishedEvent(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	var events []Event
	fixture.orch.OnEvent = func(event Event) { events = append(events, event) }
	persistCalls := 0
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 9 {
			return errors.New("injected delivery-state persistence failure")
		}
		return nil
	}
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	job := fixture.wait(t)
	for _, event := range events {
		if event.Type == "artifact" {
			t.Fatalf("artifact success was published despite failed persistence: %+v", event)
		}
	}
	if job.Status == contracts.JobSucceeded || len(job.Artifacts) != 0 {
		t.Fatalf("failed delivery persistence still produced a success record: %+v", job)
	}
}
