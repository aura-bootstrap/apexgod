package v3engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/renderer"
	"fengshen-slicer/generation_server/sliceplan"
	"fengshen-slicer/internal/v3store"
)

func prepareSucceeded(t *testing.T, engine *Engine, fake *fakeGeneration, job *v3store.Job) {
	t.Helper()
	if err := engine.createRemote(context.Background(), job); err != nil {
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
	job := createEngineJob(t, engine, t.TempDir(), nil)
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
	job := createEngineJob(t, engine, t.TempDir(), nil)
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
			job := createEngineJob(t, engine, output, nil)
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
		job := createEngineJob(t, engine, t.TempDir(), nil)
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobNeedsReview || fake.mediaCalls != 0 {
			t.Fatalf("cross-owner response was accepted: %+v", loaded)
		}
	})
}

type countingRenderer struct{ calls int }

func (r *countingRenderer) Render(context.Context, *sliceplan.Plan, map[string]string, string, sliceplan.Limits) error {
	r.calls++
	return nil
}

type scriptedRenderer struct {
	calls             int
	temporaryFailures int
	failure           error
}

func (r *scriptedRenderer) Render(_ context.Context, _ *sliceplan.Plan, _ map[string]string, output string, _ sliceplan.Limits) error {
	r.calls++
	if r.calls <= r.temporaryFailures {
		return &TemporaryRendererError{}
	}
	if r.failure != nil {
		return r.failure
	}
	return os.WriteFile(output, []byte("rendered-plan"), 0o600)
}

func TestTemporaryRendererFailureCanRecoverWithoutFailingArtifact(t *testing.T) {
	plan := []byte(`{"schema_version":1,"materials":[{"id":"m1"}],"operations":[{"operation":"trim","material_id":"m1","start_ms":0,"end_ms":100}],"output":{"width":64,"height":64,"fps":10,"format":"mp4"}}`)
	fake := newFakeGeneration(t)
	fake.setArtifacts(contracts.ArtifactSlicePlan, plan)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	scripted := &scriptedRenderer{temporaryFailures: 1}
	engine.Renderer = scripted
	input := filepath.Join(t.TempDir(), "input.mp4")
	if err := os.WriteFile(input, []byte("local-input"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 1000, Path: input}})
	prepareSucceeded(t, engine, fake, job)
	err := engine.Run(context.Background(), job.ID)
	var temporary *TemporaryRendererError
	if !errors.As(err, &temporary) {
		t.Fatalf("temporary renderer error=%v", err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobRunning || loaded.Artifacts[0].State == v3store.ArtifactFailed {
		t.Fatalf("temporary renderer failure damaged job or artifact: %+v", loaded)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ = store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded || scripted.calls != 2 {
		t.Fatalf("renderer did not recover: status=%s calls=%d", loaded.Status, scripted.calls)
	}
	output, _ := store.DeliveryPath(loaded, "artifact-1")
	if data, err := os.ReadFile(output); err != nil || string(data) != "rendered-plan" {
		t.Fatalf("recovered delivery=%q err=%v", data, err)
	}
}

func TestPermanentRendererFailureFailsArtifactWithoutRetry(t *testing.T) {
	plan := []byte(`{"schema_version":1,"materials":[{"id":"m1"}],"operations":[{"operation":"trim","material_id":"m1","start_ms":0,"end_ms":100}],"output":{"width":64,"height":64,"fps":10,"format":"mp4"}}`)
	fake := newFakeGeneration(t)
	fake.setArtifacts(contracts.ArtifactSlicePlan, plan)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	scripted := &scriptedRenderer{failure: errors.New("invalid render")}
	engine.Renderer = scripted
	input := filepath.Join(t.TempDir(), "input.mp4")
	if err := os.WriteFile(input, []byte("local-input"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 1000, Path: input}})
	prepareSucceeded(t, engine, fake, job)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobFailed || loaded.Artifacts[0].State != v3store.ArtifactFailed || scripted.calls != 1 {
		t.Fatalf("permanent renderer failure was retried or ignored: job=%+v calls=%d", loaded, scripted.calls)
	}
}

func TestMaliciousSlicePlanRejectedBeforeRenderer(t *testing.T) {
	fake := newFakeGeneration(t)
	plan := []byte(`{"schema_version":1,"materials":[{"id":"m1"}],"operations":[{"operation":"trim","material_id":"m1","start_ms":0,"end_ms":100}],"output":{"width":64,"height":64,"fps":10,"format":"mp4"},"filter":"shell; calc.exe"}`)
	fake.setArtifacts(contracts.ArtifactSlicePlan, plan)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	counting := &countingRenderer{}
	engine.Renderer = counting
	input := filepath.Join(t.TempDir(), "input.mp4")
	if err := os.WriteFile(input, []byte("not-probed"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 1000, Path: input}})
	prepareSucceeded(t, engine, fake, job)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobFailed || counting.calls != 0 {
		t.Fatalf("malicious plan reached renderer or succeeded: status=%s calls=%d", loaded.Status, counting.calls)
	}
}

