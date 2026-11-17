package v3engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/contracts"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/generationapi"
	"fengshen-slicer/engine/internal/dev/v3store"
)

type offlineNetworkGuard struct {
	base      http.RoundTripper
	mu        sync.Mutex
	loopback  int
	forbidden []string
}

func (g *offlineNetworkGuard) RoundTrip(request *http.Request) (*http.Response, error) {
	host := request.URL.Hostname()
	ip := net.ParseIP(host)
	loopback := strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
	g.mu.Lock()
	if loopback {
		g.loopback++
	} else {
		g.forbidden = append(g.forbidden, request.URL.String())
	}
	g.mu.Unlock()
	if !loopback {
		return nil, fmt.Errorf("non-loopback request blocked by offline test: %s", request.URL)
	}
	return g.base.RoundTrip(request)
}

func (g *offlineNetworkGuard) counts() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.loopback, len(g.forbidden)
}

type fakeGuard struct {
	ref                 cardkey.V3ConfigRef
	fetchRefs           []cardkey.V3ConfigRef
	fetchCalls          int
	envelopeCalls       int
	envelopes           []string
	fetchErr            error
	disableAutoDownload bool
	omitTemplates       bool
	resolutions         []string
	duration            *cardkey.V3DurationConfig
	ratios              []string
	outputResolutions   []string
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
	templates := []string{"portrait-template"}
	if g.omitTemplates {
		templates = nil
	}
	resolutions := g.resolutions
	if resolutions == nil {
		resolutions = []string{"768P", "2K"}
	}
	duration := cardkey.V3DurationConfig{Min: 4, Max: 15, Default: 8}
	if g.duration != nil {
		duration = *g.duration
	}
	ratios := g.ratios
	if ratios == nil {
		ratios = []string{"16:9", "9:16"}
	}
	outputs := g.outputResolutions
	if outputs == nil {
		outputs = []string{"original", "720P", "1080P", "2K", "4K"}
	}
	return &cardkey.V3Config{ContractVersion: 2, Client: cardkey.V3ClientConfig{
		UI: cardkey.V3UIConfig{AutoDownload: !g.disableAutoDownload},
	}, Templates: templates, Resolutions: resolutions, ResolutionCredits: map[string]int{"768P": 1, "2K": 2},
		DurationSeconds: duration, AllowedRatios: ratios, AllowedOutputResolutions: outputs, DefaultOutputResolution: "original"}, &ref, nil
}

type fakeTemplateCatalog struct{}

type fakeDevelopmentCatalog struct {
	template contracts.TextTemplate
	config   json.RawMessage
}

func (c *fakeDevelopmentCatalog) Snapshot(id string, version int64) (DevelopmentSnapshot, error) {
	if c.template.ID != id || c.template.Version != version {
		return DevelopmentSnapshot{}, errors.New("development template not found")
	}
	return DevelopmentSnapshot{Template: c.template, Config: c.config, AutoDownload: true}, nil
}

