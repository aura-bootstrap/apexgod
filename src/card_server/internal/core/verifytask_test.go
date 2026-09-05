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

// 机器码须 64 位十六进制(HandleRequest 形态校验)。
const (
	mhA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	mhB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

const vtPayload = `{
	"concat": {"target_length": 3600},
	"clip":   {"min_sec": 1},
	"params": {"bar_alpha": {"min": 30, "max": 60}, "bar_height": {"min": 2, "max": 5}, "noise": {"min": 1, "max": 3}}
}`

// TestVerifyTaskRoundTrip activate→verify-task→客户端侧 unpack 回环(任务 4.7):
// 断言传下字段与参数库一致、band=false 色带置零、AAD 绑 nonce 防串包。
// params 段区间按卡收窄(泄露溯源水印):仍在配置区间内,窄于等于原区间。
func TestVerifyTaskRoundTrip(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), "fengshen", []byte(vtPayload), "admin", 0); err != nil {
		t.Fatal(err)
	}
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()

	act := call(t, s, core.Envelope{
		Project: "fengshen", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "vt-a1"},
	}, "10.1.0.1", project.GetStrategy)
	if !act.OK || act.ParamKey == "" || act.ParamKeyWrapped || act.ExpiresAt == 0 {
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
			Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: nonce},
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
	// noise 按卡收窄:仍在 [1,3] 内且 min<max
	nz := pm["noise"].(map[string]any)
	if nz["max"].(float64) > 3 || nz["min"].(float64) < 1 || nz["min"].(float64) >= nz["max"].(float64) {
		t.Fatalf("noise 应在原区间内收窄: %v", nz)
	}

	// band=true:色带保留但收窄(在 [30,60] 内)
	r = verifyTask(true, "vt-t2")
	if !r.OK {
		t.Fatalf("band=true verify-task: %+v", r)
	}
	got = nil
	if err := core.UnpackParams(paramKey, r.ParamPack, core.ParamAAD(key, "vt-t2", 1), &got); err != nil {
		t.Fatal(err)
	}
	ba := got["params"].(map[string]any)["bar_alpha"].(map[string]any)
	if ba["max"].(float64) > 60 || ba["min"].(float64) < 30 || ba["min"].(float64) >= ba["max"].(float64) {
		t.Fatalf("band=true 色带应在原区间内收窄: %v", ba)
	}

	// AAD 绑 nonce:拿别 nonce 解同包必失败(防串包)
	if err := core.UnpackParams(paramKey, r.ParamPack, core.ParamAAD(key, "vt-OTHER", 1), &got); err == nil {
		t.Fatal("nonce 不匹配应解包失败")
	}
}

// TestVerifyTaskErrors 无参数行 / task_info 非法 / 未激活 的错误形态(任务 4.6)。
// 顺序:先验授权码(未持码者探测不到 schema 校验行为),再解析 task_info。
func TestVerifyTaskErrors(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()
	ti, _ := json.Marshal(map[string]any{"band": true, "target": 100})

	// 未激活直接 verify-task → CARD_NOT_FOUND(未激活语义无独立码,复用 not-found)
	r := call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify-task", TaskInfo: ti,
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-1"},
	}, "10.2.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeCardNotFound {
		t.Fatalf("未激活: %+v", r)
	}

	// 激活后:无参数行 → NO_PARAMS
	act := call(t, s, core.Envelope{
		Project: "fengshen", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-2"},
	}, "10.2.0.1", project.GetStrategy)
	if !act.OK {
		t.Fatalf("activate: %+v", act)
	}
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify-task", TaskInfo: ti,
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-3"},
	}, "10.2.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeNoParams {
		t.Fatalf("无参数行应 NO_PARAMS: %+v", r)
	}

	// task_info 非法(缺 band)→ TASK_INFO_INVALID(在授权码校验通过之后才可见)
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify-task",
		TaskInfo: json.RawMessage(`{"target":100}`),
		Auth:     core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-4"},
	}, "10.2.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeTaskInfoInvalid {
		t.Fatalf("缺 band: %+v", r)
	}
}

// TestMultiProjectIsolation 多项目隔离(需求 9.4):A 项目授权码在 B 项目下验证必拒。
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

	// 同授权码跨项目激活 → 查无此授权码(pk = other#key 不存在)
	r := call(t, s, core.Envelope{
		Project: "other", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "mi-1"},
	}, "10.3.0.1", getSt)
	if r.OK || r.Code != core.CodeCardNotFound {
		t.Fatalf("跨项目激活应 CARD_NOT_FOUND: %+v", r)
	}

	// 未注册项目 → PROJECT_UNKNOWN
	r = call(t, s, core.Envelope{
		Project: "ghost", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "mi-2"},
	}, "10.3.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("未知项目应 PROJECT_UNKNOWN: %+v", r)
	}

	// nonce 防重放按项目隔离:同 nonce 同 ts 换项目应放行(nonce 行 pk 带项目前缀)
	a := core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "mi-3"}
	r1 := call(t, s, core.Envelope{Project: "fengshen", Action: "activate", Auth: a}, "10.3.0.1", getSt)
	r2 := call(t, s, core.Envelope{Project: "other", Action: "activate", Auth: a}, "10.3.0.1", getSt)
	if !r1.OK {
		t.Fatalf("本项目激活应通: %+v", r1)
	}
	if r2.Code != core.CodeCardNotFound { // 业务拒(无卡)而非 REPLAY
		t.Fatalf("跨项目同 nonce 不应判 REPLAY: %+v", r2)
	}
}

