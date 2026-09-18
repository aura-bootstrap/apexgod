package core

import (
	"encoding/json"
	"testing"
)

// assignConc 测试辅助:只取并发部分(编码计划由专门用例覆盖)。
func assignConc(h HardwareMetrics, band bool) map[string]any {
	conc, _ := AssignConcurrency(h, band)
	return conc
}

// encoder 未上报(旧客户端):回退 GPU 型号表,行为须与改动前一致。
func TestAssignConcurrencyLegacyGPUTableFallback(t *testing.T) {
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
		got := assignConc(HardwareMetrics{
			GPUModel: c.gpu, CPUThreads: c.threads,
			CPUUsage: 5, GPUUsage: 5, MemFreeMB: 48000, MemTotalMB: 64000,
		}, false)
		if got["version_workers"] != c.version || got["ffmpeg_encoder_threads"] != c.encoder {
			t.Fatalf("%s: version=%v encoder=%v want %d/%d", c.gpu,
				got["version_workers"], got["ffmpeg_encoder_threads"], c.version, c.encoder)
		}
		if got["task_workers"] != 1 {
			t.Fatalf("%s: 任务并发应恒为 1, got %v", c.gpu, got["task_workers"])
		}
	}
}

// 实测编码器档位决定版本上限:同一张卡的三种编码器结果必须不同。
func TestAssignConcurrencyByEncoder(t *testing.T) {
	base := HardwareMetrics{
		GPUModel: "NVIDIA GeForce RTX 4090", CPUThreads: 32,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 48000, MemTotalMB: 64000,
	}
	// 强机(32线程/64GB)走 NVENC:实测 GPU 编码不是瓶颈,应放到全局上限
	h := base
	h.Encoder = EncoderNVENC
	nvenc := assignConc(h, false)
	if nvenc["version_workers"] != maxVersionWorkers {
		t.Fatalf("强机 NVENC 应达到全局上限 %d: %v", maxVersionWorkers, nvenc)
	}
	// 专业卡同样不受会话上限约束
	h.GPUModel = "NVIDIA RTX A6000"
	if got := assignConc(h, false); got["version_workers"] != maxVersionWorkers {
		t.Fatalf("专业卡应达到全局上限: %v", got)
	}
	// h264_mf 吞吐弱于 NVENC:封顶 mfVersionCap、编码线程 2
	h = base
	h.Encoder = EncoderMF
	mf := assignConc(h, false)
	if mf["version_workers"] != mfVersionCap || mf["ffmpeg_encoder_threads"] != 2 {
		t.Fatalf("mf 应封顶 %d 且编码线程 2: %v", mfVersionCap, mf)
	}
	if mf["version_workers"].(int) >= nvenc["version_workers"].(int) {
		t.Fatalf("mf 并发应低于 NVENC: mf=%v nvenc=%v", mf, nvenc)
	}
	// 软编:不占 GPU 会话,上限交给 CPU 线程档与内存档
	h = base
	h.Encoder = EncoderCPU
	cpu := assignConc(h, false)
	if cpu["version_workers"] != maxVersionWorkers || cpu["ffmpeg_encoder_threads"] != 2 {
		t.Fatalf("软编强机应由线程档定档到上限: %v", cpu)
	}
}

// 实测会话余量优先于内置上限:Overlay/串流常驻挤占后,按 12 路派并发必撞配额。
// 未上报(0,旧客户端)保持原行为按内置上限;上报值高于上限时不放大。
func TestAssignConcurrencyNVENCSessionsCap(t *testing.T) {
	base := HardwareMetrics{
		GPUModel: "NVIDIA GeForce RTX 4060 Ti", CPUThreads: 32,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 48000, MemTotalMB: 64000,
		Encoder: EncoderNVENC,
	}
	unset := assignConc(base, false)["version_workers"].(int)
	if unset != consumerNVENCSessionCap {
		t.Fatalf("未上报会话数应按内置上限 %d: %d", consumerNVENCSessionCap, unset)
	}
	h := base
	h.NVENCSessions = 9
	if got := assignConc(h, false)["version_workers"].(int); got != 9 {
		t.Fatalf("实测余量 9 应收缩到 9 路: %d", got)
	}
	h.NVENCSessions = 20
	if got := assignConc(h, false)["version_workers"].(int); got != consumerNVENCSessionCap {
		t.Fatalf("上报 20 不应放大,仍按内置上限 %d: %d", consumerNVENCSessionCap, got)
	}
}

