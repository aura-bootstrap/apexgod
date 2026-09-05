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
	// 角色闸:root 拥有所有功能管理权,碰业务 → OK
	if r := adminCall(t, s, "GET", "/admin/projects", root, nil); !r.OK || !strings.Contains(r.Message, "fengshen") {
		t.Fatalf("root 访问业务应 OK: %+v", r)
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
	if _, err := s.Activate(ctx(), "fengshen", auth(key, "mA"), "user"); err != nil {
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
	// 单授权码
	r = adminCall(t, s, "GET", "/admin/cards/"+keys[0]+"?project=fengshen", admin, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("单授权码查询: %+v", r)
	}
	// 缺 project → 查无此授权码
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

func TestAdminUserDeleteRoute(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	root := seedRoot(t, s)
	testutil.SeedUser(t, s, "alice", "alice-pass-123", core.RoleAdmin) // Version=1
	aliceTok := testutil.LoginToken(t, s, "alice", "alice-pass-123")

	// admin 碰账号删除 → FORBIDDEN(角色闸)
	if r := adminCall(t, s, "POST", "/admin/users/alice/delete", admin,
		map[string]any{"version": 1}); r.OK || r.Code != core.CodeForbidden {
		t.Fatalf("admin 删账号应 FORBIDDEN: %+v", r)
	}
	// 删 root → BAD_REQUEST
	if r := adminCall(t, s, "POST", "/admin/users/root/delete", root,
		map[string]any{"version": 1}); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("删 root 应 BAD_REQUEST: %+v", r)
	}
	// 版本不符(alice 当前 v1,传 99)→ CONFLICT
	if r := adminCall(t, s, "POST", "/admin/users/alice/delete", root,
		map[string]any{"version": 99}); r.OK || r.Code != core.CodeConflict {
		t.Fatalf("版本不符应 CONFLICT: %+v", r)
	}
	// 上述三次失败尝试均不得留下 user_delete 审计(事务原子:删失败则审计不落)
	r0 := adminCall(t, s, "GET", "/admin/audit?project=__admin__&card_key=alice", admin, nil)
	if strings.Contains(r0.Message, "user_delete") {
		t.Fatalf("失败删除不应留审计: %+v", r0)
	}
	// root 删 alice → OK,其旧会话随之失效
	if r := adminCall(t, s, "POST", "/admin/users/alice/delete", root,
		map[string]any{"version": 1}); !r.OK {
		t.Fatalf("delete: %+v", r)
	}
	if _, err := s.ResolveSession(ctx(), "Bearer "+aliceTok); err == nil {
		t.Fatal("被删账号的旧会话应立即失效")
	}
	// 列表不再含 alice
	r := adminCall(t, s, "GET", "/admin/users", root, nil)
	if !r.OK || strings.Contains(r.Message, "alice") {
		t.Fatalf("删除后列表不应含 alice: %+v", r)
	}
	// 审计留痕:user_delete + actor=root(占位 project=__admin__,card_key=目标用户名)
	r = adminCall(t, s, "GET", "/admin/audit?project=__admin__&card_key=alice", admin, nil)
	if !r.OK || !strings.Contains(r.Message, "user_delete") || !strings.Contains(r.Message, "root") {
		t.Fatalf("audit(应含 user_delete 与 actor=root): %+v", r)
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
		t.Fatalf("未知授权码操作: %+v", r)
	}
}

// TestAdminMethodAndProjectGate 方法校验 + 项目注册表校验(防误用与保留前缀收割)。
func TestAdminMethodAndProjectGate(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	// 方法不符 → BAD_REQUEST
	if r := adminCall(t, s, "GET", "/admin/cards/generate", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("GET generate 应拒: %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/projects", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("POST projects 应拒: %+v", r)
	}
	if r := adminCall(t, s, "DELETE", "/admin/cards?project=fengshen", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("DELETE cards 应拒: %+v", r)
	}
	// 未注册项目 → PROJECT_UNKNOWN(cards/params/audit/generate 全路由)
	if r := adminCall(t, s, "GET", "/admin/cards?project=ghost", admin, nil); r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("未知项目 cards 应 PROJECT_UNKNOWN: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/params?project=ghost", admin, nil); r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("未知项目 params 应 PROJECT_UNKNOWN: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/audit?project=ghost&card_key=AAAA-BBBB-CCCC-DDDD", admin, nil); r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("未知项目 audit 应 PROJECT_UNKNOWN: %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/cards/generate", admin,
		map[string]any{"project": "ghost", "count": 1, "batch": "b", "valid_days": 30}); r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("未知项目 generate 应 PROJECT_UNKNOWN: %+v", r)
	}
	// 保留前缀 rl(限频行)被注册表挡下:不得借 project=rl 收割授权码/IP
	if r := adminCall(t, s, "GET", "/admin/cards?project=rl", admin, nil); r.OK || r.Code != core.CodeProjectUnknown {
		t.Fatalf("project=rl 应 PROJECT_UNKNOWN: %+v", r)
	}
	// 账号管理审计占位项目 __admin__ 可查(见 TestAdminUserDeleteRoute)
	if r := adminCall(t, s, "GET", "/admin/audit?project=__admin__&card_key=nobody", admin, nil); !r.OK {
		t.Fatalf("__admin__ 审计应可查: %+v", r)
	}
	// 授权码路径参数归一化:小写/无横杠也能命中
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{Project: "fengshen", Count: 1, Batch: "norm", ValidDays: 30, Actor: "a"})
	if err != nil {
		t.Fatal(err)
	}
	lowered := strings.ToLower(strings.ReplaceAll(keys[0], "-", ""))
	if r := adminCall(t, s, "GET", "/admin/cards/"+lowered+"?project=fengshen", admin, nil); !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("小写无横杠授权码应归一化命中: %+v", r)
	}
}