func (*fakeTemplateCatalog) Summaries(context.Context, string, *cardkey.V3Config, *cardkey.V3ConfigRef) ([]cardkey.V3TemplateSummary, error) {
	return []cardkey.V3TemplateSummary{{ID: "portrait-template", Version: 7, Name: "正脸模板"}}, nil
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

type fakeImage struct {
	id     string
	sha256 string
	ref    contracts.ConfigRef
	body   []byte
	status contracts.ImageValidationStatus
}

type fakeGeneration struct {
	t *testing.T

	mu                          sync.Mutex
	server                      *httptest.Server
	jobs                        map[string]*fakeJob
	byKey                       map[string]string
	sequence                    int
	createAttempts              int
	getAttempts                 int
	cancelAttempts              int
	downloadAuthCalls           int
	mediaCalls                  int
	envelopes                   []string
	idempotencyKeys             []string
	inputs                      []string
	configRefs                  []contracts.ConfigRef
	developmentTemplates        []contracts.TextTemplate
	images                      map[string]*fakeImage
	imageCreateAttempts         int
	imageUploadAttempts         int
	imageCompleteAttempts       int
	failImageUploadOnce         bool
	loseImageUploadReplyOnce    bool
	failImageCompleteOnce       bool
	imageCompleteErrorOnce      contracts.ErrorCode
	imageCreateExpiredResponses int
	imageRejectCode             contracts.ErrorCode
	failCreateOnce              bool
	failCreateAttempts          int
	configStaleResponses        int
	pollSequence                []contracts.JobStatus
	cancelSequence              []contracts.JobStatus
	artifacts                   []contracts.ArtifactView
	bodies                      map[string][]byte
	authMetadataChange          bool
	wrongGetID                  bool
	succeedOnReplay             bool
	createStarted               chan struct{}
	createBlock                 chan struct{}
}

func newFakeGeneration(t *testing.T) *fakeGeneration {
	fake := &fakeGeneration{t: t, jobs: map[string]*fakeJob{}, byKey: map[string]string{}, bodies: map[string][]byte{}, images: map[string]*fakeImage{}}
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
	case r.Method == http.MethodPost && r.URL.Path == "/v1/image-uploads":
		f.createImage(w, r)
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/uploads/"):
		f.uploadImage(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/image-uploads/") && strings.HasSuffix(r.URL.Path, "/complete"):
		f.completeImage(w, r)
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

type fakeImageRequest struct {
	SignedEnvelope json.RawMessage     `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef `json:"config_ref"`
	ClientVersion  string              `json:"client_version"`
	Size           int64               `json:"size"`
	SHA256         string              `json:"sha256"`
}

func (f *fakeGeneration) createImage(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		f.t.Error("image create unexpectedly used bearer authorization")
	}
	var request fakeImageRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ConfigRef.Validate() != nil || request.ClientVersion != "3.1.0" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.imageCreateAttempts++
	id := fmt.Sprintf("image-%d", f.imageCreateAttempts)
	f.images[id] = &fakeImage{id: id, sha256: request.SHA256, ref: request.ConfigRef}
	digest, _ := hex.DecodeString(request.SHA256)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"image_id": id, "upload_url": f.server.URL + "/uploads/" + id + "?signature=upload-do-not-log",
		"required_headers": map[string]string{
			"content-length": fmt.Sprint(request.Size), "if-none-match": "*",
			"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(digest),
		}, "expires_at": time.Now().UTC().Add(time.Minute),
	})
}

func (f *fakeGeneration) uploadImage(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		f.t.Error("signed image PUT received authorization")
	}
	f.imageUploadAttempts++
	if f.failImageUploadOnce {
		f.failImageUploadOnce = false
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/uploads/")
	image := f.images[id]
	body, err := io.ReadAll(r.Body)
	digest := sha256.Sum256(body)
	if image == nil || err != nil || hex.EncodeToString(digest[:]) != image.sha256 || r.Header.Get("If-None-Match") != "*" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	image.body = append([]byte(nil), body...)
	image.status = contracts.ImageUploaded
	if f.loseImageUploadReplyOnce {
		f.loseImageUploadReplyOnce = false
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (f *fakeGeneration) completeImage(w http.ResponseWriter, r *http.Request) {
	f.imageCompleteAttempts++
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/image-uploads/"), "/complete")
	image := f.images[id]
	if image == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var request fakeImageRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ConfigRef != image.ref {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if f.failImageCompleteOnce {
		f.failImageCompleteOnce = false
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if f.imageCompleteErrorOnce != "" {
		code := f.imageCompleteErrorOnce
		f.imageCompleteErrorOnce = ""
		status := http.StatusUnprocessableEntity
		if code == contracts.CodeNotFound {
			status = http.StatusNotFound
		} else if code == contracts.CodeImageUploadExpired {
			status = http.StatusGone
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": "upstream-canary"}})
		return
	}
	if f.imageRejectCode != "" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": f.imageRejectCode, "message": "upstream-canary"}})
		return
	}
	if image.status != contracts.ImageUploaded && image.status != contracts.ImageValidated {
		w.WriteHeader(http.StatusConflict)
		return
	}
	image.status = contracts.ImageValidated
	_ = json.NewEncoder(w).Encode(map[string]any{
		"image_id": id, "status": contracts.ImageValidated, "sha256": image.sha256,
		"expires_at": time.Now().UTC().Add(time.Hour),
	})
}

type fakeCreateRequest struct {
	IdempotencyKey      string                  `json:"idempotency_key"`
	JobID               string                  `json:"job_id"`
	JobAccessToken      string                  `json:"job_access_token"`
	Input               json.RawMessage         `json:"input"`
	SignedEnvelope      json.RawMessage         `json:"signed_envelope"`
	ConfigRef           contracts.ConfigRef     `json:"config_ref"`
	ClientVersion       string                  `json:"client_version"`
	DevelopmentTemplate *contracts.TextTemplate `json:"development_template"`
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
	if request.DevelopmentTemplate != nil {
		f.developmentTemplates = append(f.developmentTemplates, *request.DevelopmentTemplate)
	}
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal(request.Input, &input); err != nil || input.Validate() != nil {
		f.t.Error("create did not use a valid portrait input")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	image := f.images[input.Image.ImageID]
	if request.ClientVersion != "3.1.0" || request.ConfigRef.Validate() != nil || image == nil ||
		image.status != contracts.ImageValidated || image.sha256 != input.Image.SHA256 || image.ref != request.ConfigRef {
		f.t.Errorf("invalid create identity or unvalidated image: %+v", request)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.imageCreateExpiredResponses > 0 {
		f.imageCreateExpiredResponses--
		w.WriteHeader(http.StatusGone)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": contracts.CodeImageUploadExpired, "message": "upstream-canary"}})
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
	return &Engine{Store: store, API: api, Guard: guard, Templates: &fakeTemplateCatalog{}, ClientVersion: "3.1.0",
		Sleep: func(context.Context, time.Duration) error { return nil }}
}

func portraitDraft(t *testing.T, outputDir string) PortraitVideoDraft {
	t.Helper()
	body := []byte("fake-png-portrait")
	digest := sha256.Sum256(body)
	path := filepath.Join(t.TempDir(), "portrait.png")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return PortraitVideoDraft{
		Name: "portrait", LocalImagePath: path, ImageSHA256: hex.EncodeToString(digest[:]),
		TemplateID: "portrait-template", TemplateVersion: 7, Resolution: "768P",
		DurationSeconds: 8, Ratio: "16:9", OutputDir: outputDir,
	}
}

func createEngineJob(t *testing.T, engine *Engine, outputDir string) *v3store.Job {
	t.Helper()
	runNow := true
	draft := portraitDraft(t, outputDir)
	draft.RunNow = &runNow
	job, err := engine.Create(context.Background(), draft)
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

func TestCreateRejectsResolutionRemovedFromCurrentConfig(t *testing.T) {
	fake := newFakeGeneration(t)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{
		ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}, resolutions: []string{"768P"},
	}
	engine := newTestEngine(t, store, fake, guard)
	draft := portraitDraft(t, t.TempDir())
	draft.Resolution = "2K"
	if _, err := engine.Create(context.Background(), draft); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("当前配置不允许的分辨率应拒绝: %v", err)
	}
	if fake.createAttempts != 0 {
		t.Fatalf("本地校验失败不得创建远程任务: %d", fake.createAttempts)
	}
}

func TestDevelopmentDraftAndGenerationRunAreOffline(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
	fake.setArtifacts(contracts.ArtifactVideo, []byte("development-video"))
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 9, ContractVersion: 2}}
	engine := newTestEngine(t, store, fake, guard)
	engine.API.RequireLoopback()
	baseTransport := engine.API.HTTP.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}
	network := &offlineNetworkGuard{base: baseTransport}
	engine.API.HTTP.Transport = network
	template := contracts.TextTemplate{
		ID: "portrait-template", Version: 7, Name: "本地模板",
		VisualRequirement: "创建时的画面要求", CameraRequirement: "固定镜头", DialogueText: "创建时的台词",
	}
	catalog := &fakeDevelopmentCatalog{template: template, config: json.RawMessage(`{"resolution":"768P","duration_seconds":4,"ratio":"9:16","output_resolution":"original"}`)}
	engine.Development = catalog
	converter := &fakeVideoConverter{body: []byte("development-video")}
	engine.Converter = converter
	runNow := false
	output := t.TempDir()
	draft := portraitDraft(t, output)
	draft.RunNow = &runNow
	draft.Resolution = "2K"
	draft.DurationSeconds = 15
	draft.Ratio = "16:9"
	draft.OutputResolution = "4K"
	job, err := engine.Create(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	if job.Input.Resolution != "2K" || job.Input.DurationSeconds != 15 || job.Input.Ratio != "16:9" || job.OutputResolution != "4K" {
		t.Fatalf("开发任务必须保留向导选择并经本地策略校验: %+v", job)
	}
	if string(job.DevelopmentConfig) != string(catalog.config) {
		t.Fatalf("模板版本生成快照未冻结: %+v", job)
	}
	if guard.fetchCalls != 1 || fake.imageCreateAttempts != 0 || fake.createAttempts != 0 {
		t.Fatalf("offline draft performed remote work: fetch=%d images=%d jobs=%d", guard.fetchCalls, fake.imageCreateAttempts, fake.createAttempts)
	}
	if job.ConfigRef != (contracts.ConfigRef{}) || job.DevelopmentTemplate == nil || *job.DevelopmentTemplate != template {
		t.Fatalf("development snapshot was not persisted: %+v", job)
	}
	catalog.template.VisualRequirement = "后续编辑不得进入旧任务"
	if _, err := store.RequestRun(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if guard.fetchCalls != 2 || len(fake.developmentTemplates) != 1 || fake.developmentTemplates[0] != template {
		t.Fatalf("run did not submit the frozen template: fetch=%d templates=%+v", guard.fetchCalls, fake.developmentTemplates)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil || loaded.Status != contracts.JobSucceeded || loaded.ConfigRef.ParamVersion != 9 ||
		len(loaded.Artifacts) != 1 || loaded.Artifacts[0].State != v3store.ArtifactDone {
		t.Fatalf("development job did not finish local delivery: %+v err=%v", loaded, err)
	}
	if fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 ||
		fake.createAttempts != 1 || fake.getAttempts == 0 || fake.downloadAuthCalls != 1 || fake.mediaCalls != 1 {
		t.Fatalf("offline generation did not exercise the full local protocol: images=%d/%d/%d create=%d polls=%d auth=%d media=%d",
			fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts,
			fake.createAttempts, fake.getAttempts, fake.downloadAuthCalls, fake.mediaCalls)
	}
	delivery, err := store.DeliveryPath(loaded, "artifact-1")
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(delivery)
	if err != nil || !bytes.Equal(body, []byte("development-video")) {
		t.Fatalf("local delivery body mismatch: path=%q body=%q err=%v", delivery, body, err)
	}
	if converter.calls != 1 || converter.outputResolution != "4K" {
		t.Fatalf("draft output resolution did not drive local conversion: calls=%d resolution=%q", converter.calls, converter.outputResolution)
	}
	loopback, forbidden := network.counts()
	if loopback < 7 || forbidden != 0 {
		t.Fatalf("offline AI regression made remote requests: loopback=%d forbidden=%d (%v)",
			loopback, forbidden, network.forbidden)
	}
}

func TestDevelopmentCreateRejectsSelectionOutsideLocalPolicy(t *testing.T) {
	tests := []struct {
		name   string
		guard  *fakeGuard
		mutate func(*PortraitVideoDraft)
	}{
		{name: "resolution", guard: &fakeGuard{resolutions: []string{"768P"}}, mutate: func(draft *PortraitVideoDraft) {
			draft.Resolution = "2K"
		}},
		{name: "duration", guard: &fakeGuard{duration: &cardkey.V3DurationConfig{Min: 4, Max: 10, Default: 8}}, mutate: func(draft *PortraitVideoDraft) {
			draft.DurationSeconds = 15
		}},
		{name: "output", guard: &fakeGuard{outputResolutions: []string{"original"}}, mutate: func(draft *PortraitVideoDraft) {
			draft.OutputResolution = "1080P"
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGeneration(t)
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			test.guard.ref = cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}
			engine := newTestEngine(t, store, fake, test.guard)
			engine.Development = &fakeDevelopmentCatalog{
				template: contracts.TextTemplate{ID: "portrait-template", Version: 7, Name: "本地模板"},
				config:   json.RawMessage(`{"resolution":"768P","duration_seconds":8,"ratio":"16:9","output_resolution":"original"}`),
			}
			draft := portraitDraft(t, t.TempDir())
			test.mutate(&draft)
			if _, err := engine.Create(context.Background(), draft); err == nil || !strings.Contains(err.Error(), "not allowed") {
				t.Fatalf("本地策略外的生成选择应拒绝: %v", err)
			}
			if fake.createAttempts != 0 {
				t.Fatalf("本地校验失败不得创建远程任务: %d", fake.createAttempts)
			}
		})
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
	job := createEngineJob(t, engine, output)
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
	if fake.createAttempts != 2 || len(fake.byKey) != 1 || len(fake.jobs) != 1 || guard.envelopeCalls != fake.createAttempts+2 {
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
	job := createEngineJob(t, engine, output)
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

func TestConfigStaleKeepsCreatedJobSnapshot(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.configStaleResponses = 1
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{fetchRefs: []cardkey.V3ConfigRef{
		{Track: "v3", ParamVersion: 2, ContractVersion: 2},
		{Track: "v3", ParamVersion: 3, ContractVersion: 2},
	}}
	engine := newTestEngine(t, store, fake, guard)
	job := createEngineJob(t, engine, t.TempDir())
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobFailed || loaded.ConfigRef != job.ConfigRef || loaded.TemplateHash != job.TemplateHash || loaded.ImageState == "" {
		t.Fatalf("CONFIG_STALE 改写了已创建任务快照: before=%+v after=%+v", job, loaded)
	}
	if loaded.RemoteID != "" || loaded.LastError == nil || loaded.LastError.Code != string(contracts.CodeConfigStale) {
		t.Fatalf("CONFIG_STALE 应终止旧快照任务: %+v", loaded)
	}
	if fake.createAttempts != 1 || len(fake.jobs) != 0 || len(fake.idempotencyKeys) != 1 {
		t.Fatalf("CONFIG_STALE 不应换版本重试或创建远程任务: attempts=%d jobs=%d keys=%v", fake.createAttempts, len(fake.jobs), fake.idempotencyKeys)
	}
	if len(fake.configRefs) != 1 || fake.configRefs[0] != job.ConfigRef || guard.fetchCalls != 2 {
		t.Fatalf("任务使用了新配置快照: refs=%+v fetches=%d", fake.configRefs, guard.fetchCalls)
	}
}

func TestConfigStaleFailureIsTerminalAndDoesNotCreateRemoteWork(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.configStaleResponses = 2
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{fetchRefs: []cardkey.V3ConfigRef{
		{Track: "v3", ParamVersion: 2, ContractVersion: 2},
		{Track: "v3", ParamVersion: 3, ContractVersion: 2},
	}}
	engine := newTestEngine(t, store, fake, guard)
	job := createEngineJob(t, engine, t.TempDir())
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobFailed || loaded.RemoteID != "" || loaded.CreateUnknown || loaded.ConfigRef.ParamVersion != 2 {
		t.Fatalf("stale response left an ambiguous or migrated job: %+v", loaded)
	}
	if loaded.LastError == nil || loaded.LastError.Code != string(contracts.CodeConfigStale) || strings.Contains(loaded.LastError.Message, "upstream-canary") {
		t.Fatalf("stale response crossed the public error boundary: %+v", loaded.LastError)
	}
	if fake.createAttempts != 1 || len(fake.jobs) != 0 || len(fake.idempotencyKeys) != 1 {
		t.Fatalf("stale response created remote work: attempts=%d jobs=%d keys=%v", fake.createAttempts, len(fake.jobs), fake.idempotencyKeys)
	}
	if guard.fetchCalls != 2 {
		t.Fatalf("stale response did not refresh the local config cache: fetches=%d", guard.fetchCalls)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.createAttempts != 1 {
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
	job := createEngineJob(t, engine, t.TempDir())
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
	if fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 {
		t.Fatalf("validated image was uploaded again after restart: create=%d put=%d complete=%d",
			fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts)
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
	job := createEngineJob(t, engine, t.TempDir())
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

func createLegacyEngineDatabase(t *testing.T, root, outputDir, token string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, v3store.DefaultFilename))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE jobs(
	  seq INTEGER PRIMARY KEY AUTOINCREMENT,
	  id TEXT NOT NULL UNIQUE,
	  remote_id TEXT NOT NULL DEFAULT '',
	  idempotency_key TEXT NOT NULL UNIQUE,
	  name TEXT NOT NULL,
	  input_json TEXT NOT NULL,
	  materials_json TEXT NOT NULL,
	  output_dir TEXT NOT NULL,
	  track TEXT NOT NULL,
	  param_version INTEGER NOT NULL,
	  contract_version INTEGER NOT NULL,
	  status TEXT NOT NULL,
	  remote_status TEXT NOT NULL DEFAULT '',
	  create_unknown INTEGER NOT NULL DEFAULT 0,
	  token_dpapi BLOB,
	  last_error_code TEXT NOT NULL DEFAULT '',
	  last_error_message TEXT NOT NULL DEFAULT '',
	  created_at TEXT NOT NULL,
	  updated_at TEXT NOT NULL,
	  remote_created_at TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE artifacts(
	  job_id TEXT NOT NULL, artifact_id TEXT NOT NULL, kind TEXT NOT NULL, schema_version INTEGER NOT NULL,
	  size INTEGER NOT NULL, sha256 TEXT NOT NULL, expires_at TEXT NOT NULL, state TEXT NOT NULL,
	  cache_path TEXT NOT NULL DEFAULT '', delivery_path TEXT NOT NULL DEFAULT '', delivery_size INTEGER NOT NULL DEFAULT 0,
	  delivery_sha256 TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL,
	  PRIMARY KEY(job_id,artifact_id));`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	protected, err := testProtect([]byte(token))
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = db.Exec(`INSERT INTO jobs(id,remote_id,idempotency_key,name,input_json,materials_json,output_dir,
	  track,param_version,contract_version,status,remote_status,create_unknown,token_dpapi,created_at,updated_at,remote_created_at)
	  VALUES('legacy','legacy-remote','legacy-key','legacy',?,'[]',?,'v3',2,1,'running','running',0,?,?,?,?)`,
		`{"prompt":"legacy","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`, outputDir, protected, now, now, now)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err = db.Exec(`PRAGMA user_version=1`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func seedLegacyRemote(fake *fakeGeneration, status contracts.JobStatus, ref contracts.ConfigRef, token string) {
	now := time.Now().UTC()
	fake.jobs["legacy-remote"] = &fakeJob{
		id: "legacy-remote", key: "legacy-key", token: token, ref: ref,
		status: status, created: now, updated: now,
	}
}

func TestLegacyMigrationPreservesAuthenticatedRemoteOperations(t *testing.T) {
	t.Run("query and video delivery", func(t *testing.T) {
		fake := newFakeGeneration(t)
		body := []byte("legacy-remote-video")
		fake.setArtifacts(contracts.ArtifactVideo, body)
		ref := contracts.ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 1}
		token := strings.Repeat("A", 43)
		seedLegacyRemote(fake, contracts.JobSucceeded, ref, token)
		root, output := t.TempDir(), t.TempDir()
		createLegacyEngineDatabase(t, root, output, token)
		store := openEngineStore(t, root)
		defer store.Close()
		guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}}
		engine := newTestEngine(t, store, fake, guard)
		if err := engine.Run(context.Background(), "legacy"); err != nil {
			t.Fatal(err)
		}
		loaded, err := store.Get(context.Background(), "legacy")
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Status != contracts.JobSucceeded || loaded.ImageState != v3store.ImageLegacy ||
			len(loaded.Artifacts) != 1 || loaded.Artifacts[0].State != v3store.ArtifactDone {
			t.Fatalf("legacy remote query/delivery did not finish: %+v", loaded)
		}
		path, _ := store.DeliveryPath(loaded, "artifact-1")
		delivered, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(delivered, body) {
			t.Fatalf("legacy delivered bytes=%q err=%v", delivered, err)
		}
		if fake.getAttempts != 1 || fake.downloadAuthCalls != 1 || fake.mediaCalls != 1 ||
			fake.createAttempts != 0 || fake.imageCreateAttempts != 0 || guard.fetchCalls != 0 {
			t.Fatalf("legacy recovery created new work or billing dependency: get=%d auth=%d media=%d create=%d image=%d fetch=%d",
				fake.getAttempts, fake.downloadAuthCalls, fake.mediaCalls, fake.createAttempts, fake.imageCreateAttempts, guard.fetchCalls)
		}
	})

	t.Run("authenticated cancel", func(t *testing.T) {
		fake := newFakeGeneration(t)
		ref := contracts.ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 1}
		token := strings.Repeat("A", 43)
		seedLegacyRemote(fake, contracts.JobRunning, ref, token)
		fake.cancelSequence = []contracts.JobStatus{contracts.JobCancelled}
		root := t.TempDir()
		createLegacyEngineDatabase(t, root, t.TempDir(), token)
		store := openEngineStore(t, root)
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		updated, err := engine.Cancel(context.Background(), "legacy")
		if err != nil || updated.Status != contracts.JobCancelled || updated.RemoteStatus != contracts.JobCancelled {
			t.Fatalf("legacy authenticated cancel failed: job=%+v err=%v", updated, err)
		}
		if fake.cancelAttempts != 1 || fake.getAttempts != 0 || fake.createAttempts != 0 || fake.imageCreateAttempts != 0 {
			t.Fatalf("legacy cancel used the wrong call chain: cancel=%d get=%d create=%d image=%d",
				fake.cancelAttempts, fake.getAttempts, fake.createAttempts, fake.imageCreateAttempts)
		}
	})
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
		job := createEngineJob(t, engine, t.TempDir())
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
		job := createEngineJob(t, engine, t.TempDir())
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
	runNow := false
	draft := portraitDraft(t, t.TempDir())
	draft.Name = "draft"
	draft.RunNow = &runNow
	job, err := engine.Create(context.Background(), draft)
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
	job := createEngineJob(t, engine, t.TempDir())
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
	job := createEngineJob(t, engine, t.TempDir())
	updated, err := engine.Cancel(context.Background(), job.ID)
	if err != nil || updated.Status != contracts.JobCancelled {
		t.Fatalf("local queued cancellation failed: %+v %v", updated, err)
	}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if fake.createAttempts != 0 || fake.imageCreateAttempts != 0 || fake.imageUploadAttempts != 0 {
		t.Fatal("cancelled queued job was uploaded or submitted")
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
		job := createEngineJob(t, engine, t.TempDir())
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
		job := createEngineJob(t, engine, t.TempDir())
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
	_, err := engine.Create(context.Background(), portraitDraft(t, t.TempDir()))
	if !errors.Is(err, cardkey.ErrV3ServerUpgrade) {
		t.Fatalf("old server must fail closed: %v", err)
	}
	page, _ := store.List(context.Background(), 10, 0, 0)
	if page.Total != 0 || fake.createAttempts != 0 {
		t.Fatal("old-server rejection created a local or remote job")
	}
}

func TestPortraitDraftTemplateAndImageBoundary(t *testing.T) {
	fake := newFakeGeneration(t)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	draft := portraitDraft(t, t.TempDir())
	invalid := draft
	invalid.ImageSHA256 = strings.Repeat("0", 64)
	if _, err := engine.Create(context.Background(), invalid); err == nil {
		t.Fatal("draft SHA mismatch was accepted")
	}
	invalid = draft
	invalid.TemplateVersion++
	if _, err := engine.Create(context.Background(), invalid); err == nil {
		t.Fatal("unknown template version was accepted")
	}
	page, err := store.List(context.Background(), 10, 0, 0)
	if err != nil || page.Total != 0 {
		t.Fatalf("invalid drafts were persisted: %+v err=%v", page, err)
	}
	job := createEngineJob(t, engine, t.TempDir())
	if len(job.TemplateHash) != 64 || job.ImageState != "" || job.Input.Image.ImageID != "" {
		t.Fatalf("new portrait draft has invalid local metadata: %+v", job)
	}
	stop := errors.New("stop")
	engine.Sleep = func(context.Context, time.Duration) error { return stop }
	_ = engine.Run(context.Background(), job.ID)
	if len(fake.inputs) != 1 {
		t.Fatalf("portrait job creates=%d", len(fake.inputs))
	}
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal([]byte(fake.inputs[0]), &input); err != nil || input.Validate() != nil {
		t.Fatalf("invalid portrait request: %s err=%v", fake.inputs[0], err)
	}
	if input.TemplateID != draft.TemplateID || input.TemplateVersion != draft.TemplateVersion ||
		input.Image.SHA256 != draft.ImageSHA256 || strings.Contains(fake.inputs[0], draft.LocalImagePath) ||
		strings.Contains(fake.inputs[0], "原始运镜需求") {
		t.Fatalf("portrait boundary crossed local paths or template text: %s", fake.inputs[0])
	}
	if fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 {
		t.Fatalf("unexpected image calls: create=%d put=%d complete=%d",
			fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts)
	}
}

func TestImageValidationFailureKeepsLocalDraftWithoutRemoteJob(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.imageRejectCode = contracts.CodeImageNoFace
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
	if loaded.Status != contracts.JobFailed || loaded.RemoteID != "" || loaded.CreateUnknown || loaded.ImageState != v3store.ImageUploaded ||
		loaded.LastError == nil || loaded.LastError.Code != string(contracts.CodeImageNoFace) || strings.Contains(loaded.LastError.Message, "upstream-canary") {
		t.Fatalf("image rejection did not retain a safe local draft: %+v", loaded)
	}
	if fake.createAttempts != 0 || len(fake.jobs) != 0 || fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 {
		t.Fatalf("invalid image created remote work: jobs=%d creates=%d uploads=%d completes=%d",
			len(fake.jobs), fake.createAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts)
	}
	serialized, _ := json.Marshal(loaded)
	if bytes.Contains(serialized, []byte("upload-do-not-log")) || bytes.Contains(serialized, []byte("signature=")) {
		t.Fatalf("signed image URL entered local job JSON: %s", serialized)
	}
}

func TestImageUploadRetryAndRestartFromUploadedState(t *testing.T) {
	t.Run("expired original upload after PUT failure", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.failImageUploadOnce = true
		fake.imageCompleteErrorOnce = contracts.CodeImageUploadExpired
		fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
		fake.setArtifacts(contracts.ArtifactVideo, []byte("retry-video"))
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir())
		if err := engine.Run(context.Background(), job.ID); err == nil {
			t.Fatal("temporary image PUT failure was hidden")
		}
		interrupted, _ := store.Get(context.Background(), job.ID)
		if interrupted.ImageState != v3store.ImageUploading || interrupted.RemoteID != "" || fake.createAttempts != 0 {
			t.Fatalf("PUT failure advanced the job: %+v", interrupted)
		}
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobSucceeded || fake.imageCreateAttempts != 2 || fake.imageUploadAttempts != 2 ||
			fake.imageCompleteAttempts != 2 || fake.createAttempts != 1 {
			t.Fatalf("PUT retry did not use a fresh signed upload: job=%+v create=%d put=%d complete=%d jobs=%d",
				loaded, fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts, fake.createAttempts)
		}
	})

	t.Run("restart after uploaded", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.failImageCompleteOnce = true
		fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
		fake.setArtifacts(contracts.ArtifactVideo, []byte("restart-uploaded-video"))
		root := t.TempDir()
		store := openEngineStore(t, root)
		guard := &fakeGuard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}}
		engine := newTestEngine(t, store, fake, guard)
		job := createEngineJob(t, engine, t.TempDir())
		if err := engine.Run(context.Background(), job.ID); err == nil {
			t.Fatal("temporary complete failure was hidden")
		}
		interrupted, _ := store.Get(context.Background(), job.ID)
		if interrupted.ImageState != v3store.ImageUploaded || interrupted.RemoteID != "" || fake.createAttempts != 0 {
			t.Fatalf("complete failure did not persist uploaded state: %+v", interrupted)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		store = openEngineStore(t, root)
		defer store.Close()
		restarted := newTestEngine(t, store, fake, guard)
		if err := restarted.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobSucceeded || fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 ||
			fake.imageCompleteAttempts != 2 || fake.createAttempts != 1 {
			t.Fatalf("uploaded restart repeated PUT or upload creation: job=%+v create=%d put=%d complete=%d jobs=%d",
				loaded, fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts, fake.createAttempts)
		}
	})

	t.Run("PUT succeeded but response was lost", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.loseImageUploadReplyOnce = true
		fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
		fake.setArtifacts(contracts.ArtifactVideo, []byte("lost-reply-video"))
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir())
		if err := engine.Run(context.Background(), job.ID); err == nil {
			t.Fatal("lost PUT response was hidden")
		}
		interrupted, _ := store.Get(context.Background(), job.ID)
		if interrupted.ImageState != v3store.ImageUploading || fake.imageCompleteAttempts != 0 {
			t.Fatalf("lost PUT response did not retain uploading state: %+v", interrupted)
		}
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobSucceeded || loaded.ImageExpiresAt.IsZero() || loaded.Input.Image.ImageID != "image-1" ||
			fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 || fake.createAttempts != 1 {
			t.Fatalf("original uploaded image was not recovered: job=%+v create=%d put=%d complete=%d jobs=%d",
				loaded, fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts, fake.createAttempts)
		}
	})

	t.Run("inconclusive original upload is not replaced", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.failImageUploadOnce = true
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir())
		if err := engine.Run(context.Background(), job.ID); err == nil {
			t.Fatal("temporary PUT failure was hidden")
		}
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobFailed || loaded.ImageState != v3store.ImageUploading || loaded.RemoteID != "" ||
			fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 || fake.createAttempts != 0 {
			t.Fatalf("inconclusive upload was replaced or retried remotely: job=%+v create=%d put=%d complete=%d jobs=%d",
				loaded, fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts, fake.createAttempts)
		}
	})
}

