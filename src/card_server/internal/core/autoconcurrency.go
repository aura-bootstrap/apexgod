package core

import "strings"

// autoconcurrency.go 自动并发指派:verify-task 携带 hw 快照时按三层决策指派六项并发——
// ① 能力上限(客户端实测编码器档位 / CPU 线程档 / 内存档取最小值)、
// ② 负载收缩(按他人占用逐档降,不再一刀切全 1)、
// ③ 线程反解(保证 version_workers×线程数 不超线程预算)。
// 关闭自动并发时不调用本文件,所有客户端共用参数库固化的 concurrency 段。
//
// 注意:开发版 src/dev_client/backend/internal/autoconc/autoconc.go 是本算法的本地副本
// (开发版不连服务器),两边逻辑必须同步;dev 侧有一致性测试守护。

// HardwareMetrics 客户端任务请求上报的硬件快照(mem_total_mb/cpu_threads 为 80% 余量计算辅助项)。
// Encoder/CPUUsageAvg 为新增可选项:旧客户端不上报时分别回退到 GPU 型号表与单次 CPUUsage。
type HardwareMetrics struct {
	CPUModel   string  `json:"cpu_model"`
	CPUUsage   float64 `json:"cpu_usage"`
	GPUModel   string  `json:"gpu_model"`
	GPUUsage   float64 `json:"gpu_usage"`
	MemFreeMB  int64   `json:"mem_free_mb"`
	MemTotalMB int64   `json:"mem_total_mb"`
	CPUThreads int     `json:"cpu_threads"`
	// Encoder 客户端启动自检实测的编码器档位:EncoderNVENC/EncoderMF/EncoderCPU;
	// 空串=未上报(旧客户端或判定未完成),按 GPU 型号表回退。
	Encoder string `json:"encoder"`
	// CPUUsageAvg 多次采样的 CPU 占用中位数(0 = 未上报,用 CPUUsage 兜底)。
	CPUUsageAvg float64 `json:"cpu_usage_avg"`
}

// 客户端实测编码器档位取值(与 ffmpeg.Runner 的回退链 nvenc → h264_mf → libx264 对应)。
const (
	EncoderNVENC = "nvenc"
	EncoderMF    = "mf"
	EncoderCPU   = "cpu"
)

// loadBaseline CPU 占用基线:优先多次采样中位数,回退单次瞬时值。
// 用中位数是因为单次 300ms 采样会被杀毒扫描/解压之类的瞬时峰值劫持,
// 而一次误判会锁死整个任务(可能几十分钟)的全程并发。
func (h HardwareMetrics) loadBaseline() float64 {
	if h.CPUUsageAvg > 0 {
		return h.CPUUsageAvg
	}
	return h.CPUUsage
}

