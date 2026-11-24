package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// 任务状态枚举。
const (
	TaskCreated = "created"
	TaskQueued  = "queued" // 已入队,等待引擎空闲自动调度
	TaskRunning = "running"
	TaskDone    = "done"
	TaskPartial = "partial" // 部分完成:有可用成片,但素材耗尽仍未达到目标
	TaskFailed  = "failed"
	TaskStopped = "stopped" // 手动暂停/停止:不随队列自动运行
)

// Task 一个切片任务:项目信息(目录/剧集/命名) + 参数快照 + 运行状态。
// ParamVersion/Band 为授权码维度(schema v2):快照 params_json 不含三组秘方,
// 续跑须重新 verify-task 拿当前参数包;Band=生成任务是否带色带(旧行迁移补默认 true)。
type Task struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	SrcDir       string   `json:"src_dir"`
	EpisodeRegex string   `json:"episode_regex"`
	EpisodeFiles string   `json:"episode_files"` // JSON 数组,空=正则模式
	MasterFile   string   `json:"master_file"`   // 自定义母版路径(空=引擎拼接模式)
	OutDir       string   `json:"out_dir"`
	OutName      string   `json:"out_name"`
	ParamsJSON   string   `json:"params_json"`
	ParamVersion int64    `json:"param_version"` // 任务创建时的最新配置历史版本(0=无历史,续跑比对用)
	Band         bool     `json:"band"`          // 是否带色带(v1 旧行迁移默认 true)
	Status       string   `json:"status"`
	Target       int      `json:"target"`
	Done         int      `json:"done"`
	Failed       int      `json:"failed"`
	CreatedAt    int64    `json:"created_at"`
	StartedAt    int64    `json:"started_at"`
	FinishedAt   int64    `json:"finished_at"`
	WorkDir      string   `json:"workdir"`
	Mode         TaskMode `json:"task_mode"`
	PlannedTotal *int     `json:"planned_total,omitempty"` // 高光目录实际计划数；nil=沿用 Target，0=合法零产出
}

// TaskDB 任务存储(SQLite)。
type TaskDB struct {
	db *sql.DB
}

// taskSchema 建表(v2 形态,含 param_version/band)。
// ⚠️ user_version 不在此处写:见 OpenTaskDB 的迁移逻辑(v1 库走 ALTER TABLE 补列)。
const taskSchema = `
CREATE TABLE IF NOT EXISTS tasks(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL DEFAULT '',
  src_dir TEXT NOT NULL DEFAULT '',
  episode_regex TEXT NOT NULL DEFAULT '',
  episode_files TEXT NOT NULL DEFAULT '',
  master_file TEXT NOT NULL DEFAULT '',
  out_dir TEXT NOT NULL DEFAULT '',
  out_name TEXT NOT NULL DEFAULT '',
  params_json TEXT NOT NULL DEFAULT '',
  param_version INTEGER NOT NULL DEFAULT 0,
  band INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'created',
  target INTEGER NOT NULL DEFAULT 0,
  done INTEGER NOT NULL DEFAULT 0,
  failed INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  workdir TEXT NOT NULL DEFAULT '',
  task_mode TEXT NOT NULL DEFAULT 'standard',
  planned_total INTEGER
);
`

// kvSchema 通用键值表(ffmpeg 连接记忆等引擎级小状态;幂等建表,不动 user_version)。
const kvSchema = `
CREATE TABLE IF NOT EXISTS kv(
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL DEFAULT ''
);
`

// configHistSchema 配置历史表(schema v3):配置每次成功落盘写一条(version 自增+时间戳+全量 payload),
// 供前端侧边栏「版本管理」列表与回滚;保留上限见 configHistKeep。
const configHistSchema = `
CREATE TABLE IF NOT EXISTS config_history(
  version INTEGER PRIMARY KEY AUTOINCREMENT,
  saved_at INTEGER NOT NULL,
  payload TEXT NOT NULL
);
`

