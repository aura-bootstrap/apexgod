package devapp

// ffmpeg 就绪状态机测试:状态迁移/快照/kv 记忆/启动互斥/任务闸门/本地缺失失败。
// Windows 主机上无法伪造可执行假 exe(ffmpeg 包同款限制,见 TestExistGarbageExitCode)。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/store"
)

func newFFTestServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	cfgPath := filepath.Join(root, "config.json")
	// 显式清空代理,避免调用方配置影响故障探测。
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.Env.Proxy = ""
	cfg.Encoding.Encoder.Codec = ffmpeg.GPUCodec
	cfg.Encoding.Encoder.Preset = ffmpeg.GPUPreset
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	s := &server{
		exeDir: root, cfgPath: cfgPath,
		binDir: binDir, runner: ffmpeg.NewRunner(binDir), hub: newEventHub(),
		ffPhase: ffChecking,
	}
	s.runner.OnModeChange = s.encodeModeChanged
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	return s
}

func TestFFStateMachine(t *testing.T) {
	s := newFFTestServer(t)

	// 初始快照:checking、未就绪、无错误;无子任务进程故 process_count=0,
	// 但三项占比口径含引擎自身(见 ffmpeg.withSelf),MEM 必为正
	snap := s.ffSnapshot()
	if snap["phase"] != ffChecking || snap["ready"] != false {
		t.Fatalf("init snapshot=%v", snap)
	}
	if snap["process_count"] != 0 {
		t.Fatalf("idle process count=%v", snap)
	}
	for _, k := range []string{"cpu_usage", "gpu_usage", "mem_usage"} {
		v, _ := snap[k].(float64)
		if v < 0 || v > 100 {
			t.Fatalf("%s 应落在 [0,100]: %v", k, snap)
		}
	}
	if mem, _ := snap["mem_usage"].(float64); mem <= 0 {
		t.Fatalf("空闲 mem_usage 应为引擎自身占比(>0): %v", snap)
	}

	// 迁移到下载中:进度保留,kv 落库
	s.ffSet(ffDownloading, "")
	s.ffMu.Lock()
	s.ffPct = 0.42
	s.ffMu.Unlock()
	snap = s.ffSnapshot()
	if snap["phase"] != ffDownloading || snap["pct"] != 0.42 {
		t.Fatalf("downloading snapshot=%v", snap)
	}
	v, _ := s.taskDB.GetKV("ffmpeg_state")
	var rec map[string]any
	if json.Unmarshal([]byte(v), &rec) != nil || rec["phase"] != ffDownloading {
		t.Fatalf("kv rec=%v raw=%q", rec, v)
	}

	// 失败:错误细节进快照与 kv,进度清零
	s.ffSet(ffFailed, "下载失败: 网络不可达")
	snap = s.ffSnapshot()
	if snap["phase"] != ffFailed || snap["error"] != "下载失败: 网络不可达" {
		t.Fatalf("failed snapshot=%v", snap)
	}
	if snap["pct"] != 0.0 {
		t.Fatalf("failed should reset pct, got %v", snap["pct"])
	}
	v, _ = s.taskDB.GetKV("ffmpeg_state")
	json.Unmarshal([]byte(v), &rec)
	if rec["phase"] != ffFailed || rec["error"] != "下载失败: 网络不可达" || rec["at"] == nil {
		t.Fatalf("failed kv=%q", v)
	}

	// 就绪:快照带来源与路径对,kv 记 phase;pct 归 1;快照回读 last 记忆
	s.ffSet(ffReady, "")
	snap = s.ffSnapshot()
	if snap["ready"] != true || snap["pct"] != 1.0 {
		t.Fatalf("ready snapshot=%v", snap)
	}
	if snap["ffmpeg"] != s.runner.FFmpeg || snap["ffprobe"] != s.runner.FFprobe {
		t.Fatalf("ready paths=%v", snap)
	}
	if _, ok := snap["source"]; !ok {
		t.Fatalf("ready snapshot missing source: %v", snap)
	}
	if last, ok := snap["last"].(map[string]any); !ok || last["phase"] != ffReady {
		t.Fatalf("snapshot last=%v", snap["last"])
	}
}