// TestEnvelopeGates 管线闸门:机器码形态 / 未知 action / 存在性预读在写操作前。
func TestEnvelopeGates(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()

	// 机器码非 64 位十六进制 → BAD_REQUEST(共享占位符 "shared01" 这类伪造直接拒)
	r := call(t, s, core.Envelope{
		Project: "fengshen", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: "shared01", TS: ts, Nonce: "eg-1"},
	}, "10.4.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("机器码形态非法应 BAD_REQUEST: %+v", r)
	}
	// 大写十六进制归一化为小写,可正常激活
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "activate",
		Auth: core.Auth{CardKey: key, MachineHash: "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF", TS: ts, Nonce: "eg-2"},
	}, "10.4.0.1", project.GetStrategy)
	if !r.OK {
		t.Fatalf("大写机器码应归一化通过: %+v", r)
	}
	// 未知 action → BAD_REQUEST,且不消耗 nonce(同 nonce 换合法 action 仍可用)
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "rm-rf",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "eg-3"},
	}, "10.4.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知 action 应 BAD_REQUEST: %+v", r)
	}
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "eg-3"},
	}, "10.4.0.1", project.GetStrategy)
	if r.Code == core.CodeReplay {
		t.Fatalf("未知 action 不应消耗 nonce: %+v", r)
	}
	// 不存在卡 → CARD_NOT_FOUND,nonce 不烧(换项目同 nonce 仍可用)
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify",
		Auth: core.Auth{CardKey: "ZZZZ-ZZZZ-ZZZZ-ZZZ0", MachineHash: mhA, TS: ts, Nonce: "eg-4"},
	}, "10.4.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeCardNotFound {
		t.Fatalf("不存在卡应 CARD_NOT_FOUND: %+v", r)
	}
	// ts 超窗 → TS_SKEW(在存在性预读之前,零 DDB 读写)
	r = call(t, s, core.Envelope{
		Project: "fengshen", Action: "verify",
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts - 301, Nonce: "eg-5"},
	}, "10.4.0.1", project.GetStrategy)
	if r.OK || r.Code != core.CodeTSSkew {
		t.Fatalf("ts 超窗应 TS_SKEW: %+v", r)
	}
}

// TestVerifyTaskRateLimitSplit verify 与 verify-task 分桶:轻量校验刷满不挤占参数下发。
func TestVerifyTaskRateLimitSplit(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), "fengshen", []byte(vtPayload), "admin", 0); err != nil {
		t.Fatal(err)
	}
	key := newCard(t, s, "fengshen")
	ts := time.Now().Unix()
	ip := "10.5.0.1"
	mkEnv := func(action, nonce string) core.Envelope {
		ti, _ := json.Marshal(map[string]any{"band": true, "target": 100})
		e := core.Envelope{Project: "fengshen", Action: action,
			Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: nonce}}
		if action == "verify-task" {
			e.TaskInfo = ti
		}
		return e
	}
	if r := call(t, s, mkEnv("activate", "rl-a1"), ip, project.GetStrategy); !r.OK {
		t.Fatalf("activate: %+v", r)
	}
	// verify 桶刷到 120(上限)仍放行;第 121 次 RATE_LIMITED
	for i := 0; i < 120; i++ {
		if r := call(t, s, mkEnv("verify", "rl-v"+itoa(i)), ip, project.GetStrategy); !r.OK {
			t.Fatalf("verify 第 %d 次应通: %+v", i+1, r)
		}
	}
	if r := call(t, s, mkEnv("verify", "rl-v-over"), ip, project.GetStrategy); r.Code != core.CodeRateLimited {
		t.Fatalf("verify 超 120 应 RATE_LIMITED: %+v", r)
	}
	// verify-task 独立小桶:不受 verify 桶满影响,30 次后限
	for i := 0; i < 30; i++ {
		if r := call(t, s, mkEnv("verify-task", "rl-t"+itoa(i)), ip, project.GetStrategy); !r.OK {
			t.Fatalf("verify-task 第 %d 次应通: %+v", i+1, r)
		}
	}
	if r := call(t, s, mkEnv("verify-task", "rl-t-over"), ip, project.GetStrategy); r.Code != core.CodeRateLimited {
		t.Fatalf("verify-task 超 30 应 RATE_LIMITED: %+v", r)
	}
	// 换源 IP → 桶隔离(持码攻击者从别 IP 刷,烧不了受害者的桶)
	if r := call(t, s, mkEnv("verify-task", "rl-t-otherip"), "10.5.9.9", project.GetStrategy); !r.OK {
		t.Fatalf("换 IP 后 verify-task 应通: %+v", r)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [8]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}