// OpenTaskDB 打开(不存在则创建)任务库并幂等建表;
// v1 旧库迁移到 v2:补 param_version/band 两列(旧行 band 默认 1=带色带);
// v3:新增 config_history 表(CREATE IF NOT EXISTS 幂等补表,旧库仅 bump 版本);
// v4:tasks 补 master_file 列(自定义母版,旧行默认空=拼接模式);
// v5:tasks 补 task_mode 列(旧行默认 standard,不改写其他字段或参数快照);
// v6:新增 param_locks 表(本地参数库锁定线,只读快照;CREATE IF NOT EXISTS 幂等补表);
// v7:tasks 补 planned_total 列,旧 kv 侧表(task_actual_plan_total:*)回填后清除。
func OpenTaskDB(path string) (*TaskDB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者
	// 先读版本再建表:CREATE IF NOT EXISTS 对旧库是 no-op,对新库直接建 v2 形态
	var ver int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil {
		db.Close()
		return nil, fmt.Errorf("读取 schema 版本失败: %v", err)
	}
	for _, schema := range []string{taskSchema, kvSchema, configHistSchema, paramLockSchema} {
		if _, err := db.Exec(schema); err != nil {
			db.Close()
			return nil, fmt.Errorf("建表失败: %v", err)
		}
	}
	if ver == 1 {
		// v1→v2:补两列;"duplicate column" 容忍(迁移中断重跑幂等)
		for _, col := range []string{
			`ALTER TABLE tasks ADD COLUMN param_version INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE tasks ADD COLUMN band INTEGER NOT NULL DEFAULT 1`,
		} {
			if _, err := db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
				db.Close()
				return nil, fmt.Errorf("任务库迁移 v1→v2 失败: %v", err)
			}
		}
	}
	if ver > 0 && ver < 4 {
		// v2/v3→v4:补 master_file 列;"duplicate column" 容忍(迁移中断重跑幂等)
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN master_file TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v4 失败: %v", err)
		}
	}
	if ver > 0 && ver < 5 {
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN task_mode TEXT NOT NULL DEFAULT 'standard'`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v5 失败: %v", err)
		}
	}
	if ver > 0 && ver < 7 {
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN planned_total INTEGER`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v7 失败: %v", err)
		}
		// 旧库计划数存 kv 侧表:逐键回填到列,再清除侧表键(幂等:重跑时键已不存在)。
		rows, err := db.Query(`SELECT key, value FROM kv WHERE key LIKE 'task_actual_plan_total:%'`)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v7 读取旧计划数失败: %v", err)
		}
		type planKV struct {
			id    int64
			total int
		}
		var plans []planKV
		for rows.Next() {
			var key, value string
			if err := rows.Scan(&key, &value); err != nil {
				rows.Close()
				db.Close()
				return nil, fmt.Errorf("任务库迁移 →v7 扫描旧计划数失败: %v", err)
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(key, "task_actual_plan_total:"), 10, 64)
			if err != nil {
				continue
			}
			total, err := strconv.Atoi(value)
			if err != nil || total < 0 {
				continue
			}
			plans = append(plans, planKV{id: id, total: total})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v7 遍历旧计划数失败: %v", err)
		}
		for _, p := range plans {
			if _, err := db.Exec(`UPDATE tasks SET planned_total=? WHERE id=? AND planned_total IS NULL`, p.total, p.id); err != nil {
				db.Close()
				return nil, fmt.Errorf("任务库迁移 →v7 回填计划数失败: %v", err)
			}
		}
		if _, err := db.Exec(`DELETE FROM kv WHERE key LIKE 'task_actual_plan_total:%'`); err != nil {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v7 清除旧计划数键失败: %v", err)
		}
	}
	if ver < 7 {
		if _, err := db.Exec(`PRAGMA user_version = 7`); err != nil {
			db.Close()
			return nil, fmt.Errorf("写 schema 版本失败: %v", err)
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
	mode, err := ParseTaskMode(string(tk.Mode))
	if err != nil {
		return 0, err
	}
	tk.Mode = mode
	res, err := b.db.Exec(
		`INSERT INTO tasks(name, src_dir, episode_regex, episode_files, master_file, out_dir, out_name, params_json, param_version, band, status, target, done, failed, created_at, started_at, finished_at, workdir, task_mode, planned_total)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		tk.Name, tk.SrcDir, tk.EpisodeRegex, tk.EpisodeFiles, tk.MasterFile, tk.OutDir, tk.OutName,
		tk.ParamsJSON, tk.ParamVersion, boolInt(tk.Band), tk.Status, tk.Target, tk.Done, tk.Failed,
		tk.CreatedAt, tk.StartedAt, tk.FinishedAt, tk.WorkDir, tk.Mode, tk.PlannedTotal)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func scanTask(row interface{ Scan(...any) error }) (*Task, error) {
	var tk Task
	var band int
	var mode string
	var planned sql.NullInt64
	err := row.Scan(&tk.ID, &tk.Name, &tk.SrcDir, &tk.EpisodeRegex, &tk.EpisodeFiles,
		&tk.MasterFile, &tk.OutDir, &tk.OutName, &tk.ParamsJSON, &tk.ParamVersion, &band, &tk.Status,
		&tk.Target, &tk.Done, &tk.Failed, &tk.CreatedAt, &tk.StartedAt, &tk.FinishedAt, &tk.WorkDir,
		&mode, &planned)
	if err != nil {
		return nil, err
	}
	tk.Band = band != 0
	tk.Mode, err = ParseTaskMode(mode)
	if err != nil {
		return nil, err
	}
	if planned.Valid {
		value := int(planned.Int64)
		tk.PlannedTotal = &value
	}
	return &tk, nil
}

const taskCols = `id, name, src_dir, episode_regex, episode_files, master_file, out_dir, out_name, params_json, param_version, band, status, target, done, failed, created_at, started_at, finished_at, workdir, task_mode, planned_total`

// GetTask 按 id 查询。
func (b *TaskDB) GetTask(id int64) (*Task, error) {
	return scanTask(b.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id=?`, id))
}

