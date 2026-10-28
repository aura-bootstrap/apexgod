package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

func testExecutionSnapshot() contracts.ExecutionSnapshot {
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

const testImageSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func testJob(id, principal, key, hash string, now time.Time) *contracts.Job {
	input, _ := json.Marshal(contracts.PortraitVideoInput{
		Image:      contracts.ImageRef{ImageID: "image-" + id, SHA256: testImageSHA},
		TemplateID: "template-1", TemplateVersion: 1, Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	})
	return &contracts.Job{
		ID: id, Principal: principal, IdempotencyKey: key, RequestHash: hash,
		Status: contracts.JobQueued, Input: input, Materials: []contracts.Material{},
		ConfigRef:         contracts.ConfigRef{Track: "v3", ParamVersion: 1, ContractVersion: 2},
		ExecutionSnapshot: testExecutionSnapshot(),
		PolicySnapshot: contracts.PolicySnapshot{
			Provider: "fake", AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo},
			MaxJobsPerPrincipal: 10, QuotaUnits: 2, MaxActiveQuotaUnits: 5, MaxInputBytes: 4096,
			MaxOutputDurationMS: 60000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
			MaxArtifacts: 4, MaxArtifactBytes: 1 << 20, MaxRefinementAttempts: 3, RefineLeaseMS: 1000,
			MaxSubmitAttempts: 3, SubmitLeaseMS: 1000, PollInitialMS: 10, PollMaxMS: 100, PollLeaseMS: 1000,
			MaxPolls: 5, ArtifactRetentionSeconds: 3600,
		},
		SubmissionState: contracts.SubmissionNone, NextPollAt: now,
		QuotaReservation: contracts.QuotaReservation{
			ID: "reservation-" + id, Principal: principal, JobID: id, Units: 2, Limit: 5,
			State: contracts.QuotaReserved, CreatedAt: now, UpdatedAt: now,
		},
		Artifacts: []contracts.Artifact{}, AccessTokenHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		RetainUntil: now.Add(time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now,
	}
}

func testRecord(job *contracts.Job) *contracts.IdempotencyRecord {
	return &contracts.IdempotencyRecord{
		Principal: job.Principal, IdempotencyKey: job.IdempotencyKey,
		RequestHash: job.RequestHash, JobID: job.ID, CreatedAt: job.CreatedAt,
	}
}

func testRefinement(t *testing.T, job *contracts.Job) *contracts.RefinementResult {
	t.Helper()
	value, err := contracts.NewRefinementResult(job.ExecutionSnapshot.Template, contracts.RefineResult{
		RefinedVisual: "微调画面", RefinedDialogue: "微调台词", UpstreamRequestID: "refine-request-1",
	}, job.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	return &value
}

func moveTestJobToSubmitting(t *testing.T, repository *MemoryRepository, jobID string, now time.Time) {
	t.Helper()
	if _, err := Mutate(context.Background(), repository, jobID, now, func(job *contracts.Job) error {
		job.Status = contracts.JobRefining
		job.RefinementAttempts++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Mutate(context.Background(), repository, jobID, now, func(job *contracts.Job) error {
		job.Refinement = testRefinement(t, job)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Mutate(context.Background(), repository, jobID, now, func(job *contracts.Job) error {
		job.Status = contracts.JobSubmitting
		job.SubmissionState = contracts.SubmissionInFlight
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func testImage(job *contracts.Job) *contracts.ImageValidation {
	return &contracts.ImageValidation{
		ImageID: "image-" + job.ID, Principal: job.Principal, StorageKey: "images/image-" + job.ID + "/source",
		SHA256: testImageSHA, Size: 1, Status: contracts.ImageValidated, ConfigRef: job.ConfigRef,
		ExpiresAt: job.CreatedAt.Add(24 * time.Hour), CreatedAt: job.CreatedAt.Add(-time.Minute),
		UpdatedAt: job.CreatedAt.Add(-time.Minute), Version: 2,
	}
}

func seedTestImage(t *testing.T, repository *MemoryRepository, job *contracts.Job) *contracts.ImageValidation {
	t.Helper()
	image := testImage(job)
	if _, err := repository.GetImage(context.Background(), image.ImageID); err == nil {
		return image
	}
	uploaded := *image
	uploaded.Status = contracts.ImageUploaded
	uploaded.Version = 1
	if err := repository.CreateImage(context.Background(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if err := repository.SaveImage(context.Background(), 1, image); err != nil {
		t.Fatal(err)
	}
	return image
}

func createMemoryJob(t *testing.T, repository *MemoryRepository, job *contracts.Job) (*contracts.Job, bool, error) {
	t.Helper()
	image := seedTestImage(t, repository, job)
	return repository.Create(context.Background(), job, testRecord(job), image)
}

func TestMemoryConcurrentIdempotentCreate(t *testing.T) {
	repository := NewMemoryRepository()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const callers = 24
	sharedJob := testJob("shared-job", "principal-a", "same-key", "same-hash", now)
	sharedImage := seedTestImage(t, repository, sharedJob)
	var created atomic.Int32
	ids := make(chan string, callers)
	errorsChannel := make(chan error, callers)
	var wait sync.WaitGroup
	for index := 0; index < callers; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			job := testJob("shared-job", "principal-a", "same-key", "same-hash", now)
			createdJob, wasCreated, err := repository.Create(context.Background(), job, testRecord(job), sharedImage)
			if err != nil {
				errorsChannel <- err
				return
			}
			if wasCreated {
				created.Add(1)
			}
			ids <- createdJob.ID
		}()
	}
	wait.Wait()
	close(ids)
	close(errorsChannel)
	for err := range errorsChannel {
		t.Fatalf("concurrent create: %v", err)
	}
	if created.Load() != 1 {
		t.Fatalf("created count = %d, want 1", created.Load())
	}
	var first string
	for id := range ids {
		if first == "" {
			first = id
		}
		if id != first {
			t.Fatalf("idempotent replay returned %q and %q", first, id)
		}
	}
	if reserved := repository.ReservedUnits("principal-a"); reserved != 2 {
		t.Fatalf("reserved units = %d, want exactly one reservation", reserved)
	}
	original, err := repository.Get(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	conflicting := testJob("different-job", "principal-a", "same-key", "different-hash", now)
	if _, _, err := createMemoryJob(t, repository, conflicting); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key/different hash error = %v", err)
	}
	differentJob := testJob("different-job", "principal-a", "same-key", "same-hash", now)
	if _, _, err := createMemoryJob(t, repository, differentJob); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key/different job identity error = %v", err)
	}
	differentToken := testJob(first, "principal-a", "same-key", "same-hash", now)
	differentToken.AccessTokenHash = "1123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, _, err := createMemoryJob(t, repository, differentToken); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key/different token error = %v", err)
	}
	afterConflicts, err := repository.Get(context.Background(), first)
	if err != nil || afterConflicts.Version != original.Version || afterConflicts.AccessTokenHash != original.AccessTokenHash {
		t.Fatalf("conflicting replay mutated the original job: %#v, %v", afterConflicts, err)
	}
	otherPrincipal := testJob("other-principal-job", "principal-b", "same-key", "same-hash", now)
	if _, wasCreated, err := createMemoryJob(t, repository, otherPrincipal); err != nil || !wasCreated {
		t.Fatalf("principal idempotency isolation: created=%v err=%v", wasCreated, err)
	}
	original.Input[0] = 'X'
	stored, _ := repository.Get(context.Background(), first)
	if string(stored.Input) == string(original.Input) {
		t.Fatal("repository returned mutable internal job storage")
	}
}

func TestMemoryImageConsumptionAndReplayAreAtomic(t *testing.T) {
	repository := NewMemoryRepository()
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	first := testJob("image-job-a", "principal", "image-key-a", "image-hash-a", now)
	first.RetainUntil = now.Add(72 * time.Hour)
	image := seedTestImage(t, repository, first)
	createdJob, created, err := repository.Create(context.Background(), first, testRecord(first), image)
	if err != nil || !created {
		t.Fatalf("create image job: created=%v err=%v", created, err)
	}
	stored, err := repository.GetImage(context.Background(), image.ImageID)
	if err != nil || stored.Status != contracts.ImageConsumed || stored.JobID != createdJob.ID || stored.Version != 3 ||
		!stored.ExpiresAt.Equal(first.RetainUntil) {
		t.Fatalf("consumed image = %#v, %v", stored, err)
	}
	replayed, created, err := repository.Create(context.Background(), first, testRecord(first), image)
	if err != nil || created || replayed.ID != first.ID {
		t.Fatalf("image job replay: created=%v job=%#v err=%v", created, replayed, err)
	}
	second := testJob("image-job-b", "principal", "image-key-b", "image-hash-b", now)
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal(second.Input, &input); err != nil {
		t.Fatal(err)
	}
	input.Image.ImageID = image.ImageID
	second.Input, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repository.Create(context.Background(), second, testRecord(second), image); !errors.Is(err, ErrImageConflict) {
		t.Fatalf("second image consumer error = %v", err)
	}
	after, err := repository.GetImage(context.Background(), image.ImageID)
	if err != nil || after.Version != stored.Version || after.JobID != first.ID {
		t.Fatalf("failed replay mutated consumed image = %#v, %v", after, err)
	}
	if repository.ActiveJobs("principal") != 1 || repository.ReservedUnits("principal") != 2 {
		t.Fatal("image replay or conflict changed quota")
	}
}

func TestMemoryQuotaSettlementAndNeedsReviewRetention(t *testing.T) {
	repository := NewMemoryRepository()
	ctx := context.Background()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"job-a", "job-b"} {
		job := testJob(id, "principal", "key-"+id, "hash-"+id, now)
		if _, created, err := createMemoryJob(t, repository, job); err != nil || !created {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	third := testJob("job-c", "principal", "key-c", "hash-c", now)
	if _, _, err := createMemoryJob(t, repository, third); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("quota error = %v", err)
	}
	thirdImage, err := repository.GetImage(context.Background(), "image-"+third.ID)
	if err != nil || thirdImage.Status != contracts.ImageValidated || thirdImage.Version != 2 {
		t.Fatalf("quota failure consumed its image = %#v, %v", thirdImage, err)
	}
	moveTestJobToSubmitting(t, repository, "job-a", now)
	if _, err := Mutate(ctx, repository, "job-a", now, func(job *contracts.Job) error {
		job.Status = contracts.JobFailed
		job.QuotaReservation.State = contracts.QuotaReleased
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := repository.ReservedUnits("principal"); got != 2 {
		t.Fatalf("reserved after release = %d, want 2", got)
	}
	if _, created, err := createMemoryJob(t, repository, third); err != nil || !created {
		t.Fatalf("create after release: created=%v err=%v", created, err)
	}
	moveTestJobToSubmitting(t, repository, "job-c", now)
	if _, err := Mutate(ctx, repository, "job-c", now, func(job *contracts.Job) error {
		job.Status = contracts.JobNeedsReview
		job.SubmissionState = contracts.SubmissionUnknown
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := repository.ReservedUnits("principal"); got != 4 {
		t.Fatalf("needs_review must retain quota, reserved = %d", got)
	}
	due, err := repository.Due(ctx, now.Add(24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range due {
		if job.Status == contracts.JobNeedsReview || job.Status.Terminal() {
			t.Fatalf("non-recoverable job %s was scheduled", job.ID)
		}
	}
	if got := repository.ActiveJobs("principal"); got != 2 {
		t.Fatalf("active and needs_review jobs must both retain a job slot: %d", got)
	}
}

func TestMemoryJobLimitReplayAndTerminalRelease(t *testing.T) {
	repository := NewMemoryRepository()
	ctx := context.Background()
	now := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)
	first := testJob("job-a", "principal", "key-a", "hash-a", now)
	first.PolicySnapshot.MaxJobsPerPrincipal = 1
	if _, created, err := createMemoryJob(t, repository, first); err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}
	if _, created, err := createMemoryJob(t, repository, first); err != nil || created {
		t.Fatalf("replay at job limit: created=%v err=%v", created, err)
	}
	if got := repository.ActiveJobs(first.Principal); got != 1 {
		t.Fatalf("idempotent replay changed active jobs: %d", got)
	}
	second := testJob("job-b", "principal", "key-b", "hash-b", now)
	second.PolicySnapshot.MaxJobsPerPrincipal = 1
	if _, _, err := createMemoryJob(t, repository, second); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("job limit error = %v", err)
	}
	moveTestJobToSubmitting(t, repository, first.ID, now)
	terminal, err := Mutate(ctx, repository, first.ID, now, func(job *contracts.Job) error {
		job.Status = contracts.JobFailed
		job.QuotaReservation.State = contracts.QuotaReleased
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := repository.ActiveJobs(first.Principal); got != 0 {
		t.Fatalf("terminal settlement retained a job slot: %d", got)
	}
	duplicate := CloneJob(terminal)
	duplicate.Version++
	if err := repository.Save(ctx, terminal.Version, duplicate); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("duplicate terminal settlement error = %v", err)
	}
	if got := repository.ActiveJobs(first.Principal); got != 0 {
		t.Fatalf("duplicate terminal settlement changed active jobs: %d", got)
	}
	if _, created, err := createMemoryJob(t, repository, second); err != nil || !created {
		t.Fatalf("create after terminal release: created=%v err=%v", created, err)
	}
	if got := repository.ActiveJobs(first.Principal); got != 1 {
		t.Fatalf("replacement job did not occupy exactly one slot: %d", got)
	}
}

func TestCloneJobDeepCopiesArtifactPolicy(t *testing.T) {
	now := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	original := testJob("clone-job", "principal", "key", "hash", now)
	original.PolicySnapshot.AllowedArtifactKinds = []contracts.ArtifactKind{contracts.ArtifactVideo}
	clone := CloneJob(original)
	clone.PolicySnapshot.AllowedArtifactKinds[0] = contracts.ArtifactSlicePlan
	if original.PolicySnapshot.AllowedArtifactKinds[0] != contracts.ArtifactVideo {
		t.Fatal("cloning shared the artifact policy backing array")
	}
	if validateImmutable(original, clone) {
		t.Fatal("artifact policy mutation passed the immutable-field check")
	}
}

func TestExecutionSnapshotIsImmutable(t *testing.T) {
	now := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	original := testJob("execution-immutable", "principal", "key", "hash", now)
	for _, test := range []struct {
		name   string
		mutate func(*contracts.ExecutionSnapshot)
	}{
		{name: "template", mutate: func(snapshot *contracts.ExecutionSnapshot) { snapshot.Template.DialogueText = "替换台词" }},
		{name: "deepseek", mutate: func(snapshot *contracts.ExecutionSnapshot) {
			snapshot.DeepSeek.SecretARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:other"
		}},
		{name: "minimax", mutate: func(snapshot *contracts.ExecutionSnapshot) { snapshot.MiniMax.URL = "https://other.example/v2" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			next := CloneJob(original)
			test.mutate(&next.ExecutionSnapshot)
			if validateImmutable(original, next) {
				t.Fatal("execution snapshot mutation passed the immutable-field check")
			}
		})
	}
}

func TestSuccessfulArtifactKindsMustMatchPolicy(t *testing.T) {
	now := time.Date(2026, 2, 4, 0, 0, 0, 0, time.UTC)
	old := testJob("artifact-policy", "principal", "key", "hash", now)
	old.Status = contracts.JobRunning
	next := CloneJob(old)
	next.Status = contracts.JobSucceeded
	next.QuotaReservation.State = contracts.QuotaConsumed
	next.Artifacts = []contracts.Artifact{{Kind: contracts.ArtifactSlicePlan}}
	if err := ValidateTransition(old, next); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("forbidden successful artifact error = %v", err)
	}
	next.Artifacts[0].Kind = contracts.ArtifactVideo
	if err := ValidateTransition(old, next); err != nil {
		t.Fatalf("allowed successful artifact rejected: %v", err)
	}
}

func TestStateMachineRejectsIllegalTransitions(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		from, to contracts.JobStatus
		valid    bool
	}{
		{contracts.JobQueued, contracts.JobRefining, true},
		{contracts.JobRefining, contracts.JobSubmitting, true},
		{contracts.JobRefining, contracts.JobFailed, true},
		{contracts.JobSubmitting, contracts.JobRunning, true},
		{contracts.JobSubmitting, contracts.JobNeedsReview, true},
		{contracts.JobRunning, contracts.JobCancelRequested, true},
		{contracts.JobQueued, contracts.JobSubmitting, false},
		{contracts.JobRefining, contracts.JobRunning, false},
		{contracts.JobCancelRequested, contracts.JobCancelled, true},
		{contracts.JobCancelRequested, contracts.JobSucceeded, true},
		{contracts.JobRunning, contracts.JobQueued, false},
		{contracts.JobRunning, contracts.JobSubmitting, false},
		{contracts.JobSucceeded, contracts.JobRunning, false},
		{contracts.JobNeedsReview, contracts.JobQueued, false},
		{contracts.JobCancelled, contracts.JobCancelRequested, false},
	}
	for _, test := range tests {
		t.Run(string(test.from)+"->"+string(test.to), func(t *testing.T) {
			old := testJob("state-job", "principal", "key", "hash", now)
			old.Status = test.from
			if test.from == contracts.JobRefining && test.to == contracts.JobSubmitting {
				old.Refinement = testRefinement(t, old)
				old.RefinementAttempts = 1
			}
			next := CloneJob(old)
			next.Status = test.to
			switch test.to {
			case contracts.JobSucceeded:
				next.QuotaReservation.State = contracts.QuotaConsumed
			case contracts.JobFailed, contracts.JobCancelled:
				next.QuotaReservation.State = contracts.QuotaReleased
			}
			err := ValidateTransition(old, next)
			if test.valid && err != nil {
				t.Fatalf("valid transition rejected: %v", err)
			}
			if !test.valid && !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("invalid transition error = %v", err)
			}
		})
	}
	old := testJob("immutable", "principal", "key", "hash", now)
	old.Status = contracts.JobRunning
	old.ProviderRef = "upstream-1"
	next := CloneJob(old)
	next.ProviderRef = "upstream-2"
	if err := ValidateTransition(old, next); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("provider reference overwrite error = %v", err)
	}
	next = CloneJob(old)
	next.Status = contracts.JobSucceeded
	next.QuotaReservation.State = contracts.QuotaReserved
	if err := ValidateTransition(old, next); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("success without quota consumption error = %v", err)
	}
}

func TestRefinementPersistenceAndSubmissionGuards(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	queued := testJob("refinement-state", "principal", "key", "hash", now)
	early := CloneJob(queued)
	early.Refinement = testRefinement(t, early)
	if err := ValidateTransition(queued, early); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("refinement persisted outside refining: %v", err)
	}
	refining := CloneJob(queued)
	refining.Status = contracts.JobRefining
	refining.RefinementAttempts = 1
	persisted := CloneJob(refining)
	persisted.Refinement = testRefinement(t, persisted)
	if err := ValidateTransition(refining, persisted); err != nil {
		t.Fatalf("valid refinement persistence rejected: %v", err)
	}
	changed := CloneJob(persisted)
	changed.Refinement.RefinedDialogue = "被覆盖的台词"
	if err := ValidateTransition(persisted, changed); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("persisted refinement overwrite error = %v", err)
	}
	changed = CloneJob(persisted)
	changed.RefinementAttempts++
	if err := ValidateTransition(persisted, changed); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("settled refinement attempt changed: %v", err)
	}
	withoutResult := CloneJob(refining)
	withoutResult.Status = contracts.JobSubmitting
	if err := ValidateTransition(refining, withoutResult); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("submitting without refinement error = %v", err)
	}
	submitting := CloneJob(persisted)
	submitting.Status = contracts.JobSubmitting
	submitting.SubmissionState = contracts.SubmissionInFlight
	if err := ValidateTransition(persisted, submitting); err != nil {
		t.Fatalf("submitting with persisted refinement rejected: %v", err)
	}
}

func TestSchedulingRecoveryAndCAS(t *testing.T) {
	repository := NewMemoryRepository()
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	job := testJob("scheduled", "principal", "key", "hash", now)
	job.NextPollAt = now.Add(time.Minute)
	if _, _, err := createMemoryJob(t, repository, job); err != nil {
		t.Fatal(err)
	}
	if due, _ := repository.Due(ctx, now, 10); len(due) != 0 {
		t.Fatal("future job was due too early")
	}
	if due, _ := repository.Due(ctx, now.Add(time.Minute), 10); len(due) != 1 {
		t.Fatal("recoverable queued job was not due")
	}
	moveTestJobToSubmitting(t, repository, job.ID, now.Add(time.Minute))
	updated, err := Mutate(ctx, repository, job.ID, now.Add(time.Minute), func(job *contracts.Job) error {
		job.LeaseID = "lease-1"
		job.LeaseUntil = now.Add(2 * time.Minute)
		job.NextPollAt = job.LeaseUntil
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stale := CloneJob(updated)
	stale.Version++
	if err := repository.Save(ctx, 1, stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale CAS error = %v", err)
	}
	if due, _ := repository.Due(ctx, now.Add(2*time.Minute), 10); len(due) != 1 || due[0].SubmissionState != contracts.SubmissionInFlight {
		t.Fatalf("expired submitting lease not recoverable: %#v", due)
	}
}

func TestMemoryCreateRejectsMismatchedRecordWithoutReservingQuota(t *testing.T) {
	repository := NewMemoryRepository()
	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	job := testJob("invalid-create", "principal", "key", "hash", now)
	record := testRecord(job)
	record.Principal = "another-principal"
	image := seedTestImage(t, repository, job)
	if _, _, err := repository.Create(context.Background(), job, record, image); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("mismatched create record error = %v", err)
	}
	if reserved := repository.ReservedUnits(job.Principal); reserved != 0 {
		t.Fatalf("invalid create reserved %d units", reserved)
	}
	storedImage, err := repository.GetImage(context.Background(), image.ImageID)
	if err != nil || storedImage.Status != contracts.ImageValidated {
		t.Fatalf("invalid create consumed its image = %#v, %v", storedImage, err)
	}
	if err := repository.Save(context.Background(), 1, nil); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("nil Save error = %v", err)
	}
}
