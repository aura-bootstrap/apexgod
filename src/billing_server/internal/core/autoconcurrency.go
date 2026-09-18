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
	// OpenCL 客户端探测到可用的 OpenCL 设备(GPU 色彩流水线的前提)。
	// 未上报=false:老客户端与无独显机器一律走 CPU 滤镜链,不会拿到跑不起来的参数。
	OpenCL bool `json:"opencl"`
	// NVENCSessions 客户端任务开跑前实测的 NVENC 可用会话余量。
	// 消费卡并发会话硬上限会被显卡 Overlay 即时重放/串流等常驻程序挤占,
	// 实测值低于 consumerNVENCSessionCap 时按实测收缩,避免 burst 建会话超限失败。
	// 0=未上报(旧客户端/非 nvenc 档位),按内置上限。
	NVENCSessions int `json:"nvenc_sessions"`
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

// 单版本 worker 的增量成本估算,用于负载收缩(见 shrinkByLoad)。
// 三项均由真机实测校准而非估算——原先的保守估值会系统性压低并发,
// 具体实测依据见各常量与 cpuCostPerWorker 的注释。
const (
	// 实测校准(i9-14900T + RTX 4060 Ti,1080p→720p 含完整滤镜链):
	// 单路 ffmpeg 工作集仅约 360MB(11 路并行共 3956MB),原先按 1200MB/路 估算
	// 高估 3.3 倍,会在中低配机器上白白砍掉并发。取 500 留约 40% 余量,
	// 覆盖长母带与色带/文字叠加带来的波动。
	memCostBaseMB = 500.0
	// gpuCostPerWorker 单路 NVENC 会话的 GPU 占用估算。实测 12 路会话仍能建立
	// 且总吞吐仍在上升,原 10% 偏高,取 6。
	gpuCostPerWorker = 6.0
	// gpuCostGPUChain GPU 色彩链模式下单路的 GPU 净增占用。
	// 实测:12 路时 GPU 总占 77%,扣掉常驻基线的有效部分(约 52%×0.4≈21%),
	// 12 路净增约 56% → 单路约 4.7。比纯 NVENC 的 6.0 低,因为色彩 kernel 与
	// 编码器走不同单元、可重叠执行;设成 6.5 会让 GPU 模式反而少派一路。
	gpuCostGPUChain = 4.7
	// gpuBaselineDiscount 上报的 GPU 占用中真正会与视频编解码抢资源的比例。
	// 实测:本机空闲时 GPU 就有 35-50%(远程串流/桌面合成常驻),但在此基线上
	// 跑 12 路仍只到 77%、41 秒/条——这类占用走不同引擎单元,
	// 全额计入会把并发误砍一半(6 路 = 50 秒/条)。
	gpuBaselineDiscount = 0.4

	// 资源上限按"吞吐优先、稳定兜底"分两档,故意不取同一个数:
	//
	// computeCeiling(CPU/GPU):切片是批处理场景,算力留太多余量等于浪费产出。
	// 整条滤镜链(crop/scale/eq/curves/colorbalance/noise/rotate/drawbox/overlay)
	// 是纯 CPU 软件滤镜,吃满才快;CPU 排队只会变慢,不会崩。
	//
	// memCeiling(内存):内存打满是 OOM 或页交换,表现为整批失败或全机卡死,
	// 与"保证运行稳定性"直接冲突——这里必须留真实余量,不跟着算力一起放宽。
	computeCeiling = 92.0
	memCeiling     = 85.0

	// consumerNVENCSessionCap 消费级 GeForce 的并发 NVENC 会话上限。
	// 实测(RTX 4060 Ti,驱动 596.49):12 路并发全部建会话成功,第 13 路起报
	// "OpenEncodeSessionEx failed: incompatible client key (21)"。新驱动的
	// GeForce 上限已远高于早期的 2-3 路,故取 12——即会话数不再是吞吐瓶颈。
	// 超限的那一路会被客户端回退链悄悄降级软编,导致同批产物耗时/画质不一致。
	consumerNVENCSessionCap = 12
	// mfVersionCap h264_mf(MediaFoundation)吞吐弱于 NVENC,档位封顶。
	mfVersionCap = 2
	// nvencThroughputFloor 走 NVENC 时的版本并发参考下限。
	// 实测:型号表仅 3 档的中端卡(4060 Ti)跑 12 路 NVENC 吞吐最高(15.5x 实时),
	// 证明 GPU 编码不是瓶颈——瓶颈在 CPU 滤镜链。故不让型号表压制并发,
	// 直接放到全局上限,最终值由 CPU 线程档、内存档与负载收缩决定。
	nvencThroughputFloor = maxVersionWorkers
	// threadBudgetRatio 可用逻辑线程预算比例。滤镜链是瓶颈,线程给足才出片快;
	// 留 5% 给引擎自身与系统调度即可。
	threadBudgetRatio = 0.95
	// threadOversubscribe 线程名义超订倍数。
	// -threads/-filter_threads 只是上限而非常驻占用,且滤镜各阶段不同时满载,
	// 实测 12 路×每路 2 线程(名义 48 > 32 物理线程)吞吐最高,故允许适度超订。
	threadOversubscribe = 1.5

	// maxVersionWorkers 版本并发全局上限。
	// 目标口径:单条成品约 10-15 分钟,要做到"平均每分钟产出 1 个"约需 10 路并行,
	// 留到 12 给强机余量。再往上不放开:单机内存与 NVENC 会话都撑不住,
	// 且 ffmpeg 进程过多会互相抢核,总吞吐反而下降。
	maxVersionWorkers = 12
)

