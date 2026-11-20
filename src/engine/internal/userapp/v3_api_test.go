package userapp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/contracts"
	"fengshen-slicer/engine/internal/shared/logfile"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/generationapi"
	"fengshen-slicer/engine/internal/user/v3engine"
	"fengshen-slicer/engine/internal/user/v3store"
)

func TestGenerationStatusProxy(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"face_detection": map[string]any{"ready": true, "engine": "opencv_haar"},
		})
	}))
	defer remote.Close()
	client, err := generationapi.NewClient(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.HTTP = remote.Client()
	srv := &server{v3: &v3engine.Engine{API: client}}
	response := httptest.NewRecorder()
	srv.handleGenerationStatus(response, httptest.NewRequest(http.MethodGet, "/api/generation/status", nil))
	var status map[string]bool
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !status["connected"] || !status["face_detection_available"] {
		t.Fatalf("unexpected generation status: %d %s", response.Code, response.Body.String())
	}
}

type httpV3Guard struct {
	ref                 cardkey.V3ConfigRef
	nonce               int
	disableAutoDownload bool
}

func (g *httpV3Guard) FetchV3(context.Context, string) (*cardkey.V3Config, *cardkey.V3ConfigRef, error) {
	ref := g.ref
	return &cardkey.V3Config{ContractVersion: 2, Client: cardkey.V3ClientConfig{
		UI: cardkey.V3UIConfig{AutoDownload: !g.disableAutoDownload},
	}, Templates: []string{"portrait-template"}, Resolutions: []string{"768P", "2K"}, ResolutionCredits: map[string]int{"768P": 1, "2K": 2},
		DurationSeconds: cardkey.V3DurationConfig{Min: 4, Max: 15, Default: 8}, AllowedRatios: []string{"16:9", "9:16"},
		AllowedOutputResolutions: []string{"original", "720P", "1080P", "2K", "4K"}, DefaultOutputResolution: "original"}, &ref, nil
}

type httpTemplateCatalog struct{}

func (*httpTemplateCatalog) Summaries(context.Context, string, *cardkey.V3Config, *cardkey.V3ConfigRef) ([]cardkey.V3TemplateSummary, error) {
	return []cardkey.V3TemplateSummary{{ID: "portrait-template", Version: 7, Name: "正脸模板"}}, nil
}

func (g *httpV3Guard) GenerationEnvelope(_ context.Context, version string, ref *cardkey.V3ConfigRef) (json.RawMessage, error) {
	if version != "3.1.0" || ref == nil || *ref != g.ref {
		return nil, errors.New("wrong signed envelope identity")
	}
	g.nonce++
	return json.RawMessage(fmt.Sprintf(`{"action":"verify-task","nonce":%d}`, g.nonce)), nil
}

type localGeneration struct {
	jobID          string
	token          string
	ref            contracts.ConfigRef
	artifact       contracts.ArtifactView
	body           []byte
	created        time.Time
	imageID        string
	imageSHA       string
	imageSize      int64
	imageUploaded  bool
	imageValidated bool

	mu             sync.Mutex
	creates        int
	gets           int
	downloads      int
	imageCreates   int
	imageUploads   int
	imageCompletes int
	server         *httptest.Server
}

