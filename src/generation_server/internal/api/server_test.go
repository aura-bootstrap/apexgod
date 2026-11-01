package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/images"
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/worker"
)

func testPolicy() contracts.PolicySnapshot {
	return contracts.PolicySnapshot{
		Provider: "fake", AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxJobsPerPrincipal: 10, QuotaUnits: 2, MaxActiveQuotaUnits: 10, MaxInputBytes: 4096,
		MaxOutputDurationMS: 60000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		MaxArtifacts: 4, MaxArtifactBytes: 1 << 20, MaxRefinementAttempts: 3, RefineLeaseMS: 1000,
		MaxSubmitAttempts: 3, SubmitLeaseMS: 1000, PollInitialMS: 10, PollMaxMS: 100, PollLeaseMS: 1000,
		MaxPolls: 5, ArtifactRetentionSeconds: 3600,
	}
}

func testExecutionSnapshot(version int64) contracts.ExecutionSnapshot {
	return contracts.ExecutionSnapshot{
		Template: contracts.TemplateSnapshot{
			ID: "template-1", Version: version, Name: "正脸模板",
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

type stubAuthorizer struct {
	mu       sync.Mutex
	result   AuthorizationResult
	err      error
	calls    int
	requests []AuthorizationRequest
}

func (a *stubAuthorizer) AuthorizeGeneration(_ context.Context, request AuthorizationRequest) (AuthorizationResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	a.requests = append(a.requests, request)
	return a.result, a.err
}

func (a *stubAuthorizer) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func (a *stubAuthorizer) setError(err error) {
	a.mu.Lock()
	a.err = err
	a.mu.Unlock()
}

type stubFaceValidator struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (f *stubFaceValidator) ValidateFace(context.Context, []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.err
}

type apiFixture struct {
	t             *testing.T
	repository    *jobs.MemoryRepository
	authorizer    *stubAuthorizer
	store         *artifacts.MemoryStore
	faces         *stubFaceValidator
	imageService  *images.Service
	dispatcher    *worker.MemoryDispatcher
	server        *Server
	now           time.Time
	seedMu        sync.Mutex
	skipImageSeed bool
}

type jobOverrideRepository struct {
	jobs.Repository
	job *contracts.Job
}

func (r *jobOverrideRepository) Get(context.Context, string) (*contracts.Job, error) {
	return jobs.CloneJob(r.job), nil
}

type presignTrackingStore struct {
	artifacts.Store
	calls int
}

func (s *presignTrackingStore) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	s.calls++
	return s.Store.PresignGet(ctx, key, ttl)
}

type retentionTrackingStore struct {
	artifacts.Store
	calls int
	key   string
	err   error
	check func()
}

func (s *retentionTrackingStore) RetainImageForJob(_ context.Context, key string) error {
	s.calls++
	s.key = key
	if s.check != nil {
		s.check()
	}
	if s.err != nil {
		return s.err
	}
	return s.Store.RetainImageForJob(context.Background(), key)
}

func newAPIFixture(t *testing.T) *apiFixture {
	t.Helper()
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	policy := testPolicy()
	fixture := &apiFixture{
		t: t, repository: jobs.NewMemoryRepository(), store: artifacts.NewMemoryStore(),
		dispatcher: worker.NewMemoryDispatcher(), now: now,
	}
	fixture.authorizer = &stubAuthorizer{result: AuthorizationResult{
		Principal: "principal-a", ConfigRef: contracts.ConfigRef{Track: "v3", ParamVersion: 7, ContractVersion: contracts.ContractVersionV3},
		Policy: policy, Execution: testExecutionSnapshot(1), ExpiresAt: now.Add(30 * time.Minute),
	}}
	fixture.faces = &stubFaceValidator{}
	imageService, err := images.NewService(
		fixture.store, images.NewJobRepository(fixture.repository), fixture.faces, images.DefaultLimits(),
	)
	if err != nil {
		t.Fatal(err)
	}
	imageService.SetClock(func() time.Time { return fixture.now })
	fixture.imageService = imageService
	fixture.store.SetClock(func() time.Time { return fixture.now })
	server, err := NewServer(fixture.repository, fixture.authorizer, fixture.store, imageService, fixture.dispatcher)
	if err != nil {
		t.Fatal(err)
	}
	server.SetClockAndRandom(func() time.Time { return fixture.now }, nil)
	server.SetLogger(log.New(io.Discard, "", 0))
	fixture.server = server
	return fixture
}

func TestHealthReportsLocalFaceDetectorWithoutAuthorization(t *testing.T) {
	fixture := newAPIFixture(t)
	response := httptest.NewRecorder()
	fixture.server.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d: %s", response.Code, response.Body.String())
	}
	var body struct {
		Face images.FaceDetectionStatus `json:"face_detection"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Face.Ready || body.Face.Engine == "" || fixture.authorizer.callCount() != 0 {
		t.Fatalf("unexpected health response or authorization: %+v, calls=%d", body, fixture.authorizer.callCount())
	}
}

func createIdentity(key string) (string, string) {
	jobDigest := sha256.Sum256([]byte("job-id\x00" + key))
	tokenDigest := sha256.Sum256([]byte("job-token\x00" + key))
	return hex.EncodeToString(jobDigest[:16]), base64.RawURLEncoding.EncodeToString(tokenDigest[:])
}

const validPortraitInputJSON = `{"image":{"image_id":"image-1","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"template_id":"template-1","template_version":1,"resolution":"768P","duration_seconds":8,"ratio":"16:9"}`

func portraitInputJSON(key string) string {
	digest := sha256.Sum256([]byte("image-id\x00" + key))
	imageID := hex.EncodeToString(digest[:16])
	return strings.Replace(validPortraitInputJSON, `"image_id":"image-1"`, `"image_id":"`+imageID+`"`, 1)
}

func createBody(key, _, _ string) string {
	return createBodyWithInput(key, portraitInputJSON(key))
}

func createBodyWithInput(key, input string) string {
	jobID, token := createIdentity(key)
	return fmt.Sprintf(`{"idempotency_key":%q,"job_id":%q,"job_access_token":%q,"input":%s,"signed_envelope":{"card":"signed-test-envelope"},"config_ref":{"track":"v3","param_version":7,"contract_version":2},"client_version":"3.0.0"}`,
		key, jobID, token, input)
}

func createBodyWithDevelopmentTemplate(t *testing.T, key string, template contracts.TextTemplate) string {
	t.Helper()
	raw, err := json.Marshal(template)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(createBody(key, "", ""), `,"signed_envelope"`,
		`,"development_template":`+string(raw)+`,"signed_envelope"`, 1)
}

func (f *apiFixture) seedJobImage(t *testing.T, body string) {
	t.Helper()
	if f.skipImageSeed {
		return
	}
	var input createJobRequest
	if err := json.Unmarshal([]byte(body), &input); err != nil || input.ConfigRef.Validate() != nil || input.Input.Validate() != nil {
		return
	}
	f.seedMu.Lock()
	defer f.seedMu.Unlock()
	if _, err := f.repository.GetImage(context.Background(), input.Input.Image.ImageID); err == nil {
		return
	} else if !errors.Is(err, jobs.ErrImageNotFound) {
		t.Fatal(err)
	}
	record := &contracts.ImageValidation{
		ImageID: input.Input.Image.ImageID, Principal: "principal-a",
		StorageKey: "images/" + input.Input.Image.ImageID + "/source", SHA256: input.Input.Image.SHA256,
		Size: 1, Status: contracts.ImageUploaded, ConfigRef: input.ConfigRef,
		ExpiresAt: f.now.Add(24 * time.Hour), CreatedAt: f.now.Add(-time.Minute), UpdatedAt: f.now.Add(-time.Minute), Version: 1,
	}
	if err := f.repository.CreateImage(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Put(context.Background(), record.StorageKey, bytes.NewReader([]byte{0})); err != nil {
		t.Fatal(err)
	}
	validated := *record
	validated.Status = contracts.ImageValidated
	validated.Version = 2
	if err := f.repository.SaveImage(context.Background(), 1, &validated); err != nil {
		t.Fatal(err)
	}
}

func (f *apiFixture) create(body string) *httptest.ResponseRecorder {
	f.seedJobImage(f.t, body)
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	f.server.ServeHTTP(response, request)
	return response
}

func decodeCreate(t *testing.T, response *httptest.ResponseRecorder) contracts.CreateJobResponse {
	t.Helper()
	var created contracts.CreateJobResponse
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response %d: %v; body=%s", response.Code, err, response.Body.String())
	}
	return created
}

func (f *apiFixture) request(method, path, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	f.server.ServeHTTP(response, request)
	return response
}

func (f *apiFixture) persistRefinement(t *testing.T, jobID string) {
	t.Helper()
	job, err := f.repository.Get(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	refinement, err := contracts.NewRefinementResult(job.ExecutionSnapshot.Template, contracts.RefineResult{
		RefinedVisual: "微调画面", RefinedDialogue: "微调台词", UpstreamRequestID: "refine-request-1",
	}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Mutate(context.Background(), f.repository, jobID, f.now, func(job *contracts.Job) error {
		job.Refinement = &refinement
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *apiFixture) publish(t *testing.T, jobID, artifactID string, content []byte, changes ...func(*contracts.Artifact)) {
	t.Helper()
	storageKey := "jobs/" + jobID + "/" + artifactID
	metadata, err := f.store.Put(context.Background(), storageKey, bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Mutate(context.Background(), f.repository, jobID, f.now, func(job *contracts.Job) error {
		job.Status = contracts.JobRefining
		job.RefinementAttempts = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.persistRefinement(t, jobID)
	if _, err := jobs.Mutate(context.Background(), f.repository, jobID, f.now, func(job *contracts.Job) error {
		job.Status = contracts.JobSubmitting
		job.SubmissionState = contracts.SubmissionInFlight
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Mutate(context.Background(), f.repository, jobID, f.now, func(job *contracts.Job) error {
		artifact := contracts.Artifact{
			ID: artifactID, Kind: contracts.ArtifactVideo, SchemaVersion: contracts.VideoSchemaV1,
			Size: metadata.Size, SHA256: metadata.SHA256, StorageKey: storageKey, ExpiresAt: job.RetainUntil,
		}
		for _, change := range changes {
			change(&artifact)
		}
		job.Status = contracts.JobSucceeded
		job.SubmissionState = contracts.SubmissionAccepted
		job.ProviderRef = "fake-upstream-ref"
		job.QuotaReservation.State = contracts.QuotaConsumed
		job.Artifacts = []contracts.Artifact{artifact}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateIdempotencyAccessTokenAndQueries(t *testing.T) {
	fixture := newAPIFixture(t)
	first := fixture.create(createBody("retry-key-1", `{"b":2,"a":1}`, ""))
	if first.Code != http.StatusAccepted {
		t.Fatalf("create status = %d, body=%s", first.Code, first.Body.String())
	}
	created := decodeCreate(t, first)
	authorization := fixture.authorizer.requests[0]
	if authorization.Resolution != "768P" || authorization.DurationSeconds != 8 || authorization.Ratio != "16:9" {
		t.Fatalf("create generation settings did not reach billing authorization: %#v", authorization)
	}
	expectedJobID, expectedToken := createIdentity("retry-key-1")
	if created.JobID != expectedJobID || created.JobAccessToken != expectedToken {
		t.Fatalf("server replaced the preallocated identity: %#v", created)
	}
	rawToken, err := base64.RawURLEncoding.DecodeString(created.JobAccessToken)
	if err != nil || len(rawToken) != 32 {
		t.Fatalf("access token is not a 256-bit encoding: %v, %d bytes", err, len(rawToken))
	}
	job, err := fixture.repository.Get(context.Background(), created.JobID)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(rawToken)
	if job.AccessTokenHash != hex.EncodeToString(digest[:]) {
		t.Fatal("stored access token hash does not match returned token")
	}
	if job.ExecutionSnapshot != testExecutionSnapshot(1) {
		t.Fatalf("authorized execution snapshot was not frozen: %#v", job.ExecutionSnapshot)
	}
	storedJSON, _ := json.Marshal(job)
	if bytes.Contains(storedJSON, []byte(created.JobAccessToken)) {
		t.Fatal("raw access token was persisted")
	}
	callsAfterCreate := fixture.authorizer.callCount()
	replay := fixture.create(createBody("retry-key-1", `{ "a":1, "b":2 }`, `[]`))
	if replay.Code != http.StatusOK {
		t.Fatalf("canonical idempotent replay status = %d, body=%s", replay.Code, replay.Body.String())
	}
	replayed := decodeCreate(t, replay)
	if replayed.JobID != created.JobID || replayed.JobAccessToken != created.JobAccessToken {
		t.Fatalf("idempotent identity recovery = %#v", replayed)
	}
	afterReplay, err := fixture.repository.Get(context.Background(), created.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if afterReplay.Version != job.Version || afterReplay.AccessTokenHash != job.AccessTokenHash || !afterReplay.UpdatedAt.Equal(job.UpdatedAt) {
		t.Fatal("idempotent replay mutated the stored job")
	}
	if fixture.authorizer.callCount() != callsAfterCreate {
		t.Fatal("existing idempotent replay called Authorizer")
	}
	if reserved := fixture.repository.ReservedUnits("principal-a"); reserved != 2 {
		t.Fatalf("idempotent replay duplicated quota: %d", reserved)
	}
	if messages := fixture.dispatcher.Messages(); len(messages) != 1 {
		t.Fatalf("idempotent replay duplicated dispatch: %#v", messages)
	}
	conflictInput := strings.Replace(validPortraitInputJSON, `"duration_seconds":8`, `"duration_seconds":9`, 1)
	conflict := fixture.create(createBodyWithInput("retry-key-1", conflictInput))
	if conflict.Code != http.StatusConflict {
		t.Fatalf("same key/different request status = %d", conflict.Code)
	}
	if fixture.authorizer.callCount() != callsAfterCreate {
		t.Fatal("same-identity request conflict called Authorizer")
	}
	query := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID, created.JobAccessToken)
	if query.Code != http.StatusOK {
		t.Fatalf("original-token query status = %d, body=%s", query.Code, query.Body.String())
	}
	for _, forbidden := range []string{"access_token_hash", "storage_key", "principal", "policy_snapshot", "provider_ref", "execution_snapshot", "secret_arn", "deepseek.example", "minimax.example"} {
		if strings.Contains(query.Body.String(), forbidden) {
			t.Fatalf("query leaked server field %s: %s", forbidden, query.Body.String())
		}
	}
	if fixture.authorizer.callCount() != callsAfterCreate {
		t.Fatal("existing job query called Authorizer")
	}
	wrong := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID, strings.Repeat("A", 43))
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", wrong.Code)
	}
}

func TestCreateBindsImageRetentionBeforeJobTransaction(t *testing.T) {
	t.Run("accepted job", func(t *testing.T) {
		fixture := newAPIFixture(t)
		tracker := &retentionTrackingStore{Store: fixture.store}
		jobID, _ := createIdentity("retained-image")
		tracker.check = func() {
			if _, err := fixture.repository.Get(context.Background(), jobID); !errors.Is(err, jobs.ErrNotFound) {
				t.Errorf("image retention was not bound before the Job transaction: %v", err)
			}
		}
		fixture.server.artifacts = tracker
		body := createBody("retained-image", "", "")
		created := decodeCreate(t, fixture.create(body))
		var input createJobRequest
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Fatal(err)
		}
		image, err := fixture.repository.GetImage(context.Background(), input.Input.Image.ImageID)
		if err != nil || image.Status != contracts.ImageConsumed || image.JobID != created.JobID {
			t.Fatalf("consumed image = %#v, %v", image, err)
		}
		if tracker.calls != 1 || tracker.key != image.StorageKey {
			t.Fatalf("retention calls=%d key=%q, want %q", tracker.calls, tracker.key, image.StorageKey)
		}
	})
	t.Run("tagging failure fails closed", func(t *testing.T) {
		fixture := newAPIFixture(t)
		tracker := &retentionTrackingStore{Store: fixture.store, err: errors.New("S3 tagging unavailable")}
		fixture.server.artifacts = tracker
		body := createBody("retention-failure", "", "")
		response := fixture.create(body)
		if response.Code != http.StatusServiceUnavailable || tracker.calls != 1 {
			t.Fatalf("retention failure status=%d calls=%d", response.Code, tracker.calls)
		}
		jobID, _ := createIdentity("retention-failure")
		if _, err := fixture.repository.Get(context.Background(), jobID); !errors.Is(err, jobs.ErrNotFound) {
			t.Fatalf("job persisted despite retention failure: %v", err)
		}
		if fixture.repository.ActiveJobs("principal-a") != 0 || len(fixture.dispatcher.Messages()) != 0 {
			t.Fatal("retention failure consumed quota or dispatched work")
		}
	})
}

func TestCreateRejectsLegacyTextMaterialsAndContractV1(t *testing.T) {
	fixture := newAPIFixture(t)
	legacyText := `{"prompt":"video","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`
	withMaterials := strings.Replace(createBody("legacy-materials", "", ""), `,"signed_envelope"`, `,"materials":[],"signed_envelope"`, 1)
	oldContract := strings.Replace(createBody("old-contract", "", ""), `"contract_version":2`, `"contract_version":1`, 1)
	for name, body := range map[string]string{
		"pure text":   createBodyWithInput("legacy-text", legacyText),
		"materials":   withMaterials,
		"contract v1": oldContract,
	} {
		t.Run(name, func(t *testing.T) {
			response := fixture.create(body)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("legacy create status = %d body=%s", response.Code, response.Body.String())
			}
		})
	}
	if fixture.authorizer.callCount() != 0 || fixture.repository.ActiveJobs("principal-a") != 0 {
		t.Fatal("legacy creation reached authorization or persisted a job")
	}
}

func TestCreateRejectsInvalidOrMismatchedExecutionSnapshot(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*contracts.ExecutionSnapshot)
	}{
		{name: "missing", mutate: func(execution *contracts.ExecutionSnapshot) { *execution = contracts.ExecutionSnapshot{} }},
		{name: "template version", mutate: func(execution *contracts.ExecutionSnapshot) { execution.Template.Version = 2 }},
		{name: "template id", mutate: func(execution *contracts.ExecutionSnapshot) { execution.Template.ID = "template-2" }},
		{name: "secret arn", mutate: func(execution *contracts.ExecutionSnapshot) { execution.DeepSeek.SecretARN = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAPIFixture(t)
			test.mutate(&fixture.authorizer.result.Execution)
			response := fixture.create(createBody("invalid-execution-"+strings.ReplaceAll(test.name, " ", "-"), "", ""))
			if response.Code != http.StatusForbidden {
				t.Fatalf("invalid execution status = %d body=%s", response.Code, response.Body.String())
			}
			if fixture.repository.ActiveJobs("principal-a") != 0 || len(fixture.dispatcher.Messages()) != 0 {
				t.Fatal("invalid execution snapshot persisted or dispatched a job")
			}
		})
	}
}

func TestCreateDevelopmentTemplateValidationAndAuthorization(t *testing.T) {
	template := contracts.TextTemplate{
		ID: "template-1", Version: 1, Name: "开发模板全文",
		VisualRequirement: "开发画面需求全文", CameraRequirement: "开发运镜需求全文", DialogueText: "开发台词全文",
	}
	fixture := newAPIFixture(t)
	fixture.authorizer.result.Execution.Template = template
	response := fixture.create(createBodyWithDevelopmentTemplate(t, "development-create", template))
	if response.Code != http.StatusAccepted {
		t.Fatalf("开发模板创建状态 = %d body=%s", response.Code, response.Body.String())
	}
	authorization := fixture.authorizer.requests[0]
	if authorization.DevelopmentTemplate == nil || *authorization.DevelopmentTemplate != template {
		t.Fatalf("开发模板未完整透传 AuthorizationRequest: %#v", authorization)
	}
	created := decodeCreate(t, response)
	job, err := fixture.repository.Get(context.Background(), created.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.ExecutionSnapshot.Template != template {
		t.Fatalf("任务冻结的开发模板全文不一致: %#v", job.ExecutionSnapshot.Template)
	}
}

func TestCreateRejectsInvalidDevelopmentTemplate(t *testing.T) {
	valid := contracts.TextTemplate{
		ID: "template-1", Version: 1, Name: "开发模板",
		VisualRequirement: "开发画面", CameraRequirement: "开发运镜", DialogueText: "开发台词",
	}
	for _, test := range []struct {
		name   string
		mutate func(*contracts.TextTemplate)
	}{
		{name: "invalid id", mutate: func(template *contracts.TextTemplate) { template.ID = "" }},
		{name: "invalid version", mutate: func(template *contracts.TextTemplate) { template.Version = 0 }},
		{name: "invalid body", mutate: func(template *contracts.TextTemplate) { template.DialogueText = "" }},
		{name: "input id mismatch", mutate: func(template *contracts.TextTemplate) { template.ID = "template-2" }},
		{name: "input version mismatch", mutate: func(template *contracts.TextTemplate) { template.Version = 2 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAPIFixture(t)
			template := valid
			test.mutate(&template)
			response := fixture.create(createBodyWithDevelopmentTemplate(t, "invalid-development-"+strings.ReplaceAll(test.name, " ", "-"), template))
			if response.Code != http.StatusBadRequest {
				t.Fatalf("非法开发模板创建状态 = %d body=%s", response.Code, response.Body.String())
			}
			if fixture.authorizer.callCount() != 0 || fixture.repository.ActiveJobs("principal-a") != 0 {
				t.Fatal("本地非法开发模板不得进入授权或创建任务")
			}
		})
	}
}

func TestReplaySurvivesBillingOutageAndStaleConfig(t *testing.T) {
	fixture := newAPIFixture(t)
	body := createBody("existing-replay", `{"prompt":"video"}`, `[]`)
	created := decodeCreate(t, fixture.create(body))
	calls := fixture.authorizer.callCount()
	for _, authorizationErr := range []error{
		errors.New("billing unavailable"),
		&contracts.Error{Code: contracts.CodeConfigStale, Message: "canary-upstream-secret"},
	} {
		fixture.authorizer.setError(authorizationErr)
		response := fixture.create(body)
		if response.Code != http.StatusOK {
			t.Fatalf("existing replay during authorization failure = %d body=%s", response.Code, response.Body.String())
		}
		replayed := decodeCreate(t, response)
		if replayed.JobID != created.JobID || replayed.JobAccessToken != created.JobAccessToken {
			t.Fatalf("existing replay changed identity: %#v", replayed)
		}
		if fixture.authorizer.callCount() != calls {
			t.Fatal("existing replay consulted billing")
		}
	}
	if reserved := fixture.repository.ReservedUnits("principal-a"); reserved != 2 || len(fixture.dispatcher.Messages()) != 1 {
		t.Fatalf("existing replay duplicated work: reserved=%d dispatched=%d", reserved, len(fixture.dispatcher.Messages()))
	}
}

func TestConcurrentHTTPCreationIsAtomic(t *testing.T) {
	fixture := newAPIFixture(t)
	const callers = 20
	responses := make(chan *httptest.ResponseRecorder, callers)
	var wait sync.WaitGroup
	for index := 0; index < callers; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			responses <- fixture.create(createBody("concurrent-key", `{"prompt":"same"}`, `[]`))
		}()
	}
	wait.Wait()
	close(responses)
	var accepted, replayed int
	var jobID string
	tokens := make([]string, 0, callers)
	for response := range responses {
		created := decodeCreate(t, response)
		if jobID == "" {
			jobID = created.JobID
		}
		if created.JobID != jobID {
			t.Fatalf("concurrent idempotency returned different jobs: first=%s current=%q status=%d body=%s", jobID, created.JobID, response.Code, response.Body.String())
		}
		if created.JobAccessToken == "" {
			t.Fatal("create/recovery response omitted its replacement access token")
		}
		tokens = append(tokens, created.JobAccessToken)
		switch response.Code {
		case http.StatusAccepted:
			accepted++
		case http.StatusOK:
			replayed++
		default:
			t.Fatalf("concurrent create status = %d body=%s", response.Code, response.Body.String())
		}
	}
	if accepted != 1 || replayed != callers-1 {
		t.Fatalf("accepted=%d replayed=%d", accepted, replayed)
	}
	if reserved := fixture.repository.ReservedUnits("principal-a"); reserved != 2 {
		t.Fatalf("concurrent reservations = %d", reserved)
	}
	if len(fixture.dispatcher.Messages()) != 1 {
		t.Fatal("concurrent creation dispatched more than once")
	}
	stored, err := fixture.repository.Get(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	_, expectedToken := createIdentity("concurrent-key")
	for _, token := range tokens {
		if token != expectedToken {
			t.Fatal("concurrent creation returned different access tokens")
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(raw) != 32 {
			t.Fatalf("invalid recovery token encoding: %v", err)
		}
		digest := sha256.Sum256(raw)
		if hex.EncodeToString(digest[:]) != stored.AccessTokenHash {
			t.Fatal("concurrent recovery rotated the stored token")
		}
		if response := fixture.request(http.MethodGet, "/v1/jobs/"+jobID, token); response.Code != http.StatusOK {
			t.Fatalf("stable token was rejected: %d", response.Code)
		}
	}
}

func TestDifferentIdempotencyKeyCreatesIndependentCredential(t *testing.T) {
	fixture := newAPIFixture(t)
	var logs bytes.Buffer
	fixture.server.SetLogger(log.New(&logs, "", 0))
	first := decodeCreate(t, fixture.create(createBody("original-key", `{"n":1}`, `[]`)))
	before, err := fixture.repository.Get(context.Background(), first.JobID)
	if err != nil {
		t.Fatal(err)
	}
	secondResponse := fixture.create(createBody("different-key", `{"n":1}`, `[]`))
	second := decodeCreate(t, secondResponse)
	if secondResponse.Code != http.StatusAccepted || second.JobID == first.JobID || second.JobAccessToken == "" {
		t.Fatalf("different idempotency key did not create independent work: %#v", second)
	}
	if response := fixture.request(http.MethodGet, "/v1/jobs/"+first.JobID, first.JobAccessToken); response.Code != http.StatusOK {
		t.Fatal("different idempotency key rotated the original job credential")
	}
	if response := fixture.request(http.MethodGet, "/v1/jobs/"+first.JobID, second.JobAccessToken); response.Code != http.StatusUnauthorized {
		t.Fatal("different job credential was accepted for the original job")
	}
	after, err := fixture.repository.Get(context.Background(), first.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AccessTokenHash != before.AccessTokenHash || after.Version != before.Version {
		t.Fatal("different idempotency key mutated the original job")
	}
	for _, token := range []string{first.JobAccessToken, second.JobAccessToken} {
		if strings.Contains(logs.String(), token) {
			t.Fatal("raw job access token appeared in server logs")
		}
		storedJSON, err := json.Marshal(after)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(storedJSON, []byte(token)) {
			t.Fatal("raw job access token appeared in persisted job/artifact metadata")
		}
	}
}

func TestConfigStaleCreateDoesNotConsumeIdempotencyOrQuota(t *testing.T) {
	fixture := newAPIFixture(t)
	body := createBody("stale-config-key", `{"prompt":"video"}`, `[]`)
	fixture.authorizer.setError(&contracts.Error{Code: contracts.CodeConfigStale, Message: "canary-upstream-secret"})
	stale := fixture.create(body)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale create status = %d body=%s", stale.Code, stale.Body.String())
	}
	var envelope errorEnvelope
	if err := json.Unmarshal(stale.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error == nil || envelope.Error.Code != contracts.CodeConfigStale || envelope.Error.Message != "generation config is stale" || envelope.Error.Retryable {
		t.Fatalf("stale create error = %+v", envelope.Error)
	}
	if strings.Contains(stale.Body.String(), "canary-upstream-secret") {
		t.Fatalf("stale create leaked billing text: %s", stale.Body.String())
	}
	if reserved := fixture.repository.ReservedUnits("principal-a"); reserved != 0 || len(fixture.dispatcher.Messages()) != 0 {
		t.Fatalf("stale create consumed work: reserved=%d dispatched=%d", reserved, len(fixture.dispatcher.Messages()))
	}

	fixture.authorizer.setError(nil)
	created := fixture.create(body)
	if created.Code != http.StatusAccepted {
		t.Fatalf("same idempotency key after stale rejection = %d body=%s", created.Code, created.Body.String())
	}
	if reserved := fixture.repository.ReservedUnits("principal-a"); reserved != 2 || len(fixture.dispatcher.Messages()) != 1 {
		t.Fatalf("recovered create did not consume exactly one unit of work: reserved=%d dispatched=%d", reserved, len(fixture.dispatcher.Messages()))
	}
}

func TestAuthorizationFailureKeepsExistingQueryAndDownload(t *testing.T) {
	fixture := newAPIFixture(t)
	response := fixture.create(createBody("existing-job", `{"prompt":"video"}`, `[]`))
	created := decodeCreate(t, response)
	content := []byte("verified-private-video")
	fixture.publish(t, created.JobID, "artifact-a", content)
	fixture.authorizer.setError(errors.New("billing unavailable"))
	failedCreate := fixture.create(createBody("new-during-outage", `{"prompt":"new"}`, `[]`))
	if failedCreate.Code != http.StatusServiceUnavailable {
		t.Fatalf("new consumption during authorization outage = %d", failedCreate.Code)
	}
	calls := fixture.authorizer.callCount()
	query := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID, created.JobAccessToken)
	if query.Code != http.StatusOK {
		t.Fatalf("existing query during outage = %d", query.Code)
	}
	download := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID+"/artifacts/artifact-a/download", created.JobAccessToken)
	if download.Code != http.StatusOK {
		t.Fatalf("existing download during outage = %d body=%s", download.Code, download.Body.String())
	}
	var authorization contracts.DownloadAuthorization
	if err := json.Unmarshal(download.Body.Bytes(), &authorization); err != nil {
		t.Fatal(err)
	}
	opened, err := fixture.store.OpenURL(authorization.URL)
	if err != nil || !bytes.Equal(opened, content) {
		t.Fatalf("download content = %q, err=%v", opened, err)
	}
	if fixture.authorizer.callCount() != calls {
		t.Fatal("query/download called Authorizer during outage")
	}
	if strings.Contains(download.Body.String(), "storage_key") || strings.Contains(download.Body.String(), "signed-test-envelope") {
		t.Fatalf("download leaked private metadata: %s", download.Body.String())
	}
}

func TestCancelObjectOwnershipAndRetention(t *testing.T) {
	fixture := newAPIFixture(t)
	first := decodeCreate(t, fixture.create(createBody("job-one", `{"n":1}`, `[]`)))
	second := decodeCreate(t, fixture.create(createBody("job-two", `{"n":2}`, `[]`)))
	fixture.publish(t, first.JobID, "artifact-a", []byte("a"))
	fixture.publish(t, second.JobID, "artifact-b", []byte("b"))
	calls := fixture.authorizer.callCount()
	crossJob := fixture.request(http.MethodGet, "/v1/jobs/"+second.JobID+"/artifacts/artifact-b/download", first.JobAccessToken)
	if crossJob.Code != http.StatusUnauthorized {
		t.Fatalf("cross-job token status = %d", crossJob.Code)
	}
	wrongObject := fixture.request(http.MethodGet, "/v1/jobs/"+first.JobID+"/artifacts/artifact-b/download", first.JobAccessToken)
	if wrongObject.Code != http.StatusNotFound {
		t.Fatalf("unowned artifact status = %d", wrongObject.Code)
	}
	active := decodeCreate(t, fixture.create(createBody("job-active", `{"n":3}`, `[]`)))
	wrongCancel := fixture.request(http.MethodPost, "/v1/jobs/"+active.JobID+"/cancel", second.JobAccessToken)
	if wrongCancel.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-token cancel = %d", wrongCancel.Code)
	}
	cancelled := fixture.request(http.MethodPost, "/v1/jobs/"+active.JobID+"/cancel", active.JobAccessToken)
	if cancelled.Code != http.StatusAccepted || !strings.Contains(cancelled.Body.String(), "cancel_requested") {
		t.Fatalf("cancel response = %d %s", cancelled.Code, cancelled.Body.String())
	}
	repeated := fixture.request(http.MethodPost, "/v1/jobs/"+active.JobID+"/cancel", active.JobAccessToken)
	if repeated.Code != http.StatusAccepted {
		t.Fatalf("idempotent cancel = %d", repeated.Code)
	}
	activeJob, _ := fixture.repository.Get(context.Background(), active.JobID)
	if activeJob.QuotaReservation.State != contracts.QuotaReserved {
		t.Fatal("cancel_requested released quota before worker reconciliation")
	}
	if fixture.authorizer.callCount() != calls+1 { // only creation of active job
		t.Fatal("cancel/download called Authorizer")
	}
	fixture.now = fixture.now.Add(2 * time.Hour)
	expired := fixture.request(http.MethodGet, "/v1/jobs/"+first.JobID+"/artifacts/artifact-a/download", first.JobAccessToken)
	if expired.Code != http.StatusGone {
		t.Fatalf("expired artifact status = %d, want 410", expired.Code)
	}
}

func TestDownloadUsesEarliestRetentionAndExactObjectScope(t *testing.T) {
	t.Run("artifact expiry caps URL", func(t *testing.T) {
		fixture := newAPIFixture(t)
		created := decodeCreate(t, fixture.create(createBody("artifact-expiry", `{"n":1}`, `[]`)))
		expiresAt := fixture.now.Add(time.Minute)
		fixture.publish(t, created.JobID, "artifact-a", []byte("a"), func(artifact *contracts.Artifact) {
			artifact.ExpiresAt = expiresAt
		})
		response := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID+"/artifacts/artifact-a/download", created.JobAccessToken)
		if response.Code != http.StatusOK {
			t.Fatalf("download status = %d, body=%s", response.Code, response.Body.String())
		}
		var authorization contracts.DownloadAuthorization
		if err := json.Unmarshal(response.Body.Bytes(), &authorization); err != nil {
			t.Fatal(err)
		}
		if !authorization.ExpiresAt.Equal(expiresAt) {
			t.Fatalf("download expiry = %s, want artifact expiry %s", authorization.ExpiresAt, expiresAt)
		}
	})
	t.Run("job retention caps URL", func(t *testing.T) {
		fixture := newAPIFixture(t)
		fixture.authorizer.result.Policy.ArtifactRetentionSeconds = 120
		created := decodeCreate(t, fixture.create(createBody("job-expiry", `{"n":1}`, `[]`)))
		fixture.publish(t, created.JobID, "artifact-a", []byte("a"), func(artifact *contracts.Artifact) {
			artifact.ExpiresAt = fixture.now.Add(time.Hour)
		})
		response := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID+"/artifacts/artifact-a/download", created.JobAccessToken)
		if response.Code != http.StatusOK {
			t.Fatalf("download status = %d, body=%s", response.Code, response.Body.String())
		}
		var authorization contracts.DownloadAuthorization
		if err := json.Unmarshal(response.Body.Bytes(), &authorization); err != nil {
			t.Fatal(err)
		}
		if want := fixture.now.Add(2 * time.Minute); !authorization.ExpiresAt.Equal(want) {
			t.Fatalf("download expiry = %s, want job retention %s", authorization.ExpiresAt, want)
		}
	})
	t.Run("foreign storage key and invalid metadata fail closed", func(t *testing.T) {
		for _, change := range []func(*contracts.Artifact){
			func(artifact *contracts.Artifact) { artifact.StorageKey = "jobs/another-job/artifact-a" },
			func(artifact *contracts.Artifact) { artifact.Size = 0 },
			func(artifact *contracts.Artifact) { artifact.SHA256 = strings.Repeat("z", 64) },
		} {
			fixture := newAPIFixture(t)
			created := decodeCreate(t, fixture.create(createBody("invalid-artifact", `{"n":1}`, `[]`)))
			fixture.publish(t, created.JobID, "artifact-a", []byte("a"), change)
			response := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID+"/artifacts/artifact-a/download", created.JobAccessToken)
			if response.Code != http.StatusGone {
				t.Fatalf("invalid artifact metadata status = %d, want 410", response.Code)
			}
		}
	})
}

func TestDownloadRejectsArtifactOutsidePolicyBeforePresign(t *testing.T) {
	fixture := newAPIFixture(t)
	created := decodeCreate(t, fixture.create(createBody("legacy-artifact", `{"n":1}`, `[]`)))
	fixture.publish(t, created.JobID, "artifact-a", []byte("private-video"))
	persisted, err := fixture.repository.Get(context.Background(), created.JobID)
	if err != nil {
		t.Fatal(err)
	}
	inconsistent := jobs.CloneJob(persisted)
	inconsistent.PolicySnapshot.AllowedArtifactKinds = []contracts.ArtifactKind{contracts.ArtifactSlicePlan}
	store := &presignTrackingStore{Store: fixture.store}
	fixture.server.repository = &jobOverrideRepository{Repository: fixture.repository, job: inconsistent}
	fixture.server.artifacts = store
	response := fixture.request(http.MethodGet, "/v1/jobs/"+created.JobID+"/artifacts/artifact-a/download", created.JobAccessToken)
	if response.Code != http.StatusNotFound {
		t.Fatalf("forbidden artifact download status = %d, body=%s", response.Code, response.Body.String())
	}
	if store.calls != 0 {
		t.Fatalf("forbidden artifact reached URL signing %d times", store.calls)
	}
}

func TestJobLimitReplayAndTerminalRelease(t *testing.T) {
	fixture := newAPIFixture(t)
	fixture.authorizer.result.Policy.MaxJobsPerPrincipal = 1
	firstBody := createBody("job-limit-a", `{"n":1}`, `[]`)
	first := decodeCreate(t, fixture.create(firstBody))
	replay := fixture.create(firstBody)
	if replay.Code != http.StatusOK {
		t.Fatalf("idempotent replay at job limit = %d, body=%s", replay.Code, replay.Body.String())
	}
	if got := fixture.repository.ActiveJobs("principal-a"); got != 1 {
		t.Fatalf("idempotent replay changed active jobs: %d", got)
	}
	secondBody := createBody("job-limit-b", `{"n":2}`, `[]`)
	if response := fixture.create(secondBody); response.Code != http.StatusTooManyRequests {
		t.Fatalf("over-limit job status = %d, body=%s", response.Code, response.Body.String())
	}
	if _, err := jobs.Mutate(context.Background(), fixture.repository, first.JobID, fixture.now, func(job *contracts.Job) error {
		job.Status = contracts.JobRefining
		job.RefinementAttempts = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fixture.persistRefinement(t, first.JobID)
	if _, err := jobs.Mutate(context.Background(), fixture.repository, first.JobID, fixture.now, func(job *contracts.Job) error {
		job.Status = contracts.JobSubmitting
		job.SubmissionState = contracts.SubmissionInFlight
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Mutate(context.Background(), fixture.repository, first.JobID, fixture.now, func(job *contracts.Job) error {
		job.Status = contracts.JobFailed
		job.QuotaReservation.State = contracts.QuotaReleased
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := fixture.repository.ActiveJobs("principal-a"); got != 0 {
		t.Fatalf("terminal job retained its slot: %d", got)
	}
	if response := fixture.create(secondBody); response.Code != http.StatusAccepted {
		t.Fatalf("create after terminal release = %d, body=%s", response.Code, response.Body.String())
	}
}

func TestQuotaAndAuthorizationValidationFailClosed(t *testing.T) {
	fixture := newAPIFixture(t)
	policy := testPolicy()
	policy.MaxActiveQuotaUnits = 2
	fixture.authorizer.result.Policy = policy
	if response := fixture.create(createBody("quota-one", `{"n":1}`, `[]`)); response.Code != http.StatusAccepted {
		t.Fatalf("first quota job = %d", response.Code)
	}
	if response := fixture.create(createBody("quota-two", `{"n":2}`, `[]`)); response.Code != http.StatusTooManyRequests {
		t.Fatalf("over-quota job = %d body=%s", response.Code, response.Body.String())
	}
	if reserved := fixture.repository.ReservedUnits("principal-a"); reserved != 2 {
		t.Fatalf("over-quota create changed reservation count: %d", reserved)
	}
	invalidTrack := strings.Replace(createBody("bad-track", `{}`, ""), `"track":"v3"`, `"track":"v2"`, 1)
	calls := fixture.authorizer.callCount()
	if response := fixture.create(invalidTrack); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid track status = %d", response.Code)
	}
	if fixture.authorizer.callCount() != calls {
		t.Fatal("locally invalid ConfigRef reached Authorizer")
	}
}

func TestDispatchFailureLeavesRecoverableSchedule(t *testing.T) {
	fixture := newAPIFixture(t)
	fixture.dispatcher.Err = errors.New("queue unavailable")
	created := decodeCreate(t, fixture.create(createBody("queue-failure", `{"n":1}`, `[]`)))
	due, err := fixture.repository.Due(context.Background(), fixture.now, 10)
	if err != nil || len(due) != 1 || due[0].ID != created.JobID || due[0].Status != contracts.JobQueued {
		t.Fatalf("DB-written/queue-failed job is not recoverable: %#v, %v", due, err)
	}
}

func (f *apiFixture) post(path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	f.server.ServeHTTP(response, request)
	return response
}

func apiTestImageBytes(t *testing.T) []byte {
	t.Helper()
	var content bytes.Buffer
	if err := png.Encode(&content, stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return content.Bytes()
}

func imageUploadBody(content []byte, ref contracts.ConfigRef) string {
	digest := sha256.Sum256(content)
	return fmt.Sprintf(`{"signed_envelope":{"card":"signed-test-envelope"},"config_ref":{"track":%q,"param_version":%d,"contract_version":%d},"client_version":"3.0.0","size":%d,"sha256":%q}`,
		ref.Track, ref.ParamVersion, ref.ContractVersion, len(content), hex.EncodeToString(digest[:]))
}

func imageCompleteBody(ref contracts.ConfigRef) string {
	return fmt.Sprintf(`{"signed_envelope":{"card":"signed-test-envelope"},"config_ref":{"track":%q,"param_version":%d,"contract_version":%d},"client_version":"3.0.0"}`,
		ref.Track, ref.ParamVersion, ref.ContractVersion)
}

func (f *apiFixture) startImageUpload(t *testing.T, content []byte) imageUploadResponse {
	t.Helper()
	f.authorizer.result.Execution = contracts.ExecutionSnapshot{}
	response := f.post("/v1/image-uploads", imageUploadBody(content, f.authorizer.result.ConfigRef))
	if response.Code != http.StatusCreated {
		t.Fatalf("create image upload = %d %s", response.Code, response.Body.String())
	}
	var upload imageUploadResponse
	if err := json.Unmarshal(response.Body.Bytes(), &upload); err != nil {
		t.Fatal(err)
	}
	return upload
}

func portraitInputForImage(imageID, sha256 string) string {
	input, _ := json.Marshal(contracts.PortraitVideoInput{
		Image:      contracts.ImageRef{ImageID: imageID, SHA256: sha256},
		TemplateID: "template-1", TemplateVersion: 1, Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	})
	return string(input)
}

func TestImageUploadPrecheckDoesNotReserveQuotaAndCompletesIdempotently(t *testing.T) {
	fixture := newAPIFixture(t)
	content := apiTestImageBytes(t)
	upload := fixture.startImageUpload(t, content)
	for _, forbidden := range []string{"principal", "storage_key", "execution_snapshot", "secret_arn", "deepseek", "minimax"} {
		if strings.Contains(strings.ToLower(upload.UploadURL), forbidden) {
			t.Fatalf("upload URL leaked %s: %s", forbidden, upload.UploadURL)
		}
	}
	if fixture.repository.ReservedUnits("principal-a") != 0 || fixture.repository.ActiveJobs("principal-a") != 0 ||
		len(fixture.dispatcher.Messages()) != 0 {
		t.Fatal("image upload reserved quota, created a job or dispatched model work")
	}
	last := fixture.authorizer.requests[len(fixture.authorizer.requests)-1]
	if last.Purpose != AuthorizationImageUpload || last.TemplateID != "" || last.TemplateVersion != 0 {
		t.Fatalf("image upload authorization request = %#v", last)
	}
	if _, err := fixture.store.UploadURL(upload.UploadURL, content, upload.RequiredHeaders); err != nil {
		t.Fatal(err)
	}
	complete := fixture.post("/v1/image-uploads/"+upload.ImageID+"/complete", imageCompleteBody(fixture.authorizer.result.ConfigRef))
	if complete.Code != http.StatusOK || !strings.Contains(complete.Body.String(), `"status":"validated"`) {
		t.Fatalf("complete image upload = %d %s", complete.Code, complete.Body.String())
	}
	duplicate := fixture.post("/v1/image-uploads/"+upload.ImageID+"/complete", imageCompleteBody(fixture.authorizer.result.ConfigRef))
	if duplicate.Code != http.StatusOK || fixture.faces.calls != 1 {
		t.Fatalf("duplicate completion = %d %s, face calls=%d", duplicate.Code, duplicate.Body.String(), fixture.faces.calls)
	}
	for _, response := range []*httptest.ResponseRecorder{complete, duplicate} {
		for _, forbidden := range []string{"principal", "storage_key", "execution_snapshot", "secret_arn", "deepseek", "minimax"} {
			if strings.Contains(response.Body.String(), forbidden) {
				t.Fatalf("completion leaked %s: %s", forbidden, response.Body.String())
			}
		}
	}
	if fixture.repository.ReservedUnits("principal-a") != 0 || fixture.repository.ActiveJobs("principal-a") != 0 {
		t.Fatal("image precheck consumed generation quota")
	}
}

func TestImageCompletionBindsPrincipalAndConfigRef(t *testing.T) {
	fixture := newAPIFixture(t)
	content := apiTestImageBytes(t)
	upload := fixture.startImageUpload(t, content)
	if _, err := fixture.store.UploadURL(upload.UploadURL, content, upload.RequiredHeaders); err != nil {
		t.Fatal(err)
	}
	originalRef := fixture.authorizer.result.ConfigRef
	fixture.authorizer.result.Principal = "principal-b"
	crossPrincipal := fixture.post("/v1/image-uploads/"+upload.ImageID+"/complete", imageCompleteBody(originalRef))
	if crossPrincipal.Code != http.StatusConflict || fixture.faces.calls != 0 {
		t.Fatalf("cross-principal completion = %d %s, face calls=%d", crossPrincipal.Code, crossPrincipal.Body.String(), fixture.faces.calls)
	}
	otherRef := originalRef
	otherRef.ParamVersion++
	fixture.authorizer.result.Principal = "principal-a"
	fixture.authorizer.result.ConfigRef = otherRef
	crossConfig := fixture.post("/v1/image-uploads/"+upload.ImageID+"/complete", imageCompleteBody(otherRef))
	if crossConfig.Code != http.StatusConflict || fixture.faces.calls != 0 {
		t.Fatalf("cross-config completion = %d %s, face calls=%d", crossConfig.Code, crossConfig.Body.String(), fixture.faces.calls)
	}
	if fixture.repository.ActiveJobs("principal-a") != 0 || fixture.repository.ReservedUnits("principal-a") != 0 {
		t.Fatal("failed completion created generation work")
	}
}

func TestRejectedPrecheckCreatesNoJobOrModelWork(t *testing.T) {
	fixture := newAPIFixture(t)
	fixture.faces.err = &contracts.Error{Code: contracts.CodeImageNoFace, Message: "no face was detected"}
	content := apiTestImageBytes(t)
	upload := fixture.startImageUpload(t, content)
	if _, err := fixture.store.UploadURL(upload.UploadURL, content, upload.RequiredHeaders); err != nil {
		t.Fatal(err)
	}
	complete := fixture.post("/v1/image-uploads/"+upload.ImageID+"/complete", imageCompleteBody(fixture.authorizer.result.ConfigRef))
	if complete.Code != http.StatusUnprocessableEntity || !strings.Contains(complete.Body.String(), string(contracts.CodeImageNoFace)) {
		t.Fatalf("rejected precheck = %d %s", complete.Code, complete.Body.String())
	}
	fixture.authorizer.result.Execution = testExecutionSnapshot(1)
	input := portraitInputForImage(upload.ImageID, uploadSHA256(content))
	created := fixture.create(createBodyWithInput("rejected-image-job", input))
	if created.Code != http.StatusConflict || fixture.faces.calls != 1 {
		t.Fatalf("rejected image create = %d %s, face calls=%d", created.Code, created.Body.String(), fixture.faces.calls)
	}
	if fixture.repository.ActiveJobs("principal-a") != 0 || fixture.repository.ReservedUnits("principal-a") != 0 ||
		len(fixture.dispatcher.Messages()) != 0 {
		t.Fatal("rejected precheck created a job, quota or model dispatch")
	}
}

func uploadSHA256(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

func TestValidatedImageIsConsumedOnceWithAtomicJobReplay(t *testing.T) {
	fixture := newAPIFixture(t)
	content := apiTestImageBytes(t)
	upload := fixture.startImageUpload(t, content)
	if _, err := fixture.store.UploadURL(upload.UploadURL, content, upload.RequiredHeaders); err != nil {
		t.Fatal(err)
	}
	complete := fixture.post("/v1/image-uploads/"+upload.ImageID+"/complete", imageCompleteBody(fixture.authorizer.result.ConfigRef))
	if complete.Code != http.StatusOK {
		t.Fatalf("complete = %d %s", complete.Code, complete.Body.String())
	}
	fixture.authorizer.result.Execution = testExecutionSnapshot(1)
	input := portraitInputForImage(upload.ImageID, uploadSHA256(content))
	firstBody := createBodyWithInput("single-image-first", input)
	first := decodeCreate(t, fixture.create(firstBody))
	replay := fixture.create(firstBody)
	if replay.Code != http.StatusOK || decodeCreate(t, replay).JobID != first.JobID {
		t.Fatalf("same-request replay = %d %s", replay.Code, replay.Body.String())
	}
	second := fixture.create(createBodyWithInput("single-image-second", input))
	if second.Code != http.StatusConflict {
		t.Fatalf("second job consumed the same image = %d %s", second.Code, second.Body.String())
	}
	stored, err := fixture.repository.GetImage(context.Background(), upload.ImageID)
	if err != nil || stored.Status != contracts.ImageConsumed || stored.JobID != first.JobID || stored.Version != 3 {
		t.Fatalf("consumed image = %#v, %v", stored, err)
	}
	if fixture.repository.ActiveJobs("principal-a") != 1 || fixture.repository.ReservedUnits("principal-a") != 2 ||
		len(fixture.dispatcher.Messages()) != 1 {
		t.Fatal("image replay or conflict duplicated job, quota or dispatch")
	}
}

func TestCreateRequiresExistingValidatedImage(t *testing.T) {
	fixture := newAPIFixture(t)
	fixture.skipImageSeed = true
	response := fixture.create(createBody("missing-validated-image", "", ""))
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), string(contracts.CodeNotFound)) {
		t.Fatalf("missing image create = %d %s", response.Code, response.Body.String())
	}
	if fixture.repository.ActiveJobs("principal-a") != 0 || fixture.repository.ReservedUnits("principal-a") != 0 ||
		len(fixture.dispatcher.Messages()) != 0 {
		t.Fatal("missing image created a job, quota or dispatch")
	}
}

func TestCreateRequestHashCoversImageTemplateConfigAndOutput(t *testing.T) {
	fixture := newAPIFixture(t)
	body := createBody("request-hash-fields", "", "")
	if response := fixture.create(body); response.Code != http.StatusAccepted {
		t.Fatalf("initial create = %d %s", response.Code, response.Body.String())
	}
	fixture.skipImageSeed = true
	calls := fixture.authorizer.callCount()
	input := portraitInputJSON("request-hash-fields")
	tests := []struct {
		name string
		body string
	}{
		{name: "image id", body: createBodyWithInput("request-hash-fields", strings.Replace(input, `"image_id":"`, `"image_id":"other-`, 1))},
		{name: "image sha", body: createBodyWithInput("request-hash-fields", strings.Replace(input, strings.Repeat("a", 64), strings.Repeat("b", 64), 1))},
		{name: "template id", body: createBodyWithInput("request-hash-fields", strings.Replace(input, `"template_id":"template-1"`, `"template_id":"template-2"`, 1))},
		{name: "template version", body: createBodyWithInput("request-hash-fields", strings.Replace(input, `"template_version":1`, `"template_version":2`, 1))},
		{name: "resolution", body: createBodyWithInput("request-hash-fields", strings.Replace(input, `"resolution":"768P"`, `"resolution":"2K"`, 1))},
		{name: "duration", body: createBodyWithInput("request-hash-fields", strings.Replace(input, `"duration_seconds":8`, `"duration_seconds":9`, 1))},
		{name: "ratio", body: createBodyWithInput("request-hash-fields", strings.Replace(input, `"ratio":"16:9"`, `"ratio":"9:16"`, 1))},
		{name: "config ref", body: strings.Replace(body, `"param_version":7`, `"param_version":8`, 1)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.create(test.body)
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), string(contracts.CodeIdempotencyConflict)) {
				t.Fatalf("changed request = %d %s", response.Code, response.Body.String())
			}
		})
	}
	if fixture.authorizer.callCount() != calls || len(fixture.dispatcher.Messages()) != 1 ||
		fixture.repository.ReservedUnits("principal-a") != 2 {
		t.Fatal("request-hash conflicts called billing or duplicated work")
	}
}

func TestRequestHashDevelopmentTemplateCompatibility(t *testing.T) {
	input := json.RawMessage(validPortraitInputJSON)
	ref := testPolicyConfigRef()
	legacyCanonical, err := json.Marshal(struct {
		Input     json.RawMessage     `json:"input"`
		ConfigRef contracts.ConfigRef `json:"config_ref"`
	}{Input: input, ConfigRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	legacyDigest := sha256.Sum256(legacyCanonical)
	withoutDevelopment, err := requestHash(input, ref, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withoutDevelopment != hex.EncodeToString(legacyDigest[:]) {
		t.Fatalf("nil development_template 改变了旧请求哈希: got=%s want=%s", withoutDevelopment, hex.EncodeToString(legacyDigest[:]))
	}

	template := testExecutionSnapshot(1).Template
	withDevelopment, err := requestHash(input, ref, &template)
	if err != nil {
		t.Fatal(err)
	}
	if withDevelopment == withoutDevelopment {
		t.Fatal("有无 development_template 必须产生不同请求哈希")
	}
	changed := template
	changed.DialogueText = "不同的开发台词"
	differentDevelopment, err := requestHash(input, ref, &changed)
	if err != nil {
		t.Fatal(err)
	}
	if differentDevelopment == withDevelopment || differentDevelopment == withoutDevelopment {
		t.Fatal("不同 development_template 必须产生不同请求哈希")
	}
}