// cpuCostPerWorker 单路版本的 CPU 占用估算(百分比)。
// 实测校准(i9-14900T 32 线程 + RTX 4060 Ti,含完整滤镜链的 1080p→720p 转码):
// 8 路总吞吐 12.8x 实时、10 路 13.8x、12 路 15.5x,单调上升未见拐点——
// 说明单路实际占用远低于原先"每路饱和 2 个逻辑线程"(200/threads)的估算,
// 那个高估会让负载收缩过早砍档。按实测取 120/threads(32 线程下约 3.75%/路)。
func cpuCostPerWorker(threads int) float64 {
	if threads <= 0 {
		return 25.0
	}
	return 120.0 / float64(threads)
}

type concRow struct {
	version, decoder, filter, complex, encoder int
}

// 版本并发档位对应的线程行(解码/普通滤镜/复杂滤镜),与显卡推荐表对齐。
// v≤5 沿用经过实测的线程行;v≥6(为达成"平均每分钟 1 个成品"的吞吐目标)不再堆线程——
// 路数多时每路给少量线程即可,总线程量由 solveThreads 按预算兜底,
// 堆多了只会让 10 路互相抢核,反而拖慢总吞吐。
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
		return concRow{v, 2, 2, 2, encoder}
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
		// 型号表原是按"会话数"保守设计的(4060Ti 只给 3),但实测会话上限已到 12,
		// 且滤镜链在 CPU 才是真瓶颈——NVENC 编 1080p 的吞吐远高于滤镜链,
		// 编码器几乎不会先饱和。所以型号档只当参考下限,真正的上限交给 CPU/内存档。
		v, enc := gpuBaseVersion(h.GPUModel)
		if v < nvencThroughputFloor {
			v = nvencThroughputFloor
		}
		sessCap := consumerNVENCSessionCap
		if h.NVENCSessions > 0 {
			// 实测余量优先:Overlay/串流常驻挤占后,按内置上限派并发必撞配额
			sessCap = minInt(sessCap, h.NVENCSessions)
		}
		return minInt(v, sessCap), enc
	case EncoderMF:
		// MediaFoundation 硬编:型号表对 Radeon/Arc 的封顶不再适用(它们走 mf 就是硬编)
		return mfVersionCap, 2
	case EncoderCPU:
		// 软编不占 GPU 会话,版本上限完全交给 CPU 线程档与内存档去 min
		return maxVersionWorkers, 2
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
// 高核段继续放开(不再封顶 6):滤镜链是 CPU 密集的,32 线程以上的机器
// 卡在 6 路等于闲置一半算力,达不到"平均每分钟 1 个成品"的吞吐目标。
// 按每路约 2-4 个逻辑线程折算。
func cpuCapVersion(threads int) int {
	switch {
	case threads <= 0:
		return maxVersionWorkers // 未上报:交给负载收缩兜底
	case threads <= 4:
		return 1
	case threads <= 6:
		return 2
	case threads <= 8:
		return 3
	case threads <= 16:
		return 6
	case threads <= 24:
		return 8
	default:
		// 32 线程实测 12 路仍在涨吞吐(15.5x 实时、38 秒/个),不再设中间档
		return maxVersionWorkers
	}
}

