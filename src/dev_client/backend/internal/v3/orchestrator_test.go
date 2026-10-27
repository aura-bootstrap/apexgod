package v3

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/fake"
)

type orchestratorFixture struct {
	store        *JobStore
	orch         *Orchestrator
	job          *Job
	renderer     *rendererSpy
	prober       *staticProber
	providers    []*fake.Provider
	factoryCalls int
}

func newOrchestratorFixture(t *testing.T, cfg Config) *orchestratorFixture {
	t.Helper()
	root := t.TempDir()
	store, err := OpenJobStore(filepath.Join(root, "jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	request := CreateJobRequest{Prompt: "contract test"}
	prober := &staticProber{durations: make(map[string]int64)}
	if cfg.Fake.ArtifactKind == string(contracts.ArtifactSlicePlan) {
		path := filepath.Join(root, "source.mp4")
		if err := os.WriteFile(path, []byte("local-test-input"), 0o600); err != nil {
			t.Fatal(err)
		}
		request.Materials = []LocalMaterial{{ID: "source", Path: path}}
		prober.durations[path] = 5000
	}
	job, err := store.Create(request, cfg)
	if err != nil {
		t.Fatal(err)
	}
	renderer := &rendererSpy{}
	manager := &ArtifactManager{Root: filepath.Join(root, "artifacts"), Prober: prober, Renderer: renderer}
	orch := NewOrchestrator(store, manager)
	fixture := &orchestratorFixture{store: store, orch: orch, job: job, renderer: renderer, prober: prober}
	baseFactory := orch.Factory
	orch.Factory = func(job *Job, actual map[string]int64) (contracts.Provider, error) {
		provider, err := baseFactory(job, actual)
		if err != nil {
			return nil, err
		}
		fixture.factoryCalls++
		fixture.providers = append(fixture.providers, provider.(*fake.Provider))
		return provider, nil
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

func TestFakeSubmitAndArtifactScenarioMatrix(t *testing.T) {
	for _, submitMode := range []string{SubmitImmediate, SubmitPending} {
		for _, kind := range []contracts.ArtifactKind{contracts.ArtifactVideo, contracts.ArtifactSlicePlan} {
			t.Run(submitMode+"/"+string(kind), func(t *testing.T) {
				cfg := DefaultConfig()
				cfg.Fake.SubmitMode = submitMode
				cfg.Fake.ArtifactKind = string(kind)
				cfg.Fake.PendingPolls = 2
				cfg.Generation.Width, cfg.Generation.Height, cfg.Generation.FPS = 64, 64, 10
				fixture := newOrchestratorFixture(t, cfg)
				if err := fixture.orch.Start(fixture.job.ID); err != nil {
					t.Fatal(err)
				}
				job := fixture.wait(t)
				if job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
					t.Fatalf("scenario did not deliver: status=%s error=%+v", job.Status, job.LastError)
				}
				if job.Artifacts[0].Kind != kind || job.SubmitAttempts != 1 || job.SubmissionState != contracts.SubmissionAccepted {
					t.Fatalf("unexpected submission/artifact state: %+v", job)
				}
				if fixture.factoryCalls != 1 || len(fixture.providers) != 1 {
					t.Fatalf("job did not use exactly one Provider: %+v", fixture)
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
				if kind == contracts.ArtifactSlicePlan && fixture.renderer.calls != 1 {
					t.Fatal("slice plan did not reach the controlled renderer exactly once")
				}
				if kind == contracts.ArtifactVideo && fixture.renderer.calls != 0 {
					t.Fatal("direct video incorrectly reached the slice renderer")
				}
			})
		}
	}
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
	if job.SubmitAttempts != 0 || job.ProviderRef != "" || fixture.factoryCalls != 0 {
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
			fixture.orch.Factory = func(job *Job, actual map[string]int64) (contracts.Provider, error) {
				provider, err := baseFactory(job, actual)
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

type cancellationProbe struct {
	started chan struct{}
	ctx     context.Context
}

func (p *cancellationProbe) ProbeDuration(ctx context.Context, _ string) (int64, error) {
	p.ctx = ctx
	close(p.started)
	<-ctx.Done()
	return 0, ctx.Err()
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

func TestCancelOutcomePersistsBeforeProbeContextCancellation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Fake.ArtifactKind = string(contracts.ArtifactSlicePlan)
	fixture := newOrchestratorFixture(t, cfg)
	probe := &cancellationProbe{started: make(chan struct{})}
	fixture.orch.Prober = probe
	if err := fixture.orch.Start(fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-probe.started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not reach the cancellation gate")
	}
	persistCalls := 0
	var contextAtOutcomePersist error
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 2 {
			contextAtOutcomePersist = probe.ctx.Err()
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
	if job.Status != contracts.JobCancelled || job.CancelOutcome != "local_only" {
		t.Fatalf("probe cancellation was misclassified: %+v", job)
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

func TestPersistenceFailurePreventsSubmit(t *testing.T) {
	fixture := newOrchestratorFixture(t, DefaultConfig())
	persistCalls := 0
	fixture.store.persistHook = func() error {
		persistCalls++
		if persistCalls == 1 {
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
	if job.Status != contracts.JobQueued || job.SubmitAttempts != 0 {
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
		if persistCalls == 2 {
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
		if persistCalls == 4 {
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
