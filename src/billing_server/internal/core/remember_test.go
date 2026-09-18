// 记住令牌与 renew 端点测试:kind 双向隔离、换发旋转、pass_epoch 全吊、禁用/过期拒绝、旧令牌兼容。
package core_test

import (
	"encoding/json"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// msgField 从 login/renew 响应的 message(JSON 串)取字段。
func msgField(t *testing.T, r core.Resp, key string) string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(r.Message), &m); err != nil {
		t.Fatalf("message 非 JSON: %v (%s)", err, r.Message)
	}
	return m[key]
}

// TestRememberSignVerify 记住令牌签/验:kind 往返、与会话令牌形态区分、篡改拒。
func TestRememberSignVerify(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	tok, err := core.SignRemember(secret, "alice", 3, time.Now().Add(30*24*time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	pl, ok := core.VerifySession(secret, tok)
	if !ok || pl.U != "alice" || pl.Epoch != 3 || pl.K != core.KindRemember {
		t.Fatalf("记住令牌往返异常: %+v ok=%v", pl, ok)
	}
	// 会话令牌 kind 为空(在途旧令牌无 k 字段,兼容)
	stok, err := core.SignSession(secret, "alice", 3, time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if spl, ok := core.VerifySession(secret, stok); !ok || spl.K != "" {
		t.Fatalf("会话令牌 kind 应为空: %+v ok=%v", spl, ok)
	}
	// 篡改签名 → 验签失败
	if _, ok := core.VerifySession(secret, tok+"x"); ok {
		t.Fatal("篡改记住令牌应验签失败")
	}
	// 错密钥 → 验签失败
	if _, ok := core.VerifySession([]byte("ffffffffffffffffffffffffffffffff"), tok); ok {
		t.Fatal("错密钥应验签失败")
	}
}

// TestRememberRenewRoute renew 全链:增字段兼容、双向隔离、旋转、过期/吊销/禁用拒绝。
func TestRememberRenewRoute(t *testing.T) {
	s := testutil.NewServer(t)
	// 固定时钟:令牌载荷仅含 (username, epoch, exp 秒),同一秒内 renew 会产出字节相同的令牌。
	// 用 FixNow 推进时钟制造 exp 差异,才能验证 renew 的旋转/展期语义(见下 adv(time.Minute))。
	adv := testutil.FixNow(s, time.Now())
	testutil.SeedUser(t, s, seedAdminUser, seedAdminPass, core.RoleAdmin)

	// 登录响应增 remember_token(仅增字段:token/username/role 原样可读,旧客户端不受影响)
	r := adminCall(t, s, "POST", "/admin/login", "",
		map[string]string{"username": seedAdminUser, "password": seedAdminPass})
	if !r.OK {
		t.Fatalf("登录应成功: %+v", r)
	}
	stok := msgField(t, r, "token")
	rtok := msgField(t, r, "remember_token")
	if stok == "" || rtok == "" || stok == rtok {
		t.Fatalf("登录应同时回传会话与记住令牌且二者不同: %q / %q", stok, rtok)
	}
	if msgField(t, r, "username") != seedAdminUser {
		t.Fatalf("旧字段 username 应原样: %s", r.Message)
	}

	// ⑥ 双向隔离:记住令牌不能当会话用;会话令牌不能调 renew
	if r := adminCall(t, s, "GET", "/admin/me", rtok, nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("记住令牌调业务端点应 UNAUTHORIZED: %+v", r)
	}
	if r := adminCall(t, s, "POST", "/admin/renew", stok, nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("会话令牌调 renew 应 UNAUTHORIZED: %+v", r)
	}
	// ⑦ 普通会话令牌业务照旧(在途旧令牌兼容)
	if r := adminCall(t, s, "GET", "/admin/me", stok, nil); !r.OK {
		t.Fatalf("普通会话应可用: %+v", r)
	}

	// ① renew 成功 + 双令牌旋转;新会话可用
	// 推进 1 分钟:新令牌 exp 随之展期,与登录时字节不同(旋转可见);否则同秒产出相同令牌
	adv(time.Minute)
	r = adminCall(t, s, "POST", "/admin/renew", rtok, nil)
	if !r.OK {
		t.Fatalf("renew 应成功: %+v", r)
	}
	stok2 := msgField(t, r, "token")
	rtok2 := msgField(t, r, "remember_token")
	if stok2 == stok || rtok2 == rtok || stok2 == "" || rtok2 == "" {
		t.Fatalf("renew 应旋转双令牌: %q/%q → %q/%q", stok, rtok, stok2, rtok2)
	}
	if r := adminCall(t, s, "GET", "/admin/me", stok2, nil); !r.OK {
		t.Fatalf("renew 新会话应可用: %+v", r)
	}
	// 无状态令牌的代价:旧记住令牌在到期前仍可用(共存),吊销唯一路径是 pass_epoch(见下)
	if r := adminCall(t, s, "POST", "/admin/renew", rtok, nil); !r.OK {
		t.Fatalf("无状态共存:旧记住令牌到期前应仍可换发: %+v", r)
	}

	// ④ 过期记住令牌 → renew 401(SeedUser 的 pass_epoch=1)
	expired, err := core.SignRemember(s.SessionKey, seedAdminUser, 1, s.Now().Add(-time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if r := adminCall(t, s, "POST", "/admin/renew", expired, nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("过期记住令牌应 UNAUTHORIZED: %+v", r)
	}

	// ② bump pass_epoch(登出吊销)→ 新旧记住令牌全部即时失效
	if err := s.RevokeSessions(ctx(), seedAdminUser); err != nil {
		t.Fatal(err)
	}
	for i, tk := range []string{rtok, rtok2} {
		if r := adminCall(t, s, "POST", "/admin/renew", tk, nil); r.OK || r.Code != core.CodeUnauthorized {
			t.Fatalf("吊销后记住令牌[%d]应 UNAUTHORIZED: %+v", i, r)
		}
	}

	// ③ 禁用账号 → renew 401(先重新登录拿新记住令牌)
	r = adminCall(t, s, "POST", "/admin/login", "",
		map[string]string{"username": seedAdminUser, "password": seedAdminPass})
	if !r.OK {
		t.Fatalf("吊销后重新登录应成功: %+v", r)
	}
	rtok3 := msgField(t, r, "remember_token")
	if err := s.SetUserStatus(ctx(), "root", seedAdminUser, core.UserDisabled, 1); err != nil {
		t.Fatal(err)
	}
	if r := adminCall(t, s, "POST", "/admin/renew", rtok3, nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("禁用账号的记住令牌应 UNAUTHORIZED: %+v", r)
	}
}