func newLocalGeneration(t *testing.T) *localGeneration {
	body := []byte("http-direct-video")
	digest := sha256.Sum256(body)
	fake := &localGeneration{
		ref: contracts.ConfigRef{Track: "v3", ParamVersion: 6, ContractVersion: 2},
		artifact: contracts.ArtifactView{ID: "video-artifact", Kind: contracts.ArtifactVideo, SchemaVersion: 1,
			Size: int64(len(body)), SHA256: hex.EncodeToString(digest[:]), ExpiresAt: time.Now().UTC().Add(time.Hour)},
		body: body, created: time.Now().UTC(),
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *localGeneration) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/image-uploads":
		f.imageCreates++
		var request struct {
			SignedEnvelope json.RawMessage     `json:"signed_envelope"`
			ConfigRef      contracts.ConfigRef `json:"config_ref"`
			ClientVersion  string              `json:"client_version"`
			Size           int64               `json:"size"`
			SHA256         string              `json:"sha256"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || r.Header.Get("Authorization") != "" ||
			len(request.SignedEnvelope) == 0 || request.ConfigRef != f.ref || request.ClientVersion != "3.1.0" || request.Size <= 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		digest, digestErr := hex.DecodeString(request.SHA256)
		if digestErr != nil || len(digest) != sha256.Size {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.imageID, f.imageSHA, f.imageSize = "portrait-image", request.SHA256, request.Size
		f.imageUploaded, f.imageValidated = false, false
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(generationapi.ImageUpload{
			ImageID: f.imageID, UploadURL: f.server.URL + "/uploads/portrait-image?signature=upload-secret",
			RequiredHeaders: map[string]string{
				"content-length": strconv.FormatInt(request.Size, 10), "if-none-match": "*",
				"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(digest),
			}, ExpiresAt: time.Now().UTC().Add(time.Minute),
		})
	case r.Method == http.MethodPut && r.URL.Path == "/uploads/portrait-image":
		data, err := io.ReadAll(io.LimitReader(r.Body, f.imageSize+1))
		digest := sha256.Sum256(data)
		expectedDigest, _ := hex.DecodeString(f.imageSHA)
		if err != nil || r.Header.Get("Authorization") != "" || r.ContentLength != f.imageSize || int64(len(data)) != f.imageSize ||
			r.Header.Get("If-None-Match") != "*" || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(expectedDigest) ||
			hex.EncodeToString(digest[:]) != f.imageSHA {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.imageUploads++
		f.imageUploaded = true
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/image-uploads/portrait-image/complete":
		var request struct {
			SignedEnvelope json.RawMessage     `json:"signed_envelope"`
			ConfigRef      contracts.ConfigRef `json:"config_ref"`
			ClientVersion  string              `json:"client_version"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || r.Header.Get("Authorization") != "" ||
			len(request.SignedEnvelope) == 0 || request.ConfigRef != f.ref || request.ClientVersion != "3.1.0" || !f.imageUploaded {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.imageCompletes++
		f.imageValidated = true
		_ = json.NewEncoder(w).Encode(generationapi.ImageValidation{
			ImageID: f.imageID, Status: contracts.ImageValidated, SHA256: f.imageSHA, ExpiresAt: time.Now().UTC().Add(time.Hour),
		})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/jobs":
		f.creates++
		var request map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, field := range []string{"idempotency_key", "job_id", "job_access_token", "input", "signed_envelope", "config_ref", "client_version"} {
			if len(request[field]) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		var input contracts.PortraitVideoInput
		var jobID, token string
		if r.Header.Get("Authorization") != "" || json.Unmarshal(request["input"], &input) != nil || input.Validate() != nil ||
			input.Image.ImageID != f.imageID || input.Image.SHA256 != f.imageSHA || !f.imageValidated ||
			input.TemplateID != "portrait-template" || input.TemplateVersion != 7 ||
			json.Unmarshal(request["job_id"], &jobID) != nil || json.Unmarshal(request["job_access_token"], &token) != nil || jobID == "" || token == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.jobID != "" && (f.jobID != jobID || f.token != token) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.jobID, f.token = jobID, token
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(contracts.CreateJobResponse{JobID: f.jobID, Status: contracts.JobQueued, JobAccessToken: f.token, CreatedAt: f.created})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs/"+f.jobID:
		if r.Header.Get("Authorization") != "Bearer "+f.token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.gets++
		_ = json.NewEncoder(w).Encode(contracts.JobView{ID: f.jobID, Status: contracts.JobSucceeded, ConfigRef: f.ref,
			Artifacts: []contracts.ArtifactView{f.artifact}, CreatedAt: f.created, UpdatedAt: time.Now().UTC()})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs/"+f.jobID+"/artifacts/video-artifact/download":
		if r.Header.Get("Authorization") != "Bearer "+f.token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(contracts.DownloadAuthorization{URL: f.server.URL + "/media?signature=http-secret",
			ExpiresAt: time.Now().UTC().Add(time.Minute), Artifact: f.artifact})
	case r.Method == http.MethodGet && r.URL.Path == "/media":
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.downloads++
		_, _ = w.Write(f.body)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func protectHTTPTest(plain []byte) ([]byte, error) {
	out := append([]byte("ciphertext:"), plain...)
	for index := len("ciphertext:"); index < len(out); index++ {
		out[index] ^= 0xaa
	}
	return out, nil
}
func unprotectHTTPTest(ciphertext []byte) ([]byte, error) {
	if !bytes.HasPrefix(ciphertext, []byte("ciphertext:")) {
		return nil, errors.New("wrong ciphertext")
	}
	out := append([]byte(nil), ciphertext[len("ciphertext:"):]...)
	for index := range out {
		out[index] ^= 0xaa
	}
	return out, nil
}

func newHTTPV3Server(t *testing.T, fake *localGeneration) *server {
	t.Helper()
	root := t.TempDir()
	store, err := v3store.Open(v3store.Options{Root: root, Protect: protectHTTPTest, Unprotect: unprotectHTTPTest})
	if err != nil {
		t.Fatal(err)
	}
	api, err := generationapi.NewClient(fake.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	api.AllowInsecure = true
	api.HTTP = fake.server.Client()
	api.Sleep = func(context.Context, time.Duration) error { return nil }
	s := &server{exeDir: root, binDir: filepath.Join(root, "bin"), runner: ffmpeg.NewRunner(filepath.Join(root, "bin")),
		hub: newEventHub(), runs: map[int64]*taskRunState{}, v3Runs: map[string]context.CancelFunc{}, v3Store: store}
	s.v3 = &v3engine.Engine{Store: store, API: api, ClientVersion: "3.1.0",
		Guard:     &httpV3Guard{ref: cardkey.V3ConfigRef{Track: "v3", ParamVersion: 6, ContractVersion: 2}},
		Templates: &httpTemplateCatalog{}, Sleep: func(context.Context, time.Duration) error { return nil }}
	s.v3.OnEvent = func(event v3engine.Event) { s.hub.publishV3(event) }
	t.Cleanup(func() { _ = store.Close() })
	return s
}

func httpPortraitDraft(t *testing.T, outputDir string, runNow bool) v3engine.PortraitVideoDraft {
	t.Helper()
	body := []byte("http-portrait-image")
	path := filepath.Join(t.TempDir(), "portrait.png")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	return v3engine.PortraitVideoDraft{
		Name: "http", LocalImagePath: path, ImageSHA256: hex.EncodeToString(digest[:]),
		TemplateID: "portrait-template", TemplateVersion: 7, Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
		OutputDir: outputDir, RunNow: &runNow,
	}
}

func localRequest(t *testing.T, client *http.Client, method, url, token string, body io.Reader) *http.Response {
	t.Helper()
	request, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Fengshen-Token", token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestProductionHTTPTokenV3TaskAndSSEContracts(t *testing.T) {
	fake := newLocalGeneration(t)
	s := newHTTPV3Server(t, fake)
	logRoot := t.TempDir()
	logger, err := logfile.Open(logRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.Close)
	s.hub.logf = logger
	httpServer := httptest.NewServer(withLocalToken("local-http-token", s.routes()))
	defer httpServer.Close()
	client := httpServer.Client()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	eventRequest, _ := http.NewRequestWithContext(ctx, http.MethodGet, httpServer.URL+"/events", nil)
	eventRequest.Header.Set("X-Fengshen-Token", "local-http-token")
	events, err := client.Do(eventRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	reader := bufio.NewReader(events.Body)

	unauthorized := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", "wrong", strings.NewReader(`{"input":{"prompt":"x","resolution":"768P","duration_seconds":8,"ratio":"16:9"},"output_dir":"x"}`))
	unauthorized.Body.Close()
	if unauthorized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("local token gate = %d", unauthorized.StatusCode)
	}
	obsolete := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", "local-http-token",
		strings.NewReader(`{"input":{"prompt":"hello","resolution":"768P","duration_seconds":8,"ratio":"16:9"},"output_dir":"x"}`))
	obsolete.Body.Close()
	if obsolete.StatusCode != http.StatusBadRequest || fake.creates != 0 || fake.imageCreates != 0 {
		t.Fatalf("legacy text generation reached the V3 creation chain: status=%d", obsolete.StatusCode)
	}
	output := t.TempDir()
	createBody, err := json.Marshal(httpPortraitDraft(t, output, true))
	if err != nil {
		t.Fatal(err)
	}
	created := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", "local-http-token", bytes.NewReader(createBody))
	var createResponse struct {
		Task v3store.Job `json:"task"`
	}
	if err := json.NewDecoder(created.Body).Decode(&createResponse); err != nil {
		t.Fatal(err)
	}
	created.Body.Close()
	if created.StatusCode != http.StatusAccepted || createResponse.Task.ID == "" {
		t.Fatalf("create status=%d task=%+v", created.StatusCode, createResponse.Task)
	}

	var succeeded []byte
	for succeeded == nil {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := []byte(strings.TrimSpace(strings.TrimPrefix(line, "data: ")))
		var event struct {
			Type string       `json:"type"`
			Job  *v3store.Job `json:"job"`
		}
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "v3_job" && event.Job != nil && event.Job.ID == createResponse.Task.ID && event.Job.Status == contracts.JobSucceeded {
			succeeded = append([]byte(nil), data...)
		}
	}
	if bytes.Contains(succeeded, []byte(fake.token)) || bytes.Contains(succeeded, []byte("http-secret")) ||
		bytes.Contains(succeeded, []byte("upload-secret")) || bytes.Contains(succeeded, []byte("provider_ref")) {
		t.Fatalf("SSE leaked secret/platform data: %s", succeeded)
	}

	detail := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/"+createResponse.Task.ID, "local-http-token", nil)
	var job v3store.Job
	if err := json.NewDecoder(detail.Body).Decode(&job); err != nil {
		t.Fatal(err)
	}
	detail.Body.Close()
	if detail.StatusCode != http.StatusOK || job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 || job.Artifacts[0].DeliveryPath == "" {
		t.Fatalf("detail status=%d job=%+v", detail.StatusCode, job)
	}
	data, err := os.ReadFile(job.Artifacts[0].DeliveryPath)
	if err != nil || !bytes.Equal(data, fake.body) {
		t.Fatalf("HTTP direct delivery=%q err=%v", data, err)
	}
	list := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks", "local-http-token", nil)
	var page v3store.Page
	if err := json.NewDecoder(list.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	list.Body.Close()
	if page.Total != 1 || len(page.Jobs) != 1 {
		t.Fatalf("task list=%+v", page)
	}

	legacy := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", "local-http-token",
		strings.NewReader(`{"src_dir":"C:\\v2","master_file":"C:\\master.mp4","target":4,"run_now":true}`))
	legacy.Body.Close()
	if legacy.StatusCode != http.StatusBadRequest {
		t.Fatalf("V2 task model reached production V3 route: %d", legacy.StatusCode)
	}
	if fake.creates != 1 || fake.downloads != 1 || fake.imageCreates != 1 || fake.imageUploads != 1 || fake.imageCompletes != 1 {
		t.Fatalf("unexpected generation calls creates=%d downloads=%d image_create=%d put=%d complete=%d",
			fake.creates, fake.downloads, fake.imageCreates, fake.imageUploads, fake.imageCompletes)
	}
	logData, err := os.ReadFile(filepath.Join(logRoot, "logs", "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(logData, []byte(fake.token)) || bytes.Contains(logData, []byte("http-secret")) || bytes.Contains(logData, []byte("upload-secret")) {
		t.Fatalf("log leaked secret: %s", logData)
	}
}

func TestHTTPManualDownloadSurvivesIdleRecoveryAndRunExitRace(t *testing.T) {
	fake := newLocalGeneration(t)
	s := newHTTPV3Server(t, fake)
	httpServer := httptest.NewServer(withLocalToken("local-http-token", s.routes()))
	defer httpServer.Close()
	client := httpServer.Client()
	s.v3.Guard.(*httpV3Guard).disableAutoDownload = true
	job, err := s.v3.Create(context.Background(), httpPortraitDraft(t, t.TempDir(), true))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.startV3Job(job.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		current, getErr := s.v3Store.Get(context.Background(), job.ID)
		s.mu.Lock()
		_, running := s.v3Runs[job.ID]
		s.mu.Unlock()
		if getErr == nil && !running && current.RemoteStatus == contracts.JobSucceeded && !current.RunRequested {
			if current.Status != contracts.JobRunning || current.DownloadRequested {
				t.Fatalf("unexpected idle download state: %+v", current)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("automatic download did not become idle: job=%+v err=%v running=%v", current, getErr, running)
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.startV3Recovery()
	if fake.downloads != 0 {
		t.Fatalf("idle recovery downloaded artifacts: %d", fake.downloads)
	}

	s.mu.Lock()
	s.v3Runs[job.ID] = func() {}
	s.mu.Unlock()
	response := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks/"+job.ID+"/download", "local-http-token", nil)
	var accepted struct {
		Task v3store.Job `json:"task"`
	}
	if err := json.NewDecoder(response.Body).Decode(&accepted); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted || !accepted.Task.DownloadRequested || !accepted.Task.RunRequested {
		t.Fatalf("manual download was not persisted before scheduling: status=%d task=%+v", response.StatusCode, accepted.Task)
	}
	s.finishV3Job(job.ID)
	for {
		current, getErr := s.v3Store.Get(context.Background(), job.ID)
		if getErr == nil && current.Status == contracts.JobSucceeded {
			if current.RunRequested || current.DownloadRequested || len(current.Artifacts) != 1 || current.Artifacts[0].State != v3store.ArtifactDone {
				t.Fatalf("manual download completion is inconsistent: %+v", current)
			}
			data, readErr := os.ReadFile(current.Artifacts[0].DeliveryPath)
			if readErr != nil || !bytes.Equal(data, fake.body) {
				t.Fatalf("manual HTTP delivery=%q err=%v", data, readErr)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late manual request was lost at run exit: job=%+v err=%v", current, getErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
	duplicate := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks/"+job.ID+"/download", "local-http-token", nil)
	duplicate.Body.Close()
	if duplicate.StatusCode != http.StatusConflict || fake.creates != 1 || fake.downloads != 1 {
		t.Fatalf("duplicate manual download was not bounded: status=%d creates=%d downloads=%d",
			duplicate.StatusCode, fake.creates, fake.downloads)
	}
}

func TestHTTPCreateOnlyRecoveryAndExplicitRun(t *testing.T) {
	fake := newLocalGeneration(t)
	s := newHTTPV3Server(t, fake)
	httpServer := httptest.NewServer(withLocalToken("local-http-token", s.routes()))
	defer httpServer.Close()
	client := httpServer.Client()
	createBody, err := json.Marshal(httpPortraitDraft(t, t.TempDir(), false))
	if err != nil {
		t.Fatal(err)
	}
	created := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", "local-http-token", bytes.NewReader(createBody))
	var createResponse struct {
		Task v3store.Job `json:"task"`
	}
	if err := json.NewDecoder(created.Body).Decode(&createResponse); err != nil {
		t.Fatal(err)
	}
	created.Body.Close()
	if created.StatusCode != http.StatusAccepted || createResponse.Task.ID == "" || createResponse.Task.RunRequested {
		t.Fatalf("create-only status=%d task=%+v", created.StatusCode, createResponse.Task)
	}
	s.startV3Recovery()
	if fake.creates != 0 {
		t.Fatalf("create-only task was submitted during recovery: %d", fake.creates)
	}

	run := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks/"+createResponse.Task.ID+"/run", "local-http-token", nil)
	run.Body.Close()
	if run.StatusCode != http.StatusAccepted {
		t.Fatalf("explicit run status=%d", run.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, err := s.v3Store.Get(context.Background(), createResponse.Task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == contracts.JobSucceeded {
			if len(job.Artifacts) != 1 || job.Artifacts[0].DeliveryPath == "" {
				t.Fatalf("explicit run did not deliver: %+v", job)
			}
			break
		}
		if job.Status == contracts.JobFailed || time.Now().After(deadline) {
			t.Fatalf("explicit run did not succeed: %+v", job)
		}
		time.Sleep(10 * time.Millisecond)
	}
	fake.mu.Lock()
	creates, downloads := fake.creates, fake.downloads
	fake.mu.Unlock()
	if creates != 1 || downloads != 1 {
		t.Fatalf("explicit generation calls creates=%d downloads=%d", creates, downloads)
	}
}

func TestNewServerUsesInjectedIndependentV3StoreAndLeavesV2FilesUntouched(t *testing.T) {
	fake := newLocalGeneration(t)
	exeDir := t.TempDir()
	dataRoot := t.TempDir()
	t.Setenv(v3DataRootEnv, dataRoot)
	t.Setenv(v3DatabaseFileEnv, "custom-v3.sqlite")
	t.Setenv(generationURLEnv, fake.server.URL)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	configPath := filepath.Join(exeDir, "config.json")
	taskPath := filepath.Join(exeDir, "tasks.db")
	configBytes := []byte("v2-config-must-not-be-read-or-migrated")
	taskBytes := []byte("v2-database-must-stay-byte-identical")
	if err := os.WriteFile(configPath, configBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskPath, taskBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer(exeDir, configPath)
	// 本用例验证 AI 模式路由分发与 V3 store 隔离;显式钉住 AI,不依赖缺省工作模式。
	s.setMode(modeAI)
	defer s.v3Store.Close()
	if s.hub.logf != nil {
		t.Cleanup(s.hub.logf.Close)
	}
	// 双模式:AI 子系统恒在线;损坏的 V2 tasks.db 须优雅降级(无任务模式),不阻断 V3。
	if !s.productionV3() || s.v3 == nil {
		t.Fatalf("dual-mode constructor did not bring V3 online: %+v", s)
	}
	if s.taskMode || s.taskDB != nil {
		t.Fatalf("corrupt V2 tasks.db must degrade to no-task mode: taskMode=%v taskDB=%v", s.taskMode, s.taskDB)
	}
	if got, want := s.v3Store.DBPath(), filepath.Join(dataRoot, "custom-v3.sqlite"); got != want {
		t.Fatalf("V3 DB path=%q want %q", got, want)
	}
	if got, _ := os.ReadFile(configPath); !bytes.Equal(got, configBytes) {
		t.Fatal("V2 config was modified")
	}
	if got, _ := os.ReadFile(taskPath); !bytes.Equal(got, taskBytes) {
		t.Fatal("V2 tasks.db was opened, migrated, or repaired")
	}
	request := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"src_dir":"C:\\v2","master_file":"x","run_now":true}`))
	response := httptest.NewRecorder()
	s.routes().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("legacy V2 Run path is reachable from production routes: %d %s", response.Code, response.Body.String())
	}
	if fake.creates != 0 {
		t.Fatal("legacy request invoked generation/V2 orchestration")
	}
	for _, test := range []struct {
		method string
		path   string
		body   string
		want   int
	}{
		{http.MethodPut, "/api/config", `{"master":{"cropping":{"mode":"shuffle"}}}`, http.StatusGone},
		{http.MethodGet, "/api/config/history", "", http.StatusNotFound},
		{http.MethodGet, "/api/config/history/1", "", http.StatusNotFound},
	} {
		request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		response := httptest.NewRecorder()
		s.routes().ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatalf("%s %s status=%d want %d: %s", test.method, test.path, response.Code, test.want, response.Body.String())
		}
	}
	if got, _ := os.ReadFile(configPath); !bytes.Equal(got, configBytes) {
		t.Fatal("V3 config requests modified V2 config")
	}
	if got, _ := os.ReadFile(taskPath); !bytes.Equal(got, taskBytes) {
		t.Fatal("V3 config history requests modified V2 tasks.db")
	}
}

func TestNewServerDualModeSharesGuardAtConfigRootAndIsolatesV3Store(t *testing.T) {
	fake := newLocalGeneration(t)
	exeDir := t.TempDir()
	configRoot := t.TempDir()
	t.Setenv(v3DataRootEnv, "")
	t.Setenv(v3DatabaseFileEnv, "")
	t.Setenv(generationURLEnv, fake.server.URL)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")

	s := newServer(exeDir, filepath.Join(configRoot, "config.json"))
	defer s.v3Store.Close()
	defer s.taskDB.Close()
	if s.hub.logf == nil {
		t.Fatal("shared log file was not opened")
	}
	t.Cleanup(s.hub.logf.Close)

	// 双模式默认在线:V3 子系统就绪,缺省工作模式为切片(传统)。
	if !s.productionV3() || s.v3 == nil || s.v3Store == nil {
		t.Fatalf("dual-mode constructor did not bring V3 online: %+v", s)
	}
	if s.activeMode() != modeTraditional || s.aiActive() {
		t.Fatalf("default active mode should be traditional, got %q", s.activeMode())
	}
	// 传统模式 tasks.db 在 exeDir(全新目录→建库成功,taskMode 真);
	// V3 job store 隔离在 exeDir/v3-data,两轨数据根分离(需求 1.4)。
	if !s.taskMode || s.taskDB == nil {
		t.Fatalf("traditional task subsystem must initialize at exeDir: taskMode=%v", s.taskMode)
	}
	root := filepath.Join(exeDir, "v3-data")
	if s.v3DataRoot != root || s.v3Store.Root() != root ||
		s.v3Store.DBPath() != filepath.Join(root, "v3_jobs.db") || s.v3Store.WorkRoot() != filepath.Join(root, "work") {
		t.Fatalf("V3 store not isolated at %q: root=%q store=%q db=%q work=%q",
			root, s.v3DataRoot, s.v3Store.Root(), s.v3Store.DBPath(), s.v3Store.WorkRoot())
	}
	// guard 与日志共享于配置根(cardkey 一机一密、双轨共列),不随 V3 数据根隔离,也不锚 exeDir。
	if s.guard.ExeDir != configRoot {
		t.Fatalf("shared guard must live at configRoot %q, got %q", configRoot, s.guard.ExeDir)
	}
	if _, err := os.Stat(filepath.Join(configRoot, "logs", "app.log")); err != nil {
		t.Fatalf("shared log not opened at configRoot/logs: %v", err)
	}
	// 模式切换是进程内翻转,不重建 server:切到传统后冲突路由分发到 V2,V3 子系统仍在线。
	// 预置 ffmpeg 就绪,避免 ensureModeReady 在单测里触发后台下载。
	s.ffMu.Lock()
	s.ffPhase = ffReady
	s.ffMu.Unlock()
	s.switchMode(modeTraditional)
	if s.aiActive() || s.activeMode() != modeTraditional {
		t.Fatalf("switch to traditional did not take: mode=%q", s.activeMode())
	}
	if s.v3 == nil || s.v3Store == nil {
		t.Fatal("V3 subsystem must stay online across mode switch (no engine restart)")
	}
}