func bundledBinaries(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("repository integration binaries are Windows executables")
	}
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime caller")
	}
	backend := filepath.Dir(filepath.Dir(filepath.Dir(filename)))
	ffmpeg := filepath.Join(backend, "bin", "ffmpeg.exe")
	ffprobe := filepath.Join(backend, "bin", "ffprobe.exe")
	for _, binary := range []string{ffmpeg, ffprobe} {
		if _, err := os.Stat(binary); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				t.Skipf("bundled media binaries unavailable: %v", err)
			}
			t.Fatal(err)
		}
	}
	return ffmpeg, ffprobe
}

func generateMedia(t *testing.T, ffmpeg string) string {
	t.Helper()
	input := filepath.Join(t.TempDir(), "input.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, ffmpeg, "-y", "-loglevel", "error", "-f", "lavfi", "-i",
		"testsrc=size=64x64:rate=10", "-t", "2", "-an", "-c:v", "libx264", "-pix_fmt", "yuv420p", input)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate media: %v\n%s", err, output)
	}
	return input
}

func TestSlicePlanRevalidationAndRealFFmpegDelivery(t *testing.T) {
	ffmpeg, ffprobe := bundledBinaries(t)
	input := generateMedia(t, ffmpeg)
	plan := []byte(`{"schema_version":1,"materials":[{"id":"m1"}],"operations":[{"operation":"trim","material_id":"m1","start_ms":250,"end_ms":1250}],"output":{"width":64,"height":64,"fps":10,"format":"mp4"}}`)
	fake := newFakeGeneration(t)
	fake.setArtifacts(contracts.ArtifactSlicePlan, plan)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	engine.Renderer = SharedRenderer{Renderer: renderer.Renderer{FFmpegPath: ffmpeg, FFprobePath: ffprobe}}
	job := createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 2000, Path: input}})
	prepareSucceeded(t, engine, fake, job)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := engine.Run(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded {
		t.Fatalf("real SlicePlan render failed: %+v", loaded)
	}
	output, _ := store.DeliveryPath(loaded, "artifact-1")
	data, err := os.ReadFile(output)
	if err != nil || len(data) < 12 || string(data[4:8]) != "ftyp" {
		t.Fatalf("rendered output is not MP4: %d bytes, %v", len(data), err)
	}
	command := exec.CommandContext(ctx, ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", output)
	probe, err := command.CombinedOutput()
	if err != nil || strings.TrimSpace(string(probe)) == "" {
		t.Fatalf("ffprobe rendered output: %v %s", err, probe)
	}
	if len(fake.materials) == 0 || strings.Contains(string(fake.inputs[0]), input) {
		t.Fatal("local media path crossed the generation boundary")
	}
}

func TestSlicePlanActualDurationIsRevalidated(t *testing.T) {
	ffmpeg, ffprobe := bundledBinaries(t)
	input := generateMedia(t, ffmpeg)
	plan := []byte(`{"schema_version":1,"materials":[{"id":"m1"}],"operations":[{"operation":"trim","material_id":"m1","start_ms":0,"end_ms":3000}],"output":{"width":64,"height":64,"fps":10,"format":"mp4"}}`)
	fake := newFakeGeneration(t)
	fake.setArtifacts(contracts.ArtifactSlicePlan, plan)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	engine.Renderer = SharedRenderer{Renderer: renderer.Renderer{FFmpegPath: ffmpeg, FFprobePath: ffprobe}}
	job := createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 4000, Path: input}})
	prepareSucceeded(t, engine, fake, job)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobFailed {
		t.Fatalf("plan beyond actual media duration was accepted: %+v", loaded)
	}
	output, _ := store.DeliveryPath(loaded, "artifact-1")
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid duration plan produced a final output")
	}
}