// TestAdminLogoutRevokes logout 服务端吊销:登出后旧令牌立即 401。
func TestAdminLogoutRevokes(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	if r := adminCall(t, s, "POST", "/admin/logout", admin, nil); !r.OK {
		t.Fatalf("logout: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/me", admin, nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("登出后旧令牌应 401: %+v", r)
	}
	// 重新登录拿新令牌可用
	tok2 := testutil.LoginToken(t, s, seedAdminUser, seedAdminPass)
	if r := adminCall(t, s, "GET", "/admin/me", tok2, nil); !r.OK {
		t.Fatalf("重登录应可用: %+v", r)
	}
	// GET logout 不吊销(方法闸)
	if r := adminCall(t, s, "GET", "/admin/logout", tok2, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("GET logout 应拒: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/me", tok2, nil); !r.OK {
		t.Fatalf("GET logout 不得吊销会话: %+v", r)
	}
}

// TestAdminCardsCursorPagination 翻页游标全链:URL 编码后回传仍能解(审计发现 #7 回归)。
func TestAdminCardsCursorPagination(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{Project: "fengshen", Count: 3, Batch: "pg", ValidDays: 30, Actor: "a"})
	if err != nil {
		t.Fatal(err)
	}
	// limit=2 → 第 1 页 2 张 + next_cursor;游标按管理端方式 URL 编码后回传
	r := adminCall(t, s, "GET", "/admin/cards?project=fengshen&batch=pg&limit=2", admin, nil)
	if !r.OK {
		t.Fatalf("第 1 页: %+v", r)
	}
	var page1 struct {
		Cards []struct {
			PK string `json:"pk"`
		} `json:"cards"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(r.Message), &page1); err != nil {
		t.Fatal(err)
	}
	if len(page1.Cards) != 2 || page1.NextCursor == "" {
		t.Fatalf("第 1 页应 2 张且有游标: %+v", page1)
	}
	enc := strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(page1.NextCursor)
	r = adminCall(t, s, "GET", "/admin/cards?project=fengshen&batch=pg&limit=2&cursor="+enc, admin, nil)
	if !r.OK {
		t.Fatalf("第 2 页(编码游标): %+v", r)
	}
	var page2 struct {
		Cards []struct {
			PK string `json:"pk"`
		} `json:"cards"`
	}
	if err := json.Unmarshal([]byte(r.Message), &page2); err != nil {
		t.Fatal(err)
	}
	if len(page2.Cards) != 1 {
		t.Fatalf("第 2 页应 1 张: %+v", page2)
	}
	// 同批同秒创建,GSI2 排序不保证生成序:改为并集断言——两页合起来恰好覆盖 3 张卡各一次
	seen := map[string]int{}
	for _, c := range page1.Cards {
		seen[c.PK]++
	}
	for _, c := range page2.Cards {
		seen[c.PK]++
	}
	for _, k := range keys {
		pk := "fengshen#" + k
		if seen[pk] != 1 {
			t.Fatalf("%s 应恰好出现 1 次(两页并集): %v", pk, seen)
		}
	}
}

// TestAdminLoginPerIPBucket 登录每 IP 总量桶:20/min,第 21 次限(防批量扫号)。
func TestAdminLoginPerIPBucket(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, seedAdminUser, seedAdminPass, core.RoleAdmin)
	for i := 0; i < 20; i++ {
		r := adminCall(t, s, "POST", "/admin/login", "",
			map[string]any{"username": seedAdminUser, "password": seedAdminPass})
		if !r.OK {
			t.Fatalf("第 %d 次登录应通: %+v", i+1, r)
		}
	}
	if r := adminCall(t, s, "POST", "/admin/login", "",
		map[string]any{"username": seedAdminUser, "password": seedAdminPass}); r.OK || r.Code != core.CodeRateLimited {
		t.Fatalf("第 21 次应 RATE_LIMITED: %+v", r)
	}
}
