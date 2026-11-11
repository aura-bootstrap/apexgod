package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseTaskMode(t *testing.T) {
	for _, test := range []struct {
		input string
		want  TaskMode
		ok    bool
	}{
		{"", TaskModeStandard, true},
		{"standard", TaskModeStandard, true},
		{"highlight", TaskModeHighlight, true},
		{"Standard", "", false},
		{"HIGHLIGHT", "", false},
		{" standard", "", false},
		{"unknown", "", false},
	} {
		got, err := ParseTaskMode(test.input)
		if (err == nil) != test.ok || got != test.want {
			t.Errorf("ParseTaskMode(%q)=(%q,%v), want (%q,ok=%v)", test.input, got, err, test.want, test.ok)
		}
	}
}

func TestTaskModeCRUDAndPlannedTotal(t *testing.T) {
	db := openTestDB(t)
	standardID, err := db.CreateTask(&Task{Name: "旧式普通", Target: 10})
	if err != nil {
		t.Fatal(err)
	}
	highlightID, err := db.CreateTask(&Task{Name: "高光", Mode: TaskModeHighlight, Target: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetPlannedTotal(highlightID, 0); err != nil {
		t.Fatal(err)
	}
	standard, err := db.GetTask(standardID)
	if err != nil || standard.Mode != TaskModeStandard || standard.PlannedTotal != nil || standard.Target != 10 {
		t.Fatalf("普通投影: %+v err=%v", standard, err)
	}
	highlight, err := db.GetTask(highlightID)
	if err != nil || highlight.Mode != TaskModeHighlight || highlight.PlannedTotal == nil || *highlight.PlannedTotal != 0 || highlight.Target != 10 {
		t.Fatalf("高光投影: %+v err=%v", highlight, err)
	}
	list, err := db.ListTasks(0)
	if err != nil || len(list) != 2 || list[0].Mode != TaskModeHighlight || list[1].Mode != TaskModeStandard {
		t.Fatalf("混合列表: %+v err=%v", list, err)
	}
	if err := db.SetPlannedTotal(highlightID, 3); err != nil {
		t.Fatal(err)
	}
	highlight, _ = db.GetTask(highlightID)
	if highlight.PlannedTotal == nil || *highlight.PlannedTotal != 3 || highlight.Target != 10 {
		t.Fatalf("实际计划数应独立更新: %+v", highlight)
	}
	if err := db.SetPlannedTotal(highlightID, -1); err == nil {
		t.Fatal("负计划数应被拒绝")
	}
}

func TestMigrateV3PreservesRowsAndAddsHighlightColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE tasks(
	  id INTEGER PRIMARY KEY AUTOINCREMENT,
	  name TEXT NOT NULL DEFAULT '', src_dir TEXT NOT NULL DEFAULT '',
	  episode_regex TEXT NOT NULL DEFAULT '', episode_files TEXT NOT NULL DEFAULT '',
	  master_file TEXT NOT NULL DEFAULT '', out_dir TEXT NOT NULL DEFAULT '', out_name TEXT NOT NULL DEFAULT '',
	  params_json TEXT NOT NULL DEFAULT '', param_version INTEGER NOT NULL DEFAULT 0,
	  band INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'created',
	  target INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0,
	  created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0,
	  finished_at INTEGER NOT NULL DEFAULT 0, workdir TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE version_stats(
	  id INTEGER PRIMARY KEY AUTOINCREMENT, task_id INTEGER NOT NULL, seq INTEGER NOT NULL DEFAULT 0,
	  codec TEXT NOT NULL DEFAULT '', version_workers INTEGER NOT NULL DEFAULT 0,
	  decoder_threads INTEGER NOT NULL DEFAULT 0, filter_threads INTEGER NOT NULL DEFAULT 0,
	  filter_complex_threads INTEGER NOT NULL DEFAULT 0, encoder_threads INTEGER NOT NULL DEFAULT 0,
	  target_sec INTEGER NOT NULL DEFAULT 0, elapsed_ms INTEGER NOT NULL DEFAULT 0,
	  ok INTEGER NOT NULL DEFAULT 0, finished_at INTEGER NOT NULL DEFAULT 0
	);
	PRAGMA user_version=3;`)
	if err != nil {
		t.Fatal(err)
	}
	params := `{"project":"旧项目","episode_files":["第1集.mp4"],"versions_per_process":8}`
	if _, err := raw.Exec(`INSERT INTO tasks(name,src_dir,episode_regex,params_json,param_version,band,status,target,done,failed,created_at,started_at,workdir)
		VALUES('旧任务','W:\\src','^第(\\d+)集',?,4,0,'stopped',8,2,1,123,456,'W:\\work')`, params); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO version_stats(task_id,seq,codec,version_workers,target_sec,elapsed_ms,ok,finished_at)
		VALUES(1,2,'libx264',3,600,1234,1,789)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := OpenTaskDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	tk, err := db.GetTask(1)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Mode != TaskModeStandard {
		t.Errorf("旧任务模式 = %q", tk.Mode)
	}
	if tk.PlannedTotal != nil {
		t.Errorf("旧任务计划数 = %v", *tk.PlannedTotal)
	}
	if tk.ParamsJSON != params {
		t.Errorf("旧任务快照被改写:\n got %s\nwant %s", tk.ParamsJSON, params)
	}
	if tk.ParamVersion != 4 || tk.Target != 8 || tk.Done != 2 || tk.Failed != 1 || tk.WorkDir != `W:\\work` {
		t.Errorf("旧任务字段被改写: %+v", tk)
	}
	stats, err := db.ThroughputByShape(1)
	if err != nil || len(stats) != 1 || stats[0].Samples != 1 || stats[0].VersionWorkers != 3 {
		t.Fatalf("版本状态未保留: %+v err=%v", stats, err)
	}
	db.Close()
	reopened, err := OpenTaskDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, _ := reopened.GetTask(1)
	if !reflect.DeepEqual(tk, after) {
		t.Fatalf("重开数据变化:\nbefore=%+v\nafter=%+v", tk, after)
	}
}

func TestUpdateParamsJSONAtomicContract(t *testing.T) {
	db := openTestDB(t)
	id, err := db.CreateTask(&Task{Name: "高光", Mode: TaskModeHighlight, ParamsJSON: `{"task_mode":"highlight"}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateParamsJSON(id, `{bad`); err == nil {
		t.Fatal("非法快照应失败")
	}
	tk, _ := db.GetTask(id)
	if tk.ParamsJSON != `{"task_mode":"highlight"}` {
		t.Fatalf("失败留下半份快照: %s", tk.ParamsJSON)
	}
	next := `{"task_mode":"highlight","highlight_execution":{"config_ref":{"track":"traditional"}}}`
	if err := db.UpdateParamsJSON(id, next); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(tk)
	tk, _ = db.GetTask(id)
	if tk.ParamsJSON != next || !json.Valid(encoded) {
		t.Fatalf("完整快照未原子替换: %+v", tk)
	}
}
