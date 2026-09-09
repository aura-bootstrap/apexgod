package autoconc

import (
	"testing"

	"fengshen-slicer/internal/sysinfo"
)

// 本文件的首要职责:守护「开发版本地指派」与「服务端 AssignConcurrency」的一致性。
// 两者是同一算法的两份副本(开发版不连服务器),历史上就是靠人工同步——
// 期望值写死在这里,服务端改了策略而没同步过来时本文件必红。
//
// 期望值来源:与 card_server/internal/core/autoconcurrency_test.go 的同名场景逐项对齐。

type want struct {
	version, decoder, filter, complex, encoder int
}

func assertRow(t *testing.T, name string, h sysinfo.Metrics, band bool, w want) {
	t.Helper()
	got := Assign(h, band)
	if got.VersionWorkers != w.version || got.FFmpegDecoderThreads != w.decoder ||
		got.FFmpegFilterThreads != w.filter || got.FFmpegFilterComplexThreads != w.complex ||
		got.FFmpegEncoderThreads != w.encoder {
		t.Fatalf("%s: got v=%d dec=%d flt=%d cplx=%d enc=%d, want v=%d dec=%d flt=%d cplx=%d enc=%d",
			name, got.VersionWorkers, got.FFmpegDecoderThreads, got.FFmpegFilterThreads,
			got.FFmpegFilterComplexThreads, got.FFmpegEncoderThreads,
			w.version, w.decoder, w.filter, w.complex, w.encoder)
	}
	if got.TaskWorkers != 1 {
		t.Fatalf("%s: 任务并发应恒为 1, got %d", name, got.TaskWorkers)
	}
}

// 与服务端逐项比对的黄金用例:任一条不符即说明两份副本已漂移。
func TestAssignMatchesServerPolicy(t *testing.T) {
	idle := func(gpu string, threads int, freeMB, totalMB int64, enc string) sysinfo.Metrics {
		return sysinfo.Metrics{
			GPUModel: gpu, CPUThreads: threads, CPUUsage: 5, GPUUsage: 5,
			MemFreeMB: freeMB, MemTotalMB: totalMB, Encoder: enc,
		}
	}
	cases := []struct {
		name string
		h    sysinfo.Metrics
		band bool
		w    want
	}{
		// 消费级 NVENC:型号表 5 档被会话上限压到 3
		{"4090/32t nvenc", idle("NVIDIA GeForce RTX 4090", 32, 48000, 64000, EncoderNVENC),
			false, want{3, 4, 2, 2, 1}},
		// 专业卡不受会话上限约束
		{"A6000/32t nvenc", idle("NVIDIA RTX A6000", 32, 48000, 64000, EncoderNVENC),
			false, want{5, 3, 2, 2, 1}},
		// 软编:版本上限交给线程档,线程数被预算压低,编码线程 2
		{"4090/32t cpu", idle("NVIDIA GeForce RTX 4090", 32, 48000, 64000, EncoderCPU),
			false, want{6, 2, 2, 2, 2}},
		// h264_mf:封顶 2、编码线程 2
		{"RX7900/32t mf", idle("AMD Radeon RX 7900 XTX", 32, 48000, 64000, EncoderMF),
			false, want{2, 3, 2, 2, 2}},
		// encoder 未上报(旧路径):回退 GPU 型号表
		{"legacy 3060/16t", idle("NVIDIA GeForce RTX 3060", 16, 48000, 64000, ""),
			false, want{2, 3, 2, 2, 1}},
		{"legacy 4090/32t", idle("NVIDIA GeForce RTX 4090", 32, 48000, 64000, ""),
			false, want{5, 3, 2, 2, 1}},
		{"legacy 1050ti/8t", idle("NVIDIA GeForce GTX 1050 Ti", 8, 48000, 64000, ""),
			false, want{1, 2, 1, 1, 1}},
		{"legacy UHD770/16t", idle("Intel(R) UHD Graphics 770", 16, 48000, 64000, ""),
			false, want{1, 2, 1, 1, 2}},
		{"legacy unknown/16t", idle("Unknown Display Adapter", 16, 48000, 64000, ""),
			false, want{1, 2, 1, 1, 1}},
		// CPU 线程档封顶
		{"4090/4t", idle("RTX 4090", 4, 24000, 32000, EncoderNVENC), false, want{1, 2, 1, 1, 1}},
		// 内存档封顶
		{"4090/32t 8GB", idle("RTX 4090", 32, 4000, 8000, EncoderNVENC), false, want{1, 2, 1, 1, 1}},
	}
	for _, c := range cases {
		assertRow(t, c.name, c.h, c.band, c.w)
	}
}

