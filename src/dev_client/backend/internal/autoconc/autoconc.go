// Package autoconc 开发版本地自动并发指派:与 card_server 服务端 AssignConcurrency
// 同一套三层决策(能力上限 → 负载收缩 → 线程反解),供不连服务器的开发版按本机硬件
// 指派六项并发。两边逻辑必须逐项一致,由 autoconc_test.go 的一致性用例守护。
//
// 本文件由 服务端 autoconcurrency.go 机械转写而来(仅换边界类型与函数名),
// 改算法时先改服务端再同步过来。
package autoconc

import (
	"strings"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/sysinfo"
)

// 实测编码器档位取值(与 ffmpeg 回退链 nvenc → h264_mf → libx264 对应;
// 与服务端 core.Encoder* 常量同值)。
const (
	EncoderNVENC = "nvenc"
	EncoderMF    = "mf"
	EncoderCPU   = "cpu"
)

// loadBaseline CPU 占用基线:优先多次采样中位数,回退单次瞬时值。
// 单次 300ms 采样会被瞬时峰值劫持,而一次误判会压低整个任务的全程并发。
func loadBaseline(h sysinfo.Metrics) float64 {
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
func encoderCapVersion(h sysinfo.Metrics) (version, encoderThreads int) {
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

// Assign 依据硬件快照指派六项并发(任务并发恒为 1)。三层决策:
//
//	① 能力上限:min(编码器会话上限, CPU 线程档, 内存档);
//	② 负载收缩:按他人占用软降档(不再"任一项≥80% 就全 1"——那让一个瞬时噪声
//	   锁死整个任务的全程并发);唯一硬底线是可用内存装不下一个版本;
//	③ 线程反解:保证 version_workers×(decoder+filter) 不超过线程预算,消除乘积超卖。
func Assign(h sysinfo.Metrics, band bool) config.ConcurrencyCfg {
	encV, encoderThreads := encoderCapVersion(h)
	v := minInt(encV, cpuCapVersion(h.CPUThreads))
	v = minInt(v, memCapVersion(h.MemTotalMB))
	v = shrinkByLoad(h, v, band)
	return concurrencyCfg(solveThreads(v, encoderThreads, h.CPUThreads))
}

// shrinkByLoad 第二层:按他人占用把版本并发收缩到预估不超 80% 的档位。
// 与旧实现的区别:高占用不再直接归 1,而是逐档降到放得下为止(下限 1);
// 真正的硬底线只有一条——可用物理内存装不下一个版本,那是会 OOM 的情形。
func shrinkByLoad(h sysinfo.Metrics, v int, band bool) int {
	memCost := memCostFor(band)
	if h.MemTotalMB > 0 && float64(h.MemFreeMB) < memCost {
		return 1
	}
	usedMB := float64(h.MemTotalMB - h.MemFreeMB)
	cpuCost := cpuCostPerWorker(h.CPUThreads)
	cpuBase := loadBaseline(h)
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

func concurrencyCfg(r concRow) config.ConcurrencyCfg {
	return config.ConcurrencyCfg{
		TaskWorkers: 1, VersionWorkers: r.version,
		FFmpegDecoderThreads: r.decoder, FFmpegFilterThreads: r.filter,
		FFmpegFilterComplexThreads: r.complex, FFmpegEncoderThreads: r.encoder,
	}
}
