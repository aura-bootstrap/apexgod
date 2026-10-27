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
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/worker"
)

func testPolicy() contracts.PolicySnapshot {
	return contracts.PolicySnapshot{
		Provider: "fake", AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxJobsPerPrincipal: 10, QuotaUnits: 2, MaxActiveQuotaUnits: 10, MaxInputBytes: 4096,
		MaxOutputDurationMS: 60000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		MaxArtifacts: 4, MaxArtifactBytes: 1 << 20, MaxSubmitAttempts: 3,
		SubmitLeaseMS: 1000, PollInitialMS: 10, PollMaxMS: 100, PollLeaseMS: 1000,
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
	mu     sync.Mutex
	result AuthorizationResult
	err    error
	calls  int
}

func (a *stubAuthorizer) AuthorizeGeneration(_ context.Context, _ AuthorizationRequest) (AuthorizationResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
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

type apiFixture struct {
	repository *jobs.MemoryRepository
	authorizer *stubAuthorizer
	store      *artifacts.MemoryStore
	dispatcher *worker.MemoryDispatcher
	server     *Server
	now        time.Time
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

func newAPIFixture(t *testing.T) *apiFixture {
	t.Helper()
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	policy := testPolicy()
	fixture := &apiFixture{
		repository: jobs.NewMemoryRepository(), store: artifacts.NewMemoryStore(),
		dispatcher: worker.NewMemoryDispatcher(), now: now,
	}
	fixture.authorizer = &stubAuthorizer{result: AuthorizationResult{
		Principal: "principal-a", ConfigRef: contracts.ConfigRef{Track: "v3", ParamVersion: 7, ContractVersion: contracts.ContractVersionV3},
		Policy: policy, Execution: testExecutionSnapshot(1), ExpiresAt: now.Add(30 * time.Minute),
	}}
	server, err := NewServer(fixture.repository, fixture.authorizer, fixture.store, fixture.dispatcher)
	if err != nil {
		t.Fatal(err)
	}
	server.SetClockAndRandom(func() time.Time { return fixture.now }, nil)
	server.SetLogger(log.New(io.Discard, "", 0))
	fixture.server = server
	return fixture
}

func createIdentity(key string) (string, string) {
	jobDigest := sha256.Sum256([]byte("job-id\x00" + key))
	tokenDigest := sha256.Sum256([]byte("job-token\x00" + key))
	return hex.EncodeToString(jobDigest[:16]), base64.RawURLEncoding.EncodeToString(tokenDigest[:])
}

const validPortraitInputJSON = `{"image":{"image_id":"image-1","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"template_id":"template-1","template_version":1,"resolution":"768P","duration_seconds":8,"ratio":"16:9"}`

func createBody(key, _, _ string) string {
	return createBodyWithInput(key, validPortraitInputJSON)
}

func createBodyWithInput(key, input string) string {
	jobID, token := createIdentity(key)
	return fmt.Sprintf(`{"idempotency_key":%q,"job_id":%q,"job_access_token":%q,"input":%s,"signed_envelope":{"card":"signed-test-envelope"},"config_ref":{"track":"v3","param_version":7,"contract_version":2},"client_version":"3.0.0"}`,
		key, jobID, token, input)
}

func (f *apiFixture) create(body string) *httptest.ResponseRecorder {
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

func (f *apiFixture) publish(t *testing.T, jobID, artifactID string, content []byte, changes ...func(*contracts.Artifact)) {
	t.Helper()
	storageKey := "jobs/" + jobID + "/" + artifactID
	metadata, err := f.store.Put(context.Background(), storageKey, bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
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
			t.Fatalf("concurrent idempotency returned different jobs")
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
