package v3engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/generationapi"
	"fengshen-slicer/internal/v3store"
)

type fakeGuard struct {
	ref                 cardkey.V3ConfigRef
	fetchRefs           []cardkey.V3ConfigRef
	fetchCalls          int
	envelopeCalls       int
	envelopes           []string
	fetchErr            error
	disableAutoDownload bool
}

func (g *fakeGuard) FetchV3(context.Context, string) (*cardkey.V3Config, *cardkey.V3ConfigRef, error) {
	g.fetchCalls++
	if g.fetchErr != nil {
		return nil, nil, g.fetchErr
	}
	if len(g.fetchRefs) > 0 {
		index := g.fetchCalls - 1
		if index >= len(g.fetchRefs) {
			index = len(g.fetchRefs) - 1
		}
		g.ref = g.fetchRefs[index]
	}
	ref := g.ref
	return &cardkey.V3Config{ContractVersion: 2, Client: cardkey.V3ClientConfig{
		UI: cardkey.V3UIConfig{AutoDownload: !g.disableAutoDownload},
	}}, &ref, nil
}

func (g *fakeGuard) GenerationEnvelope(_ context.Context, version string, ref *cardkey.V3ConfigRef) (json.RawMessage, error) {
	if version != "3.1.0" || ref == nil || *ref != g.ref {
		return nil, errors.New("generation envelope identity mismatch")
	}
	g.envelopeCalls++
	envelope := fmt.Sprintf(`{"action":"verify-task","nonce":"nonce-%d","task_info":{"ver":%q}}`, g.envelopeCalls, version)
	g.envelopes = append(g.envelopes, envelope)
	return json.RawMessage(envelope), nil
}

type fakeJob struct {
	id        string
	key       string
	token     string
	ref       contracts.ConfigRef
	status    contracts.JobStatus
	created   time.Time
	updated   time.Time
	polls     []contracts.JobStatus
	pollIndex int
}

type fakeGeneration struct {
	t *testing.T

	mu                   sync.Mutex
	server               *httptest.Server
	jobs                 map[string]*fakeJob
	byKey                map[string]string
	sequence             int
	createAttempts       int
	getAttempts          int
	cancelAttempts       int
	downloadAuthCalls    int
	mediaCalls           int
	envelopes            []string
	idempotencyKeys      []string
	inputs               []string
	configRefs           []contracts.ConfigRef
	materials            [][]contracts.Material
	failCreateOnce       bool
	failCreateAttempts   int
	configStaleResponses int
	pollSequence         []contracts.JobStatus
	cancelSequence       []contracts.JobStatus
	artifacts            []contracts.ArtifactView
	bodies               map[string][]byte
	authMetadataChange   bool
	wrongGetID           bool
	succeedOnReplay      bool
	createStarted        chan struct{}
	createBlock          chan struct{}
}

func newFakeGeneration(t *testing.T) *fakeGeneration {
	fake := &fakeGeneration{t: t, jobs: map[string]*fakeJob{}, byKey: map[string]string{}, bodies: map[string][]byte{}}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(fake.server.Close)
	return fake
}

func bearerJobID(r *http.Request) string {
	path := strings.TrimPrefix(r.URL.Path, "/v1/jobs/")
	return strings.Split(path, "/")[0]
}

func (f *fakeGeneration) authorized(r *http.Request, job *fakeJob) bool {
	return r.Header.Get("Authorization") == "Bearer "+job.token
}

func (f *fakeGeneration) view(job *fakeJob) contracts.JobView {
	status := job.status
	artifacts := []contracts.ArtifactView{}
	if status == contracts.JobSucceeded {
		artifacts = append(artifacts, f.artifacts...)
	}
	return contracts.JobView{
		ID: job.id, Status: status, ConfigRef: job.ref, Artifacts: artifacts,
		CancelRequested: status == contracts.JobCancelRequested,
		CreatedAt:       job.created, UpdatedAt: job.updated,
	}
}