func TestFFSetOpenCLPublishesUpdatedSnapshot(t *testing.T) {
	s := newFFTestServer(t)
	events := make(chan engine.Event, 1)
	s.hub.mu.Lock()
	s.hub.clients[events] = struct{}{}
	s.hub.mu.Unlock()
	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.clients, events)
		s.hub.mu.Unlock()
	}()

	s.ffSetOpenCL(true)
	if snap := s.ffSnapshot(); snap["opencl"] != true || snap["opencl_checked"] != true {
		t.Fatalf("opencl snapshot=%v", snap)
	}
	select {
	case ev := <-events:
		if ev.Type != engine.EvFfmpeg {
			t.Fatalf("event=%v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing ffmpeg event after OpenCL probe")
	}

	// 状态迁移(重检/失败)必须清空 OpenCL 双标志,避免陈旧探测结果冒充新就绪态
	s.ffSet(ffChecking, "")
	if snap := s.ffSnapshot(); snap["opencl"] != false || snap["opencl_checked"] != false {
		t.Fatalf("reset snapshot=%v", snap)
	}
}

func TestFFSnapshotEncodeModeFallbackFromLast(t *testing.T) {
	s := newFFTestServer(t)
	s.ffSet(ffReady, "")
	rec := map[string]any{
		"phase": ffReady, "encode_mode": "gpu",
		"encode_codec": "h264_nvenc", "encode_requested_codec": "h264_nvenc",
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.taskDB.SetKV("ffmpeg_state", string(b)); err != nil {
		t.Fatal(err)
	}
	// AI 模式不读传统配置:编码模式三键应从 last 记忆回退,而非空着
	s.setMode(modeAI)
	snap := s.ffSnapshot()
	if snap["encode_mode"] != "gpu" || snap["encode_codec"] != "h264_nvenc" || snap["encode_requested_codec"] != "h264_nvenc" {
		t.Fatalf("AI 模式快照应从 last 回退编码模式: %v", snap)
	}
}

func TestEncodeModeChangePersistsBeforeEvent(t *testing.T) {
	s := newFFTestServer(t)
	s.ffSet(ffReady, "")
	actual, _, fellBack := s.runner.ResolveEncode(context.Background(), ffmpeg.GPUCodec, ffmpeg.GPUPreset)
	if !fellBack || actual != ffmpeg.CPUCodec {
		t.Fatalf("actual=%q fellBack=%v", actual, fellBack)
	}

	events := make(chan engine.Event, 1)
	s.hub.mu.Lock()
	s.hub.clients[events] = struct{}{}
	s.hub.mu.Unlock()
	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.clients, events)
		s.hub.mu.Unlock()
	}()

	s.runner.OnModeChange(ffmpeg.GPUCodec)
	select {
	case ev := <-events:
		if ev.Type != engine.EvFfmpeg {
			t.Fatalf("event=%v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing ffmpeg mode-change event")
	}

	v, err := s.taskDB.GetKV("ffmpeg_state")
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if json.Unmarshal([]byte(v), &rec) != nil || rec["encode_mode"] != "cpu" ||
		rec["encode_codec"] != ffmpeg.CPUCodec || rec["encode_requested_codec"] != ffmpeg.GPUCodec {
		t.Fatalf("mode-change kv=%q", v)
	}
	snap := s.ffSnapshot()
	if snap["encode_mode"] != "cpu" || snap["encode_codec"] != ffmpeg.CPUCodec ||
		snap["encode_requested_codec"] != ffmpeg.GPUCodec {
		t.Fatalf("mode-change snapshot=%v", snap)
	}
}

// ffTryStart 互斥:检查/下载中不可重入,终态(failed/ready)可重入。
func TestFFTryStart(t *testing.T) {
	s := newFFTestServer(t)
	if s.ffTryStart() { // 初始 checking:应拒
		t.Fatal("initial checking should not allow start")
	}
	s.ffSet(ffFailed, "x")
	if !s.ffTryStart() {
		t.Fatal("failed should allow retry")
	}
	if s.ffTryStart() { // 抢到后已是 checking:再抢被拒
		t.Fatal("second start while checking should be rejected")
	}
	s.ffSet(ffDownloading, "")
	if s.ffTryStart() {
		t.Fatal("start while downloading should be rejected")
	}
	s.ffSet(ffReady, "")
	if !s.ffTryStart() {
		t.Fatal("ready should allow re-run")
	}
}

