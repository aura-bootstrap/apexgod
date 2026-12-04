package userapp

// Phase 3 依赖检查端点回归(用户版):POST /api/deps/check 以 SSE 单趟并发回传每项探针结果。
// 注入假探针(depsOverride 测试缝),验证:content-type、每 id 恰一条 dep-result、
// 终止 done、结果不等最慢探针(增量到达)、以及用户版清单含 cardkey(两模式共享探针)。
//
// 用户版清单(见 internal/deps.ChecksFor,edition 恒为 user):
//
//	traditional(user) = [assets ffmpeg libass opencl mask fonts subtitlefonts modelcenter modelcomponents modelweights cardkey]  (11 项)
//	ai(user)          = [assets ffmpeg modelcenter modelcomponents modelweights generation facedetect cardkey]               (8 项)

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/user/deps"
)

type sseFrame struct {
	Event string
	Data  string
	At    time.Duration // 相对请求发出的到达时刻
}

// readSSE 逐帧解析 text/event-stream,直到收到 limit 帧或流结束;每帧记到达时刻。
func readSSE(t *testing.T, body io.Reader, start time.Time, limit int) []sseFrame {
	t.Helper()
	var frames []sseFrame
	scanner := bufio.NewScanner(body)
	event, data := "", ""
	for len(frames) < limit && scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "":
			if event != "" {
				frames = append(frames, sseFrame{Event: event, Data: data, At: time.Since(start)})
				event, data = "", ""
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("SSE 流读取失败: %v", err)
	}
	return frames
}

// fakeDepsRegistry 注入全部 id 的假探针(用户版两清单的并集 + modelconfig)。
// cardkey 必须注册:用户版 traditional/ai 清单都含它,未注册会被 Registry.Run 归为 fail。
func fakeDepsRegistry(t *testing.T, slowID string, slowDelay time.Duration) *deps.Registry {
	t.Helper()
	reg := deps.NewRegistry()
	status := map[string]string{
		"assets": deps.StatusPass,
		"ffmpeg": deps.StatusPass, "libass": deps.StatusPass, "opencl": deps.StatusDegraded, "mask": deps.StatusPass,
		"fonts": deps.StatusPass, "subtitlefonts": deps.StatusPass,
		"cardkey": deps.StatusPass, "generation": deps.StatusDegraded, "facedetect": deps.StatusFail,
		"modelconfig": deps.StatusDegraded,
		"modelcenter": deps.StatusDegraded, "modelcomponents": deps.StatusDegraded, "modelweights": deps.StatusDegraded,
	}
	for id, st := range status {
		id, st := id, st
		reg.Register(id, func(ctx context.Context) deps.Result {
			if id == slowID {
				select {
				case <-time.After(slowDelay):
				case <-ctx.Done():
				}
			}
			return deps.Result{Status: st, Detail: "fake " + id}
		})
	}
	return reg
}

// newDepsTestServer 构造一个仅用于依赖检查回归的引擎实例:注入假探针,ffmpeg 置就绪,
// 返回 server 与清理函数(关 V3 存储与日志文件,避免句柄泄漏)。
func newDepsTestServer(t *testing.T, reg *deps.Registry) *server {
	t.Helper()
	t.Setenv(generationURLEnv, "")
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	root := t.TempDir()
	t.Setenv(v3DataRootEnv, root)
	srv := newServer(root, filepath.Join(root, "config.json"))
	t.Cleanup(func() {
		if srv.taskDB != nil {
			srv.taskDB.Close()
		}
		if srv.v3Store != nil {
			srv.v3Store.Close()
		}
		if srv.hub.logf != nil {
			srv.hub.logf.Close()
		}
	})
	srv.ffMu.Lock()
	srv.ffPhase = ffReady
	srv.ffMu.Unlock()
	srv.depsOverride = reg
	return srv
}

func TestNewServerWithAssetsUsesFFmpegBinDir(t *testing.T) {
	t.Setenv(generationURLEnv, "")
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	root := t.TempDir()
	t.Setenv(v3DataRootEnv, root)
	assets := assetclient.Assets{Root: root}
	assets.RuntimeBinDir = filepath.Join(root, "runtime_bins")
	assets.FFmpegBinDir = filepath.Join(root, "runtime_bins", "ffmpeg")
	srv := newServerWithAssets(root, filepath.Join(root, "config.json"), assets, nil)
	t.Cleanup(func() {
		if srv.taskDB != nil {
			srv.taskDB.Close()
		}
		if srv.v3Store != nil {
			srv.v3Store.Close()
		}
		if srv.hub.logf != nil {
			srv.hub.logf.Close()
		}
	})
	ffmpegPath, ffprobePath, _ := srv.runner.Snapshot()
	if srv.binDir != assets.FFmpegBinDir ||
		ffmpegPath != filepath.Join(assets.FFmpegBinDir, "ffmpeg.exe") ||
		ffprobePath != filepath.Join(assets.FFmpegBinDir, "ffprobe.exe") {
		t.Fatalf("FFmpeg wiring uses the wrong directory: binDir=%q ffmpeg=%q ffprobe=%q", srv.binDir, ffmpegPath, ffprobePath)
	}
}

