// Package sysinfo 任务请求上报的硬件快照:CPU 型号/占用、GPU 型号/占用、剩余内存
// (另附 mem_total_mb/cpu_threads 两个辅助项,供 80% 余量计算)。
package sysinfo

import (
	"math"
	"sort"
)

// Metrics 硬件快照;采集失败项为零值,不阻断任务。
type Metrics struct {
	CPUModel   string  `json:"cpu_model"`
	CPUUsage   float64 `json:"cpu_usage"`
	GPUModel   string  `json:"gpu_model"`
	GPUUsage   float64 `json:"gpu_usage"`
	MemFreeMB  int64   `json:"mem_free_mb"`
	MemTotalMB int64   `json:"mem_total_mb"`
	CPUThreads int     `json:"cpu_threads"`
	// CPUUsageAvg 多次采样的 CPU 占用中位数。服务端优先用它做并发决策:
	// 单次采样会被杀毒扫描/解压之类的瞬时峰值劫持,而一次误判会压低整个任务的全程并发。
	CPUUsageAvg float64 `json:"cpu_usage_avg"`
	// Encoder 本机实测可用的编码器档位(nvenc/mf/cpu),由调用方注入
	// (本包不依赖 ffmpeg 包)。空串=未判定,服务端按 GPU 型号表回退。
	Encoder string `json:"encoder"`
}

// TaskInfo verify-task 请求 hw 字段内容。
func TaskInfo(m Metrics) map[string]any {
	hw := map[string]any{
		"cpu_model": m.CPUModel, "cpu_usage": round1(m.CPUUsage),
		"gpu_model": m.GPUModel, "gpu_usage": round1(m.GPUUsage),
		"mem_free_mb": m.MemFreeMB, "mem_total_mb": m.MemTotalMB,
		"cpu_threads":   m.CPUThreads,
		"cpu_usage_avg": round1(m.CPUUsageAvg),
	}
	// 未判定时不上报该键,让服务端走型号表回退而不是收到空串
	if m.Encoder != "" {
		hw["encoder"] = m.Encoder
	}
	return hw
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// median 中位数(不改动入参);空切片得 0。偶数个取中间两者均值。
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}
