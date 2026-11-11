package devapp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/generationapi"
	"fengshen-slicer/engine/internal/dev/v3"
	"fengshen-slicer/engine/internal/dev/v3engine"
	"fengshen-slicer/engine/internal/dev/v3store"
)

type guardedTransport struct {
	base      http.RoundTripper
	mu        sync.Mutex
	loopback  int
	forbidden []string
}

func (t *guardedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	host := request.URL.Hostname()
	ip := net.ParseIP(host)
	loopback := strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
	t.mu.Lock()
	if loopback {
		t.loopback++
	} else {
		t.forbidden = append(t.forbidden, request.URL.String())
	}
	t.mu.Unlock()
	if !loopback {
		return nil, fmt.Errorf("non-loopback request blocked by test: %s", request.URL)
	}
	return t.base.RoundTrip(request)
}

func (t *guardedTransport) counts() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.loopback, len(t.forbidden)
}

func localRequest(t *testing.T, client *http.Client, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Fengshen-Token", token)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, data
}

func writeAPIImage(t *testing.T, root string) (string, string) {
	t.Helper()
	path := filepath.Join(root, "portrait.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return path, hex.EncodeToString(digest[:])
}

func templateInput(id string) v3.TemplateInput {
	return v3.TemplateInput{
		ID: id, Name: "本地人物模板", VisualRequirement: "人物处于明亮室内",
		CameraRequirement: "固定镜头", DialogueText: "开发版离线模板",
		Generation: v3.DefaultDevelopmentGenerationConfig(),
	}
}

func decodeDetail(t *testing.T, data []byte) v3.TemplateDetail {
	t.Helper()
	var detail v3.TemplateDetail
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	return detail
}

func TestToolsStatusIncludesResourceUsage(t *testing.T) {
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	response := httptest.NewRecorder()
	srv.handleTools(response, httptest.NewRequest(http.MethodGet, "/api/tools", nil))
	var status map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || status["checking"] != true {
		t.Fatalf("unexpected tools status: %d %s", response.Code, response.Body.String())
	}
	for _, key := range []string{"cpu_usage", "gpu_usage", "mem_usage", "process_count"} {
		if _, ok := status[key].(float64); !ok {
			t.Fatalf("tools status missing numeric %s: %s", key, response.Body.String())
		}
	}
}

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

func TestNewGenerationClientRequiresLoopbackEndpoint(t *testing.T) {
	for _, runtime := range []string{"", "prod", "PROD", "test"} {
		t.Run("loopback_"+runtime, func(t *testing.T) {
			t.Setenv("FENGSHEN_SLICER_RUNTIME", runtime)
			for _, endpoint := range []string{
				"http://127.0.0.1:18091", "http://localhost:18091", "http://[::1]:18091", "https://127.0.0.1:18091",
			} {
				client, err := newGenerationClient(endpoint)
				if err != nil {
					t.Fatalf("runtime %q rejected local endpoint %q: %v", runtime, endpoint, err)
				}
				if !client.AllowInsecure {
					t.Fatalf("runtime %q disabled local HTTP for %q", runtime, endpoint)
				}
			}
		})
	}
	for _, endpoint := range []string{
		"http://example.com", "https://example.com", "http://192.168.1.20:18093", "https://10.0.0.8:18093", "",
	} {
		t.Run("reject_"+endpoint, func(t *testing.T) {
			if _, err := newGenerationClient(endpoint); err == nil || !strings.Contains(err.Error(), "本地生成端点") {
				t.Fatalf("remote or empty endpoint must fail locally: endpoint=%q err=%v", endpoint, err)
			}
		})
	}
}

func TestNewGenerationClientBlocksNonLoopbackSecondaryURLs(t *testing.T) {
	client, err := newGenerationClient("http://127.0.0.1:18091")
	if err != nil {
		t.Fatal(err)
	}
	guard := &guardedTransport{base: http.DefaultTransport}
	client.HTTP = &http.Client{Transport: guard}
	if err := client.Download(context.Background(), "https://192.0.2.10/signed-download", 1, io.Discard); err == nil {
		t.Fatal("development client must reject a non-loopback signed download")
	}
	if loopback, forbidden := guard.counts(); loopback != 0 || forbidden != 0 {
		t.Fatalf("secondary URL escaped the loopback transport: loopback=%d forbidden=%d", loopback, forbidden)
	}
}

func TestResolveGenerationEndpointPriority(t *testing.T) {
	// 本地 generation-config.json 的 provider.endpoint 优先于 FENGSHEN_GENERATION_URL 注入。
	root := t.TempDir()
	srv := &server{dataRoot: root}

	t.Setenv(generationURLEnv, "http://127.0.0.1:19000")
	if got := srv.resolveGenerationEndpoint(); got != "http://127.0.0.1:19000" {
		t.Fatalf("no local config should fall back to env, got %q", got)
	}

	config := cardkey.DefaultLocalGenerationConfig()
	config.Provider.Endpoint = "http://127.0.0.1:18093"
	if err := cardkey.SaveLocalGenerationConfig(root, config); err != nil {
		t.Fatal(err)
	}
	if got := srv.resolveGenerationEndpoint(); got != "http://127.0.0.1:18093" {
		t.Fatalf("local provider.endpoint should win over env, got %q", got)
	}

	t.Setenv(generationURLEnv, "")
	if got := srv.resolveGenerationEndpoint(); got != "http://127.0.0.1:18093" {
		t.Fatalf("local provider.endpoint should resolve without env, got %q", got)
	}
}

func TestLocalModelConfigReadyRejectsRemoteEndpointsWithoutFallback(t *testing.T) {
	srv := &server{dataRoot: t.TempDir()}
	t.Setenv(generationURLEnv, "http://127.0.0.1:18093")
	for _, endpoint := range []string{"http://example.com", "https://example.com"} {
		config := cardkey.DefaultLocalGenerationConfig()
		config.Provider.Endpoint = endpoint
		if err := cardkey.SaveLocalGenerationConfig(srv.dataRoot, config); err != nil {
			t.Fatal(err)
		}
		if err := srv.localModelConfigReady(context.Background()); err == nil || !strings.Contains(err.Error(), "回环地址") {
			t.Fatalf("remote endpoint must fail locally without env fallback: endpoint=%q err=%v", endpoint, err)
		}
	}
}

// TestLocalFaceDetectReadyRequiresHealthSignal 验证本地生成栈就绪不能替代真实 Health 信号。
func TestLocalFaceDetectReadyRequiresHealthSignal(t *testing.T) {
	t.Setenv(generationURLEnv, "")
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	if err := srv.localGenerationReady(context.Background()); err != nil {
		t.Fatalf("precondition: local generation stack should be ready: %v", err)
	}
	if srv.v3 == nil || srv.v3.API != nil {
		t.Fatal("precondition: generation stack without an endpoint must have no API")
	}
	if err := srv.localFaceDetectReady(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "opencv_haar") || !strings.Contains(err.Error(), "本地生成服务") {
		t.Fatalf("missing local health signal must fail face detection independently: %v", err)
	}
}

// TestLocalEndpointDrivesConnectedEngineAndFaceDetect 覆盖 T4.10/T4.11 接线:本地
// generation-config.json 的 provider.endpoint(回环 http)驱动引擎连本地生成服务,
// 端点来自本地配置而非环境注入;Health 往返取 opencv_haar 就绪信号,状态代理与
// localFaceDetectReady 探针均经本地端点通过。
func TestLocalEndpointDrivesConnectedEngineAndFaceDetect(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"face_detection": map[string]any{"ready": true, "engine": "opencv_haar"},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer fake.Close()

	root := t.TempDir()
	dataRoot := filepath.Join(root, "v3")
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	config := cardkey.DefaultLocalGenerationConfig()
	config.Provider.Endpoint = fake.URL
	if err := cardkey.SaveLocalGenerationConfig(dataRoot, config); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FENGSHEN_DEVELOPMENT_KEY", localAuthTestKey)
	t.Setenv(generationURLEnv, "") // 端点须来自本地配置,非环境注入
	srv, err := newServer(root, dataRoot, v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)

	if srv.v3Err != nil {
		t.Fatalf("local endpoint should construct a generation client: %v", srv.v3Err)
	}
	if srv.v3 == nil || srv.v3.API == nil {
		t.Fatal("engine API not wired to local endpoint")
	}
	if got := srv.v3.API.BaseURL; got != fake.URL {
		t.Fatalf("engine API base = %q, want local endpoint %q", got, fake.URL)
	}
	if !srv.v3.API.AllowInsecure {
		t.Fatal("loopback http endpoint should set AllowInsecure regardless of runtime")
	}

	response := httptest.NewRecorder()
	srv.handleGenerationStatus(response, httptest.NewRequest(http.MethodGet, "/api/generation/status", nil))
	var status map[string]bool
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status["connected"] || !status["face_detection_available"] {
		t.Fatalf("local health round-trip failed: %s", response.Body.String())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.localFaceDetectReady(ctx); err != nil {
		t.Fatalf("localFaceDetectReady via local endpoint: %v", err)
	}
	if err := srv.localModelConfigReady(ctx); err != nil {
		t.Fatalf("localModelConfigReady via local endpoint: %v", err)
	}
}

func TestOfflineTemplateAndDraftAPIWithoutGenerationEndpoint(t *testing.T) {
	t.Setenv(generationURLEnv, "")
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.token = "local-test-token"
	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	guard := &guardedTransport{base: http.DefaultTransport}
	oldDefault := http.DefaultTransport
	http.DefaultTransport = guard
	defer func() { http.DefaultTransport = oldDefault }()
	client := &http.Client{Transport: guard, Timeout: 3 * time.Second}

	request, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/api/templates", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("local API accepted a request without TOKEN: %d", response.StatusCode)
	}
	status, data := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/cardkey/status", srv.token, nil)
	if status != http.StatusNotFound {
		t.Fatalf("development activation route must not exist: %d %s", status, data)
	}

	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates", srv.token, templateInput("portrait-template"))
	if status != http.StatusCreated {
		t.Fatalf("create template failed: %d %s", status, data)
	}
	created := decodeDetail(t, data)
	edited := templateInput("portrait-template")
	edited.Name = "第二版模板"
	edited.DialogueText = "第二版台词"
	status, data = localRequest(t, client, http.MethodPut, httpServer.URL+"/api/templates/portrait-template", srv.token, edited)
	if status != http.StatusOK || decodeDetail(t, data).Template.Version != 2 {
		t.Fatalf("update template failed: %d %s", status, data)
	}
	generation := edited.Generation
	generation.Resolution = "2K"
	generation.Credits = 2
	generation.OutputResolution = "1080P"
	status, data = localRequest(t, client, http.MethodPut, httpServer.URL+"/api/templates/portrait-template/generation", srv.token, generation)
	if status != http.StatusOK || decodeDetail(t, data).Template.Version != 3 {
		t.Fatalf("save generation failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/templates/portrait-template/history", srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), `"version":3`) {
		t.Fatalf("history failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/templates/portrait-template/diff?from=1&to=3", srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), `"from"`) || !strings.Contains(string(data), `"to"`) {
		t.Fatalf("diff failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates/portrait-template/versions/1/rollback", srv.token, map[string]any{})
	if status != http.StatusOK || decodeDetail(t, data).Template.Version != 4 {
		t.Fatalf("rollback failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates/portrait-template/duplicate", srv.token, map[string]any{"new_id": "copied-template"})
	if status != http.StatusCreated || decodeDetail(t, data).Template.ID != "copied-template" {
		t.Fatalf("duplicate failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates/portrait-template/versions/2/duplicate", srv.token, map[string]any{"new_id": "copied-version"})
	if status != http.StatusCreated || decodeDetail(t, data).Template.Name != "第二版模板" {
		t.Fatalf("duplicate version failed: %d %s", status, data)
	}
	status, exported := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/templates/portrait-template/versions/2/export", srv.token, nil)
	if status != http.StatusOK {
		t.Fatalf("export failed: %d %s", status, exported)
	}
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates/paste", srv.token, map[string]any{
		"data": json.RawMessage(exported), "new_id": "pasted-template",
	})
	if status != http.StatusCreated || decodeDetail(t, data).Template.ID != "pasted-template" {
		t.Fatalf("paste failed: %d %s", status, data)
	}
	var imported map[string]any
	if err := json.Unmarshal(exported, &imported); err != nil {
		t.Fatal(err)
	}
	imported["template"].(map[string]any)["id"] = "imported-template"
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates/import", srv.token, map[string]any{"data": imported})
	if status != http.StatusCreated || decodeDetail(t, data).Template.ID != "imported-template" {
		t.Fatalf("import failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/templates?page=1&page_size=2&query=template", srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), `"page_size":2`) {
		t.Fatalf("template page failed: %d %s", status, data)
	}
	status, _ = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/templates", srv.token, map[string]any{
		"id": "provider-secret", "name": "非法", "visual_requirement": "x", "camera_requirement": "x", "dialogue_text": "x",
		"generation": map[string]any{"resolution": "768P", "credits": 1, "duration_seconds": 4, "ratio": "9:16", "output_resolution": "original", "auto_download": true, "provider_key": "must-not-persist"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("provider configuration was accepted: %d", status)
	}

	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/next-name", srv.token, nil)
	if status != http.StatusOK || string(data) != "{\"name\":\"任务1\"}\n" {
		t.Fatalf("next default task name failed: %d %s", status, data)
	}
	imagePath, imageSHA := writeAPIImage(t, root)
	runNow := false
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", srv.token, map[string]any{
		"name": "离线草稿", "local_image_path": imagePath, "image_sha256": imageSHA,
		"template_id": created.Template.ID, "template_version": 2,
		"resolution": "2K", "duration_seconds": 15, "ratio": "16:9", "output_resolution": "4K",
		"output_dir": filepath.Join(root, "output"), "run_now": runNow,
	})
	if status != http.StatusCreated {
		t.Fatalf("offline draft failed without generation endpoint: %d %s", status, data)
	}
	var createdTask struct {
		Task *v3store.Job `json:"task"`
	}
	if err := json.Unmarshal(data, &createdTask); err != nil {
		t.Fatal(err)
	}
	job := createdTask.Task
	if job.RunRequested || job.DevelopmentTemplate == nil || job.DevelopmentTemplate.Name != "第二版模板" ||
		job.Input.Resolution != "768P" || job.Input.DurationSeconds != 8 || job.Input.Ratio != "9:16" || job.OutputResolution != "original" {
		t.Fatalf("draft did not freeze the selected revision: %+v", job)
	}
	if job.ConfigRef != (contracts.ConfigRef{}) {
		t.Fatalf("offline draft fetched a server config: %+v", job.ConfigRef)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/"+job.ID, srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), job.ID) {
		t.Fatalf("task detail failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/"+job.ID+"/artifacts", srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), `"artifacts":[]`) {
		t.Fatalf("empty artifacts failed: %d %s", status, data)
	}
	status, _ = localRequest(t, client, http.MethodDelete, httpServer.URL+"/api/tasks/"+job.ID, srv.token, nil)
	if status != http.StatusOK {
		t.Fatalf("draft delete failed: %d", status)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/next-name", srv.token, nil)
	if status != http.StatusOK || string(data) != "{\"name\":\"任务2\"}\n" {
		t.Fatalf("next default task name reused a deleted sequence: %d %s", status, data)
	}
	status, _ = localRequest(t, client, http.MethodDelete, httpServer.URL+"/api/templates/portrait-template", srv.token, nil)
	if status != http.StatusOK {
		t.Fatalf("template delete failed: %d", status)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/templates/portrait-template/2", srv.token, nil)
	if status != http.StatusOK || decodeDetail(t, data).Template.Name != "第二版模板" {
		t.Fatalf("delete erased immutable history: %d %s", status, data)
	}
	// AI模式(默认)下 V2 专属端点须不可达:用各自注册方法请求,traditionalOnly 返回 404
	// (若用错方法会得 405 而非 404,故按注册方法逐一探测)。
	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/api/config"},
		{http.MethodPost, "/api/scan"},
		{http.MethodPost, "/api/run"},
		{http.MethodPost, "/api/stop"},
		{http.MethodPost, "/api/ffmpeg/download"},
		{http.MethodGet, "/api/config/history"},
	} {
		status, _ = localRequest(t, client, probe.method, httpServer.URL+probe.path, srv.token, map[string]any{})
		if status != http.StatusNotFound {
			t.Fatalf("legacy route %s %s still reachable in AI mode: %d", probe.method, probe.path, status)
		}
	}
	loopback, forbidden := guard.counts()
	if loopback == 0 || forbidden != 0 {
		t.Fatalf("unexpected network requests: loopback=%d forbidden=%d (%v)", loopback, forbidden, guard.forbidden)
	}
	repositoryData, err := os.ReadFile(v3.RepositoryDataPath(filepath.Join(root, "v3")))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(repositoryData), "must-not-persist") {
		t.Fatal("provider secret entered the local repository")
	}
}

