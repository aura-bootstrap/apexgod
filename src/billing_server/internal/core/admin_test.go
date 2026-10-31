// /admin/* 管理 API 测试:登录换会话令牌、两级角色闸、路由参数校验、参数乐观锁、审计到人。
package core_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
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
	})
}

const (
	seedAdminUser = "admin1"
	seedAdminPass = "admin-pass-123"
	seedRootPass  = "root-pass-123"
)

func currentParamsPayload(targetDuration float64) map[string]any {
	return map[string]any{
		"master": map[string]any{"assembly": map[string]any{"target_duration_sec": targetDuration, "minimum_overlap_sec": 1.0}, "overlap_detection": map[string]any{"window_sec": 120, "sample_fps": 2, "hash_size": 8, "max_hamming_distance": 10}},
		"clip":   map[string]any{"cropping": map[string]any{"mode": "full", "window_duration_sec": map[string]any{"min": 600.0, "max": 720.0}, "max_head_trim_sec": 1.5, "shuffle_segment_count": map[string]any{"min": 6.0, "max": 12.0}}},
		"dedup": map[string]any{
			"geometry_transform":  map[string]any{"pixel_shift_px": map[string]any{"min": 10.0, "max": 18.0}, "scale_jitter_ratio": 0.03, "rotation_max_degrees": 0.3, "rotation_probability": 0.7},
			"temporal_processing": map[string]any{"frame_rate_candidates_fps": []any{"25"}, "interpolation_probability": 0.6, "interpolation_mode": "linear"},
			"color_adjustment":    map[string]any{"eq_jitter_ratio": 0.02, "hue_max_degrees": 3.28, "hue_probability": 0.7, "temperature_probability": 0.4, "temperature_kelvin": map[string]any{"min": 3000.0, "max": 8000.0}, "temperature_mix_ratio": map[string]any{"min": 0.3, "max": 0.7}},
			"noise_disturbance":   map[string]any{"probability": 0.7, "strength": map[string]any{"min": 1.0, "max": 3.0}, "temporal_bucket_frames": map[string]any{"min": 1.0, "max": 4.0}, "low_frequency_share": map[string]any{"min": 0.1, "max": 0.16}, "hot_pixel_density": map[string]any{"min": 0.0001, "max": 0.0003}},
			"audio_adjustment":    map[string]any{"tempo_jitter_ratio": 0.001, "gain_db": map[string]any{"min": -2.0, "max": 3.0}}, "encoding_variation": map[string]any{"crf_candidates": []any{27.0, 28.0}}, "curves_and_vibrance": map[string]any{"shadows_y": map[string]any{"min": 0.001, "max": 0.1}, "midtones_y": map[string]any{"min": 0.4, "max": 0.6}, "highlights_y": map[string]any{"min": 0.9, "max": 0.999}, "vibrance": map[string]any{"min": -0.5, "max": 0.5}}, "color_balance": map[string]any{"strength": map[string]any{"min": 0.3, "max": 0.8}}, "container_duration": map[string]any{"declared_duration_sec": map[string]any{"min": 10800.0, "max": 25200.0}},
		},
		"overlay": map[string]any{
			"top_band":    map[string]any{"enabled": true, "automatic_height": false, "height_px": map[string]any{"min": 12.0, "max": 18.0}, "opacity": map[string]any{"min": 0.05, "max": 0.12}, "colors": []any{"green"}},
			"bottom_band": map[string]any{"enabled": true, "automatic_height": false, "height_px": map[string]any{"min": 12.0, "max": 18.0}, "opacity": map[string]any{"min": 0.05, "max": 0.12}, "colors": []any{"green"}},
			"title":       map[string]any{"top_enabled": true, "bottom_enabled": false, "font_size_px": map[string]any{"min": 12.0, "max": 16.0}, "font_file": "", "font_bold": false, "font_stroke_px": map[string]any{"min": 0.0, "max": 0.0}, "font_colors": []any{"white"}, "scroll_speed_px_per_sec": map[string]any{"min": 0.0, "max": 0.0}, "texts": []any{"title"}}, "scrolling_text": map[string]any{"top_enabled": false, "bottom_enabled": true, "font_size_px": map[string]any{"min": 13.0, "max": 17.0}, "font_file": "", "font_bold": false, "font_stroke_px": map[string]any{"min": 0.0, "max": 0.0}, "font_colors": []any{"white"}, "speed_px_per_sec": map[string]any{"min": 100.0, "max": 180.0}, "texts": []any{"scroll"}},
		},
		"encoding":    map[string]any{"automatic_encoding": map[string]any{"enabled": false}, "encoder": map[string]any{"codec": "libx264", "preset": "medium", "timeout_sec": 900.0}, "gpu_color_pipeline": map[string]any{"enabled": false}},
		"spec":        map[string]any{"output_spec": map[string]any{"video_target_bitrate": "4000k", "video_max_bitrate": "4500k", "video_buffer_size": "8000k", "audio_bitrate": "128k", "audio_sample_rate_hz": 44100, "minimum_file_size_mb": 5}},
		"concurrency": map[string]any{"automatic_concurrency": map[string]any{"enabled": false}, "task_scheduling": map[string]any{"worker_count": 1.0, "versions_per_task": 3.0}, "ffmpeg_threads": map[string]any{"decoder_threads": 4.0, "filter_threads": 5.0, "complex_filter_threads": 5.0, "encoder_threads": 2.0}},
	}
}

