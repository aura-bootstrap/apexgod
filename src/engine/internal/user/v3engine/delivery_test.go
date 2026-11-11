package v3engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/engine/internal/user/v3store"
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

type fakeVideoConverter struct {
	calls            int
	sourcePath       string
	partPath         string
	outputResolution string
	body             []byte
	failure          error
}

func (f *fakeVideoConverter) Convert(_ context.Context, sourcePath, partPath, outputResolution string) error {
	f.calls++
	f.sourcePath, f.partPath, f.outputResolution = sourcePath, partPath, outputResolution
	if f.failure != nil {
		return f.failure
	}
	return os.WriteFile(partPath, f.body, 0o600)
}

func createConvertedEngineJob(t *testing.T, engine *Engine, outputDir, outputResolution string) *v3store.Job {
	t.Helper()
	runNow := true
	draft := portraitDraft(t, outputDir)
	draft.OutputResolution = outputResolution
	draft.RunNow = &runNow
	job, err := engine.Create(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestConvertedVideoDeliveryRecordsOwnDigest(t *testing.T) {
	fake := newFakeGeneration(t)
	remoteBody := []byte("remote-video")
	fake.setArtifacts(contracts.ArtifactVideo, remoteBody)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	converter := &fakeVideoConverter{body: []byte("converted-720P")}
	engine.Converter = converter
	job := createConvertedEngineJob(t, engine, t.TempDir(), "720P")
	prepareSucceeded(t, engine, fake, job)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	path, _ := store.DeliveryPath(loaded, "artifact-1")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "converted-720P" || loaded.Status != contracts.JobSucceeded {
		t.Fatalf("converted video was not delivered: data=%q job=%+v err=%v", data, loaded, err)
	}
	size, digest, err := digestFile(path)
	if err != nil || loaded.Artifacts[0].DeliverySize != size || loaded.Artifacts[0].DeliverySHA != digest ||
		loaded.Artifacts[0].DeliverySHA == loaded.Artifacts[0].SHA256 {
		t.Fatalf("converted delivery did not record its own integrity metadata: artifact=%+v err=%v", loaded.Artifacts[0], err)
	}
	source, err := os.ReadFile(converter.sourcePath)
	if err != nil || !bytes.Equal(source, remoteBody) || converter.calls != 1 || converter.outputResolution != "720P" {
		t.Fatalf("converter did not receive the verified remote source: converter=%+v source=%q err=%v", converter, source, err)
	}
	if strings.Contains(strings.Join(fake.inputs, ""), "output_resolution") {
		t.Fatal("local output resolution entered upstream input")
	}
}

func TestConvertedVideoFailuresCannotBecomeDelivered(t *testing.T) {
	tests := []struct {
		name      string
		converter VideoConverter
	}{
		{name: "conversion failed", converter: &fakeVideoConverter{failure: errors.New("converter failed")}},
		{name: "converter unavailable", converter: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGeneration(t)
			fake.setArtifacts(contracts.ArtifactVideo, []byte("remote-video"))
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			engine := newTestEngine(t, store, fake, nil)
			engine.Converter = test.converter
			job := createConvertedEngineJob(t, engine, t.TempDir(), "1080P")
			prepareSucceeded(t, engine, fake, job)
			if err := engine.Run(context.Background(), job.ID); err != nil {
				t.Fatal(err)
			}
			loaded, _ := store.Get(context.Background(), job.ID)
			path, _ := store.DeliveryPath(loaded, "artifact-1")
			if loaded.Status != contracts.JobFailed || loaded.Artifacts[0].State != v3store.ArtifactFailed ||
				loaded.Artifacts[0].DeliverySHA != "" || loaded.Artifacts[0].DeliverySize != 0 {
				t.Fatalf("failed conversion was recorded as delivery: %+v", loaded)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed conversion produced a final file: %v", err)
			}
		})
	}
}

func TestConvertedPartRecoversWithoutReconversionOrRedownload(t *testing.T) {
	fake := newFakeGeneration(t)
	remoteBody := []byte("remote-video")
	convertedBody := []byte("converted-before-crash")
	fake.setArtifacts(contracts.ArtifactVideo, remoteBody)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	converter := &fakeVideoConverter{body: []byte("unexpected-reconversion")}
	engine.Converter = converter
	job := createConvertedEngineJob(t, engine, t.TempDir(), "2K")
	prepareSucceeded(t, engine, fake, job)
	_, cache, _ := store.SourcePaths(job.ID, "artifact-1")
	if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, remoteBody, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkSourceReady(context.Background(), job.ID, "artifact-1", cache); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	finalPath, _ := store.DeliveryPath(loaded, "artifact-1")
	partPath := finalPath + ".part"
	if err := os.WriteFile(partPath, convertedBody, 0o600); err != nil {
		t.Fatal(err)
	}
	size, digest, err := digestFile(partPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeliveryDigest(context.Background(), job.ID, "artifact-1", finalPath, size, digest); err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(finalPath)
	loaded, _ = store.Get(context.Background(), job.ID)
	if err != nil || !bytes.Equal(data, convertedBody) || loaded.Status != contracts.JobSucceeded ||
		converter.calls != 0 || fake.mediaCalls != 0 || fake.downloadAuthCalls != 0 {
		t.Fatalf("converted part was not recovered safely: data=%q job=%+v converter=%d media=%d auth=%d err=%v",
			data, loaded, converter.calls, fake.mediaCalls, fake.downloadAuthCalls, err)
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
