// /admin/* 管理 API 测试:登录换会话令牌、两级角色闸、路由参数校验、参数乐观锁、审计到人。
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

const (
	seedAdminUser = "admin1"
	seedAdminPass = "admin-pass-123"
	seedRootPass  = "root-pass-123"
)

// seedAdmin 种一个 admin 账户并返回其会话令牌(业务端点用)。
func seedAdmin(t *testing.T, s *core.Server) string {
	t.Helper()
	testutil.SeedUser(t, s, seedAdminUser, seedAdminPass, core.RoleAdmin)
	return testutil.LoginToken(t, s, seedAdminUser, seedAdminPass)
}

// seedRoot 种 root 账户并返回其会话令牌(账号管理端点用)。
func seedRoot(t *testing.T, s *core.Server) string {
	t.Helper()
	testutil.SeedUser(t, s, "root", seedRootPass, core.RoleRoot)
	return testutil.LoginToken(t, s, "root", seedRootPass)
}

func TestAdminAuth(t *testing.T) {
	s := testutil.NewServer(t)
	s.Projects = project.ListProjects
	admin := seedAdmin(t, s)
	root := seedRoot(t, s)

	// HTTP 登录:正确口令 → OK 且回传 token/role
	lg := adminCall(t, s, "POST", "/admin/login", "",
		map[string]any{"username": seedAdminUser, "password": seedAdminPass})
	if !lg.OK || !strings.Contains(lg.Message, `"role":"admin"`) || !strings.Contains(lg.Message, "token") {
		t.Fatalf("login: %+v", lg)
	}
	// 登录:错口令 → UNAUTHORIZED
	if r := adminCall(t, s, "POST", "/admin/login", "",
		map[string]any{"username": seedAdminUser, "password": "bad-pass"}); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("错口令应 UNAUTHORIZED: %+v", r)
	}
	// 无 token / 错 token → UNAUTHORIZED
	if r := adminCall(t, s, "GET", "/admin/projects", "", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("无 token: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/projects", "wrong", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("错 token: %+v", r)
	}
	// admin 令牌访问业务 → OK
	if r := adminCall(t, s, "GET", "/admin/projects", admin, nil); !r.OK || !strings.Contains(r.Message, "fengshen") {
		t.Fatalf("projects 路由: %+v", r)
	}
	// 角色闸:root 碰业务 → FORBIDDEN
	if r := adminCall(t, s, "GET", "/admin/projects", root, nil); r.OK || r.Code != core.CodeForbidden {
		t.Fatalf("root 碰业务应 FORBIDDEN: %+v", r)
	}
	// 角色闸:admin 碰账号管理 → FORBIDDEN
	if r := adminCall(t, s, "GET", "/admin/users", admin, nil); r.OK || r.Code != core.CodeForbidden {
		t.Fatalf("admin 碰账号应 FORBIDDEN: %+v", r)
	}
	// root 碰账号管理 → OK,且不泄露 pass_hash
	r := adminCall(t, s, "GET", "/admin/users", root, nil)
	if !r.OK || !strings.Contains(r.Message, "root") || !strings.Contains(r.Message, seedAdminUser) {
		t.Fatalf("root 列账号: %+v", r)
	}
	if strings.Contains(r.Message, "pbkdf2") {
		t.Fatalf("列账号不得泄露 pass_hash: %+v", r)
	}
}

func TestAdminGenerateValidation(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	// 参数校验错误形态
	for _, b := range []map[string]any{
		{"count": 1, "batch": "b", "valid_days": 30},                        // 缺 project
		{"project": "fengshen", "count": 0, "batch": "b", "valid_days": 30}, // count 越界
		{"project": "fengshen", "count": 1, "batch": "b", "valid_days": 0},  // valid_days 非法
		{"project": "fengshen", "count": 1, "valid_days": 30},               // 缺 batch
	} {
		if r := adminCall(t, s, "POST", "/admin/cards/generate", admin, b); r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("应 BAD_REQUEST: %v → %+v", b, r)
		}
	}
	// 正常生成:返回明文清单(换行分隔)
	r := adminCall(t, s, "POST", "/admin/cards/generate", admin,
		map[string]any{"project": "fengshen", "count": 3, "batch": "adm", "valid_days": 30})
	if !r.OK || len(strings.Split(r.Message, "\n")) != 3 {
		t.Fatalf("generate: %+v", r)
	}
}