func TestValidatedImageExpiryReuploadsOnlyOncePerRun(t *testing.T) {
	t.Run("locally expired validation", func(t *testing.T) {
		fake := newFakeGeneration(t)
		fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
		fake.setArtifacts(contracts.ArtifactVideo, []byte("expired-validation-video"))
		store := openEngineStore(t, t.TempDir())
		defer store.Close()
		engine := newTestEngine(t, store, fake, nil)
		job := createEngineJob(t, engine, t.TempDir())
		if err := store.RecordImageUpload(context.Background(), job.ID, "image-expired"); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkImageUploaded(context.Background(), job.ID, "image-expired"); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkImageValidated(context.Background(), job.ID, "image-expired", time.Now().UTC().Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := engine.Run(context.Background(), job.ID); err != nil {
			t.Fatal(err)
		}
		loaded, _ := store.Get(context.Background(), job.ID)
		if loaded.Status != contracts.JobSucceeded || loaded.Input.Image.ImageID != "image-1" || loaded.ImageExpiresAt.IsZero() ||
			fake.imageCreateAttempts != 1 || fake.imageUploadAttempts != 1 || fake.imageCompleteAttempts != 1 || fake.createAttempts != 1 {
			t.Fatalf("expired validation was not replaced: job=%+v create=%d put=%d complete=%d jobs=%d",
				loaded, fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts, fake.createAttempts)
		}
	})

	for _, test := range []struct {
		name             string
		expiredResponses int
		want             contracts.JobStatus
	}{
		{name: "create expiry recovers with one replacement", expiredResponses: 1, want: contracts.JobSucceeded},
		{name: "repeated create expiry is bounded", expiredResponses: 2, want: contracts.JobFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGeneration(t)
			fake.imageCreateExpiredResponses = test.expiredResponses
			fake.pollSequence = []contracts.JobStatus{contracts.JobSucceeded}
			fake.setArtifacts(contracts.ArtifactVideo, []byte("create-expiry-video"))
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			engine := newTestEngine(t, store, fake, nil)
			job := createEngineJob(t, engine, t.TempDir())
			if err := engine.Run(context.Background(), job.ID); err != nil {
				t.Fatal(err)
			}
			loaded, _ := store.Get(context.Background(), job.ID)
			if loaded.Status != test.want || loaded.RemoteID != "" && test.want == contracts.JobFailed ||
				fake.imageCreateAttempts != 2 || fake.imageUploadAttempts != 2 || fake.imageCompleteAttempts != 2 || fake.createAttempts != 2 {
				t.Fatalf("create expiry retry was not bounded: job=%+v create=%d put=%d complete=%d jobs=%d",
					loaded, fake.imageCreateAttempts, fake.imageUploadAttempts, fake.imageCompleteAttempts, fake.createAttempts)
			}
		})
	}
}

