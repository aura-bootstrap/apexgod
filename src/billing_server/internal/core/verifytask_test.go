// verify-task 全链集成测试(package core_test,经 HandleRequest 走真路由)。
package core_test

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// call 走 HandleRequest 统一入口(信封序列化/反序列化都真实发生)。
func call(t *testing.T, s *core.Server, env core.Envelope, ip string) core.Resp {
	t.Helper()
	body, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return s.HandleRequest(ctx(), core.Request{
		Method: "POST", Path: "/", Body: body, SourceIP: ip,
	})
}

// 机器码须 64 位十六进制(HandleRequest 形态校验)。
const (
	mhA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	mhB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// TestVerifyTaskRoundTrip activate→verify-task→客户端侧 unpack 回环(任务 4.7):
// 断言传下字段与参数库一致、band=false 色带置零、AAD 绑 nonce 防串包。
// params 段区间按卡收窄(泄露溯源水印):仍在配置区间内,窄于等于原区间。
func TestVerifyTaskRoundTrip(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 3600), "admin", 0); err != nil {
		t.Fatal(err)
	}
	key := newCard(t, s)
	ts := time.Now().Unix()

	act := call(t, s, core.Envelope{
		Action: "activate",
		Auth:   core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "vt-a1"},
	}, "10.1.0.1")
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
			Action: "verify-task", TaskInfo: ti,
			Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: nonce},
		}, "10.1.0.1")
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
	if got["master"].(map[string]any)["assembly"].(map[string]any)["target_duration_sec"].(float64) != 3600 {
		t.Fatalf("master 段与参数库不一致: %v", got["master"])
	}
	subtitle := got["subtitle"].(map[string]any)
	processing := subtitle["processing"].(map[string]any)
	if processing["mode"] != "off" || subtitle["text"].(map[string]any)["conversion"] != "none" || subtitle["output"].(map[string]any)["crf"].(float64) != 17 {
		t.Fatalf("verify-task 应原路径下发完整 subtitle 域: %v", subtitle)
	}
	if _, exists := subtitle["mode"]; exists {
		t.Fatalf("verify-task 当前线下发不得含 subtitle.mode 根字段: %v", subtitle)
	}
	if got["highlight"].(map[string]any)["media"].(map[string]any)["subtitle_enabled"] != true {
		t.Fatal("highlight.media.subtitle_enabled 旧 wire 不得改变")
	}
	overlay := got["overlay"].(map[string]any)
	for _, group := range []string{"top_band", "bottom_band"} {
		if overlay[group].(map[string]any)["enabled"] != false {
			t.Fatalf("band=false 应关闭 %s: %v", group, overlay[group])
		}
	}
	for _, layer := range []string{"title", "scrolling_text"} {
		m := overlay[layer].(map[string]any)
		if m["top_enabled"] != false || m["bottom_enabled"] != false {
			t.Fatalf("band=false 应关闭 %s: %v", layer, m)
		}
	}
	// dedup 区间按卡收窄:仍在 [1,3] 内且严格窄于原区间。
	nz := got["dedup"].(map[string]any)["noise_disturbance"].(map[string]any)["strength"].(map[string]any)
	if nz["max"].(float64) > 3 || nz["min"].(float64) < 1 || nz["min"].(float64) >= nz["max"].(float64) || nz["min"] == 1.0 && nz["max"] == 3.0 {
		t.Fatalf("dedup strength 应在原区间内按卡收窄: %v", nz)
	}

	// band=true:色带开关保留，同时水印收窄仍确定落在配置区间。
	r = verifyTask(true, "vt-t2")
	if !r.OK {
		t.Fatalf("band=true verify-task: %+v", r)
	}
	got = nil
	if err := core.UnpackParams(paramKey, r.ParamPack, core.ParamAAD(key, "vt-t2", 1), &got); err != nil {
		t.Fatal(err)
	}
	overlay = got["overlay"].(map[string]any)
	if overlay["top_band"].(map[string]any)["enabled"] != true || overlay["bottom_band"].(map[string]any)["enabled"] != true {
		t.Fatalf("band=true 应保留双侧色带开关: %v", overlay)
	}
	nz = got["dedup"].(map[string]any)["noise_disturbance"].(map[string]any)["strength"].(map[string]any)
	if nz["max"].(float64) > 3 || nz["min"].(float64) < 1 || nz["min"].(float64) >= nz["max"].(float64) {
		t.Fatalf("band=true 水印区间异常: %v", nz)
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
	key := newCard(t, s)
	ts := time.Now().Unix()
	ti, _ := json.Marshal(map[string]any{"band": true, "target": 100})

	// 未激活直接 verify-task → CARD_NOT_ACTIVATED(卡存在但未绑定,与卡号打错的 not-found 区分)
	r := call(t, s, core.Envelope{
		Action: "verify-task", TaskInfo: ti,
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-1"},
	}, "10.2.0.1")
	if r.OK || r.Code != core.CodeCardNotActivated {
		t.Fatalf("未激活: %+v", r)
	}

	// 激活后:无参数行 → NO_PARAMS
	act := call(t, s, core.Envelope{
		Action: "activate",
		Auth:   core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-2"},
	}, "10.2.0.1")
	if !act.OK {
		t.Fatalf("activate: %+v", act)
	}
	r = call(t, s, core.Envelope{
		Action: "verify-task", TaskInfo: ti,
		Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-3"},
	}, "10.2.0.1")
	if r.OK || r.Code != core.CodeNoParams || r.Message != "系统尚未配置核心参数,请联系管理员" {
		t.Fatalf("无参数行应保持 V2 NO_PARAMS 响应: %+v", r)
	}

	// task_info 非法(缺 band)→ TASK_INFO_INVALID(在授权码校验通过之后才可见)
	r = call(t, s, core.Envelope{
		Action:   "verify-task",
		TaskInfo: json.RawMessage(`{"target":100}`),
		Auth:     core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "ve-4"},
	}, "10.2.0.1")
	if r.OK || r.Code != core.CodeTaskInfoInvalid {
		t.Fatalf("缺 band: %+v", r)
	}
}

