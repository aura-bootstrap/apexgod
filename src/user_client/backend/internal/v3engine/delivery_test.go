package v3engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/v3store"
)

func prepareSucceeded(t *testing.T, engine *Engine, fake *fakeGeneration, job *v3store.Job) {
	t.Helper()
	if err := engine.prepareImage(context.Background(), job, true, true); err != nil {
		t.Fatal(err)
	}
	job, err := engine.Store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.createRemote(context.Background(), job, true, true); err != nil {
		t.Fatal(err)
	}
	remote := fake.onlyJob()
	if remote == nil {
		current, _ := engine.Store.Get(context.Background(), job.ID)
		t.Fatalf("create did not attach a fake remote job: local=%+v attempts=%d", current, fake.createAttempts)
	}
	fake.mu.Lock()
	remote.status = contracts.JobSucceeded
	view := fake.view(remote)
	fake.mu.Unlock()
	if err := engine.Store.ApplyRemote(context.Background(), job.ID, &view); err != nil {
		t.Fatal(err)
	}
}

func TestValidSourcePartRecoversWithoutRedownload(t *testing.T) {
	fake := newFakeGeneration(t)
	body := []byte("complete-before-crash")
	fake.setArtifacts(contracts.ArtifactVideo, body)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	job := createEngineJob(t, engine, t.TempDir())
	prepareSucceeded(t, engine, fake, job)
	part, cache, _ := store.SourcePaths(job.ID, "artifact-1")
	if err := os.MkdirAll(filepath.Dir(part), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.mediaCalls != 0 || fake.downloadAuthCalls != 0 {
		t.Fatalf("valid part was permanently redownloaded: media=%d auth=%d", fake.mediaCalls, fake.downloadAuthCalls)
	}
	if _, err := os.Stat(cache); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded {
		t.Fatalf("recovered part was not delivered: %+v", loaded)
	}
}

func TestValidFinalFileRecoversDeliveryRecordWithoutRedownload(t *testing.T) {
	fake := newFakeGeneration(t)
	body := []byte("renamed-before-database-commit")
	fake.setArtifacts(contracts.ArtifactVideo, body)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	job := createEngineJob(t, engine, t.TempDir())
	prepareSucceeded(t, engine, fake, job)
	_, cache, _ := store.SourcePaths(job.ID, "artifact-1")
	if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkSourceReady(context.Background(), job.ID, "artifact-1", cache); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	finalPath, _ := store.DeliveryPath(loaded, "artifact-1")
	if err := os.WriteFile(finalPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeliveryDigest(context.Background(), job.ID, "artifact-1", finalPath, int64(len(body)), loaded.Artifacts[0].SHA256); err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.mediaCalls != 0 || fake.downloadAuthCalls != 0 {
		t.Fatal("valid final file caused a redownload")
	}
	loaded, _ = store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded || loaded.Artifacts[0].State != v3store.ArtifactDone {
		t.Fatalf("delivery record was not recovered: %+v", loaded)
	}
}

func TestArtifactHashSizeAndOwnershipFailuresCannotBecomeSuccess(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*fakeGeneration)
		wantStatus contracts.JobStatus
	}{
		{name: "hash", mutate: func(fake *fakeGeneration) { fake.bodies["artifact-1"] = []byte("tampered-video") }, wantStatus: contracts.JobFailed},
		{name: "size", mutate: func(fake *fakeGeneration) { fake.bodies["artifact-1"] = []byte("x") }, wantStatus: contracts.JobFailed},
		{name: "download metadata ownership", mutate: func(fake *fakeGeneration) { fake.authMetadataChange = true }, wantStatus: contracts.JobFailed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGeneration(t)
			fake.setArtifacts(contracts.ArtifactVideo, []byte("expected-video"))
			test.mutate(fake)
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			engine := newTestEngine(t, store, fake, nil)
			output := t.TempDir()
			job := createEngineJob(t, engine, output)
			prepareSucceeded(t, engine, fake, job)
			if err := engine.Run(context.Background(), job.ID); err != nil {
				t.Fatal(err)
			}
			loaded, _ := store.Get(context.Background(), job.ID)
			if loaded.Status != test.wantStatus {
				t.Fatalf("invalid artifact reached %s, want %s", loaded.Status, test.wantStatus)
			}
			finalPath, _ := store.DeliveryPath(loaded, "artifact-1")
			if _, err := os.Stat(finalPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid artifact was delivered")
			}
			serialized, _ := json.Marshal(loaded)
			if strings.Contains(string(serialized), "do-not-log") || strings.Contains(string(serialized), fake.onlyJob().token) {
				t.Fatalf("failure leaked signed URL or token: %s", serialized)
			}
		})
	}

	t.Run("job ownership", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
		fake.setArtifacts(contracts.ArtifactVideo, []byte("video"))
		fake.wrongGetID = true
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir())
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobNeedsReview || fake.mediaCalls != 0 {
			t.Fatalf("cross-owner response was accepted: %+v", loaded)
		}
	})
}

func TestSlicePlanArtifactFailsClosedWithoutLocalRendering(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactSlicePlan, []byte("not-a-video"))
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	job := createEngineJob(t, engine, t.TempDir())
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobNeedsReview || len(loaded.Artifacts) != 0 || fake.mediaCalls != 0 || fake.downloadAuthCalls != 0 {
		t.Fatalf("SlicePlan reached user delivery: job=%+v media=%d auth=%d", loaded, fake.mediaCalls, fake.downloadAuthCalls)
	}
	output, _ := store.DeliveryPath(loaded, "artifact-1")
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("SlicePlan produced a local output")
	}
}