// 线程反解:version×(decoder+filter) 不得超过线程预算。
func TestAssignNoThreadOversell(t *testing.T) {
	for _, threads := range []int{4, 6, 8, 16, 24, 32, 64} {
		for _, enc := range []string{EncoderNVENC, EncoderMF, EncoderCPU, ""} {
			got := Assign(sysinfo.Metrics{
				GPUModel: "NVIDIA GeForce RTX 4090", CPUThreads: threads,
				CPUUsage: 5, GPUUsage: 5, MemFreeMB: 96000, MemTotalMB: 128000,
				Encoder: enc,
			}, false)
			perVersion := got.FFmpegDecoderThreads + got.FFmpegFilterThreads
			budget := int(float64(threads) * threadBudgetRatio)
			if got.VersionWorkers*perVersion > budget {
				t.Fatalf("threads=%d encoder=%q 超卖: %d×%d > %d",
					threads, enc, got.VersionWorkers, perVersion, budget)
			}
			if got.FFmpegDecoderThreads < got.FFmpegFilterThreads {
				t.Fatalf("threads=%d encoder=%q 解码线程不应低于滤镜线程: %+v", threads, enc, got)
			}
		}
	}
}

// 高占用逐档收缩而非一刀切;可用内存装不下一个版本才是硬底线。
func TestAssignLoadShrink(t *testing.T) {
	busy := sysinfo.Metrics{
		GPUModel: "RTX 4090", CPUThreads: 32, CPUUsage: 85, GPUUsage: 10,
		MemFreeMB: 24000, MemTotalMB: 32000, Encoder: EncoderNVENC,
	}
	if got := Assign(busy, false); got.VersionWorkers != 1 {
		t.Fatalf("CPU 85%% 应收缩到 v1: %+v", got)
	} else if got.FFmpegDecoderThreads != 2 {
		t.Fatalf("收缩到 v1 仍应给档位线程,不是全 1 退化: %+v", got)
	}
	floor := sysinfo.Metrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32, CPUUsage: 5, GPUUsage: 5,
		MemFreeMB: 800, MemTotalMB: 32000, Encoder: EncoderNVENC,
	}
	if got := Assign(floor, false); got.VersionWorkers != 1 {
		t.Fatalf("可用内存不足单版本估值应强制 v1: %+v", got)
	}
}

// CPU 中位数优先于单次瞬时值:一次采样峰值不该压低整个任务的并发。
func TestAssignPrefersAvgUsage(t *testing.T) {
	h := sysinfo.Metrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32,
		CPUUsage: 95, CPUUsageAvg: 10, GPUUsage: 5,
		MemFreeMB: 48000, MemTotalMB: 64000, Encoder: EncoderNVENC,
	}
	withAvg := Assign(h, false).VersionWorkers
	h.CPUUsageAvg = 0
	spikeOnly := Assign(h, false).VersionWorkers
	if withAvg <= spikeOnly {
		t.Fatalf("中位数应压过瞬时峰值: avg=%d spike=%d", withAvg, spikeOnly)
	}
}

// 色带开启抬高单版本内存估值,内存紧张时档位不应更高。
func TestAssignBandRaisesMemoryCost(t *testing.T) {
	h := sysinfo.Metrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32, CPUUsage: 5, GPUUsage: 5,
		MemFreeMB: 9000, MemTotalMB: 32000, Encoder: EncoderNVENC,
	}
	if Assign(h, true).VersionWorkers > Assign(h, false).VersionWorkers {
		t.Fatal("色带开启不应得到更高并发")
	}
}
