package deps

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func goodSnapshot() Snapshot {
	now := time.Now().UTC()
	s := Snapshot{Schema: 1, InstanceID: "instance", Build: "build", Installed: true, Accessible: true, Identity: "confirmed", Health: "healthy", ObservedAt: now, InventoryID: "inventory", InventoryInstanceID: "instance", FinishedAt: now, Complete: true, RegistryRevision: 2, InventoryRevision: 2}
	for _, id := range []string{"demucs-runner", "seedvc-runner", "whisper-batch", "whisper-stream", "haar-consumer", "llama-runtime"} {
		s.Components = append(s.Components, ComponentSummary{ID: id, Manifest: true, Platform: true, Files: true, Integrity: true, Startup: true, BuildBound: true, ProtocolDeclared: true, ProtocolVerified: true})
	}
	for _, id := range []string{"demucs", "demucs-ft", "seed-vc", "seed-whisper", "campplus", "bigvgan", "whisper-asr", "whisper-vad", "haar-frontal", "haar-profile", "local-text"} {
		s.Models = append(s.Models, ModelSummary{ID: id, Discovered: true, NonEmpty: true, CompositionComplete: true, DependenciesComplete: true})
	}
	return s
}

func runCenter(t *testing.T, env Env) map[string]Result {
	t.Helper()
	r := NewProductionRegistry(env)
	got := map[string]Result{}
	for res := range r.Run(context.Background(), []string{IDModelCenter, IDModelComponents, IDModelWeights}) {
		if _, exists := got[res.ID]; exists {
			t.Fatalf("duplicate %s", res.ID)
		}
		got[res.ID] = res
	}
	if len(got) != 3 {
		t.Fatalf("results: %v", got)
	}
	return got
}

func TestModelCenterSharedPerRun(t *testing.T) {
	var calls atomic.Int32
	env := Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(ctx context.Context) (Snapshot, error) {
		calls.Add(1)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			t.Error("missing 3s deadline")
		}
		return goodSnapshot(), nil
	}}
	r := NewProductionRegistry(env)
	for i := 0; i < 2; i++ {
		for res := range r.Run(context.Background(), []string{IDModelCenter, IDModelComponents, IDModelWeights}) {
			if res.Status != StatusPass {
				t.Errorf("%+v", res)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestModelCenterEvidenceMapping(t *testing.T) {
	cases := []struct {
		name, id string
		change   func(*Snapshot)
	}{
		{"missing", IDModelCenter, func(s *Snapshot) { s.Installed = false }},
		{"not running", IDModelCenter, func(s *Snapshot) { s.Accessible = false }},
		{"identity", IDModelCenter, func(s *Snapshot) { s.Identity = "unknown" }},
		{"health", IDModelCenter, func(s *Snapshot) { s.Health = "read_only_error" }},
		{"schema", IDModelCenter, func(s *Snapshot) { s.Schema = 2 }},
		{"unbuilt", IDModelComponents, func(s *Snapshot) { s.Components[2].Manifest = false }},
		{"platform", IDModelComponents, func(s *Snapshot) { s.Components[2].Platform = false }},
		{"files", IDModelComponents, func(s *Snapshot) { s.Components[2].Files = false }},
		{"component stale", IDModelComponents, func(s *Snapshot) { s.Components[2].Stale = true }},
		{"no inventory", IDModelWeights, func(s *Snapshot) { s.InventoryID = "" }},
		{"inventory stale", IDModelWeights, func(s *Snapshot) { s.Stale = true }},
		{"inventory time missing", IDModelWeights, func(s *Snapshot) { s.FinishedAt = time.Time{} }},
		{"inventory time future", IDModelWeights, func(s *Snapshot) { s.FinishedAt = time.Now().Add(time.Hour) }},
		{"partial", IDModelWeights, func(s *Snapshot) { s.Complete = false }},
		{"revision", IDModelWeights, func(s *Snapshot) { s.InventoryRevision++ }},
		{"restart", IDModelWeights, func(s *Snapshot) { s.InventoryInstanceID = "old" }},
		{"empty", IDModelWeights, func(s *Snapshot) { s.Models[0].NonEmpty = false }},
		{"composition", IDModelWeights, func(s *Snapshot) { s.Models[1].CompositionComplete = false }},
		{"dependency", IDModelWeights, func(s *Snapshot) { s.Models[2].DependenciesComplete = false }},
		{"unknown", IDModelWeights, func(s *Snapshot) { s.Models = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := goodSnapshot()
			tc.change(&s)
			got := runCenter(t, Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }})
			if got[tc.id].Status != StatusDegraded {
				t.Fatalf("%+v", got[tc.id])
			}
		})
	}
	for _, env := range []Env{{}, {ModelCenter: func(context.Context) (Snapshot, error) { return Snapshot{}, errors.New("SECRET W:/private/token") }}} {
		for _, res := range runCenter(t, env) {
			if res.Status != StatusDegraded || strings.Contains(res.Detail, "SECRET") {
				t.Fatalf("%+v", res)
			}
		}
	}
}

// 交付门禁只看 Manifest/Platform/Files/!Stale;摘要/入口/协议属未验证注记,不阻断。
// 同 id 重复登记取交付齐全记录,不再整体判降级。
func TestModelCenterNonGatingNotes(t *testing.T) {
	cases := []struct {
		name, note string
		change     func(*Snapshot)
	}{
		{"hash unverified", "摘要未验证，不阻断", func(s *Snapshot) { s.Components[0].Integrity = false }},
		{"startup unverified", "入口测试未验证，不阻断", func(s *Snapshot) { s.Components[0].Startup = false }},
		{"build unbound", "入口测试未验证，不阻断", func(s *Snapshot) { s.Components[0].BuildBound = false }},
		{"stream protocol declared", "流式协议已声明未实测，不阻断", func(s *Snapshot) { s.Components[3].ProtocolVerified = false }},
		{"stream protocol undeclared", "流式协议未声明，不阻断", func(s *Snapshot) { s.Components[3].ProtocolVerified = false; s.Components[3].ProtocolDeclared = false }},
		{"duplicate full", "证据重复，取交付齐全记录", func(s *Snapshot) { s.Components = append(s.Components, s.Components[0]) }},
		{"duplicate partial first", "证据重复，取交付齐全记录", func(s *Snapshot) {
			partial := s.Components[0]
			partial.Files = false
			s.Components = append([]ComponentSummary{partial}, s.Components...)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := goodSnapshot()
			tc.change(&s)
			got := runCenter(t, Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }})
			res := got[IDModelComponents]
			if res.Status != StatusPass || !strings.Contains(res.Detail, tc.note) {
				t.Fatalf("%+v", res)
			}
		})
	}
	// 重复且全部交付不全:仍判降级。
	s := goodSnapshot()
	s.Components[0].Files = false
	s.Components = append(s.Components, s.Components[0])
	got := runCenter(t, Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }})
	if got[IDModelComponents].Status != StatusDegraded {
		t.Fatalf("%+v", got[IDModelComponents])
	}
}

