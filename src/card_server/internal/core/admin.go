package core

import (
	"context"
	"encoding/json"
	"strings"
)

// admin.go /admin/* 管理 API:登录换无状态签名会话令牌 + 两级角色闸 + IP 限频/爆破锁 + 路由。
// root 只管账号(users*),admin 只管业务(cards/params/projects/audit);me/password/logout 两者皆可。
// 全部写审计,actor=真实用户名(操作留痕到人)。

// AdminReq 管理端请求体:业务字段 + 账户/会话/乐观锁字段。
type AdminReq struct {
	Project   string          `json:"project"`
	Reason    string          `json:"reason"`
	Count     int             `json:"count"`
	Batch     string          `json:"batch"`
	ValidDays int64           `json:"valid_days"`
	Note      string          `json:"note"`
	Payload   json.RawMessage `json:"payload"`

	// 账户 / 会话 / 乐观锁
	Username        string `json:"username"`         // 登录、建号
	Password        string `json:"password"`         // 登录口令
	CurrentPassword string `json:"current_password"` // 改自己密码:当前密码
	NewPassword     string `json:"new_password"`     // 建号/改密/重置:新密码
	Status          string `json:"status"`           // 禁用/启用:active|disabled
	Version         int64  `json:"version"`          // 账号乐观锁版本
	BaseVersion     int64  `json:"base_version"`     // 参数乐观锁:加载时的版本
}

// handleAdmin 鉴权 + 角色闸 + 路由。login 免认证;其余先 ResolveSession 得 *User。
func (s *Server) handleAdmin(ctx context.Context, req Request) Resp {
	ip := req.SourceIP
	parts, seg := adminParts(req.Path)

	// 登录:免认证,独立爆破锁(scope=login,id=用户名+IP)
	if seg == "login" {
		return s.handleLogin(ctx, req, ip)
	}

	// 其余管理端点:IP 限频 + 会话鉴权
	if rem, err := s.LockedFor(ctx, "admin", ip); err == nil && rem > 0 {
		return rateLimitedResp(rem)
	}
	if n, err := s.Hit(ctx, "admin", ip, 60); err == nil && n > 60 {
		return rateLimitedResp(60)
	}
	user, err := s.ResolveSession(ctx, req.AuthHeader)
	if err != nil {
		return toResp(err)
	}

	var body AdminReq
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return errResp(CodeBadRequest, "请求体不是合法 JSON")
		}
	}
	q := parseQuery(req)

	// 角色闸(服务端为准):不符 → FORBIDDEN(403)
	switch seg {
	case "users":
		if user.Role != RoleRoot {
			return errResp(CodeForbidden, "无权管理账号(仅超级管理员 root)")
		}
	case "cards", "params", "projects", "audit":
		if user.Role != RoleAdmin {
			return errResp(CodeForbidden, "超级管理员不处理业务数据,请改用 admin 账号")
		}
	case "me", "password", "logout":
		// 两角色皆可
	default:
		return errResp(CodeBadRequest, "未知管理路由: "+req.Path)
	}

	actor := user.Username
	switch {
	// ---- 会话自身 ----
	case seg == "me":
		b, _ := json.Marshal(map[string]string{"username": user.Username, "role": user.Role})
		return Resp{OK: true, Message: string(b)}
	case seg == "logout":
		return Resp{OK: true, Message: "已登出"} // 无状态:客户端丢弃令牌即完成登出
	case seg == "password" && req.Method == "POST":
		if err := s.ChangeOwnPassword(ctx, actor, body.CurrentPassword, body.NewPassword); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "密码已修改,请重新登录"}

	// ---- 账号管理(root)----
	case seg == "users" && len(parts) == 1 && req.Method == "GET":
		users, err := s.ListUsers(ctx)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(users)
		return Resp{OK: true, Message: string(b)}
	case seg == "users" && len(parts) == 1 && req.Method == "POST":
		if err := s.CreateAdmin(ctx, actor, body.Username, body.NewPassword); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "账号已创建"}
	case seg == "users" && len(parts) == 3 && parts[2] == "status" && req.Method == "POST":
		if err := s.SetUserStatus(ctx, actor, parts[1], body.Status, body.Version); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "状态已更新"}
	case seg == "users" && len(parts) == 3 && parts[2] == "password" && req.Method == "POST":
		if err := s.ResetUserPassword(ctx, actor, parts[1], body.NewPassword, body.Version); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "密码已重置"}

	// ---- 业务(admin)----
	case seg == "cards" && len(parts) == 2 && parts[1] == "generate":
		keys, err := s.GenerateCards(ctx, GenerateSpec{
			Project: body.Project, Count: body.Count, Batch: body.Batch,
			ValidDays: body.ValidDays, Note: body.Note, Actor: actor,
		})
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: strings.Join(keys, "\n")}
	case seg == "cards" && len(parts) == 1:
		list, err := s.ListCards(ctx, CardFilter{
			Project: q["project"], Status: q["status"], Batch: q["batch"],
			KeyPrefix: q["key_prefix"], Machine: q["machine"],
			From: atoi64(q["from"]), To: atoi64(q["to"]),
			Limit: int(atoi64(q["limit"])), Cursor: q["cursor"],
		})
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, Message: string(b)}
	case seg == "cards" && len(parts) == 2:
		c, err := s.GetCard(ctx, q["project"], parts[1])
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(c)
		return Resp{OK: true, Message: string(b)}
	case seg == "cards" && len(parts) == 3:
		var err error
		switch parts[2] {
		case "ban":
			err = s.Ban(ctx, body.Project, parts[1], body.Reason, actor)
		case "unban":
			err = s.Unban(ctx, body.Project, parts[1], body.Reason, actor)
		case "unbind":
			err = s.Unbind(ctx, body.Project, parts[1], body.Reason, actor)
		default:
			return errResp(CodeBadRequest, "未知管理操作: "+parts[2])
		}
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true}
	case seg == "params" && len(parts) == 1 && req.Method == "PUT":
		v, err := s.PutParams(ctx, body.Project, body.Payload, actor, body.BaseVersion)
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: v}
	case seg == "params" && len(parts) == 1 && req.Method == "GET":
		row, err := s.GetParams(ctx, q["project"])
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: row.Version, Message: string(row.Payload)}
	case seg == "audit" && len(parts) == 1:
		list, err := s.AuditList(ctx, q["project"], q["card_key"])
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, Message: string(b)}
	case seg == "projects" && len(parts) == 1:
		var ps []string
		if s.Projects != nil {
			ps = s.Projects()
		}
		b, _ := json.Marshal(ps)
		return Resp{OK: true, Message: string(b)}
	default:
		return errResp(CodeBadRequest, "未知管理路由: "+req.Path)
	}
}