// memCapVersion 物理内存上限档。内存是唯一会真正"压制"吞吐的稳定性约束——
// 算力不够只是慢,内存不够是 OOM/页交换,所以这里的档位比 CPU 档保守。
func memCapVersion(totalMB int64) int {
	switch {
	case totalMB <= 0:
		return maxVersionWorkers // 未上报:交给负载收缩兜底
	// 按实测重设:单路工作集约 360MB,12 路并行共约 4GB。原表按 1200MB/路 设计
	// (48GB 只给 6 路)严重压制吞吐。这里按每路预留 1GB 折算——是实测值的近 3 倍
	// 安全系数,覆盖系统占用、引擎自身与长母带波动。
	case totalMB < 8000:
		return 1
	case totalMB < 12000:
		return 2
	case totalMB < 16000:
		return 3
	case totalMB < 24000:
		return 4
	case totalMB < 32000:
		return 6
	case totalMB < 48000:
		return 8
	default:
		return maxVersionWorkers
	}
}

// EncodePlan 服务端按硬件决定的编码参数(与并发一起下发)。
// 只含性能相关项:codec/preset 决定"编码吃 GPU 还是吃 CPU",
// timeout 必须随并发放大。码率/体积等产出规格项不在此列,全网统一由参数库固化。
type EncodePlan struct {
	Codec   string
	Preset  string
	Timeout int
	// GPUChain 启用 GPU 色彩流水线:把去重的逐像素变换(色温/饱和度/曲线/色彩平衡
	// /旋转/噪点)合成一个 OpenCL kernel 一次算完,取代 CPU 上的逐滤镜遍历。
	// 实测(i9-14900T + RTX 4060 Ti):单路 18.3s→4.3s,12 路并发 40 秒/条,
	// CPU 73%、GPU 64%。前提是客户端上报了可用的 OpenCL 设备(hw.opencl)。
	GPUChain bool
}

// AssignConcurrency 依据硬件快照指派六项并发与编码计划(任务并发恒为 1)。
//
// 目标是"每台机器跑出最大产出速度且保持稳定"。要点:整条滤镜链是纯 CPU 软件滤镜,
// 它才是瓶颈——所以提速主要靠版本并发与滤镜线程,而编码器的作用是"别跟滤镜抢 CPU"
// (硬编把 CPU 让给滤镜,且避开客户端对软编的 80% CPU 限流)。
//
// 三层决策:
//
//	① 能力上限:min(编码器会话上限, CPU 线程档, 内存档);
//	② 负载收缩:算力可吃满到 computeCeiling,内存守 memCeiling(打满即 OOM);
//	③ 线程反解:version_workers×(decoder+filter) 不超线程预算,避免互相抢核。
func AssignConcurrency(h HardwareMetrics, band bool) (map[string]any, EncodePlan) {
	encV, encoderThreads := encoderCapVersion(h)
	v := minInt(encV, cpuCapVersion(h.CPUThreads))
	v = minInt(v, memCapVersion(h.MemTotalMB))
	// GPU 链是否启用只看 OpenCL 可用性(与并发数无关),故可先判定再用于收缩:
	// 它改变单路的 CPU/GPU 成本结构,见 shrinkByLoad。
	v = shrinkByLoad(h, v, band, h.OpenCL)
	row := solveThreads(v, encoderThreads, h.CPUThreads)
	return concurrencyMap(row), planEncode(h, row.version)
}

// 编码器与档位取值(与客户端 ffmpeg 包的常量对应)。
const (
	codecNVENC = "h264_nvenc"
	codecMF    = "h264_mf"
	codecCPU   = "libx264"
	// NVENC 档位:p1 最快画质最差、p7 最慢最省码率。强机给 p4 换速度,
	// 弱机给 p6——弱机本来就慢,画质档位反而是更划算的一侧。
	presetNVENCFast    = "p4"
	presetNVENCBalance = "p6"
	presetCPU          = "veryfast"
	// baseTimeoutSec 单版本超时基线;随并发放大,见 planEncode。
	baseTimeoutSec = 1800
	// strongCPUThreads 判定"强机"的逻辑线程门槛。
	strongCPUThreads = 16
)