// nvenc_sessions 解析:合法值采纳,负数/非整数宽容忽略视为未上报(0)。
func TestParseNVENCSessions(t *testing.T) {
	mk := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatalf("json: %v", err)
		}
		return m
	}
	h, ok := ParseHardwareMetrics(mk(`{"hw":{"encoder":"nvenc","nvenc_sessions":9}}`))
	if !ok || h.NVENCSessions != 9 {
		t.Fatalf("合法值 9 应解析: ok=%v got=%d", ok, h.NVENCSessions)
	}
	for _, s := range []string{
		`{"hw":{"nvenc_sessions":-1}}`,
		`{"hw":{"nvenc_sessions":2.5}}`,
		`{"hw":{"nvenc_sessions":"9"}}`,
		`{"hw":{}}`,
	} {
		if h, _ := ParseHardwareMetrics(mk(s)); h.NVENCSessions != 0 {
			t.Fatalf("%s 应视为未上报(0): %d", s, h.NVENCSessions)
		}
	}
}

// 线程分配受控:名义线程可适度超订(-threads 是上限而非常驻占用),
// 但不得超过 threadBudgetRatio×threadOversubscribe 的预算,且每路至少 2 线程。
func TestAssignConcurrencyThreadBudget(t *testing.T) {
	for _, threads := range []int{4, 6, 8, 16, 24, 32, 64} {
		for _, enc := range []string{EncoderNVENC, EncoderMF, EncoderCPU, ""} {
			got := assignConc(HardwareMetrics{
				GPUModel: "NVIDIA GeForce RTX 4090", CPUThreads: threads,
				CPUUsage: 5, GPUUsage: 5, MemFreeMB: 96000, MemTotalMB: 128000,
				Encoder: enc,
			}, false)
			v := got["version_workers"].(int)
			perVersion := got["ffmpeg_decoder_threads"].(int) + got["ffmpeg_filter_threads"].(int)
			if perVersion < 2 {
				t.Fatalf("threads=%d encoder=%q 每路至少 2 线程: %v", threads, enc, got)
			}
			// +2 容差:perVersion 按整数除法取整,末档可能略超
			budget := int(float64(threads)*threadBudgetRatio*threadOversubscribe) + 2*v
			if v*perVersion > budget {
				t.Fatalf("threads=%d encoder=%q 超出超订预算: %d×%d > %d (%v)",
					threads, enc, v, perVersion, budget, got)
			}
			if got["ffmpeg_decoder_threads"].(int) < got["ffmpeg_filter_threads"].(int) {
				t.Fatalf("threads=%d encoder=%q 解码线程不应低于滤镜线程: %v", threads, enc, got)
			}
		}
	}
}

func TestAssignConcurrencyCPUMemoryCap(t *testing.T) {
	// RTX 4090 配 4 线程老 CPU:取 CPU 上限 1
	got := assignConc(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 4, Encoder: EncoderNVENC,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 24000, MemTotalMB: 32000,
	}, false)
	if got["version_workers"] != 1 || got["ffmpeg_decoder_threads"] != 2 {
		t.Fatalf("4线程CPU应封顶v1: %v", got)
	}
	// 小内存机被内存档压制:8GB 明显低于同 CPU 的大内存机
	small := assignConc(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 4000, MemTotalMB: 8000,
	}, false)
	big := assignConc(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 60000, MemTotalMB: 65536,
	}, false)
	if small["version_workers"].(int) > 2 {
		t.Fatalf("8GB 内存应被压制到 ≤2 路: %v", small)
	}
	if small["version_workers"].(int) >= big["version_workers"].(int) {
		t.Fatalf("小内存机并发应低于大内存机: small=%v big=%v", small, big)
	}
	// 极小内存:只能单路
	tiny := assignConc(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 2000, MemTotalMB: 4096,
	}, false)
	if tiny["version_workers"] != 1 {
		t.Fatalf("4GB 内存应封顶 v1: %v", tiny)
	}
}