// LatestTask 最近一次运行的任务(started_at 最大);从未有运行返回 (nil, nil)。
func (b *TaskDB) LatestTask() (*Task, error) {
	tk, err := scanTask(b.db.QueryRow(
		`SELECT ` + taskCols + ` FROM tasks WHERE started_at>0 ORDER BY started_at DESC, id DESC LIMIT 1`))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return tk, nil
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
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// NextQueued 取队列中最先入队的任务(id 升序,即先入队先跑);空队列返回 (nil, nil)。
func (b *TaskDB) NextQueued() (*Task, error) {
	tk, err := scanTask(b.db.QueryRow(
		`SELECT `+taskCols+` FROM tasks WHERE status=? ORDER BY id ASC LIMIT 1`, TaskQueued))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return tk, nil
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
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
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
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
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
	case TaskDone, TaskPartial, TaskFailed, TaskStopped:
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

// SetPlannedTotal 固化高光目录实际计划数，不改变 Target 的创建上限语义。
func (b *TaskDB) SetPlannedTotal(id int64, total int) error {
	if total < 0 {
		return fmt.Errorf("实际计划数不得为负数")
	}
	_, err := b.db.Exec(`UPDATE tasks SET planned_total=? WHERE id=?`, total, id)
	return err
}

// configHistKeep 配置历史保留上限(超出裁掉最旧,防无限增长)。
const configHistKeep = 50

// ConfigHistEntry 配置历史索引条目(前端侧边栏「版本管理」列表用,不含 payload)。
type ConfigHistEntry struct {
	Version int64 `json:"version"`
	SavedAt int64 `json:"saved_at"`
}

// AddConfigHistory 配置成功落盘后写一条历史(version 自增),并裁剪保留最近 configHistKeep 条。
func (b *TaskDB) AddConfigHistory(payload string) (int64, error) {
	res, err := b.db.Exec(`INSERT INTO config_history(saved_at,payload) VALUES(?,?)`, time.Now().Unix(), payload)
	if err != nil {
		return 0, err
	}
	v, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := b.db.Exec(`DELETE FROM config_history WHERE version <= ?`, v-configHistKeep); err != nil {
		return 0, err
	}
	return v, nil
}

// ListConfigHistory 配置历史列表(新→旧)。
func (b *TaskDB) ListConfigHistory() ([]ConfigHistEntry, error) {
	rows, err := b.db.Query(`SELECT version, saved_at FROM config_history ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConfigHistEntry{}
	for rows.Next() {
		var e ConfigHistEntry
		if err := rows.Scan(&e.Version, &e.SavedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetConfigHistory 取单条历史 payload;不存在返回 ok=false。
func (b *TaskDB) GetConfigHistory(version int64) (string, bool, error) {
	var payload string
	err := b.db.QueryRow(`SELECT payload FROM config_history WHERE version=?`, version).Scan(&payload)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return payload, true, nil
}

// LatestConfigVersion 最新配置历史版本;无历史返回 0(不参与快照新旧比对)。
func (b *TaskDB) LatestConfigVersion() (int64, error) {
	var v int64
	err := b.db.QueryRow(`SELECT version FROM config_history ORDER BY version DESC LIMIT 1`).Scan(&v)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return v, err
}
