// user.go 测试:密码哈希、会话签发/验签/过期、root 种入、登录、账号管理(CRUD + 乐观锁)、
// 改密/重置即时失效旧会话。
package core_test

import (
	"strings"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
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

func TestDeleteUser(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, "root", "root-pass-123", core.RoleRoot)
	testutil.SeedUser(t, s, "alice", "alice-pass-123", core.RoleAdmin) // v1
	// 空用户名 → BAD_REQUEST(路由层兜底:/admin/users//delete 拆出的 parts[1]="")
	if err := s.DeleteUser(ctx(), "root", "", 1); err == nil || !strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("空用户名应 BAD_REQUEST: %v", err)
	}
	// 禁用再启用,把版本从 v1 推到 v3(纯为制造陈旧版本号)
	if err := s.SetUserStatus(ctx(), "root", "alice", core.UserDisabled, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserStatus(ctx(), "root", "alice", core.UserActive, 2); err != nil {
		t.Fatal(err)
	}
	// alice 重新登录,持有有效会话
	tok := testutil.LoginToken(t, s, "alice", "alice-pass-123")
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err != nil {
		t.Fatalf("删除前会话应有效: %v", err)
	}
	// 陈旧版本(v1,当前 v3)→ CONFLICT,且账号/会话不受影响
	if err := s.DeleteUser(ctx(), "root", "alice", 1); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("版本落后应 CONFLICT: %v", err)
	}
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err != nil {
		t.Fatalf("冲突删除不得影响会话: %v", err)
	}
	// 当前版本 v3 删除成功
	if err := s.DeleteUser(ctx(), "root", "alice", 3); err != nil {
		t.Fatal(err)
	}
	// 删除后:登录失败 + 旧会话立即失效
	if _, err := s.Login(ctx(), "alice", "alice-pass-123"); err == nil {
		t.Fatal("删除后应登录失败")
	}
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err == nil {
		t.Fatal("删除后旧会话应失效")
	}
	// 重复删除(已不存在) → CONFLICT
	if err := s.DeleteUser(ctx(), "root", "alice", 3); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("重复删除应 CONFLICT: %v", err)
	}
	// root 不可被删除
	if err := s.DeleteUser(ctx(), "root", "root", 1); err == nil {
		t.Fatal("删除 root 应被拒")
	}
	// 同名账号可重建(账号行已清,审计链仍在异键下)
	if err := s.CreateAdmin(ctx(), "root", "alice", "new-pass-45678"); err != nil {
		t.Fatalf("删除后同名重建应可用: %v", err)
	}
	// 重建后:上一化身的旧会话令牌不得复活(随机初始 pass_epoch,审计发现)
	if _, err := s.ResolveSession(ctx(), "Bearer "+tok); err == nil {
		t.Fatal("同名重建后,删除前的旧会话令牌不应复活")
	}
	// 新化身用新密码正常登录
	if _, err := s.Login(ctx(), "alice", "new-pass-45678"); err != nil {
		t.Fatalf("重建账号应能登录: %v", err)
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
