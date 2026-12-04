package devapp

// Phase 3 依赖检查端点回归:POST /api/deps/check 以 SSE 单趟并发回传每项探针结果。
// 注入假探针(depsOverride 测试缝),验证:content-type、每 id 恰一条 dep-result、
// 终止 done、以及结果不等最慢探针(增量到达)。

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/deps"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/v3"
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

func fakeDepsRegistry(t *testing.T, slowID string, slowDelay time.Duration) *deps.Registry {
	t.Helper()
	reg := deps.NewRegistry()
	status := map[string]string{
		"assets": deps.StatusPass,
		"ffmpeg": deps.StatusPass, "libass": deps.StatusPass, "opencl": deps.StatusDegraded, "mask": deps.StatusPass,
		"fonts": deps.StatusPass, "subtitlefonts": deps.StatusPass,
		"localauth": deps.StatusPass, "generation": deps.StatusPass,
		"modelconfig": deps.StatusDegraded, "facedetect": deps.StatusFail,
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

func TestNewServerWithAssetsUsesFFmpegBinDir(t *testing.T) {
	t.Setenv(generationURLEnv, "")
	root := t.TempDir()
	assets := assetclient.Assets{Root: root}
	assets.RuntimeBinDir = filepath.Join(root, "runtime_bins")
	assets.FFmpegBinDir = filepath.Join(root, "runtime_bins", "ffmpeg")
	srv, err := newServerWithAssets(root, filepath.Join(root, "v3"), root, v3.Toolchain{}, assets, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	ffmpegPath, ffprobePath, _ := srv.runner.Snapshot()
	if srv.binDir != assets.FFmpegBinDir ||
		ffmpegPath != filepath.Join(assets.FFmpegBinDir, "ffmpeg.exe") ||
		ffprobePath != filepath.Join(assets.FFmpegBinDir, "ffprobe.exe") {
		t.Fatalf("FFmpeg wiring uses the wrong directory: binDir=%q ffmpeg=%q ffprobe=%q", srv.binDir, ffmpegPath, ffprobePath)
	}
}

func TestDiscoverBundledToolchainDoesNotUseRuntimeBinRoot(t *testing.T) {
	root := t.TempDir()
	assets := assetclient.Assets{
		RuntimeBinDir: filepath.Join(root, "runtime_bins"),
		FFmpegBinDir:  filepath.Join(root, "runtime_bins", "ffmpeg"),
	}
	for _, name := range []string{"ffmpeg.exe", "ffprobe.exe"} {
		if err := os.MkdirAll(assets.RuntimeBinDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(assets.RuntimeBinDir, name), []byte("legacy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := discoverBundledToolchain(assets, v3.Toolchain{})
	if got.FFmpegPath != "" || got.FFprobePath != "" {
		t.Fatalf("legacy runtime_bins root was used as a fallback: %+v", got)
	}
	for _, name := range []string{"ffmpeg.exe", "ffprobe.exe"} {
		if err := os.MkdirAll(assets.FFmpegBinDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(assets.FFmpegBinDir, name), []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got = discoverBundledToolchain(assets, v3.Toolchain{})
	if got.FFmpegPath != filepath.Join(assets.FFmpegBinDir, "ffmpeg.exe") ||
		got.FFprobePath != filepath.Join(assets.FFmpegBinDir, "ffprobe.exe") {
		t.Fatalf("new FFmpeg directory was not selected: %+v", got)
	}
	explicit := v3.Toolchain{FFmpegPath: "flag-ffmpeg", FFprobePath: "flag-ffprobe"}
	if got = discoverBundledToolchain(assets, explicit); got != explicit {
		t.Fatalf("explicit tools must remain authoritative: %+v", got)
	}
}

func TestDepsCheckSSEConcurrentIncremental(t *testing.T) {
	t.Setenv(generationURLEnv, "") // 无远端生成配置 ⇒ 开发版清单(见 depsEdition)
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.ffMu.Lock()
	srv.ffPhase = ffReady
	srv.ffMu.Unlock()
	// facedetect 为最慢探针(500ms):其余结果必须先于它增量到达。
	srv.depsOverride = fakeDepsRegistry(t, "facedetect", 500*time.Millisecond)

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

	// 开发版 AI 清单 9 项 ⇒ 9 帧 dep-result + 1 帧 done。
	frames := readSSE(t, resp.Body, start, 10)
	if len(frames) != 10 {
		t.Fatalf("应收到 10 帧,实得 %d: %+v", len(frames), frames)
	}
	seen := map[string]deps.Result{}
	for i, f := range frames[:9] {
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
	for _, want := range []string{"assets", "ffmpeg", "generation", "modelconfig", "facedetect", "localauth", "modelcenter", "modelcomponents", "modelweights"} {
		if _, ok := seen[want]; !ok {
			t.Fatalf("缺少 %s 的 dep-result(实收 %v)", want, keysOf(seen))
		}
	}
	if seen["modelconfig"].Status != deps.StatusDegraded {
		t.Fatalf("degraded 状态应透传: %+v", seen["modelconfig"])
	}
	if seen["facedetect"].Status != deps.StatusFail {
		t.Fatalf("fail 状态应透传: %+v", seen["facedetect"])
	}
	last := frames[9]
	if last.Event != "done" {
		t.Fatalf("终止帧应为 done,实为 %q", last.Event)
	}
	if last.At < 480*time.Millisecond {
		t.Fatalf("done 过早到达(%v),未等最慢探针完成", last.At)
	}
}

func TestDepsCheckReachableInBothModesAndValidatesMode(t *testing.T) {
	t.Setenv(generationURLEnv, "")
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.ffMu.Lock()
	srv.ffPhase = ffReady
	srv.ffMu.Unlock()
	srv.depsOverride = fakeDepsRegistry(t, "", 0)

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

	// 传统模式进程内可达(路由未包 traditionalOnly):dev 版传统清单 11 项、本地授权替代 cardkey。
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
	}
	for _, want := range []string{"assets", "ffmpeg", "libass", "opencl", "mask", "fonts", "subtitlefonts", "localauth", "modelcenter", "modelcomponents", "modelweights"} {
		if !ids[want] {
			t.Fatalf("传统清单缺 %s(实收 %v)", want, ids)
		}
	}
	if ids["cardkey"] {
		t.Fatal("开发版传统清单不应含 cardkey")
	}
	if ids["sidemodel"] || ids["voices"] {
		t.Fatal("音色 sidecar 与音色库检查项已随中心链路删除")
	}
	if frames[11].Event != "done" {
		t.Fatalf("终止帧应为 done,实为 %q", frames[11].Event)
	}

	// AI 模式同样可达。
	srv.setMode(modeAI)
	resp = post("ai")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("AI 模式应可达 /api/deps/check,实为 %d", resp.StatusCode)
	}
	frames = readSSE(t, resp.Body, start, 10)
	resp.Body.Close()
	if len(frames) != 10 || frames[9].Event != "done" {
		t.Fatalf("AI 清单应回 9 dep-result + done,实得 %+v", frames)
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
	t.Setenv(generationURLEnv, "")
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.depsOverride = reg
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

// depsEnv 音色配置感知透传:dev 音色开关在本地参数库(config.json 本地投影秘方域恒清零),
// 必须取合成配置。覆盖参数库全开/总开关关/仅分离/仅变声(VC 联动分离,AC4.5)四态。
func TestDepsEnvTimbreFlagsFromParamsLibrary(t *testing.T) {
	s := newParamsTestServer(t)
	s.runner = &ffmpeg.Runner{}
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}

	env := s.depsEnv(deps.EditionDev)
	if !env.TimbreSeparationRequired || !env.TimbreConvertRequired {
		t.Fatalf("参数库音色全开,两旗应 true: sep=%v convert=%v",
			env.TimbreSeparationRequired, env.TimbreConvertRequired)
	}

	save := func(mutate func(*config.Config)) {
		t.Helper()
		cfg := configfixture.FullConfig()
		mutate(cfg)
		raw, err := config.MarshalParams(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.saveParams(raw); err != nil {
			t.Fatal(err)
		}
	}

	save(func(c *config.Config) { c.Dedup.AudioTimbre.Enabled = false })
	env = s.depsEnv(deps.EditionDev)
	if env.TimbreSeparationRequired || env.TimbreConvertRequired {
		t.Fatalf("音色总开关关闭,两旗应 false: sep=%v convert=%v",
			env.TimbreSeparationRequired, env.TimbreConvertRequired)
	}

	save(func(c *config.Config) { c.Dedup.VoiceConversion.Enabled = false })
	env = s.depsEnv(deps.EditionDev)
	if !env.TimbreSeparationRequired || env.TimbreConvertRequired {
		t.Fatalf("仅分离开启应 sep=true convert=false: sep=%v convert=%v",
			env.TimbreSeparationRequired, env.TimbreConvertRequired)
	}

	save(func(c *config.Config) { c.Dedup.StemSeparation.Enabled = false })
	env = s.depsEnv(deps.EditionDev)
	if !env.TimbreSeparationRequired || !env.TimbreConvertRequired {
		t.Fatalf("仅变声开启应联动分离(AC4.5),两旗 true: sep=%v convert=%v",
			env.TimbreSeparationRequired, env.TimbreConvertRequired)
	}
}
