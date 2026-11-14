//go:build windows

package sysusage

import (
	"testing"
	"time"
)

func TestSampleWholeSystem(t *testing.T) {
	sampler := New()
	first := sampler.Sample()
	if first.Memory <= 0 || first.Memory > 100 {
		t.Fatalf("系统内存占用应在 (0,100]: %+v", first)
	}
	if first.GPU < 0 || first.GPU > 100 {
		t.Fatalf("系统 GPU 占用应在 [0,100]: %+v", first)
	}

	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	time.Sleep(150 * time.Millisecond)
	usage := sampler.Sample()
	close(done)
	if usage.CPU <= 0 || usage.CPU > 100 {
		t.Fatalf("忙循环后系统 CPU 应大于 0: %+v", usage)
	}
}

func TestGPUBusiestEngineAggregation(t *testing.T) {
	const luid = "_luid_0x00000000_0x0000f00c_phys_0"
	samples := []gpuEngineSample{
		{"pid_1" + luid + "_eng_0_engtype_3d", 17},
		{"pid_2" + luid + "_eng_0_engtype_3d", 5},
		{"pid_1" + luid + "_eng_6_engtype_videoencode", 55},
		{"pid_3" + luid + "_eng_2_engtype_copy", 0.5},
	}
	if got := gpuBusiestEngine(samples); got != 55 {
		t.Fatalf("最忙引擎口径应为 55,而非跨引擎求和 77.5: %v", got)
	}
	// 无法解析实例名时退回求和,避免整项归零。
	if got := gpuBusiestEngine([]gpuEngineSample{{"mystery", 12}, {"other", 3}}); got != 15 {
		t.Fatalf("未知实例名应求和兜底: %v", got)
	}
	if got := gpuBusiestEngine(nil); got != 0 {
		t.Fatalf("空采样应为 0: %v", got)
	}
	if got := gpuBusiestEngine([]gpuEngineSample{{"pid_9" + luid + "_eng_0_engtype_3d", 120}}); got != 100 {
		t.Fatalf("单引擎超限应截断到 100: %v", got)
	}
}