// handleLogin 校验用户名/密码 → 签发会话令牌。爆破锁 scope=login,id=用户名+IP(失败 10 次锁 30min)。
func (s *Server) handleLogin(ctx context.Context, req Request, ip string) Resp {
	if req.Method != "POST" {
		return errResp(CodeBadRequest, "登录须用 POST")
	}
	var body AdminReq
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return errResp(CodeBadRequest, "请求体不是合法 JSON")
		}
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || body.Password == "" {
		return errResp(CodeBadRequest, "请输入用户名和密码")
	}
	lockID := body.Username + "@" + ip
	if rem, err := s.LockedFor(ctx, "login", lockID); err == nil && rem > 0 {
		return rateLimitedResp(rem)
	}
	u, err := s.Login(ctx, body.Username, body.Password)
	if err != nil {
		if lock, lerr := s.FailLock(ctx, "login", lockID, 10, 1800); lerr == nil && lock > 0 {
			r := toResp(err)
			r.Message += "(连续失败过多,已锁定 30 分钟)"
			return r
		}
		return toResp(err)
	}
	_ = s.ResetFail(ctx, "login", lockID)
	tok, err := s.IssueSession(u)
	if err != nil {
		return toResp(err)
	}
	b, _ := json.Marshal(map[string]string{"token": tok, "username": u.Username, "role": u.Role})
	return Resp{OK: true, Message: string(b)}
}

// adminParts 从 /admin/... 路径拆出段序列与首段(query 由 parseQuery 另行解析)。
func adminParts(path string) ([]string, string) {
	rest := strings.TrimPrefix(path, "/admin/")
	if i := strings.Index(rest, "?"); i >= 0 {
		rest = rest[:i]
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	seg := ""
	if len(parts) > 0 {
		seg = parts[0]
	}
	return parts, seg
}

func parseQuery(req Request) map[string]string {
	// devlocal 把 query 拼进 Path;Lambda 入口从 RawQueryString 拆。
	q := map[string]string{}
	if i := strings.Index(req.Path, "?"); i >= 0 {
		for _, kv := range strings.Split(req.Path[i+1:], "&") {
			if j := strings.Index(kv, "="); j >= 0 {
				q[kv[:j]] = kv[j+1:]
			}
		}
	}
	return q
}

func atoi64(s string) int64 {
	var n int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int64(r-'0')
	}
	return n
}