func TestCreateRejectsDurationRatioAndOutputOutsideCurrentConfig(t *testing.T) {
	tests := []struct {
		name   string
		guard  *fakeGuard
		mutate func(*PortraitVideoDraft)
	}{
		{name: "duration", guard: &fakeGuard{duration: &cardkey.V3DurationConfig{Min: 6, Max: 10, Default: 8}}, mutate: func(draft *PortraitVideoDraft) {
			draft.DurationSeconds = 11
		}},
		{name: "ratio", guard: &fakeGuard{ratios: []string{"16:9"}}, mutate: func(draft *PortraitVideoDraft) {
			draft.Ratio = "9:16"
		}},
		{name: "output", guard: &fakeGuard{outputResolutions: []string{"original"}}, mutate: func(draft *PortraitVideoDraft) {
			draft.OutputResolution = "1080P"
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGeneration(t)
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			test.guard.ref = cardkey.V3ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 2}
			engine := newTestEngine(t, store, fake, test.guard)
			draft := portraitDraft(t, t.TempDir())
			test.mutate(&draft)
			if _, err := engine.Create(context.Background(), draft); err == nil || !strings.Contains(err.Error(), "not allowed") {
				t.Fatalf("配置外生成选择应拒绝: %v", err)
			}
			if fake.createAttempts != 0 {
				t.Fatalf("本地校验失败不得创建远程任务: %d", fake.createAttempts)
			}
		})
	}
}