// 高占用按成本逐档收缩(不再一刀切全 1);可用内存装不下一个版本才是硬底线。
func TestAssignConcurrencyLoadShrink(t *testing.T) {
	// CPU 已 85%、32 线程:单 worker 6.25%,连 1 路的余量都要挤 → 收到下限 1
	got := assignConc(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 85, GPUUsage: 10, MemFreeMB: 24000, MemTotalMB: 32000,
	}, false)
	if got["version_workers"] != 1 {
		t.Fatalf("CPU 85%% 应收缩到 v1: %v", got)
	}
	// 但收缩后仍是可用配置,不是全 0/全 1 的退化值:解码线程仍按档位给 2
	if got["ffmpeg_decoder_threads"] != 2 {
		t.Fatalf("收缩到 v1 仍应给档位线程,不是全 1 退化: %v", got)
	}
	// 内存已用 85%:收缩到 v1
	got = assignConc(HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 10, GPUUsage: 10, MemFreeMB: 4800, MemTotalMB: 32000,
	}, false)
	if got["version_workers"] != 1 {
		t.Fatalf("内存 85%% 应收缩到 v1: %v", got)
	}
	// 硬底线:可用内存装不下一个版本
	got = assignConc(HardwareMetrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 800, MemTotalMB: 32000,
	}, false)
	if got["version_workers"] != 1 {
		t.Fatalf("可用内存不足单版本估值应强制 v1: %v", got)
	}
}

func TestAssignConcurrencyHeadroomShrink(t *testing.T) {
	busy := HardwareMetrics{
		GPUModel: "RTX 4090", CPUThreads: 32, Encoder: EncoderNVENC,
		CPUUsage: 50, GPUUsage: 5, MemFreeMB: 48000, MemTotalMB: 64000,
	}
	got := assignConc(busy, false)
	v := got["version_workers"].(int)
	// 收缩结果必须满足预估不超算力上限(按当前校准的单路成本算)
	if est := busy.CPUUsage + cpuCostPerWorker(busy.CPUThreads)*float64(v); est > computeCeiling {
		t.Fatalf("余量收缩后预估应不超 %.0f%%: v=%d 预估=%.1f%%", computeCeiling, v, est)
	}
	// 且要明显低于同款空闲机(证明负载确实触发了收缩)
	idle := busy
	idle.CPUUsage = 5
	if v >= assignConc(idle, false)["version_workers"].(int) {
		t.Fatalf("50%% 负载下并发应低于空闲机: busy=%d", v)
	}
}

// cpu_usage_avg 优先于单次 cpu_usage:瞬时峰值不该锁死全程并发。
func TestAssignConcurrencyPrefersAvgUsage(t *testing.T) {
	h := HardwareMetrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32,
		CPUUsage: 95, CPUUsageAvg: 10, GPUUsage: 5,
		MemFreeMB: 48000, MemTotalMB: 64000, Encoder: EncoderNVENC,
	}
	withAvg := assignConc(h, false)
	h.CPUUsageAvg = 0 // 未上报中位数:回退瞬时值
	spikeOnly := assignConc(h, false)
	if withAvg["version_workers"].(int) <= spikeOnly["version_workers"].(int) {
		t.Fatalf("中位数应压过瞬时峰值: avg=%v spike=%v", withAvg, spikeOnly)
	}
}

