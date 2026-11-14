//go:build !windows

package sysinfo

import "context"

// Collect 非 Windows 平台不上报硬件快照(全零值),服务端据此回退固化并发。
func Collect(ctx context.Context) Metrics { return Metrics{} }

// CPUUsageOnce 非 Windows 平台恒 0(视为闲置)。
func CPUUsageOnce() float64 { return 0 }

// GPUStatOnce 非 Windows 平台未探测(OK=false),调用方跳过 SM 退避与 VRAM 护栏。
func GPUStatOnce() GPUStat { return GPUStat{} }