func TestV3SSEUsesLocalTokenAndPublishesJobEvents(t *testing.T) {
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.token = "sse-token"
	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	request, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/events", nil)
	request.Header.Set("Authorization", "Bearer "+srv.token)
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d", response.StatusCode)
	}
	deadline := time.Now().Add(time.Second)
	for {
		srv.hub.mu.Lock()
		count := len(srv.hub.clients)
		srv.hub.mu.Unlock()
		if count == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	srv.hub.publishV3(v3engine.Event{Type: "job", JobID: "dev_test"})
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, `"job_id":"dev_test"`) {
				t.Fatalf("unexpected SSE frame: %s", line)
			}
			break
		}
	}
}

// TestEngineExcludesServerSideInternals 单程序双模式合并后,引擎合法吸收 V2 切片链
// (internal/engine、master、dedup、compose、timbre、fingerprint 现为正当依赖,见 design §3.2),
// 但开发版引擎仍须保持全本地:不得内嵌任何服务端内部包(billing/生成 worker/云 SDK)。
// 该边界在 Phase 4「开发版全本地化」进一步强化,故保留为回归护栏。
func TestEngineExcludesServerSideInternals(t *testing.T) {
	command := exec.Command("go", "list", "-deps", ".")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go list failed: %v\n%s", err, output)
	}
	allowedGeneration := map[string]bool{
		"fengshen-slicer/generation_server/contracts": true,
	}
	for _, dependency := range strings.Fields(string(output)) {
		sharedHighlight := strings.HasPrefix(dependency, "fengshen-slicer/generation_server/highlight/") &&
			!strings.Contains(dependency, "scoringtest")
		if strings.HasPrefix(dependency, "fengshen-slicer/generation_server/") && !allowedGeneration[dependency] && !sharedHighlight {
			t.Fatalf("engine imports an unapproved generation_server package: %s", dependency)
		}
		for _, forbidden := range []string{
			"generation_server/internal/worker", "minimax", "billing_server", "aws-sdk",
		} {
			if strings.Contains(strings.ToLower(dependency), forbidden) {
				t.Fatalf("dev engine must stay local; forbidden server-side dependency %s contains %s", dependency, forbidden)
			}
		}
	}
}
