package core

import (
	"context"
	"strings"
	"time"
)

// user.go 管理员账户体系(root 拥有所有功能管理权;admin 只管业务)。
// 单表 redimo:user:<username> 整条账户 JSON(SETNX 建号/整值 CAS 改密改态)。
// 密码 PBKDF2,会话为 HMAC 签名无状态令牌。
// 账号管理动作写审计:审计 pk=__admin__#username(与业务审计的裸授权码 pk 异键)。

const (
	RoleRoot  = "root"
	RoleAdmin = "admin"

	UserActive   = "active"
	UserDisabled = "disabled"

	adminAuditPrefix = "__admin__"         // 账号管理审计 pk 前缀:__admin__#username(区别于业务行的裸授权码 pk)
	sessionTTL       = 12 * time.Hour      // 会话令牌有效期(客户端存内存/sessionStorage,不落密码)
	rememberTTL      = 30 * 24 * time.Hour // 记住令牌有效期(客户端持久化应用私有目录;renew 旋转,pass_epoch 可全吊)
)

// User 管理员账户行。PassHash 标 json:"-" 永不下发管理端。
type User struct {
	Username  string `dynamodbav:"username" json:"username"`
	Role      string `dynamodbav:"role" json:"role"`
	PassHash  string `dynamodbav:"pass_hash" json:"-"`
	Status    string `dynamodbav:"status" json:"status"`
	PassEpoch int64  `dynamodbav:"pass_epoch" json:"pass_epoch"` // 改密/重置即 bump,旧会话随之失效
	Version   int64  `dynamodbav:"version" json:"version"`       // 乐观锁版本(root 改账号时校验)
	CreatedAt int64  `dynamodbav:"created_at" json:"created_at"`
	CreatedBy string `dynamodbav:"created_by,omitempty" json:"created_by,omitempty"`
	UpdatedAt int64  `dynamodbav:"updated_at,omitempty" json:"updated_at,omitempty"`
}

// getUser 内部读:不存在返回 (nil, nil)。store 强一致读:禁用/删号/登出吊销即时生效,
// 最终一致读会留出秒级窗口让已吊销会话继续可用。
func (s *Server) getUser(ctx context.Context, username string) (*User, error) {
	return s.store.getUser(ctx, username)
}

// EnsureRoot 部署期幂等种入超级管理员:profile 的 secrets.rootPassword 非空且 root 不存在则建。
// 已存在则跳过(不覆盖密码,避免每次部署重置 root 口令)。恢复手段:删 root 行后重部署。
func (s *Server) EnsureRoot(ctx context.Context) error {
	if s.RootPassword == "" {
		return nil // 未配置初始密码:不动 root(可能已由上次部署种入)
	}
	cur, err := s.getUser(ctx, RoleRoot)
	if err != nil {
		return err
	}
	if cur != nil {
		return nil
	}
	salt, err := GenSalt()
	if err != nil {
		return err
	}
	hash, err := HashPassword(s.RootPassword, salt)
	if err != nil {
		return err
	}
	now := s.Now().Unix()
	epoch, err := NewPassEpoch()
	if err != nil {
		return err
	}
	_, err = s.store.createUser(ctx, &User{
		Username: RoleRoot, Role: RoleRoot, PassHash: hash, Status: UserActive,
		PassEpoch: epoch, Version: 1, CreatedAt: now, CreatedBy: "system", UpdatedAt: now,
	})
	return err // 并发种入:createUser 撞名(ok=false)视为成功
}

// dummyPassHash 合法形态的哑哈希(16 字节零盐,固定值)。
// 登录时序均衡:账号不存在也跑一遍同参数 PBKDF2,响应耗时不泄露账号存在性。
const dummyPassHash = "pbkdf2-sha256$210000$AAAAAAAAAAAAAAAAAAAAAA==$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// Login 校验用户名+密码(状态 active 且 PBKDF2 匹配);失败统一 CodeUnauthorized(不区分账号/密码)。
// 爆破锁与失败计数由调用方(admin.go)按 scope="login" 处理,本函数保持纯粹。
func (s *Server) Login(ctx context.Context, username, pw string) (*User, error) {
	u, err := s.getUser(ctx, username)
	if err != nil {
		return nil, err
	}
	if u == nil {
		VerifyPassword(pw, dummyPassHash) // 时序均衡:不算会被测出"账号不存在"
		return nil, cerr(CodeUnauthorized, "用户名或密码错误")
	}
	if u.Status != UserActive || !VerifyPassword(pw, u.PassHash) {
		return nil, cerr(CodeUnauthorized, "用户名或密码错误")
	}
	return u, nil
}