// demucs/seedvc 属中心音色可选扩展:缺席/待构建不阻断;在场但交付不全仍降级。
// strict 语义文案:不得再出现「内置 DSP」回落假陈述。
func TestModelCenterOptionalTimbreComponents(t *testing.T) {
	env := func(s Snapshot) Env {
		return Env{Mode: ModeTraditional, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }}
	}
	s := goodSnapshot()
	s.Components = s.Components[2:]
	if res := runCenter(t, env(s))[IDModelComponents]; res.Status != StatusPass || !strings.Contains(res.Detail, "可选扩展未安装") || strings.Contains(res.Detail, "内置 DSP") {
		t.Fatal(res)
	}
	s = goodSnapshot()
	s.Components[0].Manifest = false
	s.Components[1].Manifest = false
	if res := runCenter(t, env(s))[IDModelComponents]; res.Status != StatusPass || !strings.Contains(res.Detail, "待构建(可选扩展") || strings.Contains(res.Detail, "内置 DSP") {
		t.Fatal(res)
	}
	s = goodSnapshot()
	s.Components[0].Files = false
	if res := runCenter(t, env(s))[IDModelComponents]; res.Status != StatusDegraded {
		t.Fatal(res)
	}
}

// 配置感知注记:启用音色后缺席/交付不全的对应组件追加任务必需提示,分级不变;
// 未启用则无注记;分离/变声分别只提示对应组件(VC 联动分离由 NeedsSeparation 表达)。
func TestModelCenterTimbreConfigNote(t *testing.T) {
	s := goodSnapshot()
	s.Components = s.Components[2:]
	env := Env{Mode: ModeTraditional, Edition: EditionUser, TimbreSeparationRequired: true, TimbreConvertRequired: true, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }}
	res := runCenter(t, env)[IDModelComponents]
	if res.Status != StatusPass || strings.Count(res.Detail, "当前配置已启用音色，本项为任务必需") != 2 {
		t.Fatal(res)
	}
	env.TimbreSeparationRequired, env.TimbreConvertRequired = true, false
	res = runCenter(t, env)[IDModelComponents]
	if res.Status != StatusPass || strings.Count(res.Detail, "当前配置已启用音色，本项为任务必需") != 1 || !strings.Contains(res.Detail, "demucs-runner: 可选扩展未安装") {
		t.Fatal(res)
	}
	env.TimbreSeparationRequired, env.TimbreConvertRequired = false, false
	res = runCenter(t, env)[IDModelComponents]
	if strings.Contains(res.Detail, "当前配置已启用音色") {
		t.Fatal(res)
	}
	// 交付不全 + 配置启用:降级且带注记。
	s = goodSnapshot()
	s.Components[0].Files = false
	env.TimbreSeparationRequired = true
	res = runCenter(t, env)[IDModelComponents]
	if res.Status != StatusDegraded || !strings.Contains(res.Detail, "当前配置已启用音色，本项为任务必需") {
		t.Fatal(res)
	}
	// 交付齐全时不追加注记。
	s = goodSnapshot()
	res = runCenter(t, env)[IDModelComponents]
	if res.Status != StatusPass || strings.Contains(res.Detail, "当前配置已启用音色") {
		t.Fatal(res)
	}
}