// planEncode 按硬件决定编码参数。核心取舍:滤镜链吃满 CPU,所以只要硬编可用就用硬编
// (把 CPU 全留给滤镜,并避开客户端对软编的 80% CPU 限流);硬编不可用才落到 libx264,
// 此时并发已由 encoderCapVersion 交给 CPU 线程档去压,不会超卖。
//
// timeout 随并发放大:并发越高单版本墙钟越长,固定 1800s 会把正常产物超时误杀,
// 那是"提高并发反而降低产出"的陷阱。
func planEncode(h HardwareMetrics, versionWorkers int) EncodePlan {
	timeout := baseTimeoutSec * versionWorkers
	if timeout < baseTimeoutSec {
		timeout = baseTimeoutSec
	}
	// GPU 色彩流水线:有 OpenCL 就开。滤镜链是整条流水线的主瓶颈,搬到 GPU 后
	// CPU 只剩解码与编码调度,两边并行吃满(实测单路提速 3.7 倍)。
	gpu := h.OpenCL
	switch h.Encoder {
	case EncoderNVENC:
		preset := presetNVENCBalance
		if isProGPU(h.GPUModel) || h.CPUThreads >= strongCPUThreads {
			preset = presetNVENCFast
		}
		return EncodePlan{Codec: codecNVENC, Preset: preset, Timeout: timeout, GPUChain: gpu}
	case EncoderMF:
		// h264_mf 不吃 -preset(客户端改用 -hw_encoding 1)
		return EncodePlan{Codec: codecMF, Timeout: timeout, GPUChain: gpu}
	case EncoderCPU:
		return EncodePlan{Codec: codecCPU, Preset: presetCPU, Timeout: timeout, GPUChain: gpu}
	default:
		// 未上报实测编码器:不猜编码器(猜错会导致并发与实际编码器错配),
		// 留空让参数库固化的 encode 段生效;timeout 仍随并发放大
		return EncodePlan{Timeout: timeout, GPUChain: gpu}
	}
}

// shrinkByLoad 第二层:按他人占用把版本并发收缩到预估放得下的档位。
// 算力(CPU/GPU)可吃到 computeCeiling——吞吐优先,排队只是变慢;
// 内存守更严的 memCeiling。高占用逐档降(下限 1),不一刀切归 1;
// 真正的硬底线只有一条——可用物理内存装不下一个版本,那是会 OOM 的情形。
func shrinkByLoad(h HardwareMetrics, v int, band, gpuChain bool) int {
	memCost := memCostFor(band)
	if h.MemTotalMB > 0 && float64(h.MemFreeMB) < memCost {
		return 1
	}
	usedMB := float64(h.MemTotalMB - h.MemFreeMB)
	cpuCost := cpuCostPerWorker(h.CPUThreads)
	gpuCost := gpuCostPerWorker
	if gpuChain {
		// GPU 链下 CPU 只剩解码与编码调度,单路成本减半;
		// GPU 侧实测 12 路才到 77%,单路约 6.5(原 6 未含色彩 kernel)。
		cpuCost /= 2
		gpuCost = gpuCostGPUChain
	}
	cpuBase := h.loadBaseline()
	// GPU 基线要打折:实测本机空闲时 GPU 就有 35-50%(远程串流/桌面合成常驻),
	// 但在这个基线上跑 12 路仍只到 77%、41 秒/条——说明这类占用与视频
	// 编解码走不同的引擎单元,线性相加会把并发误砍到一半(6 路 = 50 秒/条)。
	gpuBase := h.GPUUsage * gpuBaselineDiscount
	for v > 1 {
		// 算力可吃满(排队只是变慢),内存必须留余量(打满即 OOM/页交换)
		cpuOver := cpuBase+cpuCost*float64(v) > computeCeiling
		gpuOver := gpuBase+gpuCost*float64(v) > computeCeiling
		memOver := h.MemTotalMB > 0 &&
			usedMB+memCost*float64(v) > memCeiling/100*float64(h.MemTotalMB)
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
	//
	// 允许名义超订:-threads/-filter_threads 是上限而非常驻占用,滤镜各阶段也不会
	// 同时满载。实测 12 路×每路 2 线程(名义 48 > 32 物理线程)取得最高吞吐 15.5x,
	// 而按"名义不超物理"切分会把高并发下每路压到 1 线程,反而更慢。
	perVersion := int(float64(budget)*threadOversubscribe) / v
	if perVersion < 2 {
		perVersion = 2 // 每路至少给解码 1 + 滤镜 1
	}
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
	// opencl 同为优化输入:非布尔值视为未上报,走 CPU 链
	if v, ok := raw["opencl"].(bool); ok {
		h.OpenCL = v
	}
	// nvenc_sessions 同为优化输入:负数/非整数视为未上报(0),按内置会话上限
	if f, ok := num("nvenc_sessions"); ok && f >= 0 && f == float64(int64(f)) {
		h.NVENCSessions = int(f)
	}
	return h, true
}