// IssueSession 为已登录用户签发会话令牌(12h 有效,载荷含 pass_epoch)。
func (s *Server) IssueSession(u *User) (string, error) {
	exp := s.Now().Add(sessionTTL).Unix()
	return SignSession(s.SessionKey, u.Username, u.PassEpoch, exp)
}

// IssueRemember 为已登录用户签发记住令牌(30d 有效,kind=r;仅 renew 端点可换发新会话)。
func (s *Server) IssueRemember(u *User) (string, error) {
	exp := s.Now().Add(rememberTTL).Unix()
	return SignRemember(s.SessionKey, u.Username, u.PassEpoch, exp)
}

// RevokeSessions 吊销该账号全部在途会话:bump pass_epoch(旧令牌验签后 epoch 不符即 401)+ 审计。
// 管理端登出走此路径,不再是纯客户端丢弃令牌(12h 窗口期令牌失窃不再可用)。
func (s *Server) RevokeSessions(ctx context.Context, username string) error {
	u, err := s.getUser(ctx, username)
	if err != nil {
		return err
	}
	if u == nil {
		return cerr(CodeUnauthorized, "账号不存在")
	}
	now := s.Now().Unix()
	ok, err := s.store.casUser(ctx, u, func(n *User) {
		n.PassEpoch++
		n.UpdatedAt = now
	})
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeServerBusy, "账号被并发修改,请重试")
	}
	s.appendAuditLog(ctx, adminAuditPrefix+"#"+username, auditEntry{
		Actor: username, Action: "logout", CardKey: adminAuditPrefix + "#" + username,
	})
	return nil
}

// ResolveSession 验签 + 验期 + 查库核 status/epoch(禁用或改密即时失效)。
// authHeader 须为 "Bearer <token>";拒绝记住令牌(kind=r,双向隔离)。
// 任何一步不过均 CodeUnauthorized。
func (s *Server) ResolveSession(ctx context.Context, authHeader string) (*User, error) {
	pl, err := s.verifyBearer(authHeader)
	if err != nil {
		return nil, err
	}
	if pl.K == KindRemember {
		return nil, cerr(CodeUnauthorized, "记住令牌不能当作会话使用")
	}
	return s.resolveUser(ctx, pl)
}

// ResolveRemember 验签 + 验 kind=r + 验期 + 查库核 status/epoch;仅 renew 端点使用。
// 普通会话令牌调 renew 一律拒绝(双向隔离)。
func (s *Server) ResolveRemember(ctx context.Context, authHeader string) (*User, error) {
	pl, err := s.verifyBearer(authHeader)
	if err != nil {
		return nil, err
	}
	if pl.K != KindRemember {
		return nil, cerr(CodeUnauthorized, "会话令牌不能用于换发")
	}
	return s.resolveUser(ctx, pl)
}

// verifyBearer 去 Bearer 前缀 + 验签;验期与查库留给 resolveUser(会话/记住两通道共用)。
func (s *Server) verifyBearer(authHeader string) (sessionPayload, error) {
	const pfx = "Bearer "
	if !strings.HasPrefix(authHeader, pfx) {
		return sessionPayload{}, cerr(CodeUnauthorized, "缺少会话令牌")
	}
	pl, ok := VerifySession(s.SessionKey, strings.TrimPrefix(authHeader, pfx))
	if !ok {
		return sessionPayload{}, cerr(CodeUnauthorized, "会话令牌无效")
	}
	return pl, nil
}

