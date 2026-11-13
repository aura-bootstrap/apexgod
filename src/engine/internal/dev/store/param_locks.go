package store

// 本地参数库的锁定线存储(schema v6)。语义对齐服务端 paramlock:
// 锁定线是只读快照,payload 独立复制一份,因此 config_history 的 50 条裁剪不会波及它;
// 同一阈值只允许一条线(规范化后唯一),要变更就删掉重锁。

import (
	"database/sql"
	"fmt"
	"sort"
	"time"

	"fengshen-slicer/engine/internal/dev/paramlock"
)

const paramLockSchema = `
CREATE TABLE IF NOT EXISTS param_locks(
  id INTEGER PRIMARY KEY,
  max_client_version TEXT NOT NULL UNIQUE,
  version INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  actor TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL
);
`

// ListParamLocks 锁定线列表(按阈值版本序升序,与服务端索引排序一致)。
func (b *TaskDB) ListParamLocks() ([]paramlock.Entry, error) {
	rows, err := b.db.Query(`SELECT id, max_client_version, version, created_at, actor FROM param_locks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []paramlock.Entry{}
	for rows.Next() {
		var e paramlock.Entry
		if err := rows.Scan(&e.ID, &e.MaxClientVersion, &e.Version, &e.CreatedAt, &e.Actor); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return paramlock.CompareVersion(out[i].MaxClientVersion, out[j].MaxClientVersion) < 0
	})
	return out, nil
}

// GetParamLock 取单条锁定线(含只读 payload);不存在返回 ok=false。
func (b *TaskDB) GetParamLock(id int64) (paramlock.Entry, string, bool, error) {
	var e paramlock.Entry
	var payload string
	err := b.db.QueryRow(`SELECT id, max_client_version, version, created_at, actor, payload FROM param_locks WHERE id=?`, id).
		Scan(&e.ID, &e.MaxClientVersion, &e.Version, &e.CreatedAt, &e.Actor, &payload)
	if err == sql.ErrNoRows {
		return paramlock.Entry{}, "", false, nil
	}
	if err != nil {
		return paramlock.Entry{}, "", false, err
	}
	return e, payload, true, nil
}

// ParamLockThresholdConflictError 同一阈值已有锁定线(HTTP 409,与服务端 CodeConflict 对齐)。
type ParamLockThresholdConflictError struct{ Threshold string }

func (e *ParamLockThresholdConflictError) Error() string {
	return "已有锁定配置服务客户端 ≤ " + e.Threshold + ",请先删除它或改用其他阈值"
}

// CreateParamLock 把某个参数版本锁成只读快照。规则逐条对齐服务端:
// 版本号须 ≥1、阈值规范化后唯一、被锁版本须严格大于所有已锁定版本
// (否则老客户端会读到比新客户端更新的参数,锁定线失去单调意义)。
func (b *TaskDB) CreateParamLock(version int64, maxClientVersion, actor string) (paramlock.Entry, error) {
	if version < 1 {
		return paramlock.Entry{}, fmt.Errorf("须指定要锁定的参数版本")
	}
	threshold, err := paramlock.NormalizeClientVersion(maxClientVersion)
	if err != nil {
		return paramlock.Entry{}, err
	}
	payload, ok, err := b.GetConfigHistory(version)
	if err != nil {
		return paramlock.Entry{}, err
	}
	if !ok {
		return paramlock.Entry{}, fmt.Errorf("历史版本 %d 不存在", version)
	}
	locks, err := b.ListParamLocks()
	if err != nil {
		return paramlock.Entry{}, err
	}
	for _, l := range locks {
		if l.Version >= version {
			return paramlock.Entry{}, fmt.Errorf("不得小于等于已锁定的版本:已有锁定线取自 v%d", l.Version)
		}
		if l.MaxClientVersion == threshold {
			return paramlock.Entry{}, &ParamLockThresholdConflictError{Threshold: threshold}
		}
	}
	var maxID int64
	if err := b.db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM param_locks`).Scan(&maxID); err != nil {
		return paramlock.Entry{}, err
	}
	e := paramlock.Entry{ID: maxID + 1, MaxClientVersion: threshold, Version: version, CreatedAt: time.Now().Unix(), Actor: actor}
	if _, err := b.db.Exec(`INSERT INTO param_locks(id,max_client_version,version,created_at,actor,payload) VALUES(?,?,?,?,?,?)`,
		e.ID, e.MaxClientVersion, e.Version, e.CreatedAt, e.Actor, payload); err != nil {
		return paramlock.Entry{}, err
	}
	return e, nil
}

// DeleteParamLock 删除锁定线(解锁)。快照本身是不可变历史,删线不影响 config_history。
func (b *TaskDB) DeleteParamLock(id int64) error {
	res, err := b.db.Exec(`DELETE FROM param_locks WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("锁定配置 %d 不存在", id)
	}
	return nil
}