func TestCreateFreezesOutputResolutionOutsideUpstreamInput(t *testing.T) {
	fake := newFakeGeneration(t)
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	engine := newTestEngine(t, store, fake, nil)
	runNow := false
	draft := portraitDraft(t, t.TempDir())
	draft.OutputResolution = "1080P"
	draft.RunNow = &runNow
	job, err := engine.Create(context.Background(), draft)
	if err != nil || job.OutputResolution != "1080P" {
		t.Fatalf("成品规格未冻结到本地任务: job=%+v err=%v", job, err)
	}
	input, err := json.Marshal(job.Input)
	if err != nil || bytes.Contains(input, []byte("output_resolution")) || bytes.Contains(input, []byte("1080P")) {
		t.Fatalf("成品规格进入上游生成 input: %s err=%v", input, err)
	}
}

func TestConfigStaleDoesNotRewriteOutputResolution(t *testing.T) {
	fake := newFakeGeneration(t)
	fake.configStaleResponses = 1
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	guard := &fakeGuard{fetchRefs: []cardkey.V3ConfigRef{
		{Track: "v3", ParamVersion: 2, ContractVersion: 2},
		{Track: "v3", ParamVersion: 3, ContractVersion: 2},
	}}
	engine := newTestEngine(t, store, fake, guard)
	runNow := true
	draft := portraitDraft(t, t.TempDir())
	draft.OutputResolution = "1080P"
	draft.RunNow = &runNow
	job, err := engine.Create(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	guard.duration = &cardkey.V3DurationConfig{Min: 4, Max: 6, Default: 6}
	guard.outputResolutions = []string{"original"}
	if err := engine.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobFailed || loaded.RemoteID != "" || loaded.LastError == nil ||
		loaded.LastError.Code != string(contracts.CodeConfigStale) || loaded.ConfigRef.ParamVersion != 2 ||
		loaded.OutputResolution != "1080P" {
		t.Fatalf("CONFIG_STALE 破坏了生成参数或成品分辨率快照: %+v", loaded)
	}
}