func currentParamsJSON(t *testing.T, targetDuration float64) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(currentParamsPayload(targetDuration))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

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
	if r := adminCall(t, s, "GET", "/admin/cards", "", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("无 token: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/cards", "wrong", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("错 token: %+v", r)
	}
	// admin 令牌访问业务 → OK(去 project 后 /admin/projects 已移除,改用 /admin/cards 探活)
	if r := adminCall(t, s, "GET", "/admin/cards", admin, nil); !r.OK {
		t.Fatalf("cards 路由: %+v", r)
	}
	// 角色闸:root 拥有所有功能管理权,碰业务 → OK
	if r := adminCall(t, s, "GET", "/admin/cards", root, nil); !r.OK {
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
	// 参数校验错误形态(去 project 后不再有“缺 project”用例;缺 batch 已改自动分配)
	for _, b := range []map[string]any{
		{"count": 0, "batch": "b", "valid_days": 30}, // count 越界
		{"count": 1, "batch": "b", "valid_days": 0},  // valid_days 非法
	} {
		if r := adminCall(t, s, "POST", "/admin/cards/generate", admin, b); r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("应 BAD_REQUEST: %v → %+v", b, r)
		}
	}
	// 缺 batch → 服务端自动分配数字批次,/admin/cards/next 随之递增
	if r := adminCall(t, s, "GET", "/admin/cards/next", admin, nil); !r.OK || r.Message != `{"next":1}` {
		t.Fatalf("next 应为 1: %+v", r)
	}
	r := adminCall(t, s, "POST", "/admin/cards/generate", admin, map[string]any{"count": 1, "valid_days": 30})
	if !r.OK {
		t.Fatalf("缺 batch 应自动分配: %+v", r)
	}
	key := strings.Split(r.Message, "\n")[0]
	if r := adminCall(t, s, "GET", "/admin/cards/"+key, admin, nil); !r.OK || !strings.Contains(r.Message, `"batch":"1"`) {
		t.Fatalf("自动批次应为 1: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/cards/next", admin, nil); !r.OK || r.Message != `{"next":2}` {
		t.Fatalf("next 应为 2: %+v", r)
	}
	// 正常生成:返回明文清单(换行分隔)
	r = adminCall(t, s, "POST", "/admin/cards/generate", admin,
		map[string]any{"count": 3, "batch": "adm", "valid_days": 30})
	if !r.OK || len(strings.Split(r.Message, "\n")) != 3 {
		t.Fatalf("generate: %+v", r)
	}
}

func TestAdminGenerateGenerationDev(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	response := adminCall(t, s, "POST", "/admin/cards/generate", admin, map[string]any{
		"count": 1, "batch": "generation-dev", "valid_days": 30, "generation_dev": true,
	})
	if !response.OK {
		t.Fatalf("生成开发授权码失败: %+v", response)
	}
	key := strings.Split(response.Message, "\n")[0]
	card, err := s.GetCard(ctx(), key)
	if err != nil || card == nil || !card.GenerationDev {
		t.Fatalf("开发资格未随授权码创建并落库: card=%+v err=%v", card, err)
	}
	audit, err := s.AuditList(ctx(), "*")
	if err != nil || len(audit) != 1 || audit[0]["detail"] != "count=1 batch=generation-dev days=30 generation_dev=true" {
		t.Fatalf("开发建卡审计未记录资格: audit=%+v err=%v", audit, err)
	}
}

func TestAdminReasonRequired(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	key := newCard(t, s)
	// 先激活使卡处于 bound(unbind 才有意义)
	if _, err := s.Activate(ctx(), auth(key, "mA"), "user"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"ban", "unban", "unbind"} {
		r := adminCall(t, s, "POST", "/admin/cards/"+key+"/"+op, admin,
			map[string]any{})
		if r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("%s 缺原因应 BAD_REQUEST: %+v", op, r)
		}
	}
	// 带原因:ban → OK;unbind → OK
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/ban", admin,
		map[string]any{"reason": "滥用"}); !r.OK {
		t.Fatalf("ban: %+v", r)
	}
	// 未封禁状态 unban → 条件写拒(BAD_REQUEST)
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/unbind", admin,
		map[string]any{"reason": "换机"}); r.OK {
		t.Fatalf("封禁态 unbind 应拒(条件 #st=bound 不满足): %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/cards/"+key+"/unban", admin,
		map[string]any{"reason": "误封"}); !r.OK {
		t.Fatalf("unban: %+v", r)
	}
}

