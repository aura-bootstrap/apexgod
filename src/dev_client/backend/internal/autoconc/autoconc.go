// Package autoconc 开发版本地自动并发指派:与 card_server 服务端同一套档位表与 80% 余量规则,
// 供不连服务器的开发版在开启自动并发时按本机硬件指派六项并发。
package autoconc

import (
	"strings"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/sysinfo"
)

const (
	gpuCostPerWorker = 10.0
	memCostPerWorker = 1200.0
	resourceCeiling  = 80.0
)

func cpuCostPerWorker(threads int) float64 {
	if threads <= 0 {
		return 25.0
	}
	return 200.0 / float64(threads)
}

type concRow struct {
	version, decoder, filter, complex, encoder int
}

func rowForVersion(v, encoder int) concRow {
	switch {
	case v <= 1:
		return concRow{1, 2, 1, 1, encoder}
	case v == 2:
		return concRow{2, 3, 2, 2, encoder}
	case v == 3:
		return concRow{3, 4, 2, 2, encoder}
	case v == 4:
		return concRow{4, 4, 3, 3, encoder}
	case v == 5:
		return concRow{5, 5, 3, 3, encoder}
	default:
		return concRow{6, 6, 4, 4, encoder}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func gpuBaseVersion(model string) (version, encoder int) {
	m := strings.ToUpper(model)
	encoder = 1
	switch {
	case strings.Contains(m, "5090"):
		return 6, encoder
	case strings.Contains(m, "4090"), strings.Contains(m, "5080"), strings.Contains(m, "A6000"):
		return 5, encoder
	case strings.Contains(m, "4080"), strings.Contains(m, "5070 TI"), strings.Contains(m, "5070TI"),
		strings.Contains(m, "5070"), strings.Contains(m, "4070"), strings.Contains(m, "3090"),
		strings.Contains(m, "A5000"), strings.Contains(m, "A4500"):
		return 4, encoder
	case strings.Contains(m, "3080"), strings.Contains(m, "3070"), strings.Contains(m, "3060 TI"),
		strings.Contains(m, "3060TI"), strings.Contains(m, "4060"), strings.Contains(m, "5060"),
		strings.Contains(m, "2080"), strings.Contains(m, "A4000"):
		return 3, encoder
	case strings.Contains(m, "2070"), strings.Contains(m, "2060"), strings.Contains(m, "3060"),
		strings.Contains(m, "3050"), strings.Contains(m, "1660"), strings.Contains(m, "1070"),
		strings.Contains(m, "1080"), strings.Contains(m, "1060"), strings.Contains(m, "5050"):
		return 2, encoder
	case strings.Contains(m, "RADEON"):
		encoder = 2
		if strings.Contains(m, "RX 5") || strings.Contains(m, "RX 6") ||
			strings.Contains(m, "RX 7") || strings.Contains(m, "RX 9") {
			return 2, encoder
		}
		return 1, encoder
	case strings.Contains(m, "ARC"):
		encoder = 2
		if strings.Contains(m, "A750") || strings.Contains(m, "A770") ||
			strings.Contains(m, "B570") || strings.Contains(m, "B580") {
			return 2, encoder
		}
		return 1, encoder
	case strings.Contains(m, "IRIS"), strings.Contains(m, "UHD"):
		return 1, 2
	case strings.Contains(m, "GEFORCE"), strings.Contains(m, "RTX"), strings.Contains(m, "GTX"),
		strings.Contains(m, "QUADRO"), strings.Contains(m, "TESLA"):
		return 1, encoder
	default:
		return 1, 1
	}
}

func cpuCapVersion(threads int) int {
	switch {
	case threads <= 0:
		return 6
	case threads <= 4:
		return 1
	case threads <= 6:
		return 2
	case threads <= 8:
		return 3
	case threads <= 16:
		return 4
	case threads <= 24:
		return 5
	default:
		return 6
	}
}

func memCapVersion(totalMB int64) int {
	switch {
	case totalMB <= 0:
		return 6
	case totalMB < 12000:
		return 1
	case totalMB < 20000:
		return 2
	case totalMB < 28000:
		return 3
	case totalMB < 40000:
		return 4
	case totalMB < 56000:
		return 5
	default:
		return 6
	}
}

// Assign 依据硬件快照指派六项并发(任务并发恒为 1);任一占用 ≥80% 直接全 1,
// 否则档位取最小值后按单 worker 增量成本收缩,保证预估不超过 80%。
func Assign(h sysinfo.Metrics) config.ConcurrencyCfg {
	min := config.ConcurrencyCfg{
		TaskWorkers: 1, VersionWorkers: 1,
		FFmpegDecoderThreads: 1, FFmpegFilterThreads: 1,
		FFmpegFilterComplexThreads: 1, FFmpegEncoderThreads: 1,
	}
	if h.CPUUsage >= resourceCeiling || h.GPUUsage >= resourceCeiling ||
		(h.MemTotalMB > 0 && float64(h.MemTotalMB-h.MemFreeMB)/float64(h.MemTotalMB)*100 >= resourceCeiling) {
		return min
	}
	gpuV, encoder := gpuBaseVersion(h.GPUModel)
	v := minInt(gpuV, cpuCapVersion(h.CPUThreads))
	v = minInt(v, memCapVersion(h.MemTotalMB))
	usedMB := float64(h.MemTotalMB - h.MemFreeMB)
	cpuCost := cpuCostPerWorker(h.CPUThreads)
	for v > 1 {
		cpuOver := h.CPUUsage+cpuCost*float64(v) > resourceCeiling
		gpuOver := h.GPUUsage+gpuCostPerWorker*float64(v) > resourceCeiling
		memOver := h.MemTotalMB > 0 && usedMB+memCostPerWorker*float64(v) > resourceCeiling/100*float64(h.MemTotalMB)
		if !cpuOver && !gpuOver && !memOver {
			break
		}
		v--
	}
	r := rowForVersion(v, encoder)
	return config.ConcurrencyCfg{
		TaskWorkers: 1, VersionWorkers: r.version,
		FFmpegDecoderThreads: r.decoder, FFmpegFilterThreads: r.filter,
		FFmpegFilterComplexThreads: r.complex, FFmpegEncoderThreads: r.encoder,
	}
}
