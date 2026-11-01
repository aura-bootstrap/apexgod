package main

import (
	"context"
	"net/http"
	"path/filepath"

	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/v3"
	"fengshen-slicer/internal/v3engine"
)

func (s *server) startToolChecks() {
	status := v3.InspectToolchain(s.exeDir, s.injected)
	if status.Ready {
		runner := ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
		runner.FFmpeg = status.FFmpegPath
		runner.FFprobe = status.FFprobePath
		status.OpenCL = runner.ProbeOpenCL(context.Background())
		status.OpenCLChecked = true
	}
	s.toolMu.Lock()
	s.toolStatus = status
	s.toolMu.Unlock()
	s.hub.publishV3(v3engine.Event{Type: "ffmpeg"})
}

func (s *server) handleTools(w http.ResponseWriter, r *http.Request) {
	s.toolMu.RLock()
	status := s.toolStatus
	s.toolMu.RUnlock()
	writeJSON(w, http.StatusOK, status)
}
