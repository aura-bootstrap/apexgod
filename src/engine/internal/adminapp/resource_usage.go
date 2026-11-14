package adminapp

import (
	"net/http"

	"fengshen-slicer/engine/internal/shared/sysusage"
)

// handleResourceUsage GET /api/resource-usage — 整机 CPU/GPU/MEM 占用快照,
// 与用户版/开发版状态栏共用 shared/sysusage 采样器,口径一致(最忙 GPU 引擎)。
// 管理引擎不跑 ffmpeg,故无 ffmpeg 状态机;此端点仅供状态栏每秒轮询。
func (s *server) handleResourceUsage(w http.ResponseWriter, _ *http.Request) {
	s.usageMu.Lock()
	if s.usage == nil {
		s.usage = sysusage.New()
	}
	usage := s.usage.Sample()
	s.usageMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"cpu_usage":     usage.CPU,
		"gpu_usage":     usage.GPU,
		"mem_usage":     usage.Memory,
		"process_count": usage.Processes,
	})
}