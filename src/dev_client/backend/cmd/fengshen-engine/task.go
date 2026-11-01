package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/v3engine"
	"fengshen-slicer/internal/v3store"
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