// resolveUser 验期 + 查库核 status/pass_epoch(禁用或改密即时失效);会话/记住两通道共用。
func (s *Server) resolveUser(ctx context.Context, pl sessionPayload) (*User, error) {
	if pl.Exp <= s.Now().Unix() {
		return nil, cerr(CodeUnauthorized, "会话已过期,请重新登录")
	}
	u, err := s.getUser(ctx, pl.U)
	if err != nil {
		return nil, err
	}
	if u == nil || u.Status != UserActive {
		return nil, cerr(CodeUnauthorized, "账号不存在或已禁用")
	}
	if u.PassEpoch != pl.Epoch {
		return nil, cerr(CodeUnauthorized, "密码已变更,请重新登录")
	}
	return u, nil
}

// CreateAdmin root 开普通管理员账号:用户名查重 + PBKDF2 + role=admin + 审计 user_create。
// root 只能造 admin(单一 root,不可再造 root)。
func (s *Server) CreateAdmin(ctx context.Context, actor, username, pw string) error {
	username = strings.TrimSpace(username)
	if err := validateUsername(username); err != nil {
		return err
	}
	if err := validatePassword(pw); err != nil {
		return err
	}
	salt, err := GenSalt()
	if err != nil {
		return err
	}
	hash, err := HashPassword(pw, salt)
	if err != nil {
		return err
	}
	now := s.Now().Unix()
	epoch, err := NewPassEpoch() // 随机初值:防删后同名重建复活旧会话令牌
	if err != nil {
		return err
	}
	ok, err := s.store.createUser(ctx, &User{
		Username: username, Role: RoleAdmin, PassHash: hash, Status: UserActive,
		PassEpoch: epoch, Version: 1, CreatedAt: now, CreatedBy: actor, UpdatedAt: now,
	})
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeConflict, "用户名已存在")
	}
	s.appendAuditLog(ctx, adminAuditPrefix+"#"+username, auditEntry{
		Actor: actor, Action: "user_create", CardKey: adminAuditPrefix + "#" + username,
		Detail: "role=admin",
	})
	return nil
}

// ListUsers 全量管理员(root 账号管理页用)。账户量级极小,store 枚举 user: 前缀 + 批量取值。
// 返回按用户名升序;PassHash 因 json:"-" 不会随响应外泄。
func (s *Server) ListUsers(ctx context.Context) ([]User, error) {
	return s.store.listUsers(ctx)
}

// userOp root 账号操作的共用骨架:读账号(version 乐观锁)+ mutate 构造新态 + 整值 CAS + 审计。
// 版本不符或 CAS 冲突统一 CONFLICT,与原条件写语义一致。
func (s *Server) userOp(ctx context.Context, actor, username string, version int64, action, detail string, mutate func(n *User) error) error {
	u, err := s.getUser(ctx, username)
	if err != nil {
		return err
	}
	if u == nil || u.Version != version {
		return cerr(CodeConflict, "账号已被他人修改,请刷新后重试")
	}
	now := s.Now().Unix()
	next := *u
	if err := mutate(&next); err != nil {
		return err
	}
	next.Version++
	next.UpdatedAt = now
	ok, err := s.store.casUser(ctx, u, func(n *User) { *n = next })
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeConflict, "账号已被他人修改,请刷新后重试")
	}
	s.appendAuditLog(ctx, adminAuditPrefix+"#"+username, auditEntry{
		Actor: actor, Action: action, CardKey: adminAuditPrefix + "#" + username, Detail: detail,
	})
	return nil
}

// SetUserStatus root 软禁用/启用账号(version 乐观锁)。禁用即时令其会话失效(ResolveSession 核 status),
// 且可逆(随时可启用);需要彻底清掉账号的场景走 DeleteUser(硬删,不可恢复)。root 自身不可被禁用。
func (s *Server) SetUserStatus(ctx context.Context, actor, username, status string, version int64) error {
	if status != UserActive && status != UserDisabled {
		return cerr(CodeBadRequest, "status 非法")
	}
	if username == RoleRoot && status == UserDisabled {
		return cerr(CodeBadRequest, "不能禁用超级管理员 root")
	}
	action := "user_enable"
	if status == UserDisabled {
		action = "user_disable"
	}
	return s.userOp(ctx, actor, username, version, action, "status="+status, func(n *User) error {
		n.Status = status
		return nil
	})
}