func TestAdminReasonRequired(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	key := newCard(t, s, "fengshen")
	// 先激活使卡处于 bound(unbind 才有意义)
	if _, _, err := s.Activate(ctx(), "fengshen", auth(key, "mA"), "user"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"ban", "unban", "unbind"} {
		r := adminCall(t, s, "POST", "/admin/cards/"+key+"/"+op, admin,
			map[string]any{"project": "fengshen"})
		if r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("%s 缺原因应 BAD_REQUEST: %+v", op, r)
		}
	}
	// 带原因:ban → OK;unbind → OK
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/ban", admin,
		map[string]any{"project": "fengshen", "reason": "滥用"}); !r.OK {
		t.Fatalf("ban: %+v", r)
	}
	// 未封禁状态 unban → 条件写拒(BAD_REQUEST)
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/unbind", admin,
		map[string]any{"project": "fengshen", "reason": "换机"}); r.OK {
		t.Fatalf("封禁态 unbind 应拒(条件 #st=bound 不满足): %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/unban", admin,
		map[string]any{"project": "fengshen", "reason": "误封"}); !r.OK {
		t.Fatalf("unban: %+v", r)
	}
}

func TestAdminCardsQuery(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Project: "fengshen", Count: 2, Batch: "q1", ValidDays: 30, Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 列表(query 走 path 里的 ? 后缀)
	r := adminCall(t, s, "GET", "/admin/cards?project=fengshen&batch=q1", admin, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("cards 列表: %+v", r)
	}
	// 单卡
	r = adminCall(t, s, "GET", "/admin/cards/"+keys[0]+"?project=fengshen", admin, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("单卡查询: %+v", r)
	}
	// 缺 project → 查无此卡
	if r = adminCall(t, s, "GET", "/admin/cards/"+keys[0], admin, nil); r.OK {
		t.Fatalf("缺 project 应拒: %+v", r)
	}
}

func TestAdminParamsAndAudit(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	// 未配置 GET → NO_PARAMS
	if r := adminCall(t, s, "GET", "/admin/params?project=fengshen", admin, nil); r.OK || r.Code != core.CodeNoParams {
		t.Fatalf("未配置应 NO_PARAMS: %+v", r)
	}
	// PUT 非法 payload → BAD_REQUEST
	r := adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"project": "fengshen", "payload": "not-json-object"})
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("payload 非 JSON 对象应拒: %+v", r)
	}
	// 首配(无 base_version)→ version=1
	r = adminCall(t, s, "PUT", "/admin/params", admin,
		json.RawMessage(`{"project":"fengshen","payload":{"concat":{},"clip":{},"params":{}}}`))
	if !r.OK || r.ParamVersion != 1 {
		t.Fatalf("PUT params: %+v", r)
	}
	// 带 base_version=1(匹配当前)→ version=2
	r = adminCall(t, s, "PUT", "/admin/params", admin,
		json.RawMessage(`{"project":"fengshen","base_version":1,"payload":{"concat":{"x":1},"clip":{},"params":{}}}`))
	if !r.OK || r.ParamVersion != 2 {
		t.Fatalf("base_version 匹配应放行: %+v", r)
	}
	// 带 stale base_version=1(当前=2)→ CONFLICT,不写
	r = adminCall(t, s, "PUT", "/admin/params", admin,
		json.RawMessage(`{"project":"fengshen","base_version":1,"payload":{"concat":{"y":2},"clip":{},"params":{}}}`))
	if r.OK || r.Code != core.CodeConflict {
		t.Fatalf("base_version 落后应 CONFLICT: %+v", r)
	}
	// GET 读回 version=2(冲突写未生效)
	r = adminCall(t, s, "GET", "/admin/params?project=fengshen", admin, nil)
	if !r.OK || r.ParamVersion != 2 || !strings.Contains(r.Message, "concat") {
		t.Fatalf("GET params: %+v", r)
	}
	// 审计可查:params_update + actor 为真实用户名(操作留痕到人)
	r = adminCall(t, s, "GET", "/admin/audit?project=fengshen&card_key=__params__", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "params_update") || !strings.Contains(r.Message, seedAdminUser) {
		t.Fatalf("audit(应含 params_update 与 actor=%s): %+v", seedAdminUser, r)
	}
}

func TestAdminUnknownRoute(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	if r := adminCall(t, s, "GET", "/admin/nope", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知路由: %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/cards/AAAA-BBBB-CCCC-DDDD/frobnicate", admin,
		map[string]any{"project": "fengshen", "reason": "x"}); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知卡操作: %+v", r)
	}
}
