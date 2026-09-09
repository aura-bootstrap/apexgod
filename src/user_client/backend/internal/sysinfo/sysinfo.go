// Package sysinfo 任务请求上报的硬件快照:CPU 型号/占用、GPU 型号/占用、剩余内存
// (另附 mem_total_mb/cpu_threads 两个辅助项,供 80% 余量计算)。
package sysinfo

import "math"

// Metrics 硬件快照;采集失败项为零值,不阻断任务。
type Metrics struct {
	CPUModel   string  `json:"cpu_model"`
	CPUUsage   float64 `json:"cpu_usage"`
	GPUModel   string  `json:"gpu_model"`
	GPUUsage   float64 `json:"gpu_usage"`
	MemFreeMB  int64   `json:"mem_free_mb"`
	MemTotalMB int64   `json:"mem_total_mb"`
	CPUThreads int     `json:"cpu_threads"`
}

// TaskInfo verify-task 请求 hw 字段内容。
func TaskInfo(m Metrics) map[string]any {
	return map[string]any{
		"cpu_model": m.CPUModel, "cpu_usage": round1(m.CPUUsage),
		"gpu_model": m.GPUModel, "gpu_usage": round1(m.GPUUsage),
		"mem_free_mb": m.MemFreeMB, "mem_total_mb": m.MemTotalMB,
		"cpu_threads": m.CPUThreads,
	}
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