func (f *fakeGeneration) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/jobs":
		f.create(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/jobs/") && strings.HasSuffix(r.URL.Path, "/download"):
		f.authorizeDownload(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/media/"):
		f.media(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
		f.cancel(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/jobs/"):
		f.get(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type fakeCreateRequest struct {
	IdempotencyKey string               `json:"idempotency_key"`
	JobID          string               `json:"job_id"`
	JobAccessToken string               `json:"job_access_token"`
	Input          json.RawMessage      `json:"input"`
	Materials      []contracts.Material `json:"materials"`
	SignedEnvelope json.RawMessage      `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef  `json:"config_ref"`
	ClientVersion  string               `json:"client_version"`
}

func (f *fakeGeneration) create(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		f.t.Error("create unexpectedly used bearer authorization")
	}
	var request fakeCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.createAttempts++
	f.envelopes = append(f.envelopes, string(request.SignedEnvelope))
	f.idempotencyKeys = append(f.idempotencyKeys, request.IdempotencyKey)
	f.inputs = append(f.inputs, string(request.Input))
	f.configRefs = append(f.configRefs, request.ConfigRef)
	f.materials = append(f.materials, append([]contracts.Material(nil), request.Materials...))
	if request.ClientVersion != "3.1.0" || request.ConfigRef.Validate() != nil {
		f.t.Errorf("invalid create identity: %+v", request)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.configStaleResponses > 0 {
		f.configStaleResponses--
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "CONFIG_STALE", "message": "upstream-canary"}})
		return
	}
	job := f.jobs[f.byKey[request.IdempotencyKey]]
	existing := job != nil
	if job == nil {
		f.sequence++
		now := time.Now().UTC()
		job = &fakeJob{id: request.JobID, key: request.IdempotencyKey, token: request.JobAccessToken, ref: request.ConfigRef,
			status: contracts.JobQueued, created: now, updated: now, polls: append([]contracts.JobStatus(nil), f.pollSequence...)}
		f.jobs[job.id] = job
		f.byKey[request.IdempotencyKey] = job.id
	} else if job.id != request.JobID || job.token != request.JobAccessToken {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if f.createStarted != nil {
		close(f.createStarted)
		f.createStarted = nil
	}
	if f.createBlock != nil {
		block := f.createBlock
		f.createBlock = nil
		<-block
	}
	if f.failCreateOnce || f.failCreateAttempts > 0 {
		f.failCreateOnce = false
		if f.failCreateAttempts > 0 {
			f.failCreateAttempts--
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if existing && f.succeedOnReplay {
		job.status = contracts.JobSucceeded
		job.updated = time.Now().UTC()
	}
	status := http.StatusAccepted
	if existing {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contracts.CreateJobResponse{JobID: job.id, Status: job.status, JobAccessToken: job.token, CreatedAt: job.created})
}

func (f *fakeGeneration) jobForRequest(w http.ResponseWriter, r *http.Request) *fakeJob {
	job := f.jobs[bearerJobID(r)]
	if job == nil || !f.authorized(r, job) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "UNAUTHORIZED", "message": "bad token"}})
		return nil
	}
	return job
}

func (f *fakeGeneration) get(w http.ResponseWriter, r *http.Request) {
	job := f.jobForRequest(w, r)
	if job == nil {
		return
	}
	f.getAttempts++
	if job.pollIndex < len(job.polls) {
		job.status = job.polls[job.pollIndex]
		job.pollIndex++
		job.updated = time.Now().UTC()
	}
	view := f.view(job)
	if f.wrongGetID {
		view.ID = "different-owner"
	}
	_ = json.NewEncoder(w).Encode(view)
}

func (f *fakeGeneration) cancel(w http.ResponseWriter, r *http.Request) {
	job := f.jobForRequest(w, r)
	if job == nil {
		return
	}
	f.cancelAttempts++
	if f.cancelAttempts <= len(f.cancelSequence) {
		job.status = f.cancelSequence[f.cancelAttempts-1]
	} else {
		job.status = contracts.JobCancelled
	}
	job.updated = time.Now().UTC()
	_ = json.NewEncoder(w).Encode(f.view(job))
}

func artifactIDFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

func (f *fakeGeneration) authorizeDownload(w http.ResponseWriter, r *http.Request) {
	job := f.jobForRequest(w, r)
	if job == nil {
		return
	}
	f.downloadAuthCalls++
	artifactID := artifactIDFromPath(strings.TrimSuffix(r.URL.Path, "/download"))
	var artifact *contracts.ArtifactView
	for index := range f.artifacts {
		if f.artifacts[index].ID == artifactID {
			copy := f.artifacts[index]
			artifact = &copy
		}
	}
	if artifact == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if f.authMetadataChange {
		artifact.SHA256 = strings.Repeat("0", 64)
	}
	_ = json.NewEncoder(w).Encode(contracts.DownloadAuthorization{
		URL:       f.server.URL + "/media/" + artifact.ID + "?signature=do-not-log",
		ExpiresAt: time.Now().Add(time.Minute), Artifact: *artifact,
	})
}

func (f *fakeGeneration) media(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		f.t.Error("media URL received authorization")
	}
	f.mediaCalls++
	_, _ = w.Write(f.bodies[artifactIDFromPath(r.URL.Path)])
}

func (f *fakeGeneration) setArtifacts(kind contracts.ArtifactKind, body []byte) {
	digest := sha256.Sum256(body)
	f.artifacts = []contracts.ArtifactView{{
		ID: "artifact-1", Kind: kind, SchemaVersion: 1, Size: int64(len(body)),
		SHA256: hex.EncodeToString(digest[:]), ExpiresAt: time.Now().UTC().Add(time.Hour),
	}}
	f.bodies["artifact-1"] = append([]byte(nil), body...)
}

func (f *fakeGeneration) onlyJob() *fakeJob {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, job := range f.jobs {
		return job
	}
	return nil
}

func testProtect(plain []byte) ([]byte, error) {
	out := append([]byte("protected:"), plain...)
	for index := len("protected:"); index < len(out); index++ {
		out[index] ^= 0x5a
	}
	return out, nil
}
func testUnprotect(ciphertext []byte) ([]byte, error) {
	if !bytes.HasPrefix(ciphertext, []byte("protected:")) {
		return nil, errors.New("ciphertext")
	}
	out := append([]byte(nil), ciphertext[len("protected:"):]...)
	for index := range out {
		out[index] ^= 0x5a
	}
	return out, nil
}

func openEngineStore(t *testing.T, root string) *v3store.Store {
	t.Helper()
	store, err := v3store.Open(v3store.Options{Root: root, Protect: testProtect, Unprotect: testUnprotect})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func newTestEngine(t *testing.T, store *v3store.Store, fake *fakeGeneration, guard *fakeGuard) *Engine {
	t.Helper()
	if guard == nil {
		guard = &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}}
	}
	api, err := generationapi.NewClient(fake.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	api.AllowInsecure = true
	api.HTTP = fake.server.Client()
	api.Sleep = func(context.Context, time.Duration) error { return nil }
	return &Engine{Store: store, API: api, Guard: guard, ClientVersion: "3.1.0",
		Sleep: func(context.Context, time.Duration) error { return nil }}
}

const validEngineInput = `{"prompt":"make a cut","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`

func createEngineJob(t *testing.T, engine *Engine, outputDir string, materials []v3store.LocalMaterial) *v3store.Job {
	t.Helper()
	job, err := engine.Create(context.Background(), CreateRequest{
		Name: "generic", Input: json.RawMessage(validEngineInput), OutputDir: outputDir, Materials: materials, RunRequested: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func waitEngineRun(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("engine run did not finish")
	}
}

func TestCreateRecoveryPollingAndDirectVideoDelivery(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.failCreateOnce = true
	fake.pollSequence = []contracts.JobStatus{contracts.JobRunning, contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("direct-video"))
	root, output := t.TempDir(), t.TempDir()
	store := openEngineStore(t, root)
	guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}}
	engine := newTestEngine(t, store, fake, guard)
	var events []Event
	engine.OnEvent = func(event Event) { events = append(events, event) }
	job := createEngineJob(t, engine, output, nil)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobSucceeded || loaded.RemoteStatus != contracts.JobSucceeded || len(loaded.Artifacts) != 1 || loaded.Artifacts[0].State != v3store.ArtifactDone {
		t.Fatalf("job did not finish direct delivery: %+v", loaded)
	}
	path, _ := store.DeliveryPath(loaded, "artifact-1")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "direct-video" {
		t.Fatalf("direct video=%q err=%v", data, err)
	}
	if fake.createAttempts != 2 || len(fake.byKey) != 1 || len(fake.jobs) != 1 || guard.envelopeCalls != 2 {
		t.Fatalf("lost response was not recovered idempotently: creates=%d jobs=%d envelopes=%d", fake.createAttempts, len(fake.jobs), guard.envelopeCalls)
	}
	if fake.envelopes[0] == fake.envelopes[1] || fake.idempotencyKeys[0] != fake.idempotencyKeys[1] || fake.inputs[0] != fake.inputs[1] {
		t.Fatal("recovery changed envelope reuse, idempotency key, or input")
	}
	if strings.Contains(strings.Join(fake.inputs, ""), "path") || guard.fetchCalls != 1 {
		t.Fatal("local paths entered generic input or billing was called during polling/download")
	}
	remote := fake.onlyJob()
	encodedEvents, _ := json.Marshal(events)
	if bytes.Contains(encodedEvents, []byte(remote.token)) || bytes.Contains(encodedEvents, []byte("do-not-log")) || bytes.Contains(encodedEvents, []byte("provider_ref")) {
		t.Fatalf("event stream leaked a credential or platform field: %s", encodedEvents)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	database, _ := os.ReadFile(filepath.Join(root, v3store.DefaultFilename))
	if bytes.Contains(database, []byte(remote.token)) {
		t.Fatal("job token found in database")
	}
}

func TestAutoDownloadDisabledWaitsAcrossRestartUntilManualRequest(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("manual-video"))
	root, output := t.TempDir(), t.TempDir()
	store := openEngineStore(t, root)
	guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}, disableAutoDownload: true}
	engine := newTestEngine(t, store, fake, guard)
	job := createEngineJob(t, engine, output, nil)
	if job.AutoDownload {
		t.Fatal("task did not persist the automatic-download configuration snapshot")
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	idle, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if idle.Status != contracts.JobRunning || idle.RemoteStatus != contracts.JobSucceeded || idle.RunRequested ||
		idle.DownloadRequested || len(idle.Artifacts) != 1 || idle.Artifacts[0].State != v3store.ArtifactPending {
		t.Fatalf("remote success should remain idle and undelivered: %+v", idle)
	}
	path, _ := store.DeliveryPath(idle, "artifact-1")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("automatic delivery unexpectedly produced %q: %v", path, err)
	}
	if fake.mediaCalls != 0 || fake.downloadAuthCalls != 0 {
		t.Fatalf("automatic download consumed bandwidth: auth=%d media=%d", fake.downloadAuthCalls, fake.mediaCalls)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	guard.disableAutoDownload = false
	store = openEngineStore(t, root)
	defer store.Close()
	restarted := newTestEngine(t, store, fake, guard)
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 0 {
		t.Fatalf("idle manual-download job entered restart recovery: jobs=%+v err=%v", recovery, err)
	}
	if err := restarted.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.mediaCalls != 0 || fake.downloadAuthCalls != 0 || fake.createAttempts != 1 {
		t.Fatalf("restart changed download or remote identity: auth=%d media=%d creates=%d",
			fake.downloadAuthCalls, fake.mediaCalls, fake.createAttempts)
	}
	requested, err := store.RequestDownload(context.Background(), job.ID)
	if err != nil || !requested.RunRequested || !requested.DownloadRequested {
		t.Fatalf("manual download intent was not persisted: job=%+v err=%v", requested, err)
	}
	recovery, err = store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 1 || recovery[0].ID != job.ID {
		t.Fatalf("manual download is not restart-safe: jobs=%+v err=%v", recovery, err)
	}
	if err := restarted.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	delivered, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if delivered.Status != contracts.JobSucceeded || delivered.RunRequested || delivered.DownloadRequested ||
		len(delivered.Artifacts) != 1 || delivered.Artifacts[0].State != v3store.ArtifactDone {
		t.Fatalf("manual delivery did not finish cleanly: %+v", delivered)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "manual-video" {
		t.Fatalf("manual delivery=%q err=%v", data, err)
	}
	if fake.mediaCalls != 1 || fake.createAttempts != 1 || len(fake.jobs) != 1 {
		t.Fatalf("manual delivery duplicated remote work or downloads: media=%d creates=%d jobs=%d",
			fake.mediaCalls, fake.createAttempts, len(fake.jobs))
	}
}

func TestConfigStaleRefreshesConfigAndRetriesSameIdempotencyRecord(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.configStaleResponses = 1
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("config-stale-video"))
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{fetchRefs: []cardkey.V3ConfigRef{
		{Track: "v3", ParamVersion: 2, ContractVersion: 2},
		{Track: "v3", ParamVersion: 3, ContractVersion: 2},
	}}
	engine := newTestEngine(t, store, fake, guard)
	job := createEngineJob(t, engine, t.TempDir(), nil)
	if job.ConfigRef.ParamVersion != 2 {
		t.Fatalf("initial ConfigRef=%+v", job.ConfigRef)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobSucceeded || loaded.ConfigRef.ParamVersion != 3 || loaded.RemoteID == "" {
		t.Fatalf("stale config was not refreshed and delivered: %+v", loaded)
	}
	if fake.createAttempts != 2 || len(fake.jobs) != 1 || len(fake.idempotencyKeys) != 2 || fake.idempotencyKeys[0] != fake.idempotencyKeys[1] {
		t.Fatalf("stale retry duplicated remote work: attempts=%d jobs=%d keys=%v", fake.createAttempts, len(fake.jobs), fake.idempotencyKeys)
	}
	if len(fake.configRefs) != 2 || fake.configRefs[0].ParamVersion != 2 || fake.configRefs[1].ParamVersion != 3 {
		t.Fatalf("stale retry ConfigRefs=%+v", fake.configRefs)
	}
	if len(fake.envelopes) != 2 || fake.envelopes[0] == fake.envelopes[1] || guard.fetchCalls != 2 {
		t.Fatalf("stale retry did not use fresh signed envelopes: envelopes=%v fetches=%d", fake.envelopes, guard.fetchCalls)
	}
}

func TestConfigStaleRetryIsBoundedAndDoesNotCreateRemoteWork(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.configStaleResponses = 2
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{fetchRefs: []cardkey.V3ConfigRef{
		{Track: "v3", ParamVersion: 2, ContractVersion: 2},
		{Track: "v3", ParamVersion: 3, ContractVersion: 2},
	}}
	engine := newTestEngine(t, store, fake, guard)
	job := createEngineJob(t, engine, t.TempDir(), nil)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobFailed || loaded.RemoteID != "" || loaded.CreateUnknown || loaded.ConfigRef.ParamVersion != 3 {
		t.Fatalf("repeated stale response left an ambiguous or runnable job: %+v", loaded)
	}
	if loaded.LastError == nil || loaded.LastError.Code != string(contracts.CodeConfigStale) || strings.Contains(loaded.LastError.Message, "upstream-canary") {
		t.Fatalf("repeated stale response crossed the public error boundary: %+v", loaded.LastError)
	}
	if fake.createAttempts != 2 || len(fake.jobs) != 0 || len(fake.idempotencyKeys) != 2 || fake.idempotencyKeys[0] != fake.idempotencyKeys[1] {
		t.Fatalf("stale retry was unbounded or created remote work: attempts=%d jobs=%d keys=%v", fake.createAttempts, len(fake.jobs), fake.idempotencyKeys)
	}
	if guard.fetchCalls != 2 || guard.envelopeCalls != 2 {
		t.Fatalf("stale retry billing calls=%d envelopes=%d", guard.fetchCalls, guard.envelopeCalls)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.createAttempts != 2 {
		t.Fatalf("terminal stale job was submitted again: attempts=%d", fake.createAttempts)
	}
}

func TestExhaustedUnknownCreateRecoversAfterRestartWithSameRequest(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.failCreateAttempts = 3
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("recovered-after-unknown"))
	root := t.TempDir()
	store := openEngineStore(t, root)
	t.Cleanup(func() { _ = store.Close() })
	guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}}
	engine := newTestEngine(t, store, fake, guard)
	job := createEngineJob(t, engine, t.TempDir(), nil)
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	unknown, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Status != contracts.JobNeedsReview || !unknown.CreateUnknown || unknown.RemoteID != "" || unknown.LastError == nil {
		t.Fatalf("exhausted create was not left visibly recoverable: %+v", unknown)
	}
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 1 || recovery[0].ID != job.ID {
		t.Fatalf("unknown create is absent from restart recovery: %+v err=%v", recovery, err)
	}
	if fake.createAttempts != 3 || len(fake.jobs) != 1 {
		t.Fatalf("unexpected ambiguous create attempts=%d jobs=%d", fake.createAttempts, len(fake.jobs))
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = openEngineStore(t, root)
	restarted := newTestEngine(t, store, fake, guard)
	fake.mu.Lock()
	fake.succeedOnReplay = true
	fake.mu.Unlock()
	if err := restarted.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	remote := fake.onlyJob()
	if remote == nil || recovered.Status != contracts.JobSucceeded || recovered.RemoteID != remote.id || recovered.CreateUnknown || len(recovered.Artifacts) != 1 {
		t.Fatalf("same-key recovery did not fetch and deliver the completed job artifacts: %+v", recovered)
	}
	if fake.getAttempts == 0 {
		t.Fatal("a succeeded create recovery response must be followed by a job query for artifacts")
	}
	if fake.createAttempts != 4 || len(fake.jobs) != 1 || len(fake.byKey) != 1 || guard.fetchCalls != 1 {
		t.Fatalf("recovery duplicated a job or fetched config again: attempts=%d jobs=%d keys=%d fetches=%d",
			fake.createAttempts, len(fake.jobs), len(fake.byKey), guard.fetchCalls)
	}
	seenEnvelopes := map[string]bool{}
	for index := range fake.idempotencyKeys {
		if fake.idempotencyKeys[index] != fake.idempotencyKeys[0] || fake.inputs[index] != fake.inputs[0] {
			t.Fatal("unknown-create recovery changed the idempotency key or canonical request")
		}
		if seenEnvelopes[fake.envelopes[index]] {
			t.Fatal("unknown-create recovery reused a signed envelope")
		}
		seenEnvelopes[fake.envelopes[index]] = true
	}
	if len(seenEnvelopes) != 4 {
		t.Fatalf("expected four fresh signed envelopes, got %d", len(seenEnvelopes))
	}
}

func TestRestartRecoversRunningAndCompletedDownloadWithoutBilling(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.pollSequence = []contracts.JobStatus{contracts.JobRunning}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("restart-video"))
	root := t.TempDir()
	store := openEngineStore(t, root)
	engine := newTestEngine(t, store, fake, nil)
	stop := errors.New("stop after running")
	engine.Sleep = func(context.Context, time.Duration) error { return stop }
	job := createEngineJob(t, engine, t.TempDir(), nil)
	if err := engine.Run(context.Background(), job.ID); !errors.Is(err, stop) {
		t.Fatalf("expected test stop, got %v", err)
	}
	remote := fake.onlyJob()
	fake.mu.Lock()
	remote.status = contracts.JobSucceeded
	fake.mu.Unlock()
	beforeFetch := engine.Guard.(*fakeGuard).fetchCalls
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = openEngineStore(t, root)
	defer store.Close()
	restarted := newTestEngine(t, store, fake, engine.Guard.(*fakeGuard))
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 1 || recovery[0].Status != contracts.JobRunning {
		t.Fatalf("running job was not restored: %+v err=%v", recovery, err)
	}
	if err := restarted.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded || restarted.Guard.(*fakeGuard).fetchCalls != beforeFetch {
		t.Fatalf("restart delivery or billing isolation failed: %+v", loaded)
	}
	if fake.mediaCalls != 1 {
		t.Fatalf("recovered job downloaded %d times", fake.mediaCalls)
	}
}

func TestCancellationAndNeedsReviewSurviveRestartWithoutResubmission(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.pollSequence = []contracts.JobStatus{contracts.JobRunning}
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		stop := errors.New("stop")
		engine.Sleep = func(context.Context, time.Duration) error { return stop }
		job := createEngineJob(t, engine, t.TempDir(), nil)
		_ = engine.Run(context.Background(), job.ID)
		fake.cancelSequence = []contracts.JobStatus{contracts.JobCancelRequested, contracts.JobCancelled}
		updated, err := engine.Cancel(context.Background(), job.ID)
		if err != nil || updated.Status != contracts.JobCancelRequested {
			t.Fatalf("cancel request not persisted: %+v err=%v", updated, err)
		}
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		updated, _ = store.Get(context.Background(), job.ID)
		if updated.Status != contracts.JobCancelled || fake.cancelAttempts != 2 {
			t.Fatalf("cancel state machine failed: %+v attempts=%d", updated, fake.cancelAttempts)
		}
	})

	t.Run("needs review", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.pollSequence = []contracts.JobStatus{contracts.JobNeedsReview}
		root := t.TempDir()
		store := openEngineStore(t, root)
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir(), nil)
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		creates, gets := fake.createAttempts, fake.getAttempts
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		store = openEngineStore(t, root)
		defer store.Close()
		restarted := newTestEngine(t, store, fake, nil)
		recovery, _ := store.RecoveryJobs(context.Background())
		if len(recovery) != 0 {
			t.Fatalf("server needs_review must not be automatically resubmitted: %+v", recovery)
		}
		if err := restarted.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobNeedsReview || fake.createAttempts != creates || fake.getAttempts != gets {
			t.Fatalf("needs_review was hidden or retried: %+v creates=%d gets=%d", loaded, fake.createAttempts, fake.getAttempts)
		}
	})
}

func TestCreateOnlyDoesNotSubmitAfterRestartUntilRunIsRequested(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("run-after-restart"))
	root := t.TempDir()
	store := openEngineStore(t, root)
	guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}}
	engine := newTestEngine(t, store, fake, guard)
	job, err := engine.Create(context.Background(), CreateRequest{
		Name: "draft", Input: json.RawMessage(validEngineInput), OutputDir: t.TempDir(), RunRequested: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.RunRequested || fake.createAttempts != 0 {
		t.Fatalf("create-only job unexpectedly requested execution: %+v", job)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 0 {
		t.Fatalf("create-only job entered recovery: %+v err=%v", recovery, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = openEngineStore(t, root)
	defer store.Close()
	restarted := newTestEngine(t, store, fake, guard)
	recovery, err = store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 0 {
		t.Fatalf("restarted create-only job entered recovery: %+v err=%v", recovery, err)
	}
	if err := restarted.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.createAttempts != 0 {
		t.Fatal("restart submitted a job that the user never ran")
	}
	if _, err := store.RequestRun(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded || fake.createAttempts != 1 {
		t.Fatalf("explicit run did not execute exactly once: %+v creates=%d", loaded, fake.createAttempts)
	}
}

func TestProtectFailureBeforeCreateDoesNotSubmit(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("stable-token-video"))
	protectCalls := 0
	store, err := v3store.Open(v3store.Options{Root: t.TempDir(), Unprotect: testUnprotect, Protect: func(plain []byte) ([]byte, error) {
		protectCalls++
		if protectCalls == 1 {
			return nil, errors.New("DPAPI temporarily unavailable")
		}
		return testProtect(plain)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	job := createEngineJob(t, engine, t.TempDir(), nil)
	if err := engine.Run(context.Background(), job.ID); err == nil {
		t.Fatal("DPAPI failure must stop creation before the remote request")
	}
	unchanged, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.RemoteID != "" || unchanged.CreateUnknown || unchanged.Status != contracts.JobSubmitting || !unchanged.RunRequested || fake.createAttempts != 0 {
		t.Fatalf("pre-request protection failure lost retryable submission state: job=%+v creates=%d", unchanged, fake.createAttempts)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	remote := fake.onlyJob()
	if remote == nil || loaded.Status != contracts.JobSucceeded || loaded.RemoteID != remote.id || protectCalls != 2 || fake.createAttempts != 1 {
		t.Fatalf("retry did not use the newly persisted identity exactly once: job=%+v remote=%+v protects=%d creates=%d", loaded, remote, protectCalls, fake.createAttempts)
	}
	token, err := store.AccessToken(context.Background(), job.ID, loaded.RemoteID)
	if err != nil {
		t.Fatal(err)
	}
	if string(token) != remote.token {
		t.Fatal("stored token differs from the preallocated remote credential")
	}
	for index := range token {
		token[index] = 0
	}
}

func TestQueuedCancellationDoesNotCreateRemoteJob(t *testing.T) {
	fake := newFakeGeneration(t)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	job := createEngineJob(t, engine, t.TempDir(), nil)
	updated, err := engine.Cancel(context.Background(), job.ID)
	if err != nil || updated.Status != contracts.JobCancelled {
		t.Fatalf("local queued cancellation failed: %+v %v", updated, err)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.createAttempts != 0 {
		t.Fatal("cancelled queued job was submitted")
	}
}

func TestCancelDuringCreateDoesNotAbandonRemoteJob(t *testing.T) {
	t.Run("accepted response", func(t *testing.T) {
		fake := newFakeGeneration(t)
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseCreate := func() { releaseOnce.Do(func() { close(release) }) }
		defer releaseCreate()
		fake.createStarted = started
		fake.createBlock = release
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir(), nil)
		done := make(chan error, 1)
		go func() { done <- engine.Run(context.Background(), job.ID) }()
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("create did not reach the blocked response")
		}
		updated, cancelErr := engine.Cancel(context.Background(), job.ID)
		releaseCreate()
		waitEngineRun(t, done)
		if cancelErr != nil || updated.Status != contracts.JobCancelRequested || !updated.RunRequested {
			t.Fatalf("in-flight cancellation did not persist recovery intent: job=%+v err=%v", updated, cancelErr)
		}
		loaded, err := store.Get(context.Background(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Status != contracts.JobCancelled || loaded.RemoteStatus != contracts.JobCancelled || fake.cancelAttempts != 1 || fake.createAttempts != 1 {
			t.Fatalf("accepted create was not remotely cancelled: job=%+v creates=%d cancels=%d", loaded, fake.createAttempts, fake.cancelAttempts)
		}
	})

	t.Run("unknown response then restart", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.failCreateAttempts = 3
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseCreate := func() { releaseOnce.Do(func() { close(release) }) }
		defer releaseCreate()
		fake.createStarted = started
		fake.createBlock = release
		root := t.TempDir()
		store := openEngineStore(t, root)
		t.Cleanup(func() { _ = store.Close() })
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir(), nil)
		done := make(chan error, 1)
		go func() { done <- engine.Run(context.Background(), job.ID) }()
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("create did not reach the blocked response")
		}
		updated, cancelErr := engine.Cancel(context.Background(), job.ID)
		releaseCreate()
		waitEngineRun(t, done)
		if cancelErr != nil || updated.Status != contracts.JobCancelRequested || !updated.RunRequested {
			t.Fatalf("unknown-create cancellation did not persist recovery intent: job=%+v err=%v", updated, cancelErr)
		}
		unknown, err := store.Get(context.Background(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if unknown.Status != contracts.JobCancelRequested || !unknown.CreateUnknown || !unknown.RunRequested {
			t.Fatalf("unknown create lost its pending cancellation: %+v", unknown)
		}
		recovery, err := store.RecoveryJobs(context.Background())
		if err != nil || len(recovery) != 1 || recovery[0].ID != job.ID {
			t.Fatalf("pending cancellation is absent from restart recovery: jobs=%+v err=%v", recovery, err)
		}
		beforeCreates := fake.createAttempts
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		store = openEngineStore(t, root)
		restarted := newTestEngine(t, store, fake, nil)
		if err := restarted.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		recovered, err := store.Get(context.Background(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.Status != contracts.JobCancelled || recovered.RemoteStatus != contracts.JobCancelled || recovered.CreateUnknown ||
			fake.cancelAttempts != 1 || fake.createAttempts != beforeCreates+1 || len(fake.jobs) != 1 {
			t.Fatalf("restart did not recover and cancel the same remote job: job=%+v creates=%d cancels=%d remotes=%d",
				recovered, fake.createAttempts, fake.cancelAttempts, len(fake.jobs))
		}
		for _, key := range fake.idempotencyKeys {
			if key != fake.idempotencyKeys[0] {
				t.Fatal("cancel recovery changed the idempotency key")
			}
		}
	})
}

func TestOldServerFetchFailureIsClosedBeforeJobCreation(t *testing.T) {
	fake := newFakeGeneration(t)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{fetchErr: cardkey.ErrV3ServerUpgrade}
	engine := newTestEngine(t, store, fake, guard)
	_, err := engine.Create(context.Background(), CreateRequest{Input: []byte(validEngineInput), OutputDir: t.TempDir()})
	if !errors.Is(err, cardkey.ErrV3ServerUpgrade) {
		t.Fatalf("old server must fail closed: %v", err)
	}
	page, _ := store.List(context.Background(), 10, 0, 0)
	if page.Total != 0 || fake.createAttempts != 0 {
		t.Fatal("old-server rejection created a local or remote job")
	}
}

func TestGenericInputAndMaterialBoundary(t *testing.T) {
	fake := newFakeGeneration(t)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	materialPath := filepath.Join(t.TempDir(), "local.mp4")
	if err := os.WriteFile(materialPath, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 1000, Path: materialPath}})
	if _, err := engine.Cancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	// Cancel-before-submit leaves no request to inspect; run a remote job to verify
	// that only {id,duration_ms} crosses the generic generation boundary.
	job = createEngineJob(t, engine, t.TempDir(), []v3store.LocalMaterial{{ID: "m1", DurationMS: 1000, Path: materialPath}})
	stop := errors.New("stop")
	engine.Sleep = func(context.Context, time.Duration) error { return stop }
	_ = engine.Run(context.Background(), job.ID)
	if len(fake.materials) == 0 || len(fake.materials[0]) != 1 || fake.materials[0][0] != (contracts.Material{ID: "m1", DurationMS: 1000}) {
		t.Fatalf("generic material boundary mismatch: %+v", fake.materials)
	}
	serialized, _ := json.Marshal(fake.materials)
	if bytes.Contains(serialized, []byte(materialPath)) {
		t.Fatal("local material path entered generation request")
	}
}
