// user.go 测试:密码哈希、会话签发/验签/过期、root 种入、登录、账号管理(CRUD + 乐观锁)、
// 改密/重置即时失效旧会话。
package core_test

import (
	"strings"
	"testing"
	"time"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/testutil"
)

func TestPasswordHashVerify(t *testing.T) {
	salt, err := core.GenSalt()
	if err != nil {
		t.Fatal(err)
	}
	enc, err := core.HashPassword("s3cret-pass", salt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "pbkdf2-sha256$") {
		t.Fatalf("编码前缀异常: %s", enc)
	}
	if !core.VerifyPassword("s3cret-pass", enc) {
		t.Fatal("正确密码应通过")
	}
	if core.VerifyPassword("wrong-pass", enc) {
		t.Fatal("错误密码应拒")
	}
	if core.VerifyPassword("s3cret-pass", "garbage") {
		t.Fatal("非法编码应拒")
	}
	// 同密码不同盐 → 不同哈希(盐随机)
	salt2, _ := core.GenSalt()
	enc2, _ := core.HashPassword("s3cret-pass", salt2)
	if enc == enc2 {
		t.Fatal("盐应随机,同密码哈希不应相同")
	}
}

func TestSessionSignVerify(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	tok, err := core.SignSession(secret, "alice", 3, time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	pl, ok := core.VerifySession(secret, tok)
	if !ok || pl.U != "alice" || pl.Epoch != 3 {
		t.Fatalf("验签异常: %+v ok=%v", pl, ok)
	}
	// 错密钥 → 验签失败
	if _, ok := core.VerifySession([]byte("ffffffffffffffffffffffffffffffff"), tok); ok {
		t.Fatal("错密钥应验签失败")
	}
	// 篡改签名 → 失败
	if _, ok := core.VerifySession(secret, tok+"x"); ok {
		t.Fatal("篡改令牌应验签失败")
	}
	// 无分隔符 → 失败
	if _, ok := core.VerifySession(secret, "noseparator"); ok {
		t.Fatal("形态非法应失败")
	}
}

func TestEnsureRootAndLogin(t *testing.T) {
	s := testutil.NewServer(t)
	s.RootPassword = "root-init-pass"
	// 种入前登录失败
	if _, err := s.Login(ctx(), "root", "root-init-pass"); err == nil {
		t.Fatal("种入前应登录失败")
	}
	if err := s.EnsureRoot(ctx()); err != nil {
		t.Fatal(err)
	}
	u, err := s.Login(ctx(), "root", "root-init-pass")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != core.RoleRoot || u.Status != core.UserActive {
		t.Fatalf("root 账户异常: %+v", u)
	}
	// 幂等:改初始密码后再 EnsureRoot,不覆盖已有 root
	s.RootPassword = "changed-init-pass"
	if err := s.EnsureRoot(ctx()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx(), "root", "changed-init-pass"); err == nil {
		t.Fatal("EnsureRoot 应幂等,不覆盖已有 root 密码")
	}
	if _, err := s.Login(ctx(), "root", "root-init-pass"); err != nil {
		t.Fatalf("原密码应仍有效: %v", err)
	}
	// 错误密码 → UNAUTHORIZED
	if _, err := s.Login(ctx(), "root", "bad-pass"); err == nil || !strings.Contains(err.Error(), core.CodeUnauthorized) {
		t.Fatalf("错密码应 UNAUTHORIZED: %v", err)
	}
}

func TestCreateAdminAndStatus(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, "root", "root-pass-123", core.RoleRoot)
	// root 建 admin
	if err := s.CreateAdmin(ctx(), "root", "alice", "alice-pass-123"); err != nil {
		t.Fatal(err)
	}
	// 重名 → CONFLICT
	if err := s.CreateAdmin(ctx(), "root", "alice", "another-pass-1"); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("重名应 CONFLICT: %v", err)
	}
	// 非法用户名 → BAD_REQUEST
	if err := s.CreateAdmin(ctx(), "root", "x", "valid-pass-123"); err == nil || !strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("用户名过短应 BAD_REQUEST: %v", err)
	}
	// 弱密码 → BAD_REQUEST
	if err := s.CreateAdmin(ctx(), "root", "bob", "short"); err == nil || !strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("弱密码应 BAD_REQUEST: %v", err)
	}
	// 列出含 alice(role=admin)
	users, err := s.ListUsers(ctx())
	if err != nil {
		t.Fatal(err)
	}
	var alice *core.User
	for i := range users {
		if users[i].Username == "alice" {
			alice = &users[i]
		}
	}
	if alice == nil || alice.Role != core.RoleAdmin {
		t.Fatalf("列账号异常: %+v", users)
	}
	// alice 登录 OK
	if _, err := s.Login(ctx(), "alice", "alice-pass-123"); err != nil {
		t.Fatal(err)
	}
	// 禁用 alice(version 乐观锁)
	if err := s.SetUserStatus(ctx(), "root", "alice", core.UserDisabled, alice.Version); err != nil {
		t.Fatal(err)
	}
	// 禁用后登录失败
	if _, err := s.Login(ctx(), "alice", "alice-pass-123"); err == nil {
		t.Fatal("禁用后应登录失败")
	}
	// 用旧 version 再改 → CONFLICT(版本已 bump)
	if err := s.SetUserStatus(ctx(), "root", "alice", core.UserActive, alice.Version); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("版本落后应 CONFLICT: %v", err)
	}
	// 不能禁用 root
	if err := s.SetUserStatus(ctx(), "root", "root", core.UserDisabled, 1); err == nil {
		t.Fatal("禁用 root 应被拒")
	}
}

