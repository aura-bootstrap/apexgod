package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// 批次状态枚举。
const (
	BatchCreated = "created"
	BatchRunning = "running"
	BatchDone    = "done"
	BatchFailed  = "failed"
	BatchStopped = "stopped"
)

// Project 一部连续剧（素材目录+命名规则）。
type Project struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	SrcDir       string `json:"src_dir"`
	EpisodeRegex string `json:"episode_regex"`
	CreatedAt    int64  `json:"created_at"`
}

// Batch 一次生成批次：参数快照 + 项目 + 输出目录的绑定。
type Batch struct {
	ID          int64  `json:"id"`
	ProjectID   int64  `json:"project_id"`
	ProjectName string `json:"project_name"`
	OutDir      string `json:"out_dir"`
	OutName     string `json:"out_name"`
	ParamsJSON  string `json:"params_json"`
	Status      string `json:"status"`
	Target      int    `json:"target"`
	Done        int    `json:"done"`
	Failed      int    `json:"failed"`
	CreatedAt   int64  `json:"created_at"`
	StartedAt   int64  `json:"started_at"`
	FinishedAt  int64  `json:"finished_at"`
	WorkDir     string `json:"workdir"`
}

// BatchDB 批次存储（SQLite）。
type BatchDB struct {
	db *sql.DB
}

const batchSchemaV1 = `
CREATE TABLE IF NOT EXISTS projects(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  src_dir TEXT NOT NULL,
  episode_regex TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE(name, src_dir, episode_regex)
);
CREATE TABLE IF NOT EXISTS batches(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id INTEGER NOT NULL REFERENCES projects(id),
  project_name TEXT NOT NULL DEFAULT '',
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

// OpenBatchDB 打开（不存在则创建）批次库并幂等建表。
func OpenBatchDB(path string) (*BatchDB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者
	if _, err := db.Exec(batchSchemaV1); err != nil {
		db.Close()
		return nil, fmt.Errorf("建表失败: %v", err)
	}
	return &BatchDB{db: db}, nil
}

func (b *BatchDB) Close() error { return b.db.Close() }

// UpsertProject 同 (name, src_dir, regex) 复用已有行，否则新建。
func (b *BatchDB) UpsertProject(name, srcDir, regex string) (int64, error) {
	var id int64
	err := b.db.QueryRow(
		`SELECT id FROM projects WHERE name=? AND src_dir=? AND episode_regex=?`,
		name, srcDir, regex).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	res, err := b.db.Exec(
		`INSERT INTO projects(name, src_dir, episode_regex, created_at) VALUES(?,?,?,?)`,
		name, srcDir, regex, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FindProject 按组合键查项目，不存在返回 (0, nil)。
func (b *BatchDB) FindProject(name, srcDir, regex string) (int64, error) {
	var id int64
	err := b.db.QueryRow(
		`SELECT id FROM projects WHERE name=? AND src_dir=? AND episode_regex=?`,
		name, srcDir, regex).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// CreateBatch 写入批次（含快照与工作区路径），返回自增 id。
func (b *BatchDB) CreateBatch(bt *Batch) (int64, error) {
	if bt.CreatedAt == 0 {
		bt.CreatedAt = time.Now().Unix()
	}
	if bt.Status == "" {
		bt.Status = BatchCreated
	}
	res, err := b.db.Exec(
		`INSERT INTO batches(project_id, project_name, out_dir, out_name, params_json, status, target, done, failed, created_at, started_at, finished_at, workdir)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		bt.ProjectID, bt.ProjectName, bt.OutDir, bt.OutName, bt.ParamsJSON,
		bt.Status, bt.Target, bt.Done, bt.Failed,
		bt.CreatedAt, bt.StartedAt, bt.FinishedAt, bt.WorkDir)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func scanBatch(row interface{ Scan(...any) error }) (*Batch, error) {
	var bt Batch
	err := row.Scan(&bt.ID, &bt.ProjectID, &bt.ProjectName, &bt.OutDir, &bt.OutName,
		&bt.ParamsJSON, &bt.Status, &bt.Target, &bt.Done, &bt.Failed,
		&bt.CreatedAt, &bt.StartedAt, &bt.FinishedAt, &bt.WorkDir)
	if err != nil {
		return nil, err
	}
	return &bt, nil
}

const batchCols = `id, project_id, project_name, out_dir, out_name, params_json, status, target, done, failed, created_at, started_at, finished_at, workdir`

// GetBatch 按 id 查询。
func (b *BatchDB) GetBatch(id int64) (*Batch, error) {
	return scanBatch(b.db.QueryRow(`SELECT `+batchCols+` FROM batches WHERE id=?`, id))
}

// LatestBatch 某项目最近批次；不存在返回 (nil, nil)。
func (b *BatchDB) LatestBatch(projectID int64) (*Batch, error) {
	bt, err := scanBatch(b.db.QueryRow(
		`SELECT `+batchCols+` FROM batches WHERE project_id=? ORDER BY id DESC LIMIT 1`, projectID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return bt, err
}

// ListBatches 列表（id 倒序，limit<=0 全部）。
func (b *BatchDB) ListBatches(limit int) ([]Batch, error) {
	q := `SELECT ` + batchCols + ` FROM batches ORDER BY id DESC`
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
	var out []Batch
	for rows.Next() {
		bt, err := scanBatch(rows)
		if err != nil {
			return out, err
		}
		out = append(out, *bt)
	}
	return out, rows.Err()
}

// SetStatus 更新状态（done/failed/stopped 时写 finished_at）。
func (b *BatchDB) SetStatus(id int64, status string) error {
	fin := int64(0)
	if status == BatchDone || status == BatchFailed || status == BatchStopped {
		fin = time.Now().Unix()
	}
	if fin > 0 {
		_, err := b.db.Exec(`UPDATE batches SET status=?, finished_at=? WHERE id=?`, status, fin, id)
		return err
	}
	started := int64(0)
	if status == BatchRunning {
		started = time.Now().Unix()
		_, err := b.db.Exec(`UPDATE batches SET status=?, started_at=? WHERE id=?`, status, started, id)
		return err
	}
	_, err := b.db.Exec(`UPDATE batches SET status=? WHERE id=?`, status, id)
	return err
}

// AddCounts 累加完成/失败计数。
func (b *BatchDB) AddCounts(id int64, done, failed int) error {
	_, err := b.db.Exec(`UPDATE batches SET done=done+?, failed=failed+? WHERE id=?`, done, failed, id)
	return err
}

// DeleteBatch 删除批次行（工作区目录由调用方删除）。
func (b *BatchDB) DeleteBatch(id int64) error {
	_, err := b.db.Exec(`DELETE FROM batches WHERE id=?`, id)
	return err
}

// UpdateWorkDir 回填批次工作区路径（建行后才知道自增 id）。
func (b *BatchDB) UpdateWorkDir(id int64, dir string) error {
	_, err := b.db.Exec(`UPDATE batches SET workdir=? WHERE id=?`, dir, id)
	return err
}
