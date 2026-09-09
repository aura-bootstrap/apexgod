package core

import "strings"

// autoconcurrency.go 自动并发指派:verify-task 携带 hw 五项指标(CPU 型号/占用、GPU 型号/占用、
// 剩余内存)时,按显卡档位表 + CPU 线程上限 + 内存上限取最小值,再做 80% 余量收缩。
// 关闭自动并发时不调用本文件,所有客户端共用参数库固化的 concurrency 段。

// HardwareMetrics 客户端任务请求上报的硬件快照(mem_total_mb/cpu_threads 为 80% 余量计算辅助项)。
type HardwareMetrics struct {
	CPUModel   string  `json:"cpu_model"`
	CPUUsage   float64 `json:"cpu_usage"`
	GPUModel   string  `json:"gpu_model"`
	GPUUsage   float64 `json:"gpu_usage"`
	MemFreeMB  int64   `json:"mem_free_mb"`
	MemTotalMB int64   `json:"mem_total_mb"`
	CPUThreads int     `json:"cpu_threads"`
}

// 单版本 worker 的增量成本估算,用于 80% 上限收缩:
// CPU 按每 worker 饱和约 2 个逻辑线程折算(线程越多单 worker 占比越小);
// GPU 每 NVENC 会话约 10%;内存每 worker 约 1200MB。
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

// 版本并发档位对应的线程行(解码/普通滤镜/复杂滤镜),与显卡推荐表对齐。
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

// gpuBaseVersion 显卡档位表:按型号子串匹配(先特异后泛化),返回版本并发上限与编码器线程。
func gpuBaseVersion(model string) (version, encoder int) {
	m := strings.ToUpper(model)
	encoder = 1 // NVENC 会话吞吐不随线程数提升,固定 1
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
		encoder = 2 // 无 NVENC:回退编码吃 CPU,线程 2 且档位封顶 2
		if strings.Contains(m, "RX 5") || strings.Contains(m, "RX 6") ||
			strings.Contains(m, "RX 7") || strings.Contains(m, "RX 9") {
			return 2, encoder
		}
		return 1, encoder
	case strings.Contains(m, "ARC"):
		encoder = 2 // QSV 未确认前按保守档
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
		return 1, 1 // 未知显卡:最低档
	}
}

// cpuCapVersion CPU 线程数上限(逻辑线程):与显卡档取更小值。
func cpuCapVersion(threads int) int {
	switch {
	case threads <= 0:
		return 6 // 未上报:不施加 CPU 上限(仍有 80% 余量收缩兜底)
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

// memCapVersion 物理内存上限档。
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

// AssignConcurrency 依据硬件快照指派六项并发(任务并发恒为 1)。
// 请求时 CPU/内存/GPU 任一占用已 ≥80% → 全 1 最低并发;否则按档位取最小值后,
// 以单 worker 增量成本收缩版本并发,保证预估运行占用不超过 80%。
func AssignConcurrency(h HardwareMetrics) map[string]any {
	if h.CPUUsage >= resourceCeiling || h.GPUUsage >= resourceCeiling ||
		(h.MemTotalMB > 0 && float64(h.MemTotalMB-h.MemFreeMB)/float64(h.MemTotalMB)*100 >= resourceCeiling) {
		return concurrencyMap(concRow{1, 1, 1, 1, 1})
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
	return concurrencyMap(rowForVersion(v, encoder))
}

func concurrencyMap(r concRow) map[string]any {
	return map[string]any{
		"task_workers":                  1,
		"version_workers":               r.version,
		"ffmpeg_decoder_threads":        r.decoder,
		"ffmpeg_filter_threads":         r.filter,
		"ffmpeg_filter_complex_threads": r.complex,
		"ffmpeg_encoder_threads":        r.encoder,
	}
}

// ParseHardwareMetrics 解析 task_info.hw;缺失或字段非法返回 ok=false(调用方回退固化并发)。
func ParseHardwareMetrics(ti map[string]any) (HardwareMetrics, bool) {
	raw, ok := ti["hw"].(map[string]any)
	if !ok {
		return HardwareMetrics{}, false
	}
	h := HardwareMetrics{}
	if s, ok := raw["cpu_model"].(string); ok {
		h.CPUModel = s
	}
	if s, ok := raw["gpu_model"].(string); ok {
		h.GPUModel = s
	}
	num := func(k string) (float64, bool) {
		f, ok := raw[k].(float64)
		return f, ok
	}
	if f, ok := num("cpu_usage"); ok {
		if f < 0 || f > 100 {
			return HardwareMetrics{}, false
		}
		h.CPUUsage = f
	}
	if f, ok := num("gpu_usage"); ok {
		if f < 0 || f > 100 {
			return HardwareMetrics{}, false
		}
		h.GPUUsage = f
	}
	if f, ok := num("mem_free_mb"); ok {
		if f < 0 {
			return HardwareMetrics{}, false
		}
		h.MemFreeMB = int64(f)
	}
	if f, ok := num("mem_total_mb"); ok {
		if f < 0 {
			return HardwareMetrics{}, false
		}
		h.MemTotalMB = int64(f)
	}
	if f, ok := num("cpu_threads"); ok {
		if f < 0 || f != float64(int64(f)) {
			return HardwareMetrics{}, false
		}
		h.CPUThreads = int(f)
	}
	return h, true
}
