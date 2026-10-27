package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/v3"
)

func normalizeMaterials(materials []v3.LocalMaterial) ([]v3.LocalMaterial, error) {
	result := make([]v3.LocalMaterial, len(materials))
	for index, material := range materials {
		if material.ID == "" {
			material.ID = fmt.Sprintf("material_%d", index+1)
		}
		absolute, err := filepath.Abs(material.Path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(absolute)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("material %q is not a local regular file", material.ID)
		}
		material.Path = absolute
		material.Size = info.Size()
		if strings.TrimSpace(material.Name) == "" {
			material.Name = filepath.Base(absolute)
		}
		result[index] = material
	}
	return result, nil
}

func (s *server) createJob(request v3.CreateJobRequest, runNow bool) (*v3.Job, error) {
	cfg, err := s.configs.Load()
	if err != nil {
		return nil, err
	}
	if request.Prompt == "" {
		request.Prompt = cfg.Generation.DefaultPrompt
	}
	request.Materials, err = normalizeMaterials(request.Materials)
	if err != nil {
		return nil, err
	}
	job, err := s.jobs.Create(request, cfg)
	if err != nil {
		return nil, err
	}
	if runNow {
		if err := s.orchestrator.Start(job.ID); err != nil {
			return nil, err
		}
	}
	return job, nil
}

func taskHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeErr(w, http.StatusNotFound, "V3 task does not exist")
	default:
		writeErr(w, http.StatusConflict, err.Error())
	}
}

func (s *server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		v3.CreateJobRequest
		RunNow bool `json:"run_now"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid V3 task request: "+err.Error())
		return
	}
	job, err := s.createJob(body.CreateJobRequest, body.RunNow)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"task": job})
}

func (s *server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tasks": s.jobs.List()})
}

func (s *server) handleTaskLatest(w http.ResponseWriter, r *http.Request) {
	list := s.jobs.List()
	var latest *v3.Job
	if len(list) > 0 {
		latest = list[0]
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": latest})
}

func (s *server) handleTaskDetail(w http.ResponseWriter, r *http.Request) {
	job, err := s.jobs.Get(r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *server) handleTaskRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.orchestrator.Start(id); err != nil {
		taskHTTPError(w, err)
		return
	}
	job, err := s.jobs.Get(id)
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	job, err := s.orchestrator.Cancel(r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task": job})
}

func (s *server) handleTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	job, err := s.jobs.Get(r.PathValue("id"))
	if err != nil {
		taskHTTPError(w, err)
		return
	}
	artifacts := job.Artifacts
	if artifacts == nil {
		artifacts = make([]v3.ArtifactRecord, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": artifacts})
}

func (s *server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !contracts.ValidIdentifier(id) {
		writeErr(w, http.StatusBadRequest, "invalid V3 task id")
		return
	}
	if err := s.jobs.Delete(id); err != nil {
		taskHTTPError(w, err)
		return
	}
	if err := os.RemoveAll(filepath.Join(s.dataRoot, "artifacts", id)); err != nil {
		writeErr(w, http.StatusInternalServerError, "task deleted but local artifacts could not be removed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
