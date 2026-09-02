package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// 任务状态枚举。
const (
	TaskCreated = "created"
	TaskQueued  = "queued" // 已入队,等待引擎空闲自动调度
	TaskRunning = "running"
	TaskDone    = "done"
	TaskFailed  = "failed"
	TaskStopped = "stopped" // 手动暂停/停止:不随队列自动运行
)

// Task 一个切片任务:项目信息(目录/剧集/命名) + 参数快照 + 运行状态。
type Task struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	SrcDir       string `json:"src_dir"`
	EpisodeRegex string `json:"episode_regex"`
	EpisodeFiles string `json:"episode_files"` // JSON 数组,空=正则模式
	OutDir       string `json:"out_dir"`
	OutName      string `json:"out_name"`
	ParamsJSON   string `json:"params_json"`
	Status       string `json:"status"`
	Target       int    `json:"target"`
	Done         int    `json:"done"`
	Failed       int    `json:"failed"`
	CreatedAt    int64  `json:"created_at"`
	StartedAt    int64  `json:"started_at"`
	FinishedAt   int64  `json:"finished_at"`
	WorkDir      string `json:"workdir"`
}

// TaskDB 任务存储(SQLite)。
type TaskDB struct {
	db *sql.DB
}

const taskSchemaV1 = `
CREATE TABLE IF NOT EXISTS tasks(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL DEFAULT '',
  src_dir TEXT NOT NULL DEFAULT '',
  episode_regex TEXT NOT NULL DEFAULT '',
  episode_files TEXT NOT NULL DEFAULT '',
  out_dir TEXT NOT NULL DEFAULT '',
  out_name TEXT NOT NULL DEFAULT '',
  params_json TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'created',
  target INTEGER NOT NULL DEFAULT 0,
  done INTEGER NOT NULL DEFAULT 0,
  failed INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  workdir TEXT NOT NULL DEFAULT ''
);
PRAGMA user_version = 1;
`

// kvSchema 通用键值表(ffmpeg 连接记忆等引擎级小状态;幂等建表,不动 user_version)。
const kvSchema = `
CREATE TABLE IF NOT EXISTS kv(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL DEFAULT ''
);
`

// OpenTaskDB 打开(不存在则创建)任务库并幂等建表。
func OpenTaskDB(path string) (*TaskDB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者
	for _, schema := range []string{taskSchemaV1, kvSchema} {
		if _, err := db.Exec(schema); err != nil {
			db.Close()
			return nil, fmt.Errorf("建表失败: %v", err)
		}
	}
	return &TaskDB{db: db}, nil
}

func (b *TaskDB) Close() error { return b.db.Close() }

