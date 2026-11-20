package devapp

// 本地参数库的锁定线 HTTP API:形状与管理版 /admin/params/locks 逐条对齐,
// 只是落点在本机 tasks.db、actor 固定 "local"、全程零远端。
// 锁定线是只读快照——可看、可拷贝,不能改、不能回滚;要变更就解锁再重锁。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/paramlock"
	"fengshen-slicer/engine/internal/dev/store"
)

// paramLockActor 开发版无账号体系,锁定/解锁的操作者固定为本地。
const paramLockActor = "local"

// paramLockDetail 对外详情:payload 是 JSON 对象(与管理版一致),不是 base64 字节串。
type paramLockDetail struct {
	paramlock.Entry
	Payload json.RawMessage `json:"payload"`
}

func (s *server) handleConfigLocks(w http.ResponseWriter, r *http.Request) {
	if s.taskDB == nil {
		writeJSON(w, http.StatusOK, []paramlock.Entry{})
		return
	}
	list, err := s.taskDB.ListParamLocks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "锁定线读取失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) handleConfigLockCreate(w http.ResponseWriter, r *http.Request) {
	if s.taskDB == nil {
		writeErr(w, http.StatusServiceUnavailable, "任务库不可用,无法锁定参数版本")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求体读取失败")
		return
	}
	var req struct {
		Version          int64  `json:"version"`
		MaxClientVersion string `json:"max_client_version"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	entry, err := s.taskDB.CreateParamLock(req.Version, req.MaxClientVersion, paramLockActor)
	if err != nil {
		writeParamLockErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *server) handleConfigLockGet(w http.ResponseWriter, r *http.Request) {
	id, ok := paramLockID(w, r)
	if !ok {
		return
	}
	if s.taskDB == nil {
		writeErr(w, http.StatusNotFound, "锁定配置 "+strconv.FormatInt(id, 10)+" 不存在")
		return
	}
	entry, payload, found, err := s.taskDB.GetParamLock(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "锁定线读取失败: "+err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "锁定配置 "+strconv.FormatInt(id, 10)+" 不存在")
		return
	}
	raw, _, err := config.MigrateLegacyClipJSON([]byte(payload))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "锁定配置解析失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, paramLockDetail{Entry: entry, Payload: json.RawMessage(raw)})
}

func (s *server) handleConfigLockDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := paramLockID(w, r)
	if !ok {
		return
	}
	if s.taskDB == nil {
		writeErr(w, http.StatusServiceUnavailable, "任务库不可用,无法解锁参数版本")
		return
	}
	if err := s.taskDB.DeleteParamLock(id); err != nil {
		writeParamLockErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// paramLockID 路径 ID 解析:与管理版同文案(须为正整数)。
func paramLockID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		writeErr(w, http.StatusBadRequest, "锁定配置 ID 须为正整数: "+raw)
		return 0, false
	}
	return id, true
}

// writeParamLockErr 阈值重复是冲突(409),其余业务规则一律 400,与服务端状态码对齐。
func writeParamLockErr(w http.ResponseWriter, err error) {
	var conflict *store.ParamLockThresholdConflictError
	if errors.As(err, &conflict) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}