func TestAdminCardsQuery(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Count: 2, Batch: "q1", ValidDays: 30, Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 列表(query 走 path 里的 ? 后缀)
	r := adminCall(t, s, "GET", "/admin/cards?batch=q1", admin, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("cards 列表: %+v", r)
	}
	for _, path := range []string{
		"/admin/cards?key_prefix=ABC",
		"/admin/cards?machine=A-BC",
		"/admin/cards?status=bound&from=1",
	} {
		if r := adminCall(t, s, "GET", path, admin, nil); r.OK || r.Code != core.CodeBadRequest {
			t.Fatalf("非法筛选应 BAD_REQUEST: path=%s resp=%+v", path, r)
		}
	}
	if r := adminCall(t, s, "GET", "/admin/cards?status=inactive&from=1&batch=q1", admin, nil); !r.OK {
		t.Fatalf("带批次的状态时间组合应放行: %+v", r)
	}

	// 单授权码(去 project 后无需项目号即可命中)
	r = adminCall(t, s, "GET", "/admin/cards/"+keys[0], admin, nil)
	if !r.OK || !strings.Contains(r.Message, keys[0]) {
		t.Fatalf("单授权码查询: %+v", r)
	}
}

func TestAdminParamsAndAudit(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	// 未配置 GET → NO_PARAMS
	if r := adminCall(t, s, "GET", "/admin/params", admin, nil); r.OK || r.Code != core.CodeNoParams {
		t.Fatalf("未配置应 NO_PARAMS: %+v", r)
	}
	// PUT 非法 payload → BAD_REQUEST
	r := adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"payload": "not-json-object"})
	if r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("payload 非 JSON 对象应拒: %+v", r)
	}
	// 首配(无 base_version)→ version=1
	r = adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"payload": currentParamsPayload(900)})
	if !r.OK || r.ParamVersion != 1 {
		t.Fatalf("PUT params: %+v", r)
	}
	// 带 base_version=1(匹配当前)→ version=2
	r = adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"base_version": 1, "payload": currentParamsPayload(1000)})
	if !r.OK || r.ParamVersion != 2 {
		t.Fatalf("base_version 匹配应放行: %+v", r)
	}
	// 带 stale base_version=1(当前=2)→ CONFLICT,不写
	r = adminCall(t, s, "PUT", "/admin/params", admin,
		map[string]any{"base_version": 1, "payload": currentParamsPayload(1200)})
	if r.OK || r.Code != core.CodeConflict {
		t.Fatalf("base_version 落后应 CONFLICT: %+v", r)
	}
	// GET 读回 version=2(冲突写未生效)
	r = adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !r.OK || r.ParamVersion != 2 || !strings.Contains(r.Message, `"target_duration_sec":1000`) {
		t.Fatalf("GET params: %+v", r)
	}
	// 审计可查:params_update + actor 为真实用户名(操作留痕到人)
	r = adminCall(t, s, "GET", "/admin/audit?card_key=__params__", admin, nil)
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
	r0 := adminCall(t, s, "GET", "/admin/audit?account=alice", admin, nil)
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
	// 审计留痕:user_delete + actor=root(账号审计 pk=__admin__#<user>,查询用 ?account=<user>)
	r = adminCall(t, s, "GET", "/admin/audit?account=alice", admin, nil)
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
		map[string]any{"reason": "x"}); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("未知授权码操作: %+v", r)
	}
}

