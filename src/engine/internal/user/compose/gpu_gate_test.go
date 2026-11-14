package compose

import (
	"context"
	"testing"
)

// 未接线 SM 门时恒允许 GPU 色彩(传统任务行为逐字不变);
// 接线后 SM 饱和(idle=false)退避 CPU 色彩,SM 闲置(idle=true)仍走 GPU。
// 编码回退链已禁用 GPU 色彩(allowGPUColor=false)时,SM 门不得把它重新打开。
func TestGPUColorAllowed(t *testing.T) {
	ctx := context.Background()
	if !gpuColorAllowed(ctx, true) {
		t.Fatal("未接线应恒允许 GPU 色彩")
	}
	if gpuColorAllowed(ctx, false) {
		t.Fatal("allowGPUColor=false 不得允许")
	}

	saturated := WithGPUComputeGate(ctx, func() bool { return false })
	if gpuColorAllowed(saturated, true) {
		t.Fatal("SM 饱和应退避 CPU 色彩")
	}
	if gpuColorAllowed(saturated, false) {
		t.Fatal("SM 饱和且回退链禁用仍不得允许")
	}

	idle := WithGPUComputeGate(ctx, func() bool { return true })
	if !gpuColorAllowed(idle, true) {
		t.Fatal("SM 闲置应允许 GPU 色彩")
	}
}

// SM 门是运行期实时判定:同一 ctx 下探针返回值变化即改变决策(每次重组重新采样)。
func TestGPUComputeGateIsRuntime(t *testing.T) {
	idleNow := true
	ctx := WithGPUComputeGate(context.Background(), func() bool { return idleNow })
	if !gpuColorAllowed(ctx, true) {
		t.Fatal("初始闲置应允许")
	}
	idleNow = false
	if gpuColorAllowed(ctx, true) {
		t.Fatal("探针转饱和后应退避(实时判定,非一次性快照)")
	}
}