// TestEnvelopeGates 管线闸门:机器码形态 / 未知 action / 存在性预读在写操作前。
func TestEnvelopeGates(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	ts := time.Now().Unix()

	empty := call(t, s, core.Envelope{
		Action: "verify",
		Auth:   core.Auth{MachineHash: mhA, TS: ts, Nonce: "eg-0"},
	}, "10.4.0.1")
	if empty.OK || empty.Code != core.CodeBadRequest || empty.Message != "缺少授权码 card_key" {
		t.Fatalf("空授权码应保持 V2 错误响应: %+v", empty)
	}
	wire, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(wire, &fields); err != nil {
		t.Fatal(err)
	}
	if _, present := fields["param_version"]; present {
		t.Fatalf("V2 零值 param_version 必须继续省略: %s", wire)
	}

	// 机器码非 64 位十六进制 → BAD_REQUEST(共享占位符 "shared01" 这类伪造直接拒)
	r := call(t, s, core.Envelope{
		Action: "activate",
		Auth:   core.Auth{CardKey: key, MachineHash: "shared01", TS: ts, Nonce: "eg-1"},
	}, "10.4.0.1")
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("机器码形态非法应 BAD_REQUEST: %+v", r)
	}
	// 大写十六进制归一化为小写,可正常激活
	r = call(t, s, core.Envelope{
		Action: "activate",
		Auth:   core.Auth{CardKey: key, MachineHash: "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF", TS: ts, Nonce: "eg-2"},
	}, "10.4.0.1")
	if !r.OK {
		t.Fatalf("大写机器码应归一化通过: %+v", r)
	}
	// 未知 action → BAD_REQUEST,且不消耗 nonce(同 nonce 换合法 action 仍可用)
	r = call(t, s, core.Envelope{
		Action: "rm-rf",
		Auth:   core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "eg-3"},
	}, "10.4.0.1")
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知 action 应 BAD_REQUEST: %+v", r)
	}
	r = call(t, s, core.Envelope{
		Action: "verify",
		Auth:   core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: "eg-3"},
	}, "10.4.0.1")
	if r.Code == core.CodeReplay {
		t.Fatalf("未知 action 不应消耗 nonce: %+v", r)
	}
	// 不存在卡 → CARD_NOT_FOUND,nonce 不烧(换项目同 nonce 仍可用)
	r = call(t, s, core.Envelope{
		Action: "verify",
		Auth:   core.Auth{CardKey: "ZZZZ-ZZZZ-ZZZZ-ZZZ0", MachineHash: mhA, TS: ts, Nonce: "eg-4"},
	}, "10.4.0.1")
	if r.OK || r.Code != core.CodeCardNotFound {
		t.Fatalf("不存在卡应 CARD_NOT_FOUND: %+v", r)
	}
	// ts 超窗 → TS_SKEW(在存在性预读之前,零 DDB 读写)
	r = call(t, s, core.Envelope{
		Action: "verify",
		Auth:   core.Auth{CardKey: key, MachineHash: mhA, TS: ts - 3601, Nonce: "eg-5"},
	}, "10.4.0.1")
	if r.OK || r.Code != core.CodeTSSkew {
		t.Fatalf("ts 超窗应 TS_SKEW: %+v", r)
	}
}

