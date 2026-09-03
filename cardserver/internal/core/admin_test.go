// /admin/* 管理 API 测试(任务 5.3):鉴权、路由参数校验、原因必填。
package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/project"
	"fengshen-slicer/cardserver/internal/testutil"
)

// adminCall 模拟管理端请求;token 为空则不带 Authorization 头。
func adminCall(t *testing.T, s *core.Server, method, path, token string, body any) core.Resp {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	auth := ""
	if token != "" {
		auth = "Bearer " + token
	}
	return s.HandleRequest(ctx(), core.Request{
		Method: method, Path: path, Body: raw, SourceIP: "192.168.0.9", AuthHeader: auth,
	}, project.GetStrategy)
}

const adminTok = "test-admin-token" // 与 testutil.NewServer 一致

func TestAdminAuth(t *testing.T) {
	s := testutil.NewServer(t)
	s.Projects = project.ListProjects

	// 无 token / 错 token → UNAUTHORIZED
	if r := adminCall(t, s, "GET", "/admin/projects", "", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("无 token: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/projects", "wrong", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("错 token: %+v", r)
	}
	// 正确 token
	r := adminCall(t, s, "GET", "/admin/projects", adminTok, nil)
	if !r.OK || !strings.Contains(r.Message, "fengshen") {
		t.Fatalf("projects 路由: %+v", r)
	}
}

func TestAdminGenerateValidation(t *testing.T) {
	s := testutil.NewServer(t)
	// 参数校验错误形态
	for _, b := range []map[string]any{
		{"count": 1, "batch": "b", "valid_days": 30},                        // 缺 project
		{"project": "fengshen", "count": 0, "batch": "b", "valid_days": 30}, // count 越界
		{"project": "fengshen", "count": 1, "batch": "b", "valid_days": 0},  // valid_days 非法
		{"project": "fengshen", "count": 1, "valid_days": 30},               // 缺 batch
	} {
		if r := adminCall(t, s, "POST", "/admin/cards/generate", adminTok, b); r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("应 BAD_REQUEST: %v → %+v", b, r)
		}
	}
	// 正常生成:返回明文清单(换行分隔)
	r := adminCall(t, s, "POST", "/admin/cards/generate", adminTok,
		map[string]any{"project": "fengshen", "count": 3, "batch": "adm", "valid_days": 30})
	if !r.OK || len(strings.Split(r.Message, "\n")) != 3 {
		t.Fatalf("generate: %+v", r)
	}
}

func TestAdminReasonRequired(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s, "fengshen")
	// 先激活使卡处于 bound(unbind 才有意义)
	if _, _, err := s.Activate(ctx(), "fengshen", auth(key, "mA"), "user"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"ban", "unban", "unbind"} {
		r := adminCall(t, s, "POST", "/admin/cards/"+key+"/"+op, adminTok,
			map[string]any{"project": "fengshen"})
		if r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("%s 缺原因应 BAD_REQUEST: %+v", op, r)
		}
	}
	// 带原因:ban → OK;unbind → OK
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/ban", adminTok,
		map[string]any{"project": "fengshen", "reason": "滥用"}); !r.OK {
		t.Fatalf("ban: %+v", r)
	}
	// 未封禁状态 unban → 条件写拒(BAD_REQUEST)
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/unbind", adminTok,
		map[string]any{"project": "fengshen", "reason": "换机"}); r.OK {
		t.Fatalf("封禁态 unbind 应拒(条件 #st=bound 不满足): %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/unban", adminTok,
		map[string]any{"project": "fengshen", "reason": "误封"}); !r.OK {
		t.Fatalf("unban: %+v", r)
	}
}

func TestAdminCardsQuery(t *testing.T) {
	s := testutil.NewServer(t)
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Project: "fengshen", Count: 2, Batch: "q1", ValidDays: 30, Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 列表(query 走 path 里的 ? 后缀)
	r := adminCall(t, s, "GET", "/admin/cards?project=fengshen&batch=q1", adminTok, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("cards 列表: %+v", r)
	}
	// 单卡
	r = adminCall(t, s, "GET", "/admin/cards/"+keys[0]+"?project=fengshen", adminTok, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("单卡查询: %+v", r)
	}
	// 缺 project → 查无此卡
	if r = adminCall(t, s, "GET", "/admin/cards/"+keys[0], adminTok, nil); r.OK {
		t.Fatalf("缺 project 应拒: %+v", r)
	}
}

func TestAdminParamsAndAudit(t *testing.T) {
	s := testutil.NewServer(t)
	// 未配置 GET → NO_PARAMS
	if r := adminCall(t, s, "GET", "/admin/params?project=fengshen", adminTok, nil); r.OK || r.Code != core.CodeNoParams {
		t.Fatalf("未配置应 NO_PARAMS: %+v", r)
	}
	// PUT 非法 payload → BAD_REQUEST
	r := adminCall(t, s, "PUT", "/admin/params", adminTok,
		map[string]any{"project": "fengshen", "payload": "not-json-object"})
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("payload 非 JSON 对象应拒: %+v", r)
	}
	// PUT 合法 → version=1;再 PUT → version=2
	r = adminCall(t, s, "PUT", "/admin/params", adminTok,
		json.RawMessage(`{"project":"fengshen","payload":{"concat":{},"clip":{},"params":{}}}`))
	if !r.OK || r.ParamVersion != 1 {
		t.Fatalf("PUT params: %+v", r)
	}
	// GET 读回
	r = adminCall(t, s, "GET", "/admin/params?project=fengshen", adminTok, nil)
	if !r.OK || r.ParamVersion != 1 || !strings.Contains(r.Message, "concat") {
		t.Fatalf("GET params: %+v", r)
	}
	// 审计可查(__params__ 行为参数更新审计)
	r = adminCall(t, s, "GET", "/admin/audit?project=fengshen&card_key=__params__", adminTok, nil)
	if !r.OK || !strings.Contains(r.Message, "params_update") {
		t.Fatalf("audit: %+v", r)
	}
}

func TestAdminUnknownRoute(t *testing.T) {
	s := testutil.NewServer(t)
	if r := adminCall(t, s, "GET", "/admin/nope", adminTok, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知路由: %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/cards/AAAA-BBBB-CCCC-DDDD/frobnicate", adminTok,
		map[string]any{"project": "fengshen", "reason": "x"}); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知卡操作: %+v", r)
	}
}
