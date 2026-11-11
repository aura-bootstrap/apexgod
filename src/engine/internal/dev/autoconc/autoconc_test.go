package autoconc

import (
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/shared/sysinfo"
)

// 本文件的首要职责:守护「开发版本地指派」与「服务端 AssignConcurrency」的一致性。
// 两者是同一算法的两份副本(开发版不连服务器),历史上就是靠人工同步——
// 断言用当前常量与相对关系表达不变式,服务端改了策略而没同步过来时本文件必红。
//
// 与 billing_server/internal/core/autoconcurrency_test.go 的同名场景保持对应。

// assignConc 测试辅助:只取并发部分(编码计划由专门用例覆盖)。
func assignConc(h sysinfo.Metrics, band bool) config.ConcurrencyCfg {
	conc, _ := Assign(h, band)
	return conc
}

// 与服务端逐项比对的黄金用例:任一条不符即说明两份副本已漂移。
func TestAssignMatchesServerPolicy(t *testing.T) {
	idle := func(gpu string, threads int, freeMB, totalMB int64, enc string) sysinfo.Metrics {
		return sysinfo.Metrics{
			GPUModel: gpu, CPUThreads: threads, CPUUsage: 5, GPUUsage: 5,
			MemFreeMB: freeMB, MemTotalMB: totalMB, Encoder: enc,
		}
	}
	// 强机:实测证明 GPU 编码不是瓶颈,NVENC/软编都应放到全局上限
	strongNVENC := assignConc(idle("NVIDIA GeForce RTX 4090", 32, 48000, 65536, EncoderNVENC), false)
	strongPro := assignConc(idle("NVIDIA RTX A6000", 32, 48000, 65536, EncoderNVENC), false)
	strongCPU := assignConc(idle("NVIDIA GeForce RTX 4090", 32, 48000, 65536, EncoderCPU), false)
	for name, got := range map[string]int{
		"消费级 NVENC": strongNVENC.TaskScheduling.VersionsPerTask,
		"专业卡 NVENC": strongPro.TaskScheduling.VersionsPerTask,
		"软编":        strongCPU.TaskScheduling.VersionsPerTask,
	} {
		if got != maxVersionWorkers {
			t.Fatalf("强机 %s 应达到全局上限 %d, got %d", name, maxVersionWorkers, got)
		}
	}
	// mf 吞吐弱:封顶 mfVersionCap 且低于 NVENC
	mf := assignConc(idle("AMD Radeon RX 7900 XTX", 32, 48000, 65536, EncoderMF), false)
	if mf.TaskScheduling.VersionsPerTask != mfVersionCap || mf.FFmpegThreads.EncoderThreads != 2 {
		t.Fatalf("mf 应封顶 %d 且编码线程 2: %+v", mfVersionCap, mf)
	}
	if mf.TaskScheduling.VersionsPerTask >= strongNVENC.TaskScheduling.VersionsPerTask {
		t.Fatalf("mf 并发应低于 NVENC: mf=%d nvenc=%d", mf.TaskScheduling.VersionsPerTask, strongNVENC.TaskScheduling.VersionsPerTask)
	}
	// 低配机被压制,且随硬件单调有序
	weak := assignConc(idle("NVIDIA GeForce GTX 1050 Ti", 8, 12000, 16384, EncoderNVENC), false)
	mid := assignConc(idle("NVIDIA GeForce RTX 3060", 16, 24000, 32768, EncoderNVENC), false)
	if !(weak.TaskScheduling.VersionsPerTask < mid.TaskScheduling.VersionsPerTask &&
		mid.TaskScheduling.VersionsPerTask < strongNVENC.TaskScheduling.VersionsPerTask) {
		t.Fatalf("并发应随硬件单调递增: weak=%d mid=%d strong=%d",
			weak.TaskScheduling.VersionsPerTask, mid.TaskScheduling.VersionsPerTask, strongNVENC.TaskScheduling.VersionsPerTask)
	}
	// 每路至少 2 线程(解码 1 + 滤镜 1);高并发不该把线程压到 1
	for name, got := range map[string]config.ConcurrencyCfg{
		"strongNVENC": strongNVENC, "strongCPU": strongCPU, "mid": mid, "weak": weak,
	} {
		if got.FFmpegThreads.DecoderThreads+got.FFmpegThreads.FilterThreads < 2 {
			t.Fatalf("%s 每路至少 2 线程: %+v", name, got)
		}
		if got.FFmpegThreads.DecoderThreads < got.FFmpegThreads.FilterThreads {
			t.Fatalf("%s 解码线程不应低于滤镜线程: %+v", name, got)
		}
	}
}