// 单版本 worker 的增量成本估算,用于 80% 上限收缩:
// CPU 按每 worker 饱和约 2 个逻辑线程折算(线程越多单 worker 占比越小);
// GPU 每 NVENC 会话约 10%;内存基线每 worker 约 1200MB(再按滤镜规模加成,见 memCostFor)。
const (
	gpuCostPerWorker = 10.0
	memCostBaseMB    = 1200.0
	resourceCeiling  = 80.0

	// consumerNVENCSessionCap 消费级 GeForce 的并发 NVENC 会话保守上限。
	// 驱动对同时编码会话有硬限制,超出的那一路建会话失败会被客户端回退链悄悄降级成软编,
	// 导致同一批产物耗时/画质不一致——宁可少派一路。专业卡(Quadro/Tesla/A 系列)不受此限。
	consumerNVENCSessionCap = 3
	// mfVersionCap h264_mf(MediaFoundation)吞吐弱于 NVENC,档位封顶。
	mfVersionCap = 2
	// threadBudgetRatio 可用逻辑线程预算比例:version_workers×(decoder+filter) 不得超过它。
	threadBudgetRatio = 0.8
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

// isProGPU 专业卡(不受消费级 NVENC 会话上限约束)。
func isProGPU(model string) bool {
	m := strings.ToUpper(model)
	for _, kw := range []string{"QUADRO", "TESLA", "A6000", "A5000", "A4500", "A4000", "RTX A"} {
		if strings.Contains(m, kw) {
			return true
		}
	}
	return false
}

// encoderCapVersion 第一层能力上限:按客户端实测的编码器档位决定版本并发上限与编码器线程数。
// 这取代了"按 GPU 型号猜 NVENC"——型号是 4090 但 NVENC 探测不可用时实际走软编,
// 再按 4090 派 5 路会让 5 个 libx264 抢 CPU。encoder 未上报(旧客户端)时回退型号表。
func encoderCapVersion(h HardwareMetrics) (version, encoderThreads int) {
	switch h.Encoder {
	case EncoderNVENC:
		v, enc := gpuBaseVersion(h.GPUModel)
		if !isProGPU(h.GPUModel) {
			v = minInt(v, consumerNVENCSessionCap)
		}
		return v, enc
	case EncoderMF:
		// MediaFoundation 硬编:型号表对 Radeon/Arc 的封顶不再适用(它们走 mf 就是硬编)
		return mfVersionCap, 2
	case EncoderCPU:
		// 软编不占 GPU 会话,版本上限完全交给 CPU 线程档与内存档(返回 6 让 min 生效)
		return 6, 2
	default:
		return gpuBaseVersion(h.GPUModel) // 未上报:与改动前行为一致
	}
}

// memCostFor 单版本内存成本估算:基线 + 滤镜规模加成。
// 色带开启时多一层叠加滤镜与文字渲染,内存占用明显高于纯转码。
func memCostFor(band bool) float64 {
	if band {
		return memCostBaseMB * 1.5
	}
	return memCostBaseMB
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

// AssignConcurrency 依据硬件快照指派六项并发(任务并发恒为 1)。三层决策:
//
//	① 能力上限:min(编码器会话上限, CPU 线程档, 内存档);
//	② 负载收缩:按他人占用软降档(不再"任一项≥80% 就全 1"——那让一个瞬时噪声
//	   锁死整个任务的全程并发);唯一硬底线是可用内存装不下一个版本;
//	③ 线程反解:保证 version_workers×(decoder+filter) 不超过线程预算,消除乘积超卖。
func AssignConcurrency(h HardwareMetrics, band bool) map[string]any {
	encV, encoderThreads := encoderCapVersion(h)
	v := minInt(encV, cpuCapVersion(h.CPUThreads))
	v = minInt(v, memCapVersion(h.MemTotalMB))
	v = shrinkByLoad(h, v, band)
	return concurrencyMap(solveThreads(v, encoderThreads, h.CPUThreads))
}

// shrinkByLoad 第二层:按他人占用把版本并发收缩到预估不超 80% 的档位。
// 与旧实现的区别:高占用不再直接归 1,而是逐档降到放得下为止(下限 1);
// 真正的硬底线只有一条——可用物理内存装不下一个版本,那是会 OOM 的情形。
func shrinkByLoad(h HardwareMetrics, v int, band bool) int {
	memCost := memCostFor(band)
	if h.MemTotalMB > 0 && float64(h.MemFreeMB) < memCost {
		return 1
	}
	usedMB := float64(h.MemTotalMB - h.MemFreeMB)
	cpuCost := cpuCostPerWorker(h.CPUThreads)
	cpuBase := h.loadBaseline()
	for v > 1 {
		cpuOver := cpuBase+cpuCost*float64(v) > resourceCeiling
		gpuOver := h.GPUUsage+gpuCostPerWorker*float64(v) > resourceCeiling
		memOver := h.MemTotalMB > 0 &&
			usedMB+memCost*float64(v) > resourceCeiling/100*float64(h.MemTotalMB)
		if !cpuOver && !gpuOver && !memOver {
			break
		}
		v--
	}
	return v
}

// solveThreads 第三层:在已定版本并发下反解四类线程。
// 档位表的线程行只是期望值——version_workers×decoder_threads 才是真实解码线程总量,
// 高配档查表结果(如 6 版本×6 解码)会超卖,这里按线程预算等比缩减到放得下。
// encoder 线程由编码器类型决定,不参与缩减。
func solveThreads(v, encoderThreads, threads int) concRow {
	r := rowForVersion(v, encoderThreads)
	if threads <= 0 {
		return r // 未上报线程数:沿用档位表期望值
	}
	budget := int(float64(threads) * threadBudgetRatio)
	if budget < 1 {
		budget = 1
	}
	// 每版本可分配的解码+滤镜线程配额。缩减时保持档位表固有的 decoder≥filter
	// (解码更重且更可并行,不该先被砍):砍较大的一项,相等时砍 filter。
	perVersion := budget / v
	for r.decoder+r.filter > perVersion && (r.decoder > 1 || r.filter > 1) {
		if r.filter > 1 && r.filter >= r.decoder {
			r.filter--
			continue
		}
		if r.decoder > 1 {
			r.decoder--
			continue
		}
		break
	}
	// 复杂滤镜线程不超过普通滤镜(复杂滤镜链更重,给多了只会互相抢)
	r.complex = minInt(r.complex, r.filter)
	if r.complex < 1 {
		r.complex = 1
	}
	return r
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
	if f, ok := num("cpu_usage_avg"); ok {
		if f < 0 || f > 100 {
			return HardwareMetrics{}, false
		}
		h.CPUUsageAvg = f
	}
	// encoder 只是优化输入,非法值留空走型号表回退,不拖垮整个任务
	if s, ok := raw["encoder"].(string); ok {
		switch s {
		case EncoderNVENC, EncoderMF, EncoderCPU:
			h.Encoder = s
		}
	}
	return h, true
}
