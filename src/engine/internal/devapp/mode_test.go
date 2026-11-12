package devapp

// 单程序双模式合并的核心回归:同一个 *server、同一条 httptest 监听(=同一进程,不重启)下,
// POST /api/mode 进程内翻转工作模式,冲突端点与 V2 专属端点随之改判。

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/v3"
)

func TestDualModeSwitchGatesRoutesInProcess(t *testing.T) {
	t.Setenv(generationURLEnv, "")
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	// 切进传统模式时 ensureModeReady 会推进 ffmpeg 流水线;预置 ready 避免触发真下载。
	srv.ffMu.Lock()
	srv.ffPhase = ffReady
	srv.ffMu.Unlock()

	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	client := &http.Client{Timeout: 3 * time.Second}

	get := func(path string) (int, string) {
		resp, err := client.Get(httpServer.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	setMode := func(mode string) int {
		resp, err := client.Post(httpServer.URL+"/api/mode", "application/json",
			strings.NewReader(fmt.Sprintf(`{"mode":%q}`, mode)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// 初始 = 传统模式(缺省);同一条 httptest 监听贯穿全程,即证明切换不重启进程。
	if code, body := get("/api/mode"); code != http.StatusOK || !strings.Contains(body, `"mode":"traditional"`) {
		t.Fatalf("initial mode should be traditional: %d %s", code, body)
	}
	// 传统模式:V2 配置端点放行;/api/run/state 走 V2(version_workers 字段)。
	if code, _ := get("/api/config"); code != http.StatusOK {
		t.Fatalf("traditional mode should serve /api/config, got %d", code)
	}
	if code, body := get("/api/run/state"); code != http.StatusOK || !strings.Contains(body, `version_workers`) {
		t.Fatalf("traditional /api/run/state should be V2: %d %s", code, body)
	}

	// 进程内切换到 AI 模式(同一 srv、同一监听)。
	if code := setMode(modeAI); code != http.StatusOK {
		t.Fatalf("switch to ai failed: %d", code)
	}
	if srv.activeMode() != modeAI {
		t.Fatalf("mode did not flip in-process: %s", srv.activeMode())
	}
	// AI 模式:V2 专属配置端点 404;/api/run/state 走 V3(stage=generation);V3 工具端点放行。
	if code, _ := get("/api/config"); code != http.StatusNotFound {
		t.Fatalf("AI mode should gate /api/config to 404, got %d", code)
	}
	if code, body := get("/api/run/state"); code != http.StatusOK || !strings.Contains(body, `"stage":"generation"`) {
		t.Fatalf("AI mode /api/run/state should be V3: %d %s", code, body)
	}
	if code, _ := get("/api/tools"); code != http.StatusOK {
		t.Fatalf("AI mode /api/tools should be reachable, got %d", code)
	}
	if code, body := get("/api/mode"); code != http.StatusOK || !strings.Contains(body, `"mode":"ai"`) {
		t.Fatalf("mode should report ai: %d %s", code, body)
	}

	// 切回传统:V2 端点恢复,V3 专属配置端点重新放行。
	if code := setMode(modeTraditional); code != http.StatusOK {
		t.Fatalf("switch back to traditional failed: %d", code)
	}
	if code, _ := get("/api/config"); code != http.StatusOK {
		t.Fatalf("traditional mode should re-serve /api/config, got %d", code)
	}
	if code, body := get("/api/run/state"); code != http.StatusOK || !strings.Contains(body, `version_workers`) {
		t.Fatalf("traditional /api/run/state should be V2 again: %d %s", code, body)
	}

	// 非法模式值 400。
	if code := setMode("bogus"); code != http.StatusBadRequest {
		t.Fatalf("invalid mode should 400, got %d", code)
	}
}