// SetKV 写入/覆盖一个键值(引擎级小状态落库,如 ffmpeg 连接记忆)。
func (b *TaskDB) SetKV(key, value string) error {
	_, err := b.db.Exec(`INSERT INTO kv(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// GetKV 读取键值;键不存在返回 ("", nil)。
func (b *TaskDB) GetKV(key string) (string, error) {
	var v string
	err := b.db.QueryRow(`SELECT value FROM kv WHERE key=?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

// CreateTask 写入任务(含快照),返回自增 id。
func (b *TaskDB) CreateTask(tk *Task) (int64, error) {
	if tk.CreatedAt == 0 {
		tk.CreatedAt = time.Now().Unix()
	}
	if tk.Status == "" {
		tk.Status = TaskCreated
	}
	res, err := b.db.Exec(
		`INSERT INTO tasks(name, src_dir, episode_regex, episode_files, out_dir, out_name, params_json, status, target, done, failed, created_at, started_at, finished_at, workdir)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		tk.Name, tk.SrcDir, tk.EpisodeRegex, tk.EpisodeFiles, tk.OutDir, tk.OutName,
		tk.ParamsJSON, tk.Status, tk.Target, tk.Done, tk.Failed,
		tk.CreatedAt, tk.StartedAt, tk.FinishedAt, tk.WorkDir)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func scanTask(row interface{ Scan(...any) error }) (*Task, error) {
	var tk Task
	err := row.Scan(&tk.ID, &tk.Name, &tk.SrcDir, &tk.EpisodeRegex, &tk.EpisodeFiles,
		&tk.OutDir, &tk.OutName, &tk.ParamsJSON, &tk.Status, &tk.Target, &tk.Done,
		&tk.Failed, &tk.CreatedAt, &tk.StartedAt, &tk.FinishedAt, &tk.WorkDir)
	if err != nil {
		return nil, err
	}
	return &tk, nil
}

const taskCols = `id, name, src_dir, episode_regex, episode_files, out_dir, out_name, params_json, status, target, done, failed, created_at, started_at, finished_at, workdir`

// GetTask 按 id 查询。
func (b *TaskDB) GetTask(id int64) (*Task, error) {
	return scanTask(b.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id=?`, id))
}

// LatestTask 最近一次运行的任务(started_at 最大);从未有运行返回 (nil, nil)。
func (b *TaskDB) LatestTask() (*Task, error) {
	tk, err := scanTask(b.db.QueryRow(
		`SELECT `+taskCols+` FROM tasks WHERE started_at>0 ORDER BY started_at DESC, id DESC LIMIT 1`))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return tk, err
}

// ListTasks 列表(id 倒序,limit<=0 全部)。
func (b *TaskDB) ListTasks(limit int) ([]Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks ORDER BY id DESC`
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = b.db.Query(q+` LIMIT ?`, limit)
	} else {
		rows, err = b.db.Query(q)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		tk, err := scanTask(rows)
		if err != nil {
			return out, err
		}
		out = append(out, *tk)
	}
	return out, rows.Err()
}

// NextQueued 取队列中最先入队的任务(id 升序,即先入队先跑);空队列返回 (nil, nil)。
func (b *TaskDB) NextQueued() (*Task, error) {
	tk, err := scanTask(b.db.QueryRow(
		`SELECT `+taskCols+` FROM tasks WHERE status=? ORDER BY id ASC LIMIT 1`, TaskQueued))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return tk, err
}

// ---- 窗口化分页(任务页滚动加载:内存窗口 ≤100,上下滚动按需从库拉取)----

// CountTasks 任务总数。
func (b *TaskDB) CountTasks() (int, error) {
	var n int
	err := b.db.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n)
	return n, err
}

// ListTasksBefore 向下翻(更旧):id < beforeID 的任务,id 倒序,至多 limit 条。
// beforeID<=0 时从最新开始(等价列表头)。
func (b *TaskDB) ListTasksBefore(beforeID int64, limit int) ([]Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks`
	args := []any{}
	if beforeID > 0 {
		q += ` WHERE id < ?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	return b.queryTasks(q, args...)
}

// ListTasksAfter 向上翻(更新):id > afterID 的任务,按 id 倒序返回,至多 limit 条。
// (库内按 id 升序取最近的 limit 条,再倒序,保证返回的是"紧挨窗口顶的更新任务")
func (b *TaskDB) ListTasksAfter(afterID int64, limit int) ([]Task, error) {
	rows, err := b.queryTasks(
		`SELECT `+taskCols+` FROM tasks WHERE id > ? ORDER BY id ASC LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// HasTasksBefore/HasTasksAfter 报告窗口外对应方向是否还有任务(边缘指示器用)。
func (b *TaskDB) HasTasksBefore(id int64) (bool, error) {
	return b.existsWhere(`id < ?`, id)
}

func (b *TaskDB) HasTasksAfter(id int64) (bool, error) {
	return b.existsWhere(`id > ?`, id)
}

func (b *TaskDB) existsWhere(where string, arg int64) (bool, error) {
	var n int
	err := b.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE `+where, arg).Scan(&n)
	return n > 0, err
}

func (b *TaskDB) queryTasks(q string, args ...any) ([]Task, error) {
	rows, err := b.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		tk, err := scanTask(rows)
		if err != nil {
			return out, err
		}
		out = append(out, *tk)
	}
	return out, rows.Err()
}

// ListQueued 全部排队任务(id 升序)。
func (b *TaskDB) ListQueued() ([]Task, error) {
	rows, err := b.db.Query(
		`SELECT `+taskCols+` FROM tasks WHERE status=? ORDER BY id ASC`, TaskQueued)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		tk, err := scanTask(rows)
		if err != nil {
			return out, err
		}
		out = append(out, *tk)
	}
	return out, rows.Err()
}

// ResetStale 启动时把遗留的 running/queued 重置为 stopped
// (引擎重启即流水线清空,不自动恢复运行;返回重置行数)。
func (b *TaskDB) ResetStale() (int64, error) {
	res, err := b.db.Exec(`UPDATE tasks SET status=? WHERE status IN (?,?)`,
		TaskStopped, TaskRunning, TaskQueued)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetStatus 更新状态(done/failed/stopped 时写 finished_at,running 时写 started_at)。
func (b *TaskDB) SetStatus(id int64, status string) error {
	now := time.Now().Unix()
	switch status {
	case TaskDone, TaskFailed, TaskStopped:
		_, err := b.db.Exec(`UPDATE tasks SET status=?, finished_at=? WHERE id=?`, status, now, id)
		return err
	case TaskRunning:
		_, err := b.db.Exec(`UPDATE tasks SET status=?, started_at=? WHERE id=?`, status, now, id)
		return err
	}
	_, err := b.db.Exec(`UPDATE tasks SET status=? WHERE id=?`, status, id)
	return err
}

// AddCounts 累加完成/失败计数。
func (b *TaskDB) AddCounts(id int64, done, failed int) error {
	_, err := b.db.Exec(`UPDATE tasks SET done=done+?, failed=failed+? WHERE id=?`, done, failed, id)
	return err
}

// DeleteTask 删除任务行(工作区目录由调用方删除)。
func (b *TaskDB) DeleteTask(id int64) error {
	_, err := b.db.Exec(`DELETE FROM tasks WHERE id=?`, id)
	return err
}

// UpdateWorkDir 回填任务工作区路径(建行后才知道自增 id)。
func (b *TaskDB) UpdateWorkDir(id int64, dir string) error {
	_, err := b.db.Exec(`UPDATE tasks SET workdir=? WHERE id=?`, dir, id)
	return err
}
