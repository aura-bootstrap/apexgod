package devapp

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/store"
	"fengshen-slicer/engine/internal/dev/v3engine"
	"fengshen-slicer/engine/internal/dev/v3store"
)

func decodeTaskDraft(r *http.Request) (*v3engine.PortraitVideoDraft, error) {
	var draft v3engine.PortraitVideoDraft
	if err := decodeBody(r, &draft); err != nil {
		return nil, errors.New("V3 创建请求必须符合截图模板草稿合同")
	}
	if strings.TrimSpace(draft.LocalImagePath) == "" || strings.TrimSpace(draft.ImageSHA256) == "" ||
		strings.TrimSpace(draft.TemplateID) == "" || draft.TemplateVersion <= 0 {
		return nil, errors.New("V3 草稿必须包含本地图片、图片 SHA-256 和模板 ID/版本")
	}
	if strings.TrimSpace(draft.OutputDir) == "" {
		return nil, errors.New("output_dir 不能为空")
	}
	return &draft, nil
}

func taskHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, v3store.ErrNotFound), errors.Is(err, os.ErrNotExist):
		writeErr(w, http.StatusNotFound, "V3 任务不存在")
	default:
		writeErr(w, http.StatusConflict, cardkey.Hint(err))
	}
}

func (s *server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	if err := s.requireV3Store(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, cardkey.Hint(err))
		return
	}
	draft, err := decodeTaskDraft(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	runNow := draft.RunNow == nil || *draft.RunNow
	job, err := s.v3.Create(r.Context(), *draft)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, cardkey.Hint(err))
		return
	}
	if runNow {
		if err := s.startV3Job(job.ID); err != nil {
			taskHTTPError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"task": job})
}

func parseSequence(value string) int64 {
	sequence, _ := strconv.ParseInt(value, 10, 64)
	return sequence
}

func (s *server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, err := s.v3Store.List(r.Context(), limit, parseSequence(r.URL.Query().Get("before_id")), parseSequence(r.URL.Query().Get("after_id")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 任务列表读取失败")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *server) handleTaskLatest(w http.ResponseWriter, r *http.Request) {
	job, err := s.v3Store.Latest(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 任务读取失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": job})
}

func (s *server) handleTaskNextName(w http.ResponseWriter, r *http.Request) {
	name, err := s.v3Store.NextJobName(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 默认任务名读取失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

func (s *server) handleTaskDetail(w http.ResponseWriter, r *http.Request) {
	job, err := s.v3Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *server) handleTaskRun(w http.ResponseWriter, r *http.Request) {
	if err := s.requireV3(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, cardkey.Hint(err))
		return
	}
	job, err := s.v3Store.RequestRun(r.Context(), r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	if err := s.startV3Job(job.ID); err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	if err := s.requireV3(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, cardkey.Hint(err))
		return
	}
	job, err := s.v3.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) handleTaskDownload(w http.ResponseWriter, r *http.Request) {
	if err := s.requireV3(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, cardkey.Hint(err))
		return
	}
	job, err := s.v3Store.RequestDownload(r.Context(), r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	if err := s.startV3Job(job.ID); err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) handleTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	job, err := s.v3Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": job.Artifacts})
}

func (s *server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	_, running := s.v3Runs[id]
	s.mu.Unlock()
	if running {
		writeErr(w, http.StatusConflict, "V3 任务正在运行")
		return
	}
	if err := s.v3Store.Delete(r.Context(), id); err != nil {
		taskHTTPError(w, err)
		return
	}
	if err := os.RemoveAll(filepath.Join(s.v3Store.WorkRoot(), "jobs", id)); err != nil {
		writeErr(w, http.StatusInternalServerError, "任务已删除，但本地工作目录清理失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *server) handleRunState(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	active := make([]string, 0, len(s.v3Runs))
	for id := range s.v3Runs {
		active = append(active, id)
	}
	s.mu.Unlock()
	sort.Strings(active)
	jobs, err := s.v3Store.RecoveryJobs(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "V3 活动任务读取失败")
		return
	}
	queued := 0
	for _, job := range jobs {
		if job.Status == "queued" {
			queued++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"running": len(active) > 0, "active_task_ids": active, "queued": queued,
		"done": 0, "total": 0, "stage": "generation", "task_id": "",
	})
}

// highlightErrorDiagnostics 只包含 scoring 与 highlightapi 约定的稳定码。
// 已知码的诊断不得拼接收到的 message：其中可能含密钥、提示词、台词、图片或模型原文。
var highlightErrorDiagnostics = map[string]string{
	"HIGHLIGHT_INVALID_REQUEST":           "高光请求无效，请重新运行任务；若仍失败，请更新客户端",
	scoring.CodeRequestInvalid:            "高光评分请求无效，请检查高光配置后重试",
	scoring.CodeUnauthorized:              "高光服务授权失败，请检查模型服务密钥或账号授权",
	"HIGHLIGHT_FORBIDDEN":                 "当前账号或设备无权使用高光服务",
	scoring.CodeQuotaExceeded:             "高光分析配额不足或已用尽，请检查账户配额",
	scoring.CodeConfigInvalid:             "高光配置无效，请检查模型服务、模型、密钥和服务地址等配置",
	"HIGHLIGHT_CONFIG_NOT_FOUND":          "未找到高光配置，请重新运行任务以获取配置",
	"HIGHLIGHT_CONFIG_CHANGED":            "高光配置已变更，请重新运行任务",
	scoring.CodeProviderTimeout:           "高光模型服务响应超时，请稍后重试",
	scoring.CodeProviderUnavailable:       "高光模型服务暂时不可用，请稍后重试",
	"HIGHLIGHT_PROVIDER_RESPONSE_INVALID": "高光模型服务返回了无效响应，请稍后重试",
	scoring.CodeResponseInvalid:           "高光模型服务返回了无效响应，请稍后重试",
	"HIGHLIGHT_PROVIDER_FAILURE":          "高光模型服务处理失败，请稍后重试",
	"HIGHLIGHT_RATE_LIMITED":              "高光服务请求过于频繁，请稍后重试",
	"HIGHLIGHT_TEMPORARILY_UNAVAILABLE":   "高光授权服务暂时不可用，请稍后重试",
	scoring.CodeCanceled:                  "高光评分已取消",
	"HIGHLIGHT_INTERNAL":                  "高光服务内部错误，请稍后重试",
}

// highlightErrorMessage 仅本地化已分类的稳定错误；其他高光错误保留安全原文。
// 开发版只使用本地 scoring，不引入 highlightapi 及其云 SDK 依赖。
func highlightErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var scoringError *scoring.Error
	if errors.As(err, &scoringError) && scoringError != nil {
		if diagnostic, ok := highlightErrorDiagnostics[scoringError.Code]; ok {
			return fmt.Sprintf("%s（%s）", diagnostic, scoringError.Code)
		}
	}
	return err.Error()
}

// taskRunErrorMessage 是传统任务 EvError 的本地化边界；普通切片与 V3 不经过这里。
func taskRunErrorMessage(mode store.TaskMode, err error) string {
	if err == nil {
		return ""
	}
	if mode == store.TaskModeHighlight {
		return highlightErrorMessage(err)
	}
	return err.Error()
}