// 色带开启抬高单版本内存估值 → 内存紧张时档位不应更高。
func TestAssignConcurrencyBandRaisesMemoryCost(t *testing.T) {
	h := HardwareMetrics{
		GPUModel: "NVIDIA RTX A6000", CPUThreads: 32,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 9000, MemTotalMB: 32000,
		Encoder: EncoderNVENC,
	}
	withBand := assignConc(h, true)["version_workers"].(int)
	noBand := assignConc(h, false)["version_workers"].(int)
	if withBand > noBand {
		t.Fatalf("色带开启不应得到更高并发: band=%d noBand=%d", withBand, noBand)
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
	payload := testParamsPayload()
	payload["concurrency"] = map[string]any{
		"automatic_concurrency": map[string]any{"enabled": true},
		"task_scheduling":       map[string]any{"worker_count": 3, "versions_per_task": 4},
		"ffmpeg_threads":        map[string]any{"decoder_threads": 5, "filter_threads": 5, "complex_filter_threads": 5, "encoder_threads": 5},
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
	tasks := cm["task_scheduling"].(map[string]any)
	if toInt(tasks["versions_per_task"]) != 2 || toInt(tasks["worker_count"]) != 1 {
		t.Fatalf("自动并发应指派 RTX3060/16线程档: %v", cm)
	}

	// 关闭开关:所有人共用固化值
	payload["concurrency"].(map[string]any)["automatic_concurrency"].(map[string]any)["enabled"] = false
	raw, _ = json.Marshal(payload)
	out, err = GenerateParams(ti, &ParamsRow{Payload: raw}, "CARD-0001")
	if err != nil {
		t.Fatalf("GenerateParams(off): %v", err)
	}
	cm = out["concurrency"].(map[string]any)
	tasks = cm["task_scheduling"].(map[string]any)
	if toInt(tasks["versions_per_task"]) != 4 || toInt(tasks["worker_count"]) != 3 {
		t.Fatalf("关闭自动并发应原样下发固化值: %v", cm)
	}

	// 开启但旧客户端未上报 hw:回退固化值
	payload["concurrency"].(map[string]any)["automatic_concurrency"].(map[string]any)["enabled"] = true
	raw, _ = json.Marshal(payload)
	out, err = GenerateParams(map[string]any{"band": true, "target": float64(30)}, &ParamsRow{Payload: raw}, "CARD-0001")
	if err != nil {
		t.Fatalf("GenerateParams(no hw): %v", err)
	}
	cm = out["concurrency"].(map[string]any)
	tasks = cm["task_scheduling"].(map[string]any)
	if toInt(tasks["versions_per_task"]) != 4 {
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
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"cpu_usage_avg":150}}`)); err == nil {
		t.Fatal("cpu_usage_avg=150 应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"gpu_usage":150}}`)); err == nil {
		t.Fatal("gpu_usage=150 应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"gpu_model":7}}`)); err == nil {
		t.Fatal("gpu_model 非字符串应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"encoder":7}}`)); err == nil {
		t.Fatal("encoder 非字符串应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"nvenc_sessions":-1}}`)); err == nil {
		t.Fatal("nvenc_sessions 负数应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"nvenc_sessions":2.5}}`)); err == nil {
		t.Fatal("nvenc_sessions 非整数应拒绝")
	}
	// 新增字段的正常值须通过
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,
		"hw":{"encoder":"nvenc","cpu_usage_avg":42.5,"nvenc_sessions":9}}`)); err != nil {
		t.Fatalf("encoder/cpu_usage_avg/nvenc_sessions 合法值应通过: %v", err)
	}
}

func TestApplyEncodePlanKeepsPresetField(t *testing.T) {
	out := testParamsPayload()
	applyCurrentEncodePlan(out["encoding"].(map[string]any), EncodePlan{Codec: "h264_nvenc", Timeout: 1800})
	encoder := out["encoding"].(map[string]any)["encoder"].(map[string]any)
	preset, ok := encoder["preset"]
	if !ok || preset != "" {
		t.Fatalf("最终 Schema 必须保留空 preset 字段: %v", encoder)
	}
}

// 非法 encoder 枚举值只忽略该字段(回退型号表),不拒绝整个请求——
// 编码器只是优化输入,不该让用户的任务失败。
func TestParseHardwareMetricsEncoderEnum(t *testing.T) {
	mk := func(enc string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(`{"hw":{"gpu_model":"RTX 4090","encoder":"`+enc+`"}}`), &m); err != nil {
			t.Fatalf("json: %v", err)
		}
		return m
	}
	for _, enc := range []string{EncoderNVENC, EncoderMF, EncoderCPU} {
		h, ok := ParseHardwareMetrics(mk(enc))
		if !ok || h.Encoder != enc {
			t.Fatalf("合法 encoder %q 应解析: ok=%v got=%q", enc, ok, h.Encoder)
		}
	}
	h, ok := ParseHardwareMetrics(mk("qsv-experimental"))
	if !ok {
		t.Fatal("非法 encoder 不应拒绝整个 hw")
	}
	if h.Encoder != "" {
		t.Fatalf("非法 encoder 应留空走型号表回退: %q", h.Encoder)
	}
}

// GPU 色彩流水线开关随硬件上报决定,并随 encode 段下发。
// 未上报 opencl 的老客户端必须拿到 false——否则会收到跑不起来的滤镜链。
func TestGPUChainPlan(t *testing.T) {
	base := HardwareMetrics{
		GPUModel: "NVIDIA GeForce RTX 4060 Ti", CPUThreads: 32,
		CPUUsage: 5, GPUUsage: 5, MemFreeMB: 40000, MemTotalMB: 48845,
		Encoder: EncoderNVENC,
	}
	if _, plan := AssignConcurrency(base, true); plan.GPUChain {
		t.Fatalf("未上报 opencl 不应启用 GPU 链: %+v", plan)
	}
	withOCL := base
	withOCL.OpenCL = true
	_, plan := AssignConcurrency(withOCL, true)
	if !plan.GPUChain {
		t.Fatalf("上报 opencl 应启用 GPU 链: %+v", plan)
	}
	// 下发到 encoding.gpu_color_pipeline 段
	out := map[string]any{"encoding": map[string]any{"gpu_color_pipeline": map[string]any{"enabled": false}}}
	em := out["encoding"].(map[string]any)
	applyCurrentEncodePlan(em, plan)
	gpu := em["gpu_color_pipeline"].(map[string]any)
	if gpu["enabled"] != true {
		t.Fatalf("GPU 色彩链开关应下发 true: %v", em)
	}
}

// opencl 字段的解析与校验:非 bool 拒绝,缺失即 false。
func TestParseOpenCLField(t *testing.T) {
	mk := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatalf("json: %v", err)
		}
		return m
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"opencl":"yes"}}`)); err == nil {
		t.Fatal("opencl 非 bool 应拒绝")
	}
	if err := ValidateTaskInfo(mk(`{"band":true,"target":30,"hw":{"opencl":true}}`)); err != nil {
		t.Fatalf("opencl=true 应通过: %v", err)
	}
	h, ok := ParseHardwareMetrics(mk(`{"hw":{"opencl":true}}`))
	if !ok || !h.OpenCL {
		t.Fatalf("应解析出 OpenCL=true: ok=%v h=%+v", ok, h)
	}
	h, _ = ParseHardwareMetrics(mk(`{"hw":{}}`))
	if h.OpenCL {
		t.Fatal("缺失 opencl 应为 false")
	}
}

