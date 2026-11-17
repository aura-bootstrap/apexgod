package devapp

// 任务执行链与用户版同构的回归:legacy 快照直用不碰参数库、新版快照走本地 Verifier、
// 授权未就绪拒绝启动、合并校验失败清零、运行结束秘方归零、参数链全程零远端。

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
)

// newChainTestServer 就绪态执行链夹具:ffmpeg ready + 本地授权已绑 + 任务库可用。
func newChainTestServer(t *testing.T, withAuth bool) (*server, string) {
	t.Helper()
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &server{
		exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub(),
		runner: ffmpeg.NewRunner(filepath.Join(root, "bin")),
	}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	s.ffPhase = ffReady
	if withAuth {
		grantLocalAuthForTest(t, s, filepath.Join(root, "v3"))
	}
	return s, src
}

func (s *server) createChainTask(t *testing.T, src string) *store.Task {
	t.Helper()
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(
		`{"name":"执行链","src_dir":`+jsonq(src)+`,"episode_regex":"^第(\\d+)集\\.mp4$"}`)))
	if rec.Code != 201 {
		t.Fatalf("create code=%d body=%s", rec.Code, rec.Body)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	tk, err := s.taskDB.GetTask(int64(created["task"].(map[string]any)["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func waitChainLog(t *testing.T, events chan engine.Event, want string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var seen []string
	for time.Now().Before(deadline) {
		select {
		case ev := <-events:
			if ev.Type == engine.EvLog {
				seen = append(seen, ev.Msg)
				if strings.Contains(ev.Msg, want) {
					return ev.Msg
				}
			}
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Fatalf("缺少日志 %q,已见: %v", want, seen)
	return ""
}

// legacy 快照自带完整参数:直用,不取参数库、不过授权闸(旧任务行为逐字不变)。
// 夹具故意把参数库写成损坏 payload——若误走新链会立刻报错,以此证明没碰参数库。
func TestStartTaskRunLegacySnapshotSkipsParamsLibrary(t *testing.T) {
	s, src := newChainTestServer(t, false) // 不绑授权:legacy 路径不该被授权闸拦
	if _, err := s.taskDB.AddConfigHistory(`{"master":1}`); err != nil {
		t.Fatal(err)
	}
	legacy := configfixture.FullConfig()
	legacy.OutName = "旧任务-{seq:03d}.mp4"
	// 本例只验参数库链路:旧任务不开音色,故不需要中心音色绑定。需要模型却没有
	// 冻结绑定的历史任务另有 fail-closed 用例覆盖。
	legacy.Dedup.AudioTimbre.Enabled = false
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	tk := s.createChainTask(t, src)
	tk.ParamsJSON = string(raw)
	events := subscribeLogs(s)

	if err := s.startTaskRun(tk); err != nil {
		t.Fatalf("legacy 快照应直用不报错: %v", err)
	}
	for _, msg := range drainLogs(events) {
		if strings.Contains(msg, "本地参数库下发") || strings.Contains(msg, "本地参数下发失败") {
			t.Fatalf("legacy 快照不应触碰参数库: %s", msg)
		}
	}
	// 参数库仍只有那条损坏历史,没有被 seeding/追加
	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("legacy 路径不应写参数库: %d", v)
	}
	s.stopAllRunsForTest()
}

// 旧全量高光快照(highlight 键,无 center_execution)行为逐字不变:直用快照、不碰
// 参数库、不过授权闸、也不进中心分派。夹具同样把参数库写成损坏 payload。
func TestStartTaskRunLegacyHighlightSnapshotUnchanged(t *testing.T) {
	s, src := newChainTestServer(t, false)
	if _, err := s.taskDB.AddConfigHistory(`{"master":1}`); err != nil {
		t.Fatal(err)
	}
	legacy := configfixture.FullConfig()
	legacy.SrcDir = src
	exec := localhighlight.DefaultConfig()
	exec.Version = 1 // 旧任务快照恒带冻结时的配置版本
	execRaw, err := json.Marshal(exec)
	if err != nil {
		t.Fatal(err)
	}
	legacy.Highlight = execRaw
	body, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !config.LooksLikeLegacyFull(body) {
		t.Fatal("夹具应是旧全量快照")
	}
	if raw, cerr := config.CenterHighlightExecutionFromTask(string(body)); cerr != nil || raw != nil {
		t.Fatalf("legacy 高光快照不得被识别为中心任务: %v %s", cerr, raw)
	}
	task := &store.Task{
		Name: "旧高光", SrcDir: src, OutDir: filepath.Join(src, "out"),
		ParamsJSON: string(body), Target: 1, Mode: store.TaskModeHighlight,
	}
	id, err := s.taskDB.CreateTask(task)
	if err != nil {
		t.Fatal(err)
	}
	task.ID = id
	task.WorkDir = filepath.Join(s.taskRoot(), strconv.FormatInt(id, 10))
	if err := os.MkdirAll(task.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.taskDB.UpdateWorkDir(id, task.WorkDir); err != nil {
		t.Fatal(err)
	}
	events := subscribeLogs(s)
	if err := s.startTaskRun(task); err != nil {
		t.Fatalf("legacy 高光快照应直用不报错: %v", err)
	}
	for _, msg := range drainLogs(events) {
		if strings.Contains(msg, "本地参数库下发") || strings.Contains(msg, "本地参数下发失败") {
			t.Fatalf("legacy 高光快照不应触碰参数库: %s", msg)
		}
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("legacy 路径不应写参数库: %d", v)
	}
	s.stopAllRunsForTest()
}

// 新版快照:授权闸 → 本地参数库 → MergeCore → 校验 → 预取式 Verifier,并记下发日志。
func TestStartTaskRunNewSnapshotUsesLocalParams(t *testing.T) {
	s, src := newChainTestServer(t, true)
	old := appVersion
	appVersion = "2.12.16"
	t.Cleanup(func() { appVersion = old })

	payload, err := config.MarshalParams(configfixture.FullConfig())
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.saveParams(payload)
	if err != nil || v != 1 {
		t.Fatalf("seeding 参数: %d %v", v, err)
	}
	tk := s.createChainTask(t, src)
	if config.LooksLikeLegacyFull([]byte(tk.ParamsJSON)) {
		t.Fatal("新建任务快照应是本地投影,不是旧全量")
	}
	events := subscribeLogs(s)

	if err := s.startTaskRun(tk); err != nil {
		t.Fatalf("新版快照应能启动: %v", err)
	}
	msg := waitChainLog(t, events, "本地参数库下发")
	if !strings.Contains(msg, "param_version=1") || !strings.Contains(msg, "client=2.12.16") {
		t.Fatalf("下发日志应带参数版本与客户端版本: %s", msg)
	}
	s.stopAllRunsForTest()
}

// 授权未就绪:在取参数之前就拒绝,且不把任务置为 running。
func TestStartTaskRunRejectsWhenAuthNotReady(t *testing.T) {
	s, src := newChainTestServer(t, false)
	tk := s.createChainTask(t, src)
	err := s.startTaskRun(tk)
	if err == nil || !strings.Contains(err.Error(), "本地授权校验未通过") {
		t.Fatalf("应被本地授权闸拒绝: %v", err)
	}
	got, _ := s.taskDB.GetTask(tk.ID)
	if got.Status == string(store.TaskRunning) {
		t.Fatalf("拒绝启动不应置 running: %s", got.Status)
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 0 {
		t.Fatalf("授权闸应在取参数之前,不该写参数库: %d", v)
	}
}

// 合并后校验失败:错误含任务 ID,秘方就地清零,任务不置 running。
func TestStartTaskRunValidationFailureZeroizes(t *testing.T) {
	s, src := newChainTestServer(t, true)
	bad := configfixture.FullConfig()
	bad.Concurrency.TaskScheduling.WorkerCount = 99 // 超出 1..64
	payload, err := config.MarshalParams(bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveParams(payload); err != nil {
		t.Fatal(err)
	}
	tk := s.createChainTask(t, src)
	err = s.startTaskRun(tk)
	if err == nil {
		t.Fatal("非法并发档位应拒绝启动")
	}
	if !strings.Contains(err.Error(), "本地参数校验失败") || !strings.Contains(err.Error(), "任务 1 ") {
		t.Fatalf("错误应含任务 ID 与校验失败文案: %v", err)
	}
	if !strings.Contains(err.Error(), "concurrency.task_scheduling.worker_count") {
		t.Fatalf("错误应指出越界字段: %v", err)
	}
	got, _ := s.taskDB.GetTask(tk.ID)
	if got.Status == string(store.TaskRunning) {
		t.Fatalf("校验失败不应置 running: %s", got.Status)
	}
}

// 运行结束秘方归零:预取 core(真正的秘方持有者)被清空,Concurrency 回到零值。
// 与用户版 prefetchedVerifier.zeroize 逐字同构:传入的是本地投影,秘方只在 core 上。
func TestLocalParamsVerifierZeroize(t *testing.T) {
	local := config.DefaultLocal()
	core := coreFromConfig(configfixture.FullConfig())
	vf := &localParamsVerifier{core: core, version: 7}

	merged := config.MergeCore(local, core)
	if merged.CoreEmpty() {
		t.Fatal("合并态不应是零核心")
	}
	vf.zeroize(local)

	if local.Concurrency != (config.ConcurrencyCfg{}) {
		t.Fatalf("Concurrency 应回到零值: %+v", local.Concurrency)
	}
	if vf.core != nil {
		t.Fatal("预取 core 应被释放")
	}
	if !core.IsZero() {
		t.Fatal("原 core 应被清零(引擎持有的同一份指针)")
	}
	// 幂等:再清一次不炸
	vf.zeroize(local)
}

// 高光链就地用合并态运行(RunSources 的 vf=nil),秘方域落在 cfg 自身上,
// 因此除 zeroize 外还须清 cfg 的秘方域——否则运行结束后内存里仍留着完整参数。
func TestHighlightRunZeroizesInPlaceMergedConfig(t *testing.T) {
	local := config.DefaultLocal()
	core := coreFromConfig(configfixture.FullConfig())
	vf := &localParamsVerifier{core: core, version: 7}
	merged := config.MergeCore(local, core)
	merged.Concurrency = core.Concurrency

	vf.zeroize(merged)
	merged.ZeroizeCore()

	if !merged.CoreEmpty() {
		t.Fatal("高光合并态运行结束后秘方域应归零")
	}
	if merged.Concurrency != (config.ConcurrencyCfg{}) {
		t.Fatalf("Concurrency 应回到零值: %+v", merged.Concurrency)
	}
	if !core.IsZero() {
		t.Fatal("预取 core 应被清零")
	}
}

// Fetch 返回预取结果(引擎在 Run 开头再取一次,拿到同一份 core 与版本号)。
func TestLocalParamsVerifierFetchReturnsPrefetched(t *testing.T) {
	core := coreFromConfig(configfixture.FullConfig())
	vf := &localParamsVerifier{core: core, version: 7}
	got, v, err := vf.Fetch(nil, json.RawMessage(`{"band":true}`))
	if err != nil || v != 7 || got != core {
		t.Fatalf("Fetch 应返回预取 core 与版本: %d %v", v, err)
	}
}

// 参数链与本地配置/策略/授权文件不得出现任何远端调用构造(开发版本地化红线)。
func TestParamsChainHasNoRemoteCalls(t *testing.T) {
	for _, name := range []string{
		"params_store.go", "local_verifier.go", "config_migrate.go",
		"highlight_center_run.go", "highlight_center_session.go", "center_media_journal.go",
		filepath.Join("..", "dev", "config", "local.go"),
		filepath.Join("..", "dev", "config", "migrate.go"),
		filepath.Join("..", "dev", "paramlock", "paramlock.go"),
		filepath.Join("..", "dev", "cardkey", "local_generation_config.go"),
	} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{
			"net/http", "http.Get", "http.Post", "http.Client", "http.NewRequest",
			"url.Parse", "GENERATION_URL", "BILLING_URL",
		} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("%s 不得含远端调用构造 %q", name, forbidden)
			}
		}
	}
}

// 中心创建链是本机 HTTP 处理面(策略端点由引擎自己服务),故 net/http 与
// highlightapi 的 DTO 类型属正当依赖;但不得构造任何出站远端调用或读取
// 服务端地址环境变量——策略与分析参数只能来自本机 config.json。
func TestCenterCreateChainHasNoOutboundRemote(t *testing.T) {
	raw, err := os.ReadFile("highlight_center_create.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"http.Get", "http.Post", "http.Client", "http.NewRequest", "http.DefaultClient",
		"url.Parse", "GENERATION_URL", "BILLING_URL", "HIGHLIGHT_URL",
		"billing_server", "generation_server", "highlightapi.NewClient", "ResolveSecret",
	} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("中心创建链不得含出站远端构造 %q", forbidden)
		}
	}
}

// 任务快照只允许本地投影:秘方域不得随快照落盘(参数库才是本地秘方持有者)。
func TestTaskSnapshotCarriesNoSecretDomains(t *testing.T) {
	s, src := newChainTestServer(t, true)
	payload, err := config.MarshalParams(configfixture.FullConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveParams(payload); err != nil {
		t.Fatal(err)
	}
	tk := s.createChainTask(t, src)
	snap, err := config.DecodeLocal([]byte(tk.ParamsJSON))
	if err != nil {
		t.Fatalf("任务快照应是本地投影: %v", err)
	}
	if !snap.CoreEmpty() {
		t.Fatal("任务快照不得含秘方域")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(tk.ParamsJSON), &top); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"master", "dedup", "encoding", "spec", "concurrency"} {
		if _, ok := top[secret]; ok {
			t.Fatalf("任务快照不得含秘方域 %s: %s", secret, tk.ParamsJSON)
		}
	}
}

// 中心高光快照同样只允许本地投影:schema2 冻结契约不得把秘方域取值带落盘。
func TestCenterTaskSnapshotCarriesNoSecretDomains(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)
	w := centerCreateRequest(s, policy.PolicyRef, "")
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	tasks, err := s.taskDB.ListTasks(0)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	snap, err := config.DecodeCenterTaskLocal([]byte(tasks[0].ParamsJSON))
	if err != nil {
		t.Fatalf("中心任务快照应是本地投影: %v", err)
	}
	if !snap.CoreEmpty() {
		t.Fatal("中心任务快照不得含秘方域")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(tasks[0].ParamsJSON), &top); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"master", "dedup", "encoding", "spec", "concurrency"} {
		if _, ok := top[secret]; ok {
			t.Fatalf("中心任务快照不得含秘方域 %s: %s", secret, tasks[0].ParamsJSON)
		}
	}
	if _, ok := top["highlight_center_execution"]; !ok {
		t.Fatalf("中心任务快照缺少冻结契约: %s", tasks[0].ParamsJSON)
	}
	for _, legacy := range []string{"highlight", "env"} {
		if _, ok := top[legacy]; ok {
			t.Fatalf("中心任务快照不得保留旧链键 %s: %s", legacy, tasks[0].ParamsJSON)
		}
	}
}

// stopAllRunsForTest 取消本用例启动的运行,避免 goroutine 泄漏到后续用例。
func (s *server) stopAllRunsForTest() {
	s.mu.Lock()
	for id, run := range s.runs {
		run.cancel()
		delete(s.runs, id)
	}
	s.mu.Unlock()
}
