package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseTaskModeCompatibility(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  TaskMode
		ok    bool
	}{
		{"", TaskModeStandard, true},
		{"standard", TaskModeStandard, true},
		{"highlight", TaskModeHighlight, true},
		{"   ", "", false},
		{" STANDARD ", "", false},
		{"HIGHLIGHT", "", false},
		{"HighLight", "", false},
		{" highlight ", "", false},
		{"ai", "", false},
		{"crop", "", false},
	} {
		got, err := ParseTaskMode(tc.input)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ParseTaskMode(%q) = %q, %v; want %q, ok=%v", tc.input, got, err, tc.want, tc.ok)
		}
	}
}

func TestTaskModeJSONDefaultsOldRecords(t *testing.T) {
	var task Task
	if err := json.Unmarshal([]byte(`{"id":1,"name":"old"}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.Mode != TaskModeStandard {
		t.Fatalf("old mode = %q", task.Mode)
	}
	if err := json.Unmarshal([]byte(`{"task_mode":""}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.Mode != TaskModeStandard {
		t.Fatalf("empty mode = %q", task.Mode)
	}
	if err := json.Unmarshal([]byte(`{"task_mode":"invalid"}`), &task); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestMigrateV4ToV5PreservesTaskAndModeCRUD(t *testing.T) {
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
	  target INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0,
	  failed INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
	  started_at INTEGER NOT NULL DEFAULT 0, finished_at INTEGER NOT NULL DEFAULT 0,
	  workdir TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE kv(key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '');
	PRAGMA user_version = 4;`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO tasks(name,src_dir,episode_regex,episode_files,master_file,out_dir,out_name,params_json,param_version,band,status,target,done,failed,created_at,started_at,finished_at,workdir)
	  VALUES('旧任务','D:\src','第([0-9]+)集','["a.mp4"]','D:\master.mp4','D:\out','old-{seq}.mp4','{"unchanged":true}',7,0,'stopped',12,3,1,11,12,13,'D:\work')`); err != nil {
		t.Fatal(err)
	}
	if err = raw.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := OpenTaskDB(path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := db.GetTask(1)
	if err != nil {
		t.Fatal(err)
	}
	if old.Mode != TaskModeStandard || old.ParamsJSON != `{"unchanged":true}` || old.ParamVersion != 7 || old.MasterFile != `D:\master.mp4` || old.Target != 12 || old.Done != 3 || old.Failed != 1 || old.WorkDir != `D:\work` {
		t.Fatalf("v4 row changed: %+v", old)
	}
	id, err := db.CreateTask(&Task{Name: "高光", Mode: TaskModeHighlight, Target: 4})
	if err != nil {
		t.Fatal(err)
	}
	highlight, err := db.GetTask(id)
	if err != nil || highlight.Mode != TaskModeHighlight {
		t.Fatalf("highlight CRUD: %+v, %v", highlight, err)
	}
	list, err := db.ListTasks(0)
	if err != nil || len(list) != 2 || list[0].Mode != TaskModeHighlight || list[1].Mode != TaskModeStandard {
		t.Fatalf("mixed list: %+v, %v", list, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenTaskDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, err := reopened.GetTask(1)
	if err != nil || !reflect.DeepEqual(old, after) {
		t.Fatalf("reopen changed old task:\nbefore=%+v\nafter=%+v\nerr=%v", old, after, err)
	}
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 6 {
		t.Fatalf("version=%d err=%v", version, err)
	}
}

func TestActualPlanTotalIndependentFromTarget(t *testing.T) {
	db := openTestDB(t)
	id, err := db.CreateTask(&Task{Mode: TaskModeHighlight, Target: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, total := range []int{3, 0} {
		if err := db.SetActualPlanTotal(id, total); err != nil {
			t.Fatal(err)
		}
		task, err := db.GetTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Target != 10 || task.ActualPlanTotal == nil || *task.ActualPlanTotal != total {
			t.Fatalf("target=%d actual=%v, want target=10 actual=%d", task.Target, task.ActualPlanTotal, total)
		}
	}
	if err := db.SetActualPlanTotal(id, -1); err == nil {
		t.Fatal("negative plan accepted")
	}
}

func TestCorruptedTaskModeColumnFailsQueries(t *testing.T) {
	db := openTestDB(t)
	id, err := db.CreateTask(&Task{Mode: TaskModeStandard, Target: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateTask(&Task{Mode: TaskMode("ai")}); err == nil {
		t.Fatal("CreateTask accepted unknown mode")
	}
	if _, err := db.db.Exec(`UPDATE tasks SET task_mode='ai' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetTask(id); err == nil {
		t.Fatal("GetTask accepted corrupted mode column")
	}
	if _, err := db.ListTasks(0); err == nil {
		t.Fatal("ListTasks accepted corrupted mode column")
	}
}