// GPU 色彩链下的负载模型:常驻 GPU 占用(远程串流等)不该把并发砍半。
// 真机实测:决策时 GPU 已 52%(空闲基线),全额计入只派 6 路(50 秒/条),
// 而实际跑 12 路只到 GPU 77%、CPU 48%,吞吐 41 秒/条——两项约束都没破。
func TestGPUChainNotThrottledByIdleGPUBaseline(t *testing.T) {
	base := HardwareMetrics{
		GPUModel: "NVIDIA GeForce RTX 4060 Ti", CPUThreads: 32,
		CPUUsage: 10, CPUUsageAvg: 11, GPUUsage: 52,
		MemFreeMB: 25503, MemTotalMB: 48845, Encoder: EncoderNVENC,
	}
	h := base
	h.OpenCL = true
	conc, plan := AssignConcurrency(h, true)
	if !plan.GPUChain {
		t.Fatal("上报 opencl 应启用 GPU 链")
	}
	v := conc["version_workers"].(int)
	if v < 10 {
		t.Fatalf("GPU 链下不应被常驻 GPU 占用砍到 %d 路(实测 12 路可行)", v)
	}
	// GPU 模式不该比非 GPU 模式派得更少(色彩 kernel 与编码器可重叠执行)
	h.OpenCL = false
	if noGPU := assignConc(h, true)["version_workers"].(int); v < noGPU {
		t.Fatalf("GPU 模式并发(%d)不应低于非 GPU 模式(%d)", v, noGPU)
	}
}