// llama-runtime/local-text 是高光评分必需链:缺席交付/权重降级预警;
// AI 模式清单不含 LLM(V3 生成链不走本地评分)。
func TestModelCenterLlamaScoringChain(t *testing.T) {
	env := func(s Snapshot, mode string) Env {
		return Env{Mode: mode, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }}
	}
	s := goodSnapshot()
	s.Components = s.Components[:5]
	if res := runCenter(t, env(s, ModeTraditional))[IDModelComponents]; res.Status != StatusDegraded || !strings.Contains(res.Detail, "llama-runtime") {
		t.Fatal(res)
	}
	s = goodSnapshot()
	s.Models = s.Models[:10]
	if res := runCenter(t, env(s, ModeTraditional))[IDModelWeights]; res.Status != StatusDegraded || !strings.Contains(res.Detail, "local-text") {
		t.Fatal(res)
	}
	s = goodSnapshot()
	s.Components = s.Components[4:5]
	s.Models = s.Models[8:10]
	got := runCenter(t, env(s, ModeAI))
	if got[IDModelComponents].Status != StatusPass || strings.Contains(got[IDModelComponents].Detail, "llama-runtime") {
		t.Fatal(got[IDModelComponents])
	}
	if got[IDModelWeights].Status != StatusPass || strings.Contains(got[IDModelWeights].Detail, "local-text") {
		t.Fatal(got[IDModelWeights])
	}
}

func TestModelCenterModes(t *testing.T) {
	for _, edition := range []Edition{EditionUser, EditionDev} {
		for _, mode := range []string{ModeTraditional, ModeAI} {
			got := runCenter(t, Env{Mode: mode, Edition: edition, ModelCenter: func(context.Context) (Snapshot, error) {
				s := goodSnapshot()
				if mode == ModeAI {
					s.Components = s.Components[4:]
					s.Models = s.Models[8:]
				}
				return s, nil
			}})
			for _, res := range got {
				if res.Status != StatusPass {
					t.Errorf("%s/%s %+v", mode, edition, res)
				}
			}
			if mode == ModeAI && !strings.Contains(got[IDModelWeights].Detail, "不替代") {
				t.Fatal("must preserve remote face evidence")
			}
		}
	}
}

