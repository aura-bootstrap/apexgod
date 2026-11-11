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
