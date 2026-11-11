package devapp

import (
	"context"
	"net/http"

	"fengshen-slicer/engine/internal/dev/v3"
	"fengshen-slicer/engine/internal/dev/v3engine"
)

func (s *server) startToolChecks() {
	status := v3.InspectToolchain(s.exeDir, s.injected)
	if status.Ready {
		s.runner.FFmpeg = status.FFmpegPath
		s.runner.FFprobe = status.FFprobePath
		status.OpenCL = s.runner.ProbeOpenCL(context.Background())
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
	usage := s.runner.ResourceUsage()
	writeJSON(w, http.StatusOK, struct {
		v3.ToolStatus
		CPUUsage     float64 `json:"cpu_usage"`
		GPUUsage     float64 `json:"gpu_usage"`
		MemoryUsage  float64 `json:"mem_usage"`
		ProcessCount int     `json:"process_count"`
	}{
		ToolStatus:   status,
		CPUUsage:     usage.CPU,
		GPUUsage:     usage.GPU,
		MemoryUsage:  usage.Memory,
		ProcessCount: usage.Processes,
	})
}