func TestPasswordChangeInvalidatesSession(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, "alice", "alice-pass-123", core.RoleAdmin)
	u, err := s.Login(ctx(), "alice", "alice-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := s.IssueSession(u)
	if err != nil {
		t.Fatal(err)
	}
	// 会话有效
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err != nil {
		t.Fatalf("会话应有效: %v", err)
	}
	// 当前密码错 → BAD_REQUEST,会话仍有效
	if err := s.ChangeOwnPassword(ctx(), "alice", "wrong-cur-pass", "new-pass-456"); err == nil || !strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("当前密码错应 BAD_REQUEST: %v", err)
	}
	// 改自己密码 → 旧会话失效(epoch bump)
	if err := s.ChangeOwnPassword(ctx(), "alice", "alice-pass-123", "new-pass-456"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err == nil {
		t.Fatal("改密后旧会话应失效")
	}
	// 新密码登录 OK,旧密码失败
	if _, err := s.Login(ctx(), "alice", "new-pass-456"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx(), "alice", "alice-pass-123"); err == nil {
		t.Fatal("旧密码应失效")
	}
	// root 重置密码 → 也 bump epoch,旧会话失效
	u2, _ := s.Login(ctx(), "alice", "new-pass-456")
	tok2, _ := s.IssueSession(u2)
	if err := s.ResetUserPassword(ctx(), "root", "alice", "reset-pass-789", u2.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok2); err == nil {
		t.Fatal("重置后旧会话应失效")
	}
	if _, err := s.Login(ctx(), "alice", "reset-pass-789"); err != nil {
		t.Fatal(err)
	}
}

func TestResolveSessionExpiry(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, "alice", "alice-pass-123", core.RoleAdmin)
	// 手动签发一个已过期令牌(exp 在过去)
	tok, err := core.SignSession(s.SessionKey, "alice", 1, s.Now().Add(-time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err == nil || !strings.Contains(err.Error(), core.CodeUnauthorized) {
		t.Fatalf("过期令牌应 UNAUTHORIZED: %v", err)
	}
	// 缺 Bearer 前缀 → UNAUTHORIZED
	if _, err := s.ResolveSession(ctx(), tok); err == nil || !strings.Contains(err.Error(), core.CodeUnauthorized) {
		t.Fatalf("缺 Bearer 前缀应 UNAUTHORIZED: %v", err)
	}
}
