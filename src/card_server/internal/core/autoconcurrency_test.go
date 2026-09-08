package core

import (
	"encoding/json"
	"testing"
)

func TestAssignConcurrencyGPUTable(t *testing.T) {
	cases := []struct {
		gpu     string
		threads int
		version int
		encoder int
	}{
		{"NVIDIA GeForce RTX 3060", 16, 2, 1},
		{"NVIDIA GeForce RTX 4090", 32, 5, 1},
		{"NVIDIA GeForce GTX 1050 Ti", 8, 1, 1},
		{"AMD Radeon RX 7900 XTX", 32, 2, 2},
		{"Intel(R) Arc(TM) A770", 16, 2, 2},
		{"Intel(R) UHD Graphics 770", 16, 1, 2},
		{"Unknown Display Adapter", 16, 1, 1},
	}
	for _, c := range cases {
		got := AssignConcurrency(HardwareMetrics{
			GPUModel: c.gpu, CPUThreads: c.threads,
			CPUUsage: 5, GPUUsage: 5, MemFreeMB: 48000, MemTotalMB: 64000,
		})
		if got["version_workers"] != c.version || got["ffmpeg_encoder_threads"] != c.encoder {
			t.Fatalf("%s: version=%v encoder=%v want %d/%d", c.gpu,
				got["version_workers"], got["ffmpeg_encoder_threads"], c.version, c.encoder)
		}
		if got["task_workers"] != 1 {
			t.Fatalf("%s: 任务并发应恒为 1, got %v", c.gpu, got["task_workers"])
		}
	}
}

func TestAssignConcurrencyCPUMemoryCap(t *testing.T) {
	// RTX 4090 配 4 线程老 CPU:取 CPU 上限 1
	got := AssignConcurrency(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 4,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 24000, MemTotalMB: 32000,
	})
	if got["version_workers"] != 1 || got["ffmpeg_decoder_threads"] != 2 {
		t.Fatalf("4线程CPU应封顶v1: %v", got)
	}
	// 8GB 内存:版本并发封顶 1
	got = AssignConcurrency(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 4000, MemTotalMB: 8000,
	})
	if got["version_workers"] != 1 {
		t.Fatalf("8GB内存应封顶v1: %v", got)
	}
}

func TestAssignConcurrency80PercentGuard(t *testing.T) {
	// 请求时 CPU 已 85%:全 1 最低并发
	got := AssignConcurrency(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, CPUUsage: 85, GPUUsage: 10,
		MemFreeMB: 24000, MemTotalMB: 32000,
	})
	for _, k := range []string{"task_workers", "version_workers", "ffmpeg_decoder_threads",
		"ffmpeg_filter_threads", "ffmpeg_filter_complex_threads", "ffmpeg_encoder_threads"} {
		if got[k] != 1 {
			t.Fatalf("CPU≥80%% 应全 1: %s=%v", k, got[k])
		}
	}
	// 内存已用 85%:全 1
	got = AssignConcurrency(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, CPUUsage: 10, GPUUsage: 10,
		MemFreeMB: 4800, MemTotalMB: 32000,
	})
	if got["version_workers"] != 1 || got["ffmpeg_filter_threads"] != 1 {
		t.Fatalf("内存≥80%% 应全 1: %v", got)
	}
}

func TestAssignConcurrencyHeadroomShrink(t *testing.T) {
	// CPU 已 50%、32 线程:每 worker 6.25%,v5 预估 81.25>80 → 收缩到 v4(75≤80)
	got := AssignConcurrency(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, CPUUsage: 50, GPUUsage: 5,
		MemFreeMB: 48000, MemTotalMB: 64000,
	})
	v := got["version_workers"].(int)
	if v != 4 || 50+6.25*float64(v) > 80 {
		t.Fatalf("余量收缩应到 v4: v=%d", v)
	}
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return -1
}

func TestGenerateParamsAutoConcurrency(t *testing.T) {
	payload := map[string]any{
		"concat": map[string]any{}, "clip": map[string]any{}, "params": map[string]any{},
		"concurrency": map[string]any{
			"auto_concurrency": true, "task_workers": 3, "version_workers": 4,
			"ffmpeg_decoder_threads": 5, "ffmpeg_filter_threads": 5,
			"ffmpeg_filter_complex_threads": 5, "ffmpeg_encoder_threads": 5,
		},
	}
	raw, _ := json.Marshal(payload)
	row := &ParamsRow{Payload: raw}
	var ti map[string]any
	_ = json.Unmarshal([]byte(`{"band":true,"target":30,"hw":{"cpu_model":"Intel i7","cpu_usage":5,
		"gpu_model":"NVIDIA GeForce RTX 3060","gpu_usage":5,"mem_free_mb":24000,
		"mem_total_mb":32000,"cpu_threads":16}}`), &ti)
	out, err := GenerateParams(ti, row, "CARD-0001")
	if err != nil {
		t.Fatalf("GenerateParams: %v", err)
	}
	cm := out["concurrency"].(map[string]any)
	if toInt(cm["version_workers"]) != 2 || toInt(cm["task_workers"]) != 1 {
		t.Fatalf("自动并发应指派 RTX3060/16线程档: %v", cm)
	}

	// 关闭开关:所有人共用固化值
	payload["concurrency"].(map[string]any)["auto_concurrency"] = false
	raw, _ = json.Marshal(payload)
	out, err = GenerateParams(ti, &ParamsRow{Payload: raw}, "CARD-0001")
	if err != nil {
		t.Fatalf("GenerateParams(off): %v", err)
	}
	cm = out["concurrency"].(map[string]any)
	if toInt(cm["version_workers"]) != 4 || toInt(cm["task_workers"]) != 3 {
		t.Fatalf("关闭自动并发应原样下发固化值: %v", cm)
	}

	// 开启但旧客户端未上报 hw:回退固化值
	payload["concurrency"].(map[string]any)["auto_concurrency"] = true
	raw, _ = json.Marshal(payload)
	out, err = GenerateParams(map[string]any{"band": true, "target": float64(30)}, &ParamsRow{Payload: raw}, "CARD-0001")
	if err != nil {
		t.Fatalf("GenerateParams(no hw): %v", err)
	}
	cm = out["concurrency"].(map[string]any)
	if toInt(cm["version_workers"]) != 4 {
		t.Fatalf("缺 hw 应回退固化值: %v", cm)
	}
}

func TestValidateTaskInfoHardware(t *testing.T) {
	mk := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatalf("json: %v", err)
		}
		return m
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30}`)); err != nil {
		t.Fatalf("无 hw 应通过: %v", err)
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"cpu_usage":150}}`)); err == nil {
		t.Fatal("cpu_usage=150 应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"mem_free_mb":-1}}`)); err == nil {
		t.Fatal("mem_free_mb 负数应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":"x"}`)); err == nil {
		t.Fatal("hw 非对象应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"cpu_threads":2.5}}`)); err == nil {
		t.Fatal("cpu_threads 非整数应拒绝")
	}
}