// ResetUserPassword root 重置指定账号密码(version 乐观锁 + bump pass_epoch → 其旧会话立即失效)。
func (s *Server) ResetUserPassword(ctx context.Context, actor, username, newpw string, version int64) error {
	if err := validatePassword(newpw); err != nil {
		return err
	}
	salt, err := GenSalt()
	if err != nil {
		return err
	}
	hash, err := HashPassword(newpw, salt)
	if err != nil {
		return err
	}
	return s.userOp(ctx, actor, username, version, "user_resetpw", "", func(n *User) error {
		n.PassHash = hash
		n.PassEpoch++
		return nil
	})
}

// DeleteUser root 硬删账号(version 乐观锁 + 条件删除,防与并发改动互相覆盖)。
// 行删后其会话立即失效(ResolveSession 查库无此行 → UNAUTHORIZED);
// 审计链保留:审计在 __admin__#username 异键下,不随账号行删除。root 自身不可被删除。
func (s *Server) DeleteUser(ctx context.Context, actor, username string, version int64) error {
	if username == "" { // 路由层兜底:/admin/users//delete 拆出 parts[1]=""
		return cerr(CodeBadRequest, "用户名不能为空")
	}
	if username == RoleRoot {
		return cerr(CodeBadRequest, "不能删除超级管理员 root")
	}
	u, err := s.getUser(ctx, username)
	if err != nil {
		return err
	}
	if u == nil || u.Version != version {
		return cerr(CodeConflict, "账号不存在或已被他人修改,请刷新后重试")
	}
	ok, err := s.store.deleteUser(ctx, u)
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeConflict, "账号不存在或已被他人修改,请刷新后重试")
	}
	s.appendAuditLog(ctx, adminAuditPrefix+"#"+username, auditEntry{
		Actor: actor, Action: "user_delete", CardKey: adminAuditPrefix + "#" + username,
	})
	return nil
}

// ChangeOwnPassword 管理员改自己密码(核当前密码 + bump pass_epoch → 自身旧会话立即失效,须重登)。
// 版本乐观锁基于读取时的整值基线,防与 root 的并发改动互相覆盖。
func (s *Server) ChangeOwnPassword(ctx context.Context, username, cur, new string) error {
	if err := validatePassword(new); err != nil {
		return err
	}
	u, err := s.getUser(ctx, username)
	if err != nil {
		return err
	}
	if u == nil || u.Status != UserActive {
		return cerr(CodeUnauthorized, "账号不存在或已禁用")
	}
	if !VerifyPassword(cur, u.PassHash) {
		return cerr(CodeBadRequest, "当前密码错误")
	}
	if cur == new {
		return cerr(CodeBadRequest, "新密码不能与当前密码相同")
	}
	salt, err := GenSalt()
	if err != nil {
		return err
	}
	hash, err := HashPassword(new, salt)
	if err != nil {
		return err
	}
	now := s.Now().Unix()
	ok, err := s.store.casUser(ctx, u, func(n *User) {
		n.PassHash = hash
		n.PassEpoch++
		n.Version++
		n.UpdatedAt = now
	})
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeConflict, "账号状态已变更,请刷新后重试")
	}
	s.appendAuditLog(ctx, adminAuditPrefix+"#"+username, auditEntry{
		Actor: username, Action: "password_change", CardKey: adminAuditPrefix + "#" + username,
	})
	return nil
}

func validateUsername(u string) error {
	if u == "" {
		return cerr(CodeBadRequest, "用户名不能为空")
	}
	if len(u) < 3 || len(u) > 32 {
		return cerr(CodeBadRequest, "用户名长度须 3..32")
	}
	if u == RoleRoot {
		return cerr(CodeBadRequest, "该用户名保留")
	}
	for _, r := range u {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '_' || r == '-' || r == '.'
		if !ok {
			return cerr(CodeBadRequest, "用户名仅允许字母、数字及 _ - .")
		}
	}
	return nil
}

func validatePassword(pw string) error {
	if len(pw) < 8 {
		return cerr(CodeBadRequest, "密码长度至少 8 位")
	}
	if len(pw) > 128 {
		return cerr(CodeBadRequest, "密码过长")
	}
	return nil
}
