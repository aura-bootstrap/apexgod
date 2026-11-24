package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// TaskMode 任务级切片模式。旧请求、旧行和空值一律解释为普通切片。
type TaskMode string

const (
	TaskModeStandard  TaskMode = "standard"
	TaskModeHighlight TaskMode = "highlight"
)

// ParseTaskMode 解析外部任务模式；大小写不做隐式转换，未知值明确拒绝。
func ParseTaskMode(value string) (TaskMode, error) {
	if value == "" {
		return TaskModeStandard, nil
	}
	mode := TaskMode(value)
	switch mode {
	case TaskModeStandard, TaskModeHighlight:
		return mode, nil
	default:
		return "", fmt.Errorf("未知任务模式 %q", value)
	}
}

func (m TaskMode) String() string {
	if m == "" {
		return string(TaskModeStandard)
	}
	return string(m)
}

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
// 快照 params_json 不含三组秘方,续跑须重新 verify-task 拿当前参数包;
// ParamVersion=任务创建时的本地配置历史版本(0=无历史,续跑比对用);Band=生成任务是否带色带(旧行迁移补默认 true)。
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

// configHistSchema 配置历史表(schema v5):配置每次成功落盘写一条(version 自增+时间戳+
// 本地投影 payload),供前端「版本管理」列表/单看/对比/回滚;保留上限见 configHistKeep。
// payload 只含本地投影(可见配置),绝不含秘方域(master/dedup/encoding/spec/concurrency)。
const configHistSchema = `
CREATE TABLE IF NOT EXISTS config_history(
  version INTEGER PRIMARY KEY AUTOINCREMENT,
  saved_at INTEGER NOT NULL,
  payload TEXT NOT NULL
);
`

// SchemaVersion 任务库当前 schema 版本(PRAGMA user_version 的目标值)。
// 迁移逻辑与测试共用此常量,避免版本号散落在多处。
const SchemaVersion = 6

// versionStatsSchema 版本级出片耗时(幂等建表)。
// 用途:自动并发策略此前靠拍脑袋的成本常数估算"派几路最快",这里落下每个版本的
// 真实耗时与当时的并发/编码参数,才能回答"这台机器 3 路还是 5 路吞吐更高"。
// 只存性能数据,不含任何配置秘方(码率/滤镜参数一律不入表)。
const versionStatsSchema = `
CREATE TABLE IF NOT EXISTS version_stats(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id INTEGER NOT NULL,
  seq INTEGER NOT NULL DEFAULT 0,
  codec TEXT NOT NULL DEFAULT '',
  version_workers INTEGER NOT NULL DEFAULT 0,
  decoder_threads INTEGER NOT NULL DEFAULT 0,
  filter_threads INTEGER NOT NULL DEFAULT 0,
  filter_complex_threads INTEGER NOT NULL DEFAULT 0,
  encoder_threads INTEGER NOT NULL DEFAULT 0,
  target_sec INTEGER NOT NULL DEFAULT 0,
  elapsed_ms INTEGER NOT NULL DEFAULT 0,
  ok INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_version_stats_shape
  ON version_stats(codec, version_workers, ok);
`

// OpenTaskDB 打开(不存在则创建)任务库并幂等建表;
// v1 旧库迁移到 v2:补 param_version/band 两列(旧行 band 默认 1=带色带);
// v3:tasks 补 master_file 列(自定义母版,旧行默认空=拼接模式);
// v4:新增 version_stats 表(版本级出片耗时);
// v5:新增 config_history 表(本地配置版本历史);建表即迁移,无需 ALTER;
// v6:tasks 补 task_mode/planned_total，旧行缺省普通切片且实际计划数未知。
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
	for _, schema := range []string{taskSchema, kvSchema, versionStatsSchema, configHistSchema} {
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
	if ver > 0 && ver < 3 {
		// v2→v3:补 master_file 列;"duplicate column" 容忍(迁移中断重跑幂等)
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN master_file TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("任务库迁移 →v3 失败: %v", err)
		}
	}
	if ver > 0 && ver < 6 {
		for _, col := range []string{
			`ALTER TABLE tasks ADD COLUMN task_mode TEXT NOT NULL DEFAULT 'standard'`,
			`ALTER TABLE tasks ADD COLUMN planned_total INTEGER`,
		} {
			if _, err := db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column") {
				db.Close()
				return nil, fmt.Errorf("任务库迁移 →v6 失败: %v", err)
			}
		}
	}
	if ver < SchemaVersion {
		// v4 新增 version_stats、v5 新增 config_history(建表语句均已幂等执行),仅记版本
		// PRAGMA 不支持参数绑定,用常量拼接
		if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion)); err != nil {
			db.Close()
			return nil, fmt.Errorf("写 schema 版本失败: %v", err)
		}
	}
	return &TaskDB{db: db}, nil
}