// startTaskRun 的 ffmpeg 闸门:状态机未就绪按阶段拒绝,错误包装 errFFmpegNotReady;
// 就绪后不再走闸门(运行链路真机验收覆盖)。
func TestStartTaskRunFFmpegGate(t *testing.T) {
	s := newFFTestServer(t)
	src := filepath.Join(s.exeDir, "素材")
	os.MkdirAll(src, 0o755)
	// 建行(正则模式;快照取默认配置 + 目录覆盖)
	id, err := s.taskDB.CreateTask(&store.Task{
		Name: "闸门", SrcDir: src, EpisodeRegex: `^第(\d+)集\.mp4$`,
		OutDir: filepath.Join(src, "切片"), OutName: "闸门-{seq:03d}.mp4",
		Target: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.taskDB.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		phase string
		err   string
		pct   float64
		want  string // 错误文案须含
	}{
		{ffChecking, "", 0, "正在检查运行环境"},
		{ffDownloading, "", 0.42, "42%"},
		{ffFailed, "网络不可达", 0, "网络不可达"},
		{"", "", 0, "ffmpeg 未就绪"}, // 零值兜底(老库升级后未及初始化)
	}
	for _, c := range cases {
		s.ffMu.Lock()
		s.ffPhase, s.ffErr, s.ffPct = c.phase, c.err, c.pct
		s.ffMu.Unlock()
		err := s.startTaskRun(tk)
		if !errors.Is(err, errFFmpegNotReady) {
			t.Fatalf("phase=%q should wrap errFFmpegNotReady, got %v", c.phase, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Fatalf("phase=%q err=%q want %q", c.phase, err.Error(), c.want)
		}
		// 闸门拒绝后不得占用任务槽(可再次尝试)
		s.mu.Lock()
		running := len(s.runs) > 0
		s.mu.Unlock()
		if running {
			t.Fatalf("phase=%q left engine running", c.phase)
		}
		// 任务状态不被闸门改动(仍是 created,等就绪后手动/调度运行)
		got, _ := s.taskDB.GetTask(id)
		if got.Status != store.TaskCreated {
			t.Fatalf("phase=%q task status=%s", c.phase, got.Status)
		}
	}
}

func TestFFPipelineMissingFailsLocallyWithoutNetwork(t *testing.T) {
	t.Setenv("PATH", "")
	s := newFFTestServer(t)
	guard := &guardedTransport{base: http.DefaultTransport}
	previous := http.DefaultTransport
	http.DefaultTransport = guard
	t.Cleanup(func() { http.DefaultTransport = previous })

	s.ffPipeline()
	snap := s.ffSnapshot()
	if snap["phase"] != ffFailed || snap["ready"] != false {
		t.Fatalf("missing ffmpeg snapshot=%v", snap)
	}
	message, _ := snap["error"].(string)
	for _, want := range []string{"手动安装 ffmpeg 8.x", "系统 PATH", "bin 文件夹", "不会联网下载"} {
		if !strings.Contains(message, want) {
			t.Fatalf("local failure %q missing %q", message, want)
		}
	}
	if loopback, forbidden := guard.counts(); loopback != 0 || forbidden != 0 {
		t.Fatalf("ffmpeg local failure made network requests: loopback=%d forbidden=%d", loopback, forbidden)
	}
	if _, err := os.Stat(filepath.Join(s.binDir, "ffmpeg-download.zip")); !os.IsNotExist(err) {
		t.Fatalf("ffmpeg local failure left a download artifact: %v", err)
	}
}

// recheck HTTP 语义:进行中 409;且状态接口秒回(读状态机不跑自检)。
func TestFFRecheckAPI(t *testing.T) {
	t.Setenv("PATH", "")
	s := newFFTestServer(t)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	post := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
		return rec
	}

	// 检查中:status 秒回 checking;recheck 409
	if rec := get("/api/ffmpeg/status"); rec.Code != 200 {
		t.Fatalf("status code=%d", rec.Code)
	} else {
		var j map[string]any
		json.Unmarshal(rec.Body.Bytes(), &j)
		if j["phase"] != ffChecking || j["ready"] != false {
			t.Fatalf("status body=%s", rec.Body.String())
		}
	}
	if rec := post("/api/ffmpeg/recheck"); rec.Code != 409 {
		t.Fatalf("recheck while checking should 409, got %d", rec.Code)
	}

	// 失败态:recheck 202 并立即转入 checking(本地检查 goroutine 异步跑)。
	s.ffSet(ffFailed, "x")
	if rec := post("/api/ffmpeg/recheck"); rec.Code != 202 {
		t.Fatalf("recheck while failed should 202, got %d body=%s", rec.Code, rec.Body.String())
	}
	s.ffMu.Lock()
	phase := s.ffPhase
	s.ffMu.Unlock()
	if phase != ffChecking {
		t.Fatalf("after recheck phase=%s", phase)
	}
	// 重复 recheck(检查中)409
	if rec := post("/api/ffmpeg/recheck"); rec.Code != 409 {
		t.Fatalf("second recheck should 409, got %d", rec.Code)
	}
	// 等本地检查 goroutine 收敛,避免测试结束后异步落库打到已关闭的 db。
	for range 100 {
		s.ffMu.Lock()
		done := s.ffPhase == ffFailed
		s.ffMu.Unlock()
		if done {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("pipeline should converge to failed within 10s")
}
