package store

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTestDB(t *testing.T) *TaskDB {
	t.Helper()
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestOpenTaskDBIdempotent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.db")
	db1, err := OpenTaskDB(p)
	if err != nil {
		t.Fatal(err)
	}
	db1.Close()
	// 二次打开不报错(幂等建表)
	db2, err := OpenTaskDB(p)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	db2.Close()
}

func TestTaskCRUD(t *testing.T) {
	db := openTestDB(t)

	params := map[string]any{"master": map[string]any{"cropping": map[string]any{"mode": "full"}}, "workers": 3}
	pj, _ := json.Marshal(params)
	files, _ := json.Marshal([]string{`W:\src\第1集.mp4`, `W:\src\第2集.mp4`})
	id, err := db.CreateTask(&Task{
		Name: "捕蟹王", SrcDir: `W:\src`, EpisodeFiles: string(files),
		OutDir: `W:\src\切片`, OutName: "捕蟹王-{prefix}{seq:03d}.mp4",
		ParamsJSON: string(pj), Target: 30, WorkDir: `W:\ws\tasks\0`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != 1 {
		t.Fatalf("task id = %d", id)
	}

	tk, err := db.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != TaskCreated || tk.Target != 30 || tk.Name != "捕蟹王" {
		t.Fatalf("got %+v", tk)
	}
	// 快照 JSON 与剧集文件列表往返
	var back map[string]any
	if err := json.Unmarshal([]byte(tk.ParamsJSON), &back); err != nil {
		t.Fatal(err)
	}
	if back["workers"].(float64) != 3 {
		t.Fatalf("snapshot roundtrip: %v", back)
	}
	var filesBack []string
	if err := json.Unmarshal([]byte(tk.EpisodeFiles), &filesBack); err != nil || len(filesBack) != 2 {
		t.Fatalf("episode_files roundtrip: %v %v", filesBack, err)
	}

	if err := db.SetStatus(id, TaskRunning); err != nil {
		t.Fatal(err)
	}
	tk, _ = db.GetTask(id)
	if tk.Status != TaskRunning || tk.StartedAt == 0 {
		t.Fatalf("running: %+v", tk)
	}
	if err := db.AddCounts(id, 5, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.AddCounts(id, 3, 0); err != nil {
		t.Fatal(err)
	}
	tk, _ = db.GetTask(id)
	if tk.Done != 8 || tk.Failed != 1 {
		t.Fatalf("counts: %+v", tk)
	}
	if err := db.SetStatus(id, TaskDone); err != nil {
		t.Fatal(err)
	}
	tk, _ = db.GetTask(id)
	if tk.Status != TaskDone || tk.FinishedAt == 0 {
		t.Fatalf("done: %+v", tk)
	}

	// LatestTask = started_at 最大的运行过的任务
	latest, err := db.LatestTask()
	if err != nil || latest == nil || latest.ID != id {
		t.Fatalf("latest: %+v %v", latest, err)
	}

	// 再建一个从未运行的任务,LatestTask 仍指向跑过的
	id2, _ := db.CreateTask(&Task{Name: "未跑", Target: 10})
	if id2 != 2 {
		t.Fatalf("second task id = %d", id2)
	}
	latest, _ = db.LatestTask()
	if latest == nil || latest.ID != id {
		t.Fatalf("latest should skip never-run: %+v", latest)
	}
	list, err := db.ListTasks(0)
	if err != nil || len(list) != 2 || list[0].ID != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	limited, _ := db.ListTasks(1)
	if len(limited) != 1 || limited[0].ID != 2 {
		t.Fatalf("limit: %+v", limited)
	}

	if err := db.DeleteTask(id2); err != nil {
		t.Fatal(err)
	}
	list, _ = db.ListTasks(0)
	if len(list) != 1 {
		t.Fatalf("after delete: %+v", list)
	}
}

func TestLatestTaskEmpty(t *testing.T) {
	db := openTestDB(t)
	none, err := db.LatestTask()
	if err != nil || none != nil {
		t.Fatalf("empty latest should be nil: %v %v", none, err)
	}
	// 只有从未运行的任务时也是 nil
	db.CreateTask(&Task{Name: "x"})
	none, err = db.LatestTask()
	if err != nil || none != nil {
		t.Fatalf("no-run latest should be nil: %v %v", none, err)
	}
	// 运行过即出现(started_at 与查询同秒时靠 id 倒序兜底)
	db.SetStatus(1, TaskRunning)
	time.Sleep(0) // 无需等待,秒级时间戳同秒由 id DESC 兜住
	tk, err := db.LatestTask()
	if err != nil || tk == nil || tk.ID != 1 {
		t.Fatalf("latest after run: %+v %v", tk, err)
	}
}

func TestOpenTaskDBBadPath(t *testing.T) {
	// 父路径是普通文件时建目录必败(引擎据此降级,不崩)
	f := filepath.Join(t.TempDir(), "afile")
	os.WriteFile(f, []byte("x"), 0o644)
	_, err := OpenTaskDB(filepath.Join(f, "tasks.db"))
	if err == nil {
		t.Fatal("file-as-dir should error")
	}
}

// 队列:NextQueued 先入队先出;ResetStale 把 running/queued 重置为 stopped。
func TestTaskQueue(t *testing.T) {
	db := openTestDB(t)
	for range 3 {
		if _, err := db.CreateTask(&Task{Name: "t", Target: 5}); err != nil {
			t.Fatal(err)
		}
	}
	// 空队列
	if tk, err := db.NextQueued(); err != nil || tk != nil {
		t.Fatalf("empty queue should be nil: %v %v", tk, err)
	}
	db.SetStatus(2, TaskQueued)
	db.SetStatus(3, TaskQueued)
	db.SetStatus(1, TaskRunning)
	// FIFO:先入队(小 id)先出,不受 running 干扰
	tk, err := db.NextQueued()
	if err != nil || tk == nil || tk.ID != 2 {
		t.Fatalf("next queued should be #2: %+v %v", tk, err)
	}
	l, err := db.ListQueued()
	if err != nil || len(l) != 2 || l[0].ID != 2 || l[1].ID != 3 {
		t.Fatalf("list queued: %+v %v", l, err)
	}
	// 出队(手动暂停)→ 下一个顶上
	db.SetStatus(2, TaskStopped)
	tk, _ = db.NextQueued()
	if tk == nil || tk.ID != 3 {
		t.Fatalf("after dequeue next should be #3: %+v", tk)
	}
	// 启动重置:running/queued → stopped,done 不受影响
	db.SetStatus(1, TaskDone)
	db.SetStatus(3, TaskQueued)
	db.SetStatus(2, TaskRunning)
	n, err := db.ResetStale()
	if err != nil || n != 2 {
		t.Fatalf("reset stale n=%d err=%v", n, err)
	}
	for id, want := range map[int64]string{1: TaskDone, 2: TaskStopped, 3: TaskStopped} {
		tk, _ := db.GetTask(id)
		if tk.Status != want {
			t.Fatalf("task %d status=%s want %s", id, tk.Status, want)
		}
	}
	if tk, _ := db.NextQueued(); tk != nil {
		t.Fatalf("queue should be empty after reset: %+v", tk)
	}
}

// kv 键值表:写入/覆盖/读取/缺键(ffmpeg 连接记忆等引擎级小状态用)。
func TestKV(t *testing.T) {
	db := openTestDB(t)
	// 缺键返回空串无错
	if v, err := db.GetKV("nope"); err != nil || v != "" {
		t.Fatalf("missing key: v=%q err=%v", v, err)
	}
	if err := db.SetKV("ffmpeg_state", `{"phase":"ready"}`); err != nil {
		t.Fatal(err)
	}
	if v, _ := db.GetKV("ffmpeg_state"); v != `{"phase":"ready"}` {
		t.Fatalf("got %q", v)
	}
	// 覆盖同键
	if err := db.SetKV("ffmpeg_state", `{"phase":"failed","error":"x"}`); err != nil {
		t.Fatal(err)
	}
	if v, _ := db.GetKV("ffmpeg_state"); v != `{"phase":"failed","error":"x"}` {
		t.Fatalf("overwrite got %q", v)
	}
	// 多键互不干扰
	db.SetKV("other", "1")
	if v, _ := db.GetKV("ffmpeg_state"); v != `{"phase":"failed","error":"x"}` {
		t.Fatalf("after other key got %q", v)
	}
}

// 窗口化分页:滚动加载的四个原语(Before/After/HasBefore/HasAfter/Count)。
func TestTaskWindowPagination(t *testing.T) {
	db := openTestDB(t)
	for i := 0; i < 150; i++ {
		if _, err := db.CreateTask(&Task{Name: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := db.CountTasks(); n != 150 {
		t.Fatalf("count=%d", n)
	}

	// 最新一窗:无 beforeID 取头部,id 倒序
	head, err := db.ListTasksBefore(0, 100)
	if err != nil || len(head) != 100 {
		t.Fatalf("head len=%d err=%v", len(head), err)
	}
	if head[0].ID != 150 || head[99].ID != 51 {
		t.Fatalf("head range %d..%d", head[0].ID, head[99].ID)
	}
	if ok, _ := db.HasTasksBefore(51); !ok {
		t.Fatal("51 之前应有更旧任务")
	}
	if ok, _ := db.HasTasksAfter(150); ok {
		t.Fatal("150 之后不应有更新任务")
	}

	// 向下翻:id < 51,倒序,步长 50
	older, err := db.ListTasksBefore(51, 50)
	if err != nil || len(older) != 50 {
		t.Fatalf("older len=%d err=%v", len(older), err)
	}
	if older[0].ID != 50 || older[49].ID != 1 {
		t.Fatalf("older range %d..%d", older[0].ID, older[49].ID)
	}
	// 到底:id < 1 为空
	end, err := db.ListTasksBefore(1, 50)
	if err != nil || len(end) != 0 {
		t.Fatalf("end len=%d", len(end))
	}
	if ok, _ := db.HasTasksBefore(1); ok {
		t.Fatal("1 之前不应有任务")
	}

	// 向上翻:id > 100 取最近的 50 条,返回按 id 倒序(151 不存在,顶部即 150)
	newer, err := db.ListTasksAfter(100, 50)
	if err != nil || len(newer) != 50 {
		t.Fatalf("newer len=%d err=%v", len(newer), err)
	}
	if newer[0].ID != 150 || newer[49].ID != 101 {
		t.Fatalf("newer range %d..%d", newer[0].ID, newer[49].ID)
	}
	// 超过步长的向上翻:只取紧挨窗口顶的 20 条(101..120),返回倒序 120..101
	part, err := db.ListTasksAfter(100, 20)
	if err != nil || len(part) != 20 {
		t.Fatalf("part len=%d", len(part))
	}
	if part[0].ID != 120 || part[19].ID != 101 {
		t.Fatalf("part range %d..%d(应取紧挨窗口顶的 20 条)", part[0].ID, part[19].ID)
	}
	if ok, _ := db.HasTasksAfter(120); !ok {
		t.Fatal("120 之后应还有更新任务")
	}
}

// 任务 7.5:v1 旧库迁移 —— 补 param_version/band 两列,旧行 band 默认 true,幂等
func TestMigrateV1ToV2(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.db")

	// 手工建 v1 形态(旧 schema + user_version=1)并插一行
	raw, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE tasks(
	  id INTEGER PRIMARY KEY AUTOINCREMENT,
	  name TEXT NOT NULL DEFAULT '', src_dir TEXT NOT NULL DEFAULT '',
	  episode_regex TEXT NOT NULL DEFAULT '', episode_files TEXT NOT NULL DEFAULT '',
	  out_dir TEXT NOT NULL DEFAULT '', out_name TEXT NOT NULL DEFAULT '',
	  params_json TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'created',
	  target INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0,
	  failed INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
	  started_at INTEGER NOT NULL DEFAULT 0, finished_at INTEGER NOT NULL DEFAULT 0,
	  workdir TEXT NOT NULL DEFAULT ''
	); PRAGMA user_version = 1;`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO tasks(name, params_json, created_at) VALUES('旧任务','{}',1)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	// 迁移
	db, err := OpenTaskDB(p)
	if err != nil {
		t.Fatalf("迁移打开失败: %v", err)
	}
	tk, err := db.GetTask(1)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Name != "旧任务" || !tk.Band || tk.ParamVersion != 0 {
		t.Fatalf("旧行迁移应为 band=true/param_version=0: %+v", tk)
	}
	// 新行带新列往返
	id, err := db.CreateTask(&Task{Name: "新任务", ParamsJSON: "{}", Band: false, ParamVersion: 3})
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := db.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk2.Band || tk2.ParamVersion != 3 {
		t.Fatalf("新行新列往返失败: %+v", tk2)
	}
	db.Close()

	// 幂等:再次打开不报错,数据不变
	db2, err := OpenTaskDB(p)
	if err != nil {
		t.Fatalf("迁移后重开失败: %v", err)
	}
	defer db2.Close()
	tk3, err := db2.GetTask(1)
	if err != nil || !tk3.Band {
		t.Fatalf("重开后旧行应仍 band=true: %+v err=%v", tk3, err)
	}
	var ver int
	if err := db2.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != SchemaVersion {
		t.Fatalf("user_version 应为 %d: %d err=%v", SchemaVersion, ver, err)
	}
}

// v2 旧库迁移:补 master_file 列,旧行为空(拼接模式),新行往返,幂等
func TestMigrateV2ToV3MasterFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.db")

	// 手工建 v2 形态(有 param_version/band,无 master_file)并插一行
	raw, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE tasks(
	  id INTEGER PRIMARY KEY AUTOINCREMENT,
	  name TEXT NOT NULL DEFAULT '', src_dir TEXT NOT NULL DEFAULT '',
	  episode_regex TEXT NOT NULL DEFAULT '', episode_files TEXT NOT NULL DEFAULT '',
	  out_dir TEXT NOT NULL DEFAULT '', out_name TEXT NOT NULL DEFAULT '',
	  params_json TEXT NOT NULL DEFAULT '', param_version INTEGER NOT NULL DEFAULT 0,
	  band INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'created',
	  target INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0,
	  failed INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
	  started_at INTEGER NOT NULL DEFAULT 0, finished_at INTEGER NOT NULL DEFAULT 0,
	  workdir TEXT NOT NULL DEFAULT ''
	); PRAGMA user_version = 2;`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO tasks(name, params_json, created_at) VALUES('旧拼接任务','{}',1)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := OpenTaskDB(p)
	if err != nil {
		t.Fatalf("v2→v3 迁移打开失败: %v", err)
	}
	tk, err := db.GetTask(1)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Name != "旧拼接任务" || tk.MasterFile != "" {
		t.Fatalf("旧行迁移应为 master_file 空: %+v", tk)
	}
	// 新行 master_file 往返
	mf := filepath.Join(dir, "母版.mp4")
	id, err := db.CreateTask(&Task{Name: "自定义母版任务", MasterFile: mf, SrcDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := db.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk2.MasterFile != mf {
		t.Fatalf("master_file 往返失败: %+v", tk2)
	}
	// 列表查询也带出新列(列顺序与 scanTask 对齐)
	list, err := db.ListTasks(0)
	if err != nil || len(list) != 2 || list[0].MasterFile != mf {
		t.Fatalf("list master_file: %+v err=%v", list, err)
	}
	db.Close()

	// 幂等:重开不报错(duplicate column 容忍),数据与版本不变
	db2, err := OpenTaskDB(p)
	if err != nil {
		t.Fatalf("迁移后重开失败: %v", err)
	}
	defer db2.Close()
	tk3, err := db2.GetTask(id)
	if err != nil || tk3.MasterFile != mf {
		t.Fatalf("重开后 master_file 应保留: %+v err=%v", tk3, err)
	}
	var ver int
	if err := db2.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != SchemaVersion {
		t.Fatalf("user_version 应为 %d: %d err=%v", SchemaVersion, ver, err)
	}
}