// 实测会话余量优先于内置上限(对应服务端 TestAssignConcurrencyNVENCSessionsCap)。
func TestAssignNVENCSessionsCap(t *testing.T) {
	base := sysinfo.Metrics{
		GPUModel: "NVIDIA GeForce RTX 4060 Ti", CPUThreads: 32,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 48000, MemTotalMB: 64000,
		Encoder: EncoderNVENC,
	}
	if got := assignConc(base, false).TaskScheduling.VersionsPerTask; got != consumerNVENCSessionCap {
		t.Fatalf("未上报会话数应按内置上限 %d: %d", consumerNVENCSessionCap, got)
	}
	h := base
	h.NVENCSessions = 9
	if got := assignConc(h, false).TaskScheduling.VersionsPerTask; got != 9 {
		t.Fatalf("实测余量 9 应收缩到 9 路: %d", got)
	}
	h.NVENCSessions = 20
	if got := assignConc(h, false).TaskScheduling.VersionsPerTask; got != consumerNVENCSessionCap {
		t.Fatalf("上报 20 不应放大,仍按内置上限 %d: %d", consumerNVENCSessionCap, got)
	}
}

// 线程分配受控:名义线程可适度超订(-threads 是上限而非常驻占用),
// 但不得超过 threadBudgetRatio×threadOversubscribe 的预算,且每路至少 2 线程。
func TestAssignThreadBudget(t *testing.T) {
	for _, threads := range []int{4, 6, 8, 16, 24, 32, 64} {
		for _, enc := range []string{EncoderNVENC, EncoderMF, EncoderCPU, ""} {
			got := assignConc(sysinfo.Metrics{
				GPUModel: "NVIDIA GeForce RTX 4090", CPUThreads: threads,
				CPUUsage: 5, GPUUsage: 5, MemFreeMB: 96000, MemTotalMB: 128000,
				Encoder: enc,
			}, false)
			perVersion := got.FFmpegThreads.DecoderThreads + got.FFmpegThreads.FilterThreads
			if perVersion < 2 {
				t.Fatalf("threads=%d encoder=%q 每路至少 2 线程: %+v", threads, enc, got)
			}
			// +2 容差:perVersion 按整数除法取整,末档可能略超
			budget := int(float64(threads)*threadBudgetRatio*threadOversubscribe) +
				2*got.TaskScheduling.VersionsPerTask
			if got.TaskScheduling.VersionsPerTask*perVersion > budget {
				t.Fatalf("threads=%d encoder=%q 超出超订预算: %d×%d > %d",
					threads, enc, got.TaskScheduling.VersionsPerTask, perVersion, budget)
			}
			if got.FFmpegThreads.DecoderThreads < got.FFmpegThreads.FilterThreads {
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
	if got := assignConc(busy, false); got.TaskScheduling.VersionsPerTask != 1 {
		t.Fatalf("CPU 85%% 应收缩到 v1: %+v", got)
	} else if got.FFmpegThreads.DecoderThreads != 2 {
		t.Fatalf("收缩到 v1 仍应给档位线程,不是全 1 退化: %+v", got)
	}
	floor := sysinfo.Metrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32, CPUUsage: 5, GPUUsage: 5,
		MemFreeMB: 800, MemTotalMB: 32000, Encoder: EncoderNVENC,
	}
	if got := assignConc(floor, false); got.TaskScheduling.VersionsPerTask != 1 {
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
	withAvg := assignConc(h, false).TaskScheduling.VersionsPerTask
	h.CPUUsageAvg = 0
	spikeOnly := assignConc(h, false).TaskScheduling.VersionsPerTask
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
	if assignConc(h, true).TaskScheduling.VersionsPerTask > assignConc(h, false).TaskScheduling.VersionsPerTask {
		t.Fatal("色带开启不应得到更高并发")
	}
}
