package sysinfo

import (
	"reflect"
	"testing"
)

func TestMedian(t *testing.T) {
	cases := []struct {
		name string
		in   []float64
		want float64
	}{
		{"空切片", nil, 0},
		{"单值", []float64{42}, 42},
		{"奇数个取中值", []float64{10, 95, 12}, 12},
		{"偶数个取中间均值", []float64{10, 20, 30, 40}, 25},
		{"瞬时峰值被压过", []float64{95, 8, 9}, 9},
		{"已排序", []float64{1, 2, 3}, 2},
	}
	for _, c := range cases {
		if got := median(c.in); got != c.want {
			t.Fatalf("%s: median(%v) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}

// median 不得改动入参(Collect 复用 samples[0] 作展示值)。
func TestMedianDoesNotMutateInput(t *testing.T) {
	in := []float64{95, 8, 9}
	orig := append([]float64(nil), in...)
	median(in)
	if !reflect.DeepEqual(in, orig) {
		t.Fatalf("median 改动了入参: %v, want %v", in, orig)
	}
}

// 未判定编码器时不上报 encoder 键,让服务端回退 GPU 型号表(而非收到空串)。
func TestTaskInfoOmitsEmptyEncoder(t *testing.T) {
	hw := TaskInfo(Metrics{CPUModel: "x", CPUThreads: 8})
	if _, present := hw["encoder"]; present {
		t.Fatalf("未判定时不应上报 encoder: %v", hw["encoder"])
	}
	hw = TaskInfo(Metrics{Encoder: "nvenc"})
	if hw["encoder"] != "nvenc" {
		t.Fatalf("已判定应上报 encoder: %v", hw["encoder"])
	}
}

func TestTaskInfoReportsAvgUsage(t *testing.T) {
	hw := TaskInfo(Metrics{CPUUsage: 91.27, CPUUsageAvg: 12.34})
	if hw["cpu_usage"] != 91.3 || hw["cpu_usage_avg"] != 12.3 {
		t.Fatalf("占用应保留一位小数: %v / %v", hw["cpu_usage"], hw["cpu_usage_avg"])
	}
}

// nvenc_sessions 仅在实测过(>0)时上报;0=未探测,服务端按内置上限。
func TestTaskInfoOmitsZeroNVENCSessions(t *testing.T) {
	hw := TaskInfo(Metrics{Encoder: "nvenc"})
	if _, present := hw["nvenc_sessions"]; present {
		t.Fatalf("未探测不应上报 nvenc_sessions: %v", hw["nvenc_sessions"])
	}
	hw = TaskInfo(Metrics{Encoder: "nvenc", NVENCSessions: 9})
	if hw["nvenc_sessions"] != 9 {
		t.Fatalf("已探测应上报 nvenc_sessions: %v", hw["nvenc_sessions"])
	}
}

// V3 新增 GPU/显存键仅在实测到时上报;未探测(零值)省略,V2 线协议逐字不变。
func TestTaskInfoOmitsUnprobedGPUFields(t *testing.T) {
	hw := TaskInfo(Metrics{CPUModel: "x", GPUModel: "RTX 4060 Ti", GPUUsage: 50})
	for _, key := range []string{"gpu_usage_avg", "gpu_encoder_usage", "vram_used_mb", "vram_total_mb"} {
		if _, present := hw[key]; present {
			t.Fatalf("未探测不应上报 %s: %v", key, hw[key])
		}
	}
	// 既有键不受影响
	if hw["gpu_usage"] != 50.0 {
		t.Fatalf("gpu_usage 应保留: %v", hw["gpu_usage"])
	}
}

func TestTaskInfoReportsProbedGPUFields(t *testing.T) {
	hw := TaskInfo(Metrics{
		GPUUsageAvg: 97.26, GPUEncoderUsage: 12.34,
		VRAMUsedMB: 10736, VRAMTotalMB: 16380,
	})
	if hw["gpu_usage_avg"] != 97.3 || hw["gpu_encoder_usage"] != 12.3 {
		t.Fatalf("GPU 占用应保留一位小数: %v / %v", hw["gpu_usage_avg"], hw["gpu_encoder_usage"])
	}
	if hw["vram_used_mb"] != int64(10736) || hw["vram_total_mb"] != int64(16380) {
		t.Fatalf("显存应原样上报: %v / %v", hw["vram_used_mb"], hw["vram_total_mb"])
	}
}

// 显存余量:未探测(OK=false 或 total<=0)返回 0,调用方据此跳过护栏。
func TestVRAMHeadroom(t *testing.T) {
	if got := (GPUStat{}).VRAMHeadroomMB(); got != 0 {
		t.Fatalf("未探测余量应为 0: %d", got)
	}
	if got := (GPUStat{OK: true, VRAMTotalMB: 0}).VRAMHeadroomMB(); got != 0 {
		t.Fatalf("total<=0 余量应为 0: %d", got)
	}
	if got := (GPUStat{OK: true, VRAMUsedMB: 10736, VRAMTotalMB: 16380}).VRAMHeadroomMB(); got != 5644 {
		t.Fatalf("余量应为 5644: %d", got)
	}
}