func TestModelCenterBoundaryAndIsolation(t *testing.T) {
	now := time.Now().UTC()
	s := goodSnapshot()
	s.ObservedAt = now
	// 盘点是持久状态:静止环境里陈旧完成时间不判过期。
	s.FinishedAt = now.Add(-24 * time.Hour)
	if res := projectModelCenter(IDModelWeights, ModeAI, EditionUser, s, nil, now, false, false); res.Status != StatusPass {
		t.Fatal(res)
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Stale = true },
		func(s *Snapshot) { s.FinishedAt = time.Time{} },
		func(s *Snapshot) { s.FinishedAt = now.Add(time.Second) },
	} {
		s := goodSnapshot()
		change(&s)
		if res := projectModelCenter(IDModelWeights, ModeAI, EditionUser, s, nil, now, false, false); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.ObservedAt = time.Time{} },
		func(s *Snapshot) { s.ObservedAt = now.Add(time.Second) },
		func(s *Snapshot) { s.ComponentStale = true },
		func(s *Snapshot) { s.Components = make([]ComponentSummary, 65) },
	} {
		s := goodSnapshot()
		change(&s)
		if res := projectModelCenter(IDModelComponents, ModeTraditional, EditionUser, s, nil, time.Now(), false, false); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	for _, id := range []string{IDModelCenter, IDModelComponents, IDModelWeights, "unknown"} {
		if res := projectModelCenter(id, ModeAI, Edition("unknown"), goodSnapshot(), nil, now, false, false); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	// Center online does not manufacture component/weight evidence.
	s = goodSnapshot()
	s.Components = nil
	s.Models = nil
	got := runCenter(t, Env{Mode: ModeAI, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return s, nil }})
	if got[IDModelCenter].Status != StatusPass || got[IDModelComponents].Status != StatusDegraded || got[IDModelWeights].Status != StatusDegraded {
		t.Fatal(got)
	}
	// The independent face probe still fails; local Haar evidence cannot replace it.
	r := NewProductionRegistry(Env{Mode: ModeAI, Edition: EditionUser, ModelCenter: func(context.Context) (Snapshot, error) { return goodSnapshot(), nil }})
	for res := range r.Run(context.Background(), []string{IDFaceDetect, IDModelWeights}) {
		if res.ID == IDFaceDetect && res.Status != StatusFail {
			t.Fatal(res)
		}
	}
}

func TestModelCenterCallbackPanic(t *testing.T) {
	for _, res := range runCenter(t, Env{Edition: EditionUser, Mode: ModeAI, ModelCenter: func(context.Context) (Snapshot, error) { panic("SECRET") }}) {
		if res.Status != StatusDegraded || strings.Contains(res.Detail, "SECRET") {
			t.Fatal(res)
		}
	}
}

func TestModelCenterTimeoutAndCancel(t *testing.T) {
	env := Env{Mode: ModeAI, ModelCenter: func(ctx context.Context) (Snapshot, error) { <-ctx.Done(); return Snapshot{}, ctx.Err() }}
	start := time.Now()
	for _, res := range runCenter(t, env) {
		if res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	if elapsed := time.Since(start); elapsed < 2900*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("timeout %v", elapsed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range NewProductionRegistry(env).Run(ctx, []string{IDModelCenter, IDModelComponents, IDModelWeights}) {
		t.Fatal("result after cancel")
	}
}

// 中心不可达诊断分流:二进制缺席≠进程未运行;user/dev 自动拉起与 admin 外部连接
// 的语义文案按版如实区分;未知错误不得泄漏原始 err 文本。
func TestModelCenterReadFailureCodes(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		user  string
		admin string
	}{
		{"missing", fmt.Errorf("center_missing: 模型中心二进制未交付: %w", errors.New("center_binary_missing")), "中心二进制未交付；启动期自动拉起失败", "中心二进制未交付；连接外部中心，不自动拉起"},
		{"unbuilt", errors.New("center_unbuilt: 缺少受信中心或交付摘要"), "中心二进制未交付；启动期自动拉起失败", "中心二进制未交付；连接外部中心，不自动拉起"},
		{"unavailable", fmt.Errorf("center_unavailable: 模型中心未运行: %w", errors.New("dial tcp refused")), "中心未运行或不可达；启动期已尝试自动拉起", "中心未运行或不可达；连接外部中心，不自动拉起"},
		{"generic", errors.New("SECRET unknown"), "中心只读快照不可访问（未知/未检查）；引擎启动期自动拉起按端中心", "中心只读快照不可访问（未知/未检查）；连接外部中心，不自动拉起"},
		{"callback", errors.New("center_callback_missing"), "中心只读检查未接线（未知/未检查）", "中心只读检查未接线（未知/未检查）"},
		{"cancelled", fmt.Errorf("center_start_cancelled: 已取消: %w", context.Canceled), "中心只读检查已取消（未检查）", "中心只读检查已取消（未检查）"},
		{"timeout", fmt.Errorf("center_start_timeout: 超时: %w", context.DeadlineExceeded), "中心只读检查超时（3秒）", "中心只读检查超时（3秒）"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, ed := range []struct {
				edition Edition
				want    string
			}{{EditionUser, tc.user}, {EditionAdmin, tc.admin}} {
				env := Env{Mode: ModeTraditional, Edition: ed.edition, ModelCenter: func(context.Context) (Snapshot, error) { return Snapshot{}, tc.err }}
				for _, res := range runCenter(t, env) {
					if res.Status != StatusDegraded || res.Detail != ed.want || strings.Contains(res.Detail, "SECRET") {
						t.Fatalf("edition=%s: %+v", ed.edition, res)
					}
				}
			}
		})
	}
}