func TestDepsCheckSSEConcurrentIncremental(t *testing.T) {
	// facedetect 为最慢探针(500ms):其余结果必须先于它增量到达。
	srv := newDepsTestServer(t, fakeDepsRegistry(t, "facedetect", 500*time.Millisecond))

	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	client := &http.Client{Timeout: 15 * time.Second}

	start := time.Now()
	resp, err := client.Post(httpServer.URL+"/api/deps/check", "application/json",
		strings.NewReader(`{"mode":"ai"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200,实为 %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type 应为 text/event-stream,实为 %q", ct)
	}

	// 用户版 AI 清单 8 项 ⇒ 8 帧 dep-result + 1 帧 done。
	frames := readSSE(t, resp.Body, start, 9)
	if len(frames) != 9 {
		t.Fatalf("应收到 9 帧,实得 %d: %+v", len(frames), frames)
	}
	seen := map[string]deps.Result{}
	for i, f := range frames[:8] {
		if f.Event != "dep-result" {
			t.Fatalf("第 %d 帧应为 dep-result,实为 %q", i, f.Event)
		}
		var res deps.Result
		if err := json.Unmarshal([]byte(f.Data), &res); err != nil {
			t.Fatalf("dep-result 载荷应为 {id,status,detail} JSON: %v (%s)", err, f.Data)
		}
		if res.ID == "" || res.Status == "" {
			t.Fatalf("dep-result 缺 id/status: %+v", res)
		}
		if _, dup := seen[res.ID]; dup {
			t.Fatalf("id %s 回传了不止一条 dep-result", res.ID)
		}
		seen[res.ID] = res
		// 增量证明:三个快探针的结果都必须显著早于最慢探针(500ms)完成前到达。
		if res.ID != "facedetect" && f.At > 300*time.Millisecond {
			t.Fatalf("快探针 %s 到达过晚(%v),结果未增量回传", res.ID, f.At)
		}
	}
	for _, want := range []string{"assets", "cardkey", "generation", "facedetect", "ffmpeg", "modelcenter", "modelcomponents", "modelweights"} {
		if _, ok := seen[want]; !ok {
			t.Fatalf("缺少 %s 的 dep-result(实收 %v)", want, keysOf(seen))
		}
	}
	if seen["generation"].Status != deps.StatusDegraded {
		t.Fatalf("degraded 状态应透传: %+v", seen["generation"])
	}
	if seen["facedetect"].Status != deps.StatusFail {
		t.Fatalf("fail 状态应透传: %+v", seen["facedetect"])
	}
	last := frames[8]
	if last.Event != "done" {
		t.Fatalf("终止帧应为 done,实为 %q", last.Event)
	}
	if last.At < 480*time.Millisecond {
		t.Fatalf("done 过早到达(%v),未等最慢探针完成", last.At)
	}
}

func TestDepsCheckReachableInBothModesAndValidatesMode(t *testing.T) {
	srv := newDepsTestServer(t, fakeDepsRegistry(t, "", 0))

	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	client := &http.Client{Timeout: 10 * time.Second}

	post := func(mode string) *http.Response {
		resp, err := client.Post(httpServer.URL+"/api/deps/check", "application/json",
			strings.NewReader(`{"mode":`+jsonQuote(mode)+`}`))
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 传统模式进程内可达(路由未包 traditionalOnly):user 版传统清单 11 项、含 cardkey。
	srv.setMode(modeTraditional)
	resp := post("traditional")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("传统模式应可达 /api/deps/check,实为 %d", resp.StatusCode)
	}
	start := time.Now()
	frames := readSSE(t, resp.Body, start, 12)
	resp.Body.Close()
	if len(frames) != 12 {
		t.Fatalf("传统清单应回 11 dep-result + done,实得 %d", len(frames))
	}
	ids := map[string]bool{}
	for _, f := range frames[:11] {
		var res deps.Result
		if err := json.Unmarshal([]byte(f.Data), &res); err != nil {
			t.Fatal(err)
		}
		ids[res.ID] = true
		if res.ID == "opencl" && res.Status != deps.StatusDegraded {
			t.Fatalf("opencl degraded 应透传: %+v", res)
		}
	}
	for _, want := range []string{"assets", "ffmpeg", "libass", "opencl", "mask", "fonts", "subtitlefonts", "cardkey", "modelcenter", "modelcomponents", "modelweights"} {
		if !ids[want] {
			t.Fatalf("传统清单缺 %s(实收 %v)", want, ids)
		}
	}
	if ids["sidemodel"] || ids["voices"] {
		t.Fatal("音色 sidecar 与音色库检查项已随中心链路删除")
	}
	if frames[11].Event != "done" {
		t.Fatalf("终止帧应为 done,实为 %q", frames[11].Event)
	}

	// AI 模式同样可达(user 版 8 项)。
	srv.setMode(modeAI)
	resp = post("ai")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("AI 模式应可达 /api/deps/check,实为 %d", resp.StatusCode)
	}
	frames = readSSE(t, resp.Body, start, 9)
	resp.Body.Close()
	if len(frames) != 9 || frames[8].Event != "done" {
		t.Fatalf("AI 清单应回 8 dep-result + done,实得 %+v", frames)
	}

	// 未知模式 400(JSON 错误,不是 SSE)。
	resp = post("bogus")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未知模式应 400,实为 %d (%s)", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("400 应为 JSON 错误,Content-Type=%q", ct)
	}
}

func TestDepsCheckCancelStopsWaiting(t *testing.T) {
	reg := fakeDepsRegistry(t, "", 0)
	entered := make(chan struct{})
	release := make(chan struct{})
	reg.Register("modelcenter", func(context.Context) deps.Result {
		close(entered)
		<-release
		return deps.Result{Status: deps.StatusPass}
	})
	srv := newDepsTestServer(t, reg)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/api/deps/check", strings.NewReader(`{"mode":"ai"}`)).WithContext(ctx)
	w := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() { srv.handleDepsCheck(w, req); close(finished) }()
	<-entered
	cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("cancellation still waits for probe")
	}
	close(release)
	if strings.Contains(w.Body.String(), "event: done") || strings.Contains(w.Body.String(), `"id":"modelcenter"`) {
		t.Fatal(w.Body.String())
	}
}

func keysOf(m map[string]deps.Result) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func jsonQuote(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}
