package devapp

// 开发版本地授权接线回归(T4.02/T4.04):启动自绑后就绪、非 internal 构建报无密钥、
// 清除后报未激活。全程本地、零远端(开发版无 cardkey 云往返)。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/v3"
)

const localAuthTestKey = "3FvuHMfyKWwFeoukeOK3ra2EeRVeQoIXn2jEC9ZLvgk="

// grantLocalAuthForTest 给裸构造的 server 补一张本地许可证。执行链与用户版同构:
// startTaskRun 取参数前必过本地授权闸,缺许可证会在忙闸之前就拒绝启动。
func grantLocalAuthForTest(t *testing.T, s *server, dataRoot string) {
	t.Helper()
	t.Setenv("FENGSHEN_DEVELOPMENT_KEY", localAuthTestKey)
	s.developmentKey = localAuthTestKey
	s.dataRoot = dataRoot
	// 许可证/身份属配置根(cfgRoot),与 ValidateLocalLicense 读取落点一致;任务库仍锚 exeDir。
	configRoot := s.cfgRoot()
	if err := os.MkdirAll(configRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := cardkey.ActivateLocalLicense(configRoot, localAuthTestKey); err != nil {
		t.Fatal(err)
	}
}

func newLocalAuthTestServer(t *testing.T, key string) *server {
	t.Helper()
	t.Setenv("FENGSHEN_DEVELOPMENT_KEY", key)
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	return srv
}

func TestLocalAuthReadyAfterStartupBind(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	if err := srv.localAuthReady(context.Background()); err != nil {
		t.Fatalf("internal 构建启动后本地授权应就绪: %v", err)
	}
	if _, err := os.Stat(cardkey.LocalLicensePath(srv.cfgRoot())); err != nil {
		t.Fatalf("启动自绑应落 license.json: %v", err)
	}
	if _, err := os.Stat(cardkey.IdentityPath(srv.cfgRoot())); err != nil {
		t.Fatalf("启动自绑应落 device_identity.json: %v", err)
	}
}

func TestLocalAuthReadyWithoutKeyIsNoKey(t *testing.T) {
	srv := newLocalAuthTestServer(t, "")
	if err := srv.localAuthReady(context.Background()); !errors.Is(err, cardkey.ErrLocalAuthNoKey) {
		t.Fatalf("非 internal 构建应报 ErrLocalAuthNoKey got %v", err)
	}
	if _, err := os.Stat(cardkey.LocalLicensePath(srv.cfgRoot())); !os.IsNotExist(err) {
		t.Fatalf("无密钥不应写 license.json: %v", err)
	}
}

func TestLocalAuthReadyAfterClearIsNotActivated(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	if err := srv.localAuthReady(context.Background()); err != nil {
		t.Fatalf("precondition ready: %v", err)
	}
	if err := cardkey.ClearLocalLicense(srv.cfgRoot()); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := srv.localAuthReady(context.Background()); !errors.Is(err, cardkey.ErrLocalAuthNotActivated) {
		t.Fatalf("清除后应报 ErrLocalAuthNotActivated got %v", err)
	}
}

func TestOfflineTraditionalModeUsesOnlyLocalState(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	srv.setMode(modeTraditional)
	srv.token = "offline-traditional-token"
	if err := srv.localAuthReady(context.Background()); err != nil {
		t.Fatalf("local authorization: %v", err)
	}

	guard := &guardedTransport{base: http.DefaultTransport}
	oldDefault := http.DefaultTransport
	http.DefaultTransport = guard
	defer func() { http.DefaultTransport = oldDefault }()
	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	client := &http.Client{Transport: guard, Timeout: 3 * time.Second}

	status, data := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/config", srv.token, nil)
	if status != http.StatusOK {
		t.Fatalf("offline config read failed: %d %s", status, data)
	}
	src := filepath.Join(srv.exeDir, "素材")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	episode := filepath.Join(src, "第1集.mp4")
	if err := os.WriteFile(episode, []byte("offline-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, data = localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", srv.token, map[string]any{
		"name": "离线传统", "src_dir": src, "episode_files": []string{episode}, "run_now": false,
	})
	if status != http.StatusCreated {
		t.Fatalf("offline traditional task creation failed: %d %s", status, data)
	}
	var created struct {
		Task struct {
			ID      int64  `json:"id"`
			WorkDir string `json:"workdir"`
		} `json:"task"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	status, data = localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks", srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), "离线传统") {
		t.Fatalf("offline traditional task list failed: %d %s", status, data)
	}
	status, data = localRequest(t, client, http.MethodGet,
		httpServer.URL+fmt.Sprintf("/api/tasks/%d", created.Task.ID), srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(data), "离线传统") {
		t.Fatalf("offline traditional task detail failed: %d %s", status, data)
	}
	if _, err := os.Stat(filepath.Join(srv.exeDir, "tasks.db")); err != nil {
		t.Fatalf("traditional task database escaped or missing: %v", err)
	}
	loopback, forbidden := guard.counts()
	if loopback == 0 || forbidden != 0 {
		t.Fatalf("traditional offline regression made remote requests: loopback=%d forbidden=%d (%v)",
			loopback, forbidden, guard.forbidden)
	}
}

func TestDevelopmentPersistentStateStaysUnderLocalDataRoots(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	if _, err := srv.repository.Create(templateInput("offline-data-root")); err != nil {
		t.Fatal(err)
	}
	if got, want := srv.repository.Path(), v3.RepositoryDataPath(srv.cfgRoot()); got != want {
		t.Fatalf("repository path = %q, want %q", got, want)
	}
	if got, want := srv.v3Store.DBPath(), filepath.Join(srv.dataRoot, "v3_jobs.db"); got != want {
		t.Fatalf("V3 database path = %q, want %q", got, want)
	}
	for _, path := range []string{
		cardkey.LocalLicensePath(srv.cfgRoot()), cardkey.IdentityPath(srv.cfgRoot()),
		cardkey.LocalGenerationConfigPath(srv.cfgRoot()), srv.repository.Path(), srv.v3Store.DBPath(),
		filepath.Join(srv.exeDir, "tasks.db"),
	} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("local persistent state missing: path=%q info=%v err=%v", path, info, err)
		}
	}
	for _, root := range []string{srv.exeDir, srv.dataRoot} {
		for _, name := range []string{"cardkey.json", "server-config.json", "param-pack.json", "v3-config-cache.json"} {
			if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
				t.Fatalf("legacy remote state exists under %q: %s (err=%v)", root, name, err)
			}
		}
	}
}
