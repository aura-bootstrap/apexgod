package devapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"fengshen-slicer/engine/internal/dev/v3"
)

func templateHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, v3.ErrTemplateNotFound):
		writeErr(w, http.StatusNotFound, "本地模板或版本不存在")
	case errors.Is(err, v3.ErrTemplateExists):
		writeErr(w, http.StatusConflict, "模板 ID 已存在或已使用")
	default:
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	}
}

func pathVersion(r *http.Request) (int64, error) {
	version, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || version <= 0 {
		return 0, errors.New("模板版本必须是正整数")
	}
	return version, nil
}

func (s *server) handleTemplateList(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if page == 0 {
		page = 1
	}
	result, err := s.repository.Summaries(r.URL.Query().Get("query"), page, pageSize)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) handleTemplateCreate(w http.ResponseWriter, r *http.Request) {
	var input v3.TemplateInput
	if err := decodeBody(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, "模板请求无效: "+err.Error())
		return
	}
	detail, err := s.repository.Create(input)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *server) handleTemplateDetail(w http.ResponseWriter, r *http.Request) {
	version, err := pathVersion(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.repository.Detail(r.PathValue("id"), version)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *server) handleTemplateUpdate(w http.ResponseWriter, r *http.Request) {
	var input v3.TemplateInput
	if err := decodeBody(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, "模板请求无效: "+err.Error())
		return
	}
	detail, err := s.repository.Update(r.PathValue("id"), input)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *server) handleTemplateDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.repository.Delete(r.PathValue("id")); err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *server) handleTemplateHistory(w http.ResponseWriter, r *http.Request) {
	history, err := s.repository.History(r.PathValue("id"))
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": history})
}

func (s *server) handleTemplateDiff(w http.ResponseWriter, r *http.Request) {
	fromVersion, fromErr := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	toVersion, toErr := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	if fromErr != nil || toErr != nil || fromVersion <= 0 || toVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "from 和 to 必须是正整数版本")
		return
	}
	from, to, err := s.repository.DiffSnapshots(r.PathValue("id"), fromVersion, toVersion)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to})
}

type templateDuplicateRequest struct {
	NewID string `json:"new_id"`
}

func (s *server) handleTemplateDuplicate(w http.ResponseWriter, r *http.Request) {
	var request templateDuplicateRequest
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "复制请求无效: "+err.Error())
		return
	}
	detail, err := s.repository.Duplicate(r.PathValue("id"), request.NewID)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *server) handleTemplateDuplicateVersion(w http.ResponseWriter, r *http.Request) {
	version, err := pathVersion(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var request templateDuplicateRequest
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "复制请求无效: "+err.Error())
		return
	}
	detail, err := s.repository.DuplicateVersion(r.PathValue("id"), version, request.NewID)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *server) handleTemplateGeneration(w http.ResponseWriter, r *http.Request) {
	var generation v3.DevelopmentGenerationConfig
	if err := decodeBody(r, &generation); err != nil {
		writeErr(w, http.StatusBadRequest, "生成配置无效: "+err.Error())
		return
	}
	detail, err := s.repository.SaveGeneration(r.PathValue("id"), generation)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *server) handleTemplateRollback(w http.ResponseWriter, r *http.Request) {
	version, err := pathVersion(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	detail, err := s.repository.Rollback(r.PathValue("id"), version)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

type templateImportRequest struct {
	Data  json.RawMessage `json:"data"`
	NewID string          `json:"new_id,omitempty"`
}

func (s *server) handleTemplateImport(w http.ResponseWriter, r *http.Request) {
	var request templateImportRequest
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "导入请求无效: "+err.Error())
		return
	}
	detail, err := s.repository.Import(request.Data)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *server) handleTemplatePaste(w http.ResponseWriter, r *http.Request) {
	var request templateImportRequest
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "粘贴请求无效: "+err.Error())
		return
	}
	detail, err := s.repository.Paste(request.Data, request.NewID)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, detail)
}

func (s *server) handleTemplateExport(w http.ResponseWriter, r *http.Request) {
	version, err := pathVersion(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := s.repository.Export(r.PathValue("id"), version)
	if err != nil {
		templateHTTPError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", r.PathValue("id")+"-v"+strconv.FormatInt(version, 10)+".json"))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