func (b *TaskDB) Close() error { return b.db.Close() }

// VersionStat 一个版本的出片耗时与当时的并发/编码形态。
type VersionStat struct {
	TaskID               int64
	Seq                  int
	Codec                string
	VersionWorkers       int
	DecoderThreads       int
	FilterThreads        int
	FilterComplexThreads int
	EncoderThreads       int
	TargetSec            int
	ElapsedMS            int64
	OK                   bool
}

// AddVersionStat 记录一条版本级耗时(失败也记:失败率是稳定性信号,选并发时要参考)。
func (b *TaskDB) AddVersionStat(s VersionStat) error {
	_, err := b.db.Exec(`INSERT INTO version_stats(task_id,seq,codec,version_workers,
		decoder_threads,filter_threads,filter_complex_threads,encoder_threads,
		target_sec,elapsed_ms,ok,finished_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.TaskID, s.Seq, s.Codec, s.VersionWorkers, s.DecoderThreads, s.FilterThreads,
		s.FilterComplexThreads, s.EncoderThreads, s.TargetSec, s.ElapsedMS,
		boolToInt(s.OK), time.Now().Unix())
	return err
}

// ShapeThroughput 某个「编码器 × 版本并发」形态的实测吞吐。
type ShapeThroughput struct {
	Codec          string
	VersionWorkers int
	Samples        int     // 成功样本数
	Failures       int     // 失败样本数(高并发压垮机器时会上升)
	AvgElapsedMS   float64 // 单版本平均墙钟
	PerHour        float64 // 每小时出片数 = 3600/平均秒数 × 并发数
}

// ThroughputByShape 按形态聚合实测吞吐,供并发策略选最快的一档。
// minSamples 过滤样本太少的形态(偶发抖动不足以定论)。
func (b *TaskDB) ThroughputByShape(minSamples int) ([]ShapeThroughput, error) {
	rows, err := b.db.Query(`SELECT codec, version_workers,
			SUM(ok), SUM(1-ok), AVG(CASE WHEN ok=1 THEN elapsed_ms END)
		FROM version_stats GROUP BY codec, version_workers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShapeThroughput
	for rows.Next() {
		var s ShapeThroughput
		var avg sql.NullFloat64
		if err := rows.Scan(&s.Codec, &s.VersionWorkers, &s.Samples, &s.Failures, &avg); err != nil {
			return nil, err
		}
		if s.Samples < minSamples || !avg.Valid || avg.Float64 <= 0 {
			continue
		}
		s.AvgElapsedMS = avg.Float64
		s.PerHour = 3600 / (avg.Float64 / 1000) * float64(s.VersionWorkers)
		out = append(out, s)
	}
	return out, rows.Err()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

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
	mode, err := ParseTaskMode(tk.Mode.String())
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

// SetStatus 更新状态(done/partial/failed/stopped 时写 finished_at,running 时写 started_at)。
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

// UpdateParamsJSON 以单条 SQLite UPDATE 原子替换完整执行快照。
// 调用方须先完成严格序列化与秘密扫描；失败时数据库保留旧快照。
func (b *TaskDB) UpdateParamsJSON(id int64, snapshot string) error {
	if !json.Valid([]byte(snapshot)) {
		return fmt.Errorf("任务快照不是有效 JSON")
	}
	_, err := b.db.Exec(`UPDATE tasks SET params_json=? WHERE id=?`, snapshot, id)
	return err
}

// configHistKeep 配置历史保留上限(超出裁掉最旧,防无限增长)。
const configHistKeep = 50

// ConfigHistEntry 配置历史索引条目(前端「版本管理」列表用,不含 payload)。
type ConfigHistEntry struct {
	Version int64 `json:"version"`
	SavedAt int64 `json:"saved_at"`
}

// AddConfigHistory 配置成功落盘后写一条历史(version 自增),并裁剪保留最近 configHistKeep 条。
// payload 应为本地投影 JSON(MarshalLocal 产物),不含秘方域。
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
