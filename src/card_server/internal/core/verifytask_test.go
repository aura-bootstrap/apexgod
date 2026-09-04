// verify-task 全链集成测试(package core_test,经 HandleRequest 走真路由)。
package core_test

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/project"
	"fengshen-slicer/cardserver/internal/testutil"
)

// call 走 HandleRequest 统一入口(信封序列化/反序列化都真实发生)。
func call(t *testing.T, s *core.Server, env core.Envelope, ip string, getSt core.GetStrategyFunc) core.Resp {
	t.Helper()
	body, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return s.HandleRequest(ctx(), core.Request{
		Method: "POST", Path: "/", Body: body, SourceIP: ip,
	}, getSt)
}

const vtPayload = `{
	"concat": {"target_length": 3600},
	"clip":   {"min_sec": 1},
	"params": {"bar_alpha": {"min": 30, "max": 60}, "bar_height": {"min": 2, "max": 5}, "noise": {"min": 1, "max": 3}}
}`

// TestVerifyTaskRoundTrip activate→verify-task→客户端侧 unpack 回环(任务 4.7):
// 断言传下字段与参数库一致、band=false 色带置零、AAD 绑 nonce 防串包。
func TestVerifyTaskRoundTrip(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), "fengshen", []byte(vtPayload), "admin", 0); err != nil {
		t.Fatal(err)
	}
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()

	act := call(t, s, core.Envelope{
		Project: "fengshen", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "vt-a1"},
	}, "10.1.0.1", project.GetStrategy)
	if !act.OK || act.ParamKey == "" || act.ExpiresAt == 0 {
		t.Fatalf("activate: %+v", act)
	}
	paramKey, err := base64.StdEncoding.DecodeString(act.ParamKey)
	if err != nil || len(paramKey) != 32 {
		t.Fatalf("param_key 形态: %v len=%d", err, len(paramKey))
	}

	verifyTask := func(band bool, nonce string) core.Resp {
		ti, _ := json.Marshal(map[string]any{"band": band, "target": 100})
		return call(t, s, core.Envelope{
			Project: "fengshen", Action: "verify-task", TaskInfo: ti,
			Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: nonce},
		}, "10.1.0.1", project.GetStrategy)
	}

	// band=false:色带置零
	r := verifyTask(false, "vt-t1")
	if !r.OK || r.ParamPack == nil || r.ParamVersion != 1 || r.ExpiresAt != act.ExpiresAt {
		t.Fatalf("verify-task: %+v", r)
	}
	var got map[string]any
	aad := core.ParamAAD(key, "vt-t1", 1)
	if err := core.UnpackParams(paramKey, r.ParamPack, aad, &got); err != nil {
		t.Fatalf("客户端侧解包失败: %v", err)
	}
	if got["concat"].(map[string]any)["target_length"].(float64) != 3600 {
		t.Fatalf("concat 段与参数库不一致: %v", got["concat"])
	}
	pm := got["params"].(map[string]any)
	if pm["bar_alpha"].(map[string]any)["max"].(float64) != 0 ||
		pm["bar_height"].(map[string]any)["max"].(float64) != 0 {
		t.Fatalf("band=false 色带应置零: %v", pm)
	}
	if pm["noise"].(map[string]any)["max"].(float64) != 3 {
		t.Fatalf("noise 应透传: %v", pm["noise"])
	}

	// band=true:色带保留
	r = verifyTask(true, "vt-t2")
	if !r.OK {
		t.Fatalf("band=true verify-task: %+v", r)
	}
	got = nil
	if err := core.UnpackParams(paramKey, r.ParamPack, core.ParamAAD(key, "vt-t2", 1), &got); err != nil {
		t.Fatal(err)
	}
	if got["params"].(map[string]any)["bar_alpha"].(map[string]any)["max"].(float64) != 60 {
		t.Fatalf("band=true 色带应保留: %v", got["params"])
	}

	// AAD 绑 nonce:拿别 nonce 解同包必失败(防串包)
	if err := core.UnpackParams(paramKey, r.ParamPack, core.ParamAAD(key, "vt-OTHER", 1), &got); err == nil {
		t.Fatal("nonce 不匹配应解包失败")
	}
}

// TestVerifyTaskErrors 无参数行 / task_info 非法 / 未激活 的错误形态(任务 4.6)。
func TestVerifyTaskErrors(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()
	ti, _ := json.Marshal(map[string]any{"band": true, "target": 100})

	// 未激活直接 verify-task → CARD_NOT_FOUND(未激活语义无独立码,复用 not-found)
	r := call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify-task", TaskInfo: ti,
		Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "ve-1"},
	}, "10.2.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeCardNotFound {
		t.Fatalf("未激活: %+v", r)
	}

	// task_info 非法(缺 band)→ TASK_INFO_INVALID,且发生在卡密校验前
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify-task",
		TaskInfo: json.RawMessage(`{"target":100}`),
		Auth:     core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "ve-2"},
	}, "10.2.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeTaskInfoInvalid {
		t.Fatalf("缺 band: %+v", r)
	}

	// 激活后无参数行 → NO_PARAMS
	act := call(t, s, core.Envelope{
		Project: "fengshen", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "ve-3"},
	}, "10.2.0.1", project.GetStrategy)
	if !act.OK {
		t.Fatalf("activate: %+v", act)
	}
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify-task", TaskInfo: ti,
		Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "ve-4"},
	}, "10.2.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeNoParams {
		t.Fatalf("无参数行应 NO_PARAMS: %+v", r)
	}
}

// TestMultiProjectIsolation 多项目隔离(需求 9.4):A 项目卡密在 B 项目下验证必拒。
func TestMultiProjectIsolation(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()

	// 测试内临时注册第二个项目(复用 Fengshen 实现,隔离语义在 pk 前缀)
	getSt := func(p string) (core.Strategy, error) {
		if p == "other" {
			return project.Fengshen{}, nil
		}
		return project.GetStrategy(p)
	}

	// 同卡密跨项目激活 → 查无此卡(pk = other#key 不存在)
	r := call(t, s, core.Envelope{
		Project: "other", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "mi-1"},
	}, "10.3.0.1", getSt)
	if r.OK || r.Code != core.CodeCardNotFound {
		t.Fatalf("跨项目激活应 CARD_NOT_FOUND: %+v", r)
	}

	// 未注册项目 → PROJECT_UNKNOWN
	r = call(t, s, core.Envelope{
		Project: "ghost", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "mi-2"},
	}, "10.3.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("未知项目应 PROJECT_UNKNOWN: %+v", r)
	}

	// nonce 防重放按项目隔离:同 nonce 同 ts 换项目应放行(nonce 行 pk 带项目前缀)
	a := core.Auth{CardKey: key, MachineHash: "mA", TS: ts, Nonce: "mi-3"}
	r1 := call(t, s, core.Envelope{Project: "fengshen", Action: "activate", Auth: a}, "10.3.0.1", getSt)
	r2 := call(t, s, core.Envelope{Project: "other", Action: "activate", Auth: a}, "10.3.0.1", getSt)
	if !r1.OK {
		t.Fatalf("本项目激活应通: %+v", r1)
	}
	if r2.Code != core.CodeCardNotFound { // 业务拒(无卡)而非 REPLAY
		t.Fatalf("跨项目同 nonce 不应判 REPLAY: %+v", r2)
	}
}