// TestVerifyTaskRateLimitSplit verify 与 verify-task 分桶:轻量校验刷满不挤占参数下发。
func TestVerifyTaskRateLimitSplit(t *testing.T) {
	s := testutil.NewServer(t)
	// Keep all requests in one rate-limit window even on a slow local database.
	testutil.FixNow(s, time.Now())
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 3600), "admin", 0); err != nil {
		t.Fatal(err)
	}
	key := newCard(t, s)
	ts := time.Now().Unix()
	ip := "10.5.0.1"
	mkEnv := func(action, nonce string) core.Envelope {
		ti, _ := json.Marshal(map[string]any{"band": true, "target": 100})
		e := core.Envelope{Action: action,
			Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: ts, Nonce: nonce}}
		if action == "verify-task" {
			e.TaskInfo = ti
		}
		return e
	}
	if r := call(t, s, mkEnv("activate", "rl-a1"), ip); !r.OK {
		t.Fatalf("activate: %+v", r)
	}
	// verify 桶刷到 120(上限)仍放行;第 121 次 RATE_LIMITED
	for i := 0; i < 120; i++ {
		if r := call(t, s, mkEnv("verify", "rl-v"+itoa(i)), ip); !r.OK {
			t.Fatalf("verify 第 %d 次应通: %+v", i+1, r)
		}
	}
	if r := call(t, s, mkEnv("verify", "rl-v-over"), ip); r.Code != core.CodeRateLimited {
		t.Fatalf("verify 超 120 应 RATE_LIMITED: %+v", r)
	}
	// verify-task 独立小桶:不受 verify 桶满影响,30 次后限
	for i := 0; i < 30; i++ {
		if r := call(t, s, mkEnv("verify-task", "rl-t"+itoa(i)), ip); !r.OK {
			t.Fatalf("verify-task 第 %d 次应通: %+v", i+1, r)
		}
	}
	if r := call(t, s, mkEnv("verify-task", "rl-t-over"), ip); r.Code != core.CodeRateLimited {
		t.Fatalf("verify-task 超 30 应 RATE_LIMITED: %+v", r)
	}
	// 换源 IP → 桶隔离(持码攻击者从别 IP 刷,烧不了受害者的桶)
	if r := call(t, s, mkEnv("verify-task", "rl-t-otherip"), "10.5.9.9"); !r.OK {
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
