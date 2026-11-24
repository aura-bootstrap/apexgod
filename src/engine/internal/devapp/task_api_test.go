package devapp

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/store"
)

// 任务 API(创建/列表/详情/最近/删除 + 参数校验),不涉及真跑(需 ffmpeg)。
func TestTaskAPI(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	// 旧批次库启动即清(先放好再初始化,一次 init 同时验证)
	os.WriteFile(filepath.Join(root, "batches.db"), []byte("x"), 0o644)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	if _, err := os.Stat(filepath.Join(root, "batches.db")); !os.IsNotExist(err) {
		t.Fatal("batches.db should be removed on init")
	}

	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		s.routes().ServeHTTP(rec, req)
		return rec
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}

	// 参数校验:空目录 / 无剧集
	if rec := post("/api/tasks", `{"src_dir":""}`); rec.Code != 422 {
		t.Fatalf("empty src_dir should 422, got %d", rec.Code)
	}
	if rec := post("/api/tasks", `{"src_dir":`+jsonq(src)+`}`); rec.Code != 422 {
		t.Fatalf("no episodes should 422, got %d", rec.Code)
	}

	// 正常创建(正则模式,不立即运行)
	rec := post("/api/tasks", `{"name":"捕蟹王","src_dir":`+jsonq(src)+
		`,"episode_regex":"^第(\\d+)集\\.mp4$","out_dir":`+jsonq(filepath.Join(src, "切片"))+
		`,"out_name":"捕蟹王-{prefix}{seq:03d}.mp4"}`)
	if rec.Code != 201 {
		t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	json.Unmarshal(rec.Body.Bytes(), &created)
	tk := created["task"].(map[string]any)
	if tk["id"].(float64) != 1 || tk["status"] != "created" {
		t.Fatalf("task=%v", tk)
	}
	if tk["target"].(float64) != 30 { // 默认配置 versions_per_process=30
		t.Fatalf("target=%v", tk["target"])
	}
	// 显式传 out_name:尊重模板(API 兼容)
	if tk["out_name"] != "捕蟹王-{prefix}{seq:03d}.mp4" {
		t.Fatalf("explicit out_name=%v", tk["out_name"])
	}
	// target 显式覆盖快照目标数
	rec = post("/api/tasks", `{"name":"指定目标","src_dir":`+jsonq(src)+
		`,"episode_regex":"^第(\\d+)集\\.mp4$","target":7}`)
	if rec.Code != 201 {
		t.Fatalf("create with target code=%d body=%s", rec.Code, rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &created)
	tkT := created["task"].(map[string]any)
	if tkT["target"].(float64) != 7 {
		t.Fatalf("target override=%v", tkT["target"])
	}
	if !strings.Contains(tkT["params_json"].(string), `"versions_per_process":7`) {
		t.Fatalf("snapshot should carry target 7: %v", tkT["params_json"])
	}
	// 未传 out_name:从项目名派生「项目名-{task}-{seq:03d}.mp4」({task}=批次号=任务 ID)
	if tkT["out_name"] != "指定目标-{task}-{seq:03d}.mp4" {
		t.Fatalf("derived out_name=%v", tkT["out_name"])
	}
	// 清掉,避免影响后续列表计数
	delReq := httptest.NewRequest("DELETE", "/api/tasks/2", nil)
	delRec := httptest.NewRecorder()
	s.routes().ServeHTTP(delRec, delReq)
	if delRec.Code != 200 {
		t.Fatalf("delete override task code=%d", delRec.Code)
	}
	wd := tk["workdir"].(string)
	if _, err := os.Stat(wd); err != nil {
		t.Fatalf("workdir should exist: %v", err)
	}
	// 手动指定模式(显式文件列表)
	rec = post("/api/tasks", `{"src_dir":`+jsonq(src)+
		`,"episode_files":[`+jsonq(filepath.Join(src, "第1集.mp4"))+`],"run_now":false}`)
	if rec.Code != 201 {
		t.Fatalf("create files mode code=%d body=%s", rec.Code, rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &created)
	tk2 := created["task"].(map[string]any)
	if !strings.Contains(tk2["episode_files"].(string), "第1集.mp4") {
		t.Fatalf("episode_files=%v", tk2["episode_files"])
	}
	// name 为空时取目录 basename
	if tk2["name"] != "素材" {
		t.Fatalf("name fallback=%v", tk2["name"])
	}
	// 未传 out_name 且 name 兜底 basename 后,从项目名派生命名模板
	if tk2["out_name"] != "素材-{task}-{seq:03d}.mp4" {
		t.Fatalf("derived out_name=%v", tk2["out_name"])
	}

	// 列表(id 倒序)
	rec = get("/api/tasks")
	var list map[string]any
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list["tasks"].([]any)) != 2 {
		t.Fatalf("list=%v", list["tasks"])
	}

	// 详情 + 最近(从未运行 → null)
	rec = get("/api/tasks/1")
	if rec.Code != 200 {
		t.Fatalf("detail code=%d", rec.Code)
	}
	rec = get("/api/tasks/latest")
	json.Unmarshal(rec.Body.Bytes(), &list)
	if list["task"] != nil {
		t.Fatalf("latest should be null, got %v", list["task"])
	}

	// 未在运行:stop 409
	if rec := post("/api/tasks/1/stop", ""); rec.Code != 409 {
		t.Fatalf("stop idle should 409, got %d", rec.Code)
	}

	// 删除:行与工作区都清掉
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("DELETE", "/api/tasks/1", nil)
	req.SetPathValue("id", "1")
	s.handleV2TaskDelete(rec, req)
	if rec.Code != 200 {
		t.Fatalf("delete code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(wd); !os.IsNotExist(err) {
		t.Fatal("workdir should be removed")
	}
	rec = get("/api/tasks")
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list["tasks"].([]any)) != 1 {
		t.Fatalf("after delete list=%v", list["tasks"])
	}

	// 运行路径冒烟:无 ffmpeg 走 4xx/5xx 而不 panic
	s.runner = ffmpeg.NewRunner(filepath.Join(root, "bin"))
	rec = post("/api/tasks/"+strconv.Itoa(2)+"/run", "")
	if rec.Code == 200 {
		t.Fatal("run without ffmpeg should not 200")
	}
}

// 队列语义:引擎忙时 run → 202 queued;重复 run 幂等;stop 出队;全局 stop 清队列。
func TestTaskQueueAPI(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	grantLocalAuthForTest(t, s, filepath.Join(root, "v3"))
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}
	// 引擎启动时会重置遗留 running/queued(此处无遗留,验证不炸即可)

	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		s.routes().ServeHTTP(rec, req)
		return rec
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	body := `{"name":"捕蟹王","src_dir":` + jsonq(src) +
		`,"episode_regex":"^第(\\d+)集\\.mp4$","out_name":"捕蟹王-{prefix}{seq:03d}.mp4"}`
	for range 2 {
		if rec := post("/api/tasks", body); rec.Code != 201 {
			t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	// 模拟 ffmpeg 已就绪且 task_workers=1 的任务已占满运行槽(不真跑)
	s.ffPhase = ffReady
	s.mu.Lock()
	s.runs[99] = &taskRunState{taskWorkers: 1, total: 1}
	s.mu.Unlock()

	// 槽满时 run → 入队(不启动 ffmpeg)
	rec := post("/api/tasks/1/run", "")
	if rec.Code != 202 {
		t.Fatalf("run while busy code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["status"] != "queued" {
		t.Fatalf("status=%v", resp)
	}
	// 重复 run 幂等仍 queued
	if rec := post("/api/tasks/1/run", ""); rec.Code != 202 {
		t.Fatalf("re-run queued should 202, got %d", rec.Code)
	}
	// 忙时 run_now 创建 → 建行成功且状态 queued
	rec = post("/api/tasks", `{"name":"排队剧","src_dir":`+jsonq(src)+
		`,"episode_regex":"^第(\\d+)集\\.mp4$","run_now":true}`)
	if rec.Code != 201 {
		t.Fatalf("create run_now while busy code=%d body=%s", rec.Code, rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["task"].(map[string]any)["status"] != "queued" {
		t.Fatalf("run_now busy status=%v", resp["task"])
	}
	// run/state 带队列数(1号+3号在排,2号未排)
	rec = get("/api/run/state")
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["queued"].(float64) != 2 || resp["running"] != true {
		t.Fatalf("run state=%v", resp)
	}

	// 手动暂停排队任务 → 出队
	if rec := post("/api/tasks/1/stop", ""); rec.Code != 200 {
		t.Fatalf("stop queued code=%d body=%s", rec.Code, rec.Body.String())
	}
	tk, _ := s.taskDB.GetTask(1)
	if tk.Status != "stopped" {
		t.Fatalf("dequeued status=%s", tk.Status)
	}
	// 已暂停任务不在队列
	if nxt, _ := s.taskDB.NextQueued(); nxt == nil || nxt.ID != 3 {
		t.Fatalf("next queued should be #3: %+v", nxt)
	}

	// 全局 stop:清队列(3号 paused)
	if rec := post("/api/stop", ""); rec.Code != 200 {
		t.Fatalf("global stop code=%d", rec.Code)
	}
	if l, _ := s.taskDB.ListQueued(); len(l) != 0 {
		t.Fatalf("queue should be cleared: %+v", l)
	}
	tk, _ = s.taskDB.GetTask(3)
	if tk.Status != "stopped" {
		t.Fatalf("cleared queued status=%s", tk.Status)
	}
	s.mu.Lock()
	delete(s.runs, 99)
	s.mu.Unlock()
}

func TestTaskWorkerLimitMatchesConcurrencyMode(t *testing.T) {
	c := configfixture.FullConcurrency()
	c.AutomaticConcurrency.Enabled = false // 默认档为自动并发,本用例先锁固定档路径
	c.TaskScheduling.WorkerCount = 4
	if got := taskWorkerLimit(c); got != 4 {
		t.Fatalf("固定并发任务槽=%d, want 4", got)
	}
	c.AutomaticConcurrency.Enabled = true
	c.TaskScheduling.WorkerCount = 9
	if got := taskWorkerLimit(c); got != 1 {
		t.Fatalf("自动并发任务槽=%d, want 1", got)
	}
}

func TestTaskRunSlotsUseStrictestLimit(t *testing.T) {
	s := &server{runs: map[int64]*taskRunState{}}
	if !s.canStartTaskLocked(1, 2) {
		t.Fatal("empty slots should accept first task")
	}
	s.runs[1] = &taskRunState{taskWorkers: 2}
	if !s.canStartTaskLocked(2, 2) {
		t.Fatal("task_workers=2 should accept second task")
	}
	if s.canStartTaskLocked(1, 2) {
		t.Fatal("same task must not start twice")
	}
	s.runs[2] = &taskRunState{taskWorkers: 2}
	if s.canStartTaskLocked(3, 2) {
		t.Fatal("full task_workers=2 slots should reject third task")
	}

	s.runs = map[int64]*taskRunState{1: {taskWorkers: 1}}
	if s.canStartTaskLocked(2, 4) {
		t.Fatal("existing lower limit must constrain newer task")
	}
	s.runs = map[int64]*taskRunState{1: {taskWorkers: 4}}
	if s.canStartTaskLocked(2, 1) {
		t.Fatal("new lower limit must constrain existing task set")
	}
}

// 调度器:一轮结束自动取下一个排队任务;引擎被抢先占用则保持排队;
// ffmpeg 未就绪保持排队(等就绪事件再调度,不标失败);
// 真启动失败(如快照损坏)标记失败并继续取,直到队列清空。
func TestStartNextQueued(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	s.runner = ffmpeg.NewRunner(filepath.Join(root, "bin"))
	// 手工构造的 server 无 ffmpeg 状态机(ffPhase 零值):闸门按未就绪处理

	mk := func() int64 {
		id, err := s.taskDB.CreateTask(&store.Task{
			Name: "t", SrcDir: src, EpisodeRegex: `^第(\d+)集\.mp4$`,
			OutName: "a-{seq}.mp4", Target: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id1, id2 := mk(), mk()
	s.taskDB.SetStatus(id1, store.TaskQueued)
	s.taskDB.SetStatus(id2, store.TaskQueued)

	// task_workers=1 的槽已占满:保持排队,不调度
	s.mu.Lock()
	s.runs[99] = &taskRunState{taskWorkers: 1, total: 1}
	s.mu.Unlock()
	s.startNextQueued()
	if l, _ := s.taskDB.ListQueued(); len(l) != 2 {
		t.Fatalf("busy should keep queue: %+v", l)
	}

	// 槽空闲但 ffmpeg 未就绪(ffPhase 零值):保持排队等待就绪,不标失败
	s.mu.Lock()
	delete(s.runs, 99)
	s.mu.Unlock()
	s.startNextQueued()
	if l, _ := s.taskDB.ListQueued(); len(l) != 2 {
		t.Fatalf("ffmpeg-not-ready should keep queue: %+v", l)
	}
	for _, id := range []int64{id1, id2} {
		if tk, _ := s.taskDB.GetTask(id); tk.Status != store.TaskQueued {
			t.Fatalf("task %d status=%s want queued", id, tk.Status)
		}
	}

	// ffmpeg 就绪但任务快照损坏:真启动失败 → 标失败并继续取,队列清空
	s.ffPhase = ffReady
	bad1, err := s.taskDB.CreateTask(&store.Task{
		Name: "bad", SrcDir: src, EpisodeRegex: `x`, OutName: "a-{seq}.mp4",
		Target: 1, ParamsJSON: "{bad",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 好任务移出队列,只留坏快照任务验证 failed 跳过
	s.taskDB.SetStatus(id1, store.TaskStopped)
	s.taskDB.SetStatus(id2, store.TaskStopped)
	s.taskDB.SetStatus(bad1, store.TaskQueued)
	s.startNextQueued()
	if tk, _ := s.taskDB.GetTask(bad1); tk.Status != store.TaskFailed {
		t.Fatalf("bad snapshot task status=%s want failed", tk.Status)
	}
	if l, _ := s.taskDB.ListQueued(); len(l) != 0 {
		t.Fatalf("queue should drain: %+v", l)
	}
}

// 任务列表窗口分页:无参取最新 100;before_id/after_id 双向翻窗;
// total/has_newer/has_older 恒带(前端滚动窗口与边缘指示器的数据源)。
func TestTasksWindowAPI(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	for i := 0; i < 150; i++ {
		if _, err := s.taskDB.CreateTask(&store.Task{Name: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string) map[string]any {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s code=%d", path, rec.Code)
		}
		var j map[string]any
		json.Unmarshal(rec.Body.Bytes(), &j)
		return j
	}
	ids := func(j map[string]any) []int64 {
		var out []int64
		for _, e := range j["tasks"].([]any) {
			out = append(out, int64(e.(map[string]any)["id"].(float64)))
		}
		return out
	}

	// 无参:最新 100 条(150..51),total=150,上有顶(无更新)下有旧
	j := get("/api/tasks")
	if j["total"].(float64) != 150 {
		t.Fatalf("total=%v", j["total"])
	}
	if j["has_newer"].(bool) || !j["has_older"].(bool) {
		t.Fatalf("flags newer=%v older=%v", j["has_newer"], j["has_older"])
	}
	got := ids(j)
	if len(got) != 100 || got[0] != 150 || got[99] != 51 {
		t.Fatalf("head window %v..%v len=%d", got[0], got[len(got)-1], len(got))
	}

	// before_id=51:更旧一页(50..1),两个方向标记都应有/无正确
	j = get("/api/tasks?before_id=51&limit=50")
	got = ids(j)
	if len(got) != 50 || got[0] != 50 || got[49] != 1 {
		t.Fatalf("older window %v..%v", got[0], got[len(got)-1])
	}
	if !j["has_newer"].(bool) || j["has_older"].(bool) {
		t.Fatalf("flags newer=%v older=%v", j["has_newer"], j["has_older"])
	}

	// after_id=100:紧挨窗口顶的更新一页,倒序(150..101)
	j = get("/api/tasks?after_id=100&limit=50")
	got = ids(j)
	if len(got) != 50 || got[0] != 150 || got[49] != 101 {
		t.Fatalf("newer window %v..%v", got[0], got[len(got)-1])
	}
	if j["has_newer"].(bool) || !j["has_older"].(bool) {
		t.Fatalf("flags newer=%v older=%v", j["has_newer"], j["has_older"])
	}
}

// 手动暂停不是失败:运行中点暂停(引擎以 ctx 取消的 EvError 收尾)任务落 stopped,
// 日志收到的是「已暂停」而非错误;只有非暂停的真错误才落 failed。
func TestConsumePauseNotFailed(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	id, err := s.taskDB.CreateTask(&store.Task{Name: "t"})
	if err != nil {
		t.Fatal(err)
	}

	runOnce := func(stopped bool) {
		s.mu.Lock()
		s.runs[id] = &taskRunState{stopped: stopped, total: 1, taskWorkers: 1}
		s.mu.Unlock()
		ev := make(chan engine.Event, 1)
		go s.consume(ev, id)
		ev <- engine.Event{Type: engine.EvError, Msg: "context canceled"}
		// consume 处理 EvError 后 return;轮询状态落定(带超时)
		deadline := time.Now().Add(3 * time.Second)
		for {
			tk, _ := s.taskDB.GetTask(id)
			if tk.Status != store.TaskRunning {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("status stuck at running (stopped=%v)", stopped)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// 暂停路径:EvError + stopped 标志 → stopped
	s.taskDB.SetStatus(id, store.TaskRunning)
	runOnce(true)
	if tk, _ := s.taskDB.GetTask(id); tk.Status != store.TaskStopped {
		t.Fatalf("pause should land stopped, got %s", tk.Status)
	}
	// 真错误路径:无 stopped 标志 → failed
	s.taskDB.SetStatus(id, store.TaskRunning)
	runOnce(false)
	if tk, _ := s.taskDB.GetTask(id); tk.Status != store.TaskFailed {
		t.Fatalf("real error should land failed, got %s", tk.Status)
	}

	// 暂停掐断的在制版本(引擎发 EvTaskDone「中断」)不计成功/失败,
	// 进度计数不动——续跑重跑该版本,暂停任务不应留下「失败 N」痕迹
	s.taskDB.SetStatus(id, store.TaskRunning)
	if err := s.taskDB.AddCounts(id, 1, 0); err != nil { // 已有 1 片成功
		t.Fatal(err)
	}
	s.mu.Lock()
	s.runs[id] = &taskRunState{stopped: true, total: 3, taskWorkers: 1}
	s.mu.Unlock()
	ev := make(chan engine.Event, 4)
	go s.consume(ev, id)
	ev <- engine.Event{Type: engine.EvTaskDone, TaskID: 2, Msg: "中断"}
	ev <- engine.Event{Type: engine.EvTaskDone, TaskID: 3, Msg: "中断"}
	ev <- engine.Event{Type: engine.EvError, Msg: "context canceled"}
	deadline := time.Now().Add(3 * time.Second)
	for {
		tk, _ := s.taskDB.GetTask(id)
		if tk.Status == store.TaskStopped {
			if tk.Done != 1 || tk.Failed != 0 {
				t.Fatalf("interrupted versions miscounted: done=%d failed=%d", tk.Done, tk.Failed)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("status stuck at running (interrupted pause)")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 开发版:任务快照只含本地投影(秘方域运行时从本地参数库取,绝不落快照);
// band 入参默认 true,显式 false 落库;param_version=0(无配置历史,不参与续跑比对)
func TestTaskSnapshotNoCore(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
		return rec
	}

	rec := post(`{"name":"无秘方","src_dir":` + jsonq(src) + `,"episode_regex":"^第(\\d+)集\\.mp4$"}`)
	if rec.Code != 201 {
		t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	json.Unmarshal(rec.Body.Bytes(), &created)
	tk := created["task"].(map[string]any)
	if tk["band"] != true {
		t.Fatalf("band 缺省应为 true: %v", tk["band"])
	}
	if tk["param_version"].(float64) != 0 {
		t.Fatalf("param_version 初始应为 0: %v", tk["param_version"])
	}
	snap := tk["params_json"].(string)
	var snapshotTop map[string]json.RawMessage
	if err := json.Unmarshal([]byte(snap), &snapshotTop); err != nil {
		t.Fatal(err)
	}
	// 开发版:秘方域绝不落快照,运行时才从本地参数库取。
	for _, secret := range []string{"clip", "dedup", "encoding", "spec", "concurrency"} {
		if _, ok := snapshotTop[secret]; ok {
			t.Fatalf("快照不得含秘方域 %s: %s", secret, snap)
		}
	}
	// 本地投影键齐全(clip/overlay 只带本机可见子域)。
	for _, local := range []string{"project", "src_dir", "out_dir", "episode_regex", "out_name", "versions_per_process", "master", "overlay", "env"} {
		if _, ok := snapshotTop[local]; !ok {
			t.Fatalf("快照应含本地投影键 %s: %s", local, snap)
		}
	}
	for _, old := range []string{"concat", "params", "colors", "texts", "encode"} {
		if _, ok := snapshotTop[old]; ok {
			t.Fatalf("新版快照不得含旧顶层键 %q: %s", old, snap)
		}
	}
	if strings.Contains(snap, `"target_duration_sec"`) {
		t.Fatalf("快照不得含母版时长参数: %s", snap)
	}
	// 旧 band 请求字段仅兼容接收,配置 params.band_enable 才是权威值
	rec = post(`{"name":"配置色带","src_dir":` + jsonq(src) + `,"episode_regex":"^第(\\d+)集\\.mp4$","band":false}`)
	if rec.Code != 201 {
		t.Fatalf("create with legacy band code=%d body=%s", rec.Code, rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &created)
	if created["task"].(map[string]any)["band"] != true {
		t.Fatalf("旧 band 字段不应覆盖默认配置: %v", created["task"])
	}
	// Schema 断代门禁:旧 concat/params 快照必须明确拒绝,不得迁移。
	if _, err := cfgFromTask(&store.Task{ID: 9, ParamsJSON: `{"workers":4,"concat":{"target_length":1200},"clip":{"mode":"full"},"params":{"hue_max":9}}`}); err == nil {
		t.Fatal("旧 concat/params 任务快照应被拒绝")
	}
}

func TestLegacyFullTaskSnapshotsRestoreInMemory(t *testing.T) {
	legacy := string(legacyFullConfigBytes(t))
	for _, mode := range []store.TaskMode{store.TaskModeStandard, store.TaskModeHighlight} {
		tk := &store.Task{ID: 10, Mode: mode, ParamsJSON: legacy}
		cfg, err := cfgFromTask(tk)
		if err != nil {
			t.Fatalf("mode=%s 旧快照应恢复: %v", mode, err)
		}
		if cfg.Master.Cropping.Mode != "shuffle" || cfg.Master.Cropping.WindowDurationSec.Max != 720 {
			t.Fatalf("mode=%s master 剪辑值未恢复: %+v", mode, cfg.Master.Cropping)
		}
		if tk.ParamsJSON != legacy {
			t.Fatal("旧任务快照不得原地改写")
		}
	}
}

// 参数库版本印记:创建任务记创建时最新配置历史版本;配置再保存后续跑,
// 运行日志提示「创建 v旧→当前 v新,按运行时锁定的参数版本出片」;
// 无历史印记 0 不比对;印记追平现行版本不提示。
func TestTaskSnapshotVersionStamp(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	events := make(chan engine.Event, 16)
	s.hub.mu.Lock()
	s.hub.clients[events] = struct{}{}
	s.hub.mu.Unlock()

	putCfg := func(project string) {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(`{"project":"`+project+`"}`)))
		if rec.Code != 200 {
			t.Fatalf("put config code=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	createTask := func(name string) map[string]any {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks",
			strings.NewReader(`{"name":"`+name+`","src_dir":`+jsonq(src)+`,"episode_regex":"^第(\\d+)集\\.mp4$"}`)))
		if rec.Code != 201 {
			t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String())
		}
		var created map[string]any
		json.Unmarshal(rec.Body.Bytes(), &created)
		return created["task"].(map[string]any)
	}

	if v := createTask("A")["param_version"].(float64); v != 0 {
		t.Fatalf("无配置历史时 param_version 应为 0: %v", v)
	}
	putCfg("x") // 配置历史 v1
	tkB := createTask("B")
	if v := tkB["param_version"].(float64); v != 1 {
		t.Fatalf("创建应印记当前配置版本 v1: %v", v)
	}
	putCfg("y") // 配置历史 v2(参数逐字节相同不追加版本,故这里必须真的改一个字段)

	drain := func() {
		for {
			select {
			case <-events:
			default:
				return
			}
		}
	}
	drain()
	tk, err := s.taskDB.GetTask(int64(tkB["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.startTaskRun(tk) // ffmpeg 未就绪会失败,版本比对日志在校验后即发布
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case ev := <-events:
			if ev.Type == engine.EvLog && strings.Contains(ev.Msg, "创建于参数库 v1") && strings.Contains(ev.Msg, "已保存到 v2") && strings.Contains(ev.Msg, "按运行时锁定的参数版本") {
				return
			}
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Fatal("缺少快照版本差异提示日志")
}

// 自定义母版任务:母版不存在 422;存在则免素材目录/免剧集创建成功
// (src_dir 兜底母版目录、out_dir 随之派生、快照带 master_file、剧集列表作废);
// cfgFromTask 以列权威回填 MasterFile,旧任务(master_file 空)不受影响。
func TestTaskCustomMasterAPI(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	mf := filepath.Join(src, "母版.mp4")
	if err := os.WriteFile(mf, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
		return rec
	}

	// 母版文件不存在 → 422(不落库)
	if rec := post(`{"master_file":` + jsonq(filepath.Join(src, "没有.mp4")) + `}`); rec.Code != 422 {
		t.Fatalf("missing master should 422, got %d body=%s", rec.Code, rec.Body.String())
	}
	if l, _ := s.taskDB.ListTasks(0); len(l) != 0 {
		t.Fatalf("422 不应建任务: %+v", l)
	}

	// 免素材目录、免剧集;显式带剧集也应作废
	rec := post(`{"name":"自定义母版","master_file":` + jsonq(mf) +
		`,"episode_files":[` + jsonq(filepath.Join(src, "第1集.mp4")) + `]}`)
	if rec.Code != 201 {
		t.Fatalf("create custom master code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	json.Unmarshal(rec.Body.Bytes(), &created)
	tk := created["task"].(map[string]any)
	if tk["master_file"] != mf {
		t.Fatalf("master_file=%v", tk["master_file"])
	}
	if tk["src_dir"] != src {
		t.Fatalf("src_dir 应兜底为母版目录: %v", tk["src_dir"])
	}
	if tk["out_dir"] != filepath.Join(src, "切片") {
		t.Fatalf("out_dir 应按兜底目录派生: %v", tk["out_dir"])
	}
	snap := tk["params_json"].(string)
	if !strings.Contains(snap, `"master_file"`) {
		t.Fatalf("快照应含 master_file: %s", snap)
	}
	if strings.Contains(snap, "第1集.mp4") || strings.Contains(tk["episode_files"].(string), "第1集") {
		t.Fatalf("自定义母版不应留剧集列表: snap=%s files=%v", snap, tk["episode_files"])
	}
	// 落库往返
	stored, err := s.taskDB.GetTask(int64(tk["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if stored.MasterFile != mf {
		t.Fatalf("库中 master_file=%q", stored.MasterFile)
	}

	// cfgFromTask:列权威回填(快照被剥也带着母版走)
	cfg, err := cfgFromTask(&store.Task{ID: 1, MasterFile: mf})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MasterFile != mf {
		t.Fatalf("cfgFromTask 应回填 MasterFile: %q", cfg.MasterFile)
	}
	// 旧任务无母版:仍走拼接流程
	cfg2, err := cfgFromTask(&store.Task{ID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.MasterFile != "" {
		t.Fatalf("旧任务不应有母版: %q", cfg2.MasterFile)
	}
}