// TestAdminMethodGate 方法校验 + 审计查询契约(去 project 重构后不再有项目注册表闸)。
func TestAdminMethodGate(t *testing.T) {
	s := testutil.NewServer(t)
	admin := seedAdmin(t, s)
	// 方法不符 → BAD_REQUEST
	if r := adminCall(t, s, "GET", "/admin/cards/generate", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("GET generate 应拒: %+v", r)
	}
	if r := adminCall(t, s, "DELETE", "/admin/cards", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("DELETE cards 应拒: %+v", r)
	}
	// 去 project 后 /admin/projects 路由已移除 → BAD_REQUEST(未知路由)
	if r := adminCall(t, s, "GET", "/admin/projects", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("/admin/projects 已移除应 BAD_REQUEST: %+v", r)
	}
	// 审计查询新契约:card_key 与 account 互斥、都缺 → BAD_REQUEST
	if r := adminCall(t, s, "GET", "/admin/audit", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("audit 缺查询参数应 BAD_REQUEST: %+v", r)
	}
	if r := adminCall(t, s, "GET", "/admin/audit?card_key=AAAA-BBBB-CCCC-DDDD&account=alice", admin, nil); r.OK || r.Code != core.CodeBadRequest {
		t.Fatalf("audit card_key/account 互斥应 BAD_REQUEST: %+v", r)
	}
	// 账号审计 ?account=nobody 可查(空链)
	if r := adminCall(t, s, "GET", "/admin/audit?account=nobody", admin, nil); !r.OK {
		t.Fatalf("账号审计应可查: %+v", r)
	}
	// 授权码路径参数归一化:小写/无横杠也能命中
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "norm", ValidDays: 30, Actor: "a"})
	if err != nil {
		t.Fatal(err)
	}
	lowered := strings.ToLower(strings.ReplaceAll(keys[0], "-", ""))
	if r := adminCall(t, s, "GET", "/admin/cards/"+lowered, admin, nil); !r.OK || !strings.Contains(r.Message, keys[0]) {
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
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 3, Batch: "pg", ValidDays: 30, Actor: "a"})
	if err != nil {
		t.Fatal(err)
	}
	// limit=2 → 第 1 页 2 张 + next_cursor;游标按管理端方式 URL 编码后回传
	r := adminCall(t, s, "GET", "/admin/cards?batch=pg&limit=2", admin, nil)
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
	r = adminCall(t, s, "GET", "/admin/cards?batch=pg&limit=2&cursor="+enc, admin, nil)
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
		if seen[k] != 1 {
			t.Fatalf("%s 应恰好出现 1 次(两页并集): %v", k, seen)
		}
	}
}

// TestAdminLoginPerIPBucket 登录每 IP 总量桶:20/min,第 21 次限(防批量扫号)。
// 窗口键=墙上时钟分钟序号,固定时钟防跨分钟边界翻转窗口致偶发假绿。
func TestAdminLoginPerIPBucket(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.FixNow(s, time.Now())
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
