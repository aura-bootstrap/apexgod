// Package sysinfo 任务请求上报的硬件快照:CPU 型号/占用、GPU 型号/占用、剩余内存
// (另附 mem_total_mb/cpu_threads 两个辅助项,供 80% 余量计算)。
package sysinfo

import (
	"math"
	"sort"
	"strings"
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
	// OpenCL 本机 GPU 色彩流水线是否可用,由调用方注入(真跑一次 kernel 判定)。
	// false=不可用:服务端不会下发 GPU 链,客户端走 CPU 滤镜链。
	OpenCL bool `json:"opencl"`
	// NVENCSessions 当前可用的 NVENC 并发会话余量(任务开跑前实测)。
	// 消费卡有并发会话硬上限且被常驻程序挤占;0=未探测/不适用,服务端按内置上限。
	NVENCSessions int `json:"nvenc_sessions"`
	// GPUUsageAvg 多次采样的 GPU SM 占用中位数(抗瞬时峰值,与 CPUUsageAvg 同理)。
	// 百分比驱动调度用它判 SM 是否接近饱和,而非被单帧 prefill 峰值劫持。
	GPUUsageAvg float64 `json:"gpu_usage_avg"`
	// GPUEncoderUsage NVENC 编码引擎占用(与 SM 分离:编码走独立 ASIC,
	// 不随 SM 饱和而退避)。多次采样中位数;0=未探测/无 NVIDIA 工具。
	GPUEncoderUsage float64 `json:"gpu_encoder_usage"`
	// VRAMUsedMB / VRAMTotalMB 显存占用与总量(MB)。VRAM 是选片(llama+whisper)
	// 与出片(NVENC+OpenCL)并发时唯一的硬护栏:余量不足须封顶出片会话防 OOM。
	// 0=未探测/无 NVIDIA 工具,调用方据此跳过显存护栏。
	VRAMUsedMB  int64 `json:"vram_used_mb"`
	VRAMTotalMB int64 `json:"vram_total_mb"`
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
	hw["opencl"] = m.OpenCL // 恒上报:false 也是明确信息(不可用)
	// 探测过才上报:0=未探测,服务端用内置上限而非当成"没有可用会话"
	if m.NVENCSessions > 0 {
		hw["nvenc_sessions"] = m.NVENCSessions
	}
	// 以下均为 V3 纯新增键:仅在实测到时上报,未探测(零值)省略,
	// 旧服务端忽略未知键、V2 线协议逐字不变。
	if m.GPUUsageAvg > 0 {
		hw["gpu_usage_avg"] = round1(m.GPUUsageAvg)
	}
	if m.GPUEncoderUsage > 0 {
		hw["gpu_encoder_usage"] = round1(m.GPUEncoderUsage)
	}
	if m.VRAMTotalMB > 0 {
		hw["vram_used_mb"] = m.VRAMUsedMB
		hw["vram_total_mb"] = m.VRAMTotalMB
	}
	return hw
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// GPUStat 运行期单次 GPU 快照,供百分比驱动调度反馈(SM 退避 / VRAM 硬护栏)。
// OK=false 表示未探测(无 NVIDIA 工具/查询失败),调用方不得当成"占用为零"。
type GPUStat struct {
	SMUsage      float64
	EncoderUsage float64
	VRAMUsedMB   int64
	VRAMTotalMB  int64
	OK           bool
}

// VRAMHeadroomMB 显存余量(MB);未探测返回 0。
func (s GPUStat) VRAMHeadroomMB() int64 {
	if !s.OK || s.VRAMTotalMB <= 0 {
		return 0
	}
	return s.VRAMTotalMB - s.VRAMUsedMB
}

// 虚拟显示器驱动特征:远程控制/串流工具装的假适配器,不是真实显卡。
var virtualGPUMarkers = []string{
	"ORAY", "IDDDRIVER", "GAMEVIEWER", "VIRTUAL", "REMOTE", "MIRROR",
	"BASIC DISPLAY", "PARSEC", "SUNSHINE", "SPACEDESK", "DUMMY",
}

// 真实显卡厂商/系列关键词。
var realGPUMarkers = []string{
	"NVIDIA", "GEFORCE", "RTX", "GTX", "QUADRO", "TESLA",
	"RADEON", "AMD", "ARC", "INTEL", "UHD", "IRIS",
}

// pickRealGPU 从显卡名列表里挑出真实显卡。
// 必要性:装了向日葵/GameViewer 一类远程工具的机器上,WMI 列出的第一个适配器常是
// 虚拟显示器驱动。若把它当显卡上报,服务端型号表匹配不到,会按最低档派并发,
// 白白压死这台机器的吞吐(实测 i9+4060Ti 的机器就会被认成未知显卡)。
func pickRealGPU(names []string) string {
	var fallback string
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		upper := strings.ToUpper(name)
		if containsAny(upper, virtualGPUMarkers) {
			continue
		}
		if containsAny(upper, realGPUMarkers) {
			return name
		}
		if fallback == "" {
			fallback = name
		}
	}
	return fallback
}

func containsAny(s string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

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
