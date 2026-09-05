package core

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

// admin.go /admin/* 管理 API:登录换无状态签名会话令牌 + 角色闸 + IP 限频/爆破锁 + 路由。
// root 拥有所有功能管理权(账号 users* + 业务 cards/params/projects/audit),admin 只管业务;
// me/password/logout 两者皆可。全部写审计,actor=真实用户名(操作留痕到人)。
// 业务路由的 project 一律过项目注册表(打错项目号/构造 rl 等保留前缀一律 PROJECT_UNKNOWN),
// 防止错配项目号写入读不回的死数据、以及借 project=rl 收割限频行里的授权码/IP。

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
func (s *Server) handleAdmin(ctx context.Context, req Request, getStrategy GetStrategyFunc) Resp {
	ip := req.SourceIP
	parts, seg := adminParts(req.Path)

	// 登录:免认证,独立爆破锁(scope=login,id=用户名+IP;另有每 IP 总量桶)
	if seg == "login" {
		return s.handleLogin(ctx, req, ip)
	}

	// 其余管理端点:IP 限频(fail-closed)+ 会话鉴权
	if rem, err := s.LockedFor(ctx, "admin", ip); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if rem > 0 {
		return rateLimitedResp(rem)
	}
	if n, err := s.Hit(ctx, "admin", ip, 60); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if n > 60 {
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
		// root 拥有所有功能管理权;admin 只管业务(两者皆可)
		if user.Role != RoleAdmin && user.Role != RoleRoot {
			return errResp(CodeForbidden, "无权访问业务数据")
		}
	case "me", "password", "logout":
		// 两角色皆可
	default:
		return errResp(CodeBadRequest, "未知管理路由: "+req.Path)
	}

	// 业务路由的项目号必须已注册;返回非 nil 即已构造好错误响应
	checkProject := func(p string) *Resp {
		if p == "" {
			r := errResp(CodeBadRequest, "缺少项目号 project")
			return &r
		}
		if getStrategy != nil {
			if _, err := getStrategy(p); err != nil {
				r := errResp(CodeProjectUnknown, "未知项目号")
				return &r
			}
		}
		return nil
	}

	actor := user.Username
	switch {
	// ---- 会话自身 ----
	case seg == "me" && req.Method == "GET":
		b, _ := json.Marshal(map[string]string{"username": user.Username, "role": user.Role})
		return Resp{OK: true, Message: string(b)}
	case seg == "logout" && req.Method == "POST":
		// 服务端吊销:bump pass_epoch → 该账号所有在途令牌立即失效
		if err := s.RevokeSessions(ctx, actor); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "已登出(会话已吊销)"}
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
	case seg == "users" && len(parts) == 3 && parts[2] == "delete" && req.Method == "POST":
		if err := s.DeleteUser(ctx, actor, parts[1], body.Version); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "账号已删除"}

	// ---- 业务(admin)----
	case seg == "cards" && len(parts) == 2 && parts[1] == "generate" && req.Method == "POST":
		if r := checkProject(body.Project); r != nil {
			return *r
		}
		keys, err := s.GenerateCards(ctx, GenerateSpec{
			Project: body.Project, Count: body.Count, Batch: body.Batch,
			ValidDays: body.ValidDays, Note: body.Note, Actor: actor,
		})
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: strings.Join(keys, "\n")}
	case seg == "cards" && len(parts) == 1 && req.Method == "GET":
		if r := checkProject(q["project"]); r != nil {
			return *r
		}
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
	case seg == "cards" && len(parts) == 2 && req.Method == "GET":
		if r := checkProject(q["project"]); r != nil {
			return *r
		}
		key, err := NormalizeCardKey(parts[1])
		if err != nil {
			return errResp(CodeBadRequest, err.Error())
		}
		c, err := s.GetCard(ctx, q["project"], key)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(c)
		return Resp{OK: true, Message: string(b)}
	case seg == "cards" && len(parts) == 3 && req.Method == "POST":
		if r := checkProject(body.Project); r != nil {
			return *r
		}
		key, err := NormalizeCardKey(parts[1])
		if err != nil {
			return errResp(CodeBadRequest, err.Error())
		}
		switch parts[2] {
		case "ban":
			err = s.Ban(ctx, body.Project, key, body.Reason, actor)
		case "unban":
			err = s.Unban(ctx, body.Project, key, body.Reason, actor)
		case "unbind":
			err = s.Unbind(ctx, body.Project, key, body.Reason, actor)
		default:
			return errResp(CodeBadRequest, "未知管理操作: "+parts[2])
		}
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true}
	case seg == "params" && len(parts) == 1 && req.Method == "PUT":
		if r := checkProject(body.Project); r != nil {
			return *r
		}
		v, err := s.PutParams(ctx, body.Project, body.Payload, actor, body.BaseVersion)
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: v}
	case seg == "params" && len(parts) == 1 && req.Method == "GET":
		if r := checkProject(q["project"]); r != nil {
			return *r
		}
		row, err := s.GetParams(ctx, q["project"])
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: row.Version, Message: string(row.Payload)}
	case seg == "audit" && len(parts) == 1 && req.Method == "GET":
		// 账号管理审计在占位项目 __admin__ 下,与业务项目同样可查
		if q["project"] != adminProject {
			if r := checkProject(q["project"]); r != nil {
				return *r
			}
		}
		ck := q["card_key"]
		// 授权码归一化仅限真实授权码;__admin__ 审计的 card_key 是用户名,
		// 另有 __params__ 等保留占位符,均非授权码形态,原样放行
		if ck != "" && ck != "*" && q["project"] != adminProject && !strings.HasPrefix(ck, "__") {
			var err error
			if ck, err = NormalizeCardKey(ck); err != nil {
				return errResp(CodeBadRequest, err.Error())
			}
		}
		list, err := s.AuditList(ctx, q["project"], ck)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, Message: string(b)}
	case seg == "projects" && len(parts) == 1 && req.Method == "GET":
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

// handleLogin 校验用户名/密码 → 签发会话令牌。
// 限频两道(fail-closed):每 IP 总量 20/min(防批量扫号) + 用户名@IP 连续失败 10 次锁 30min。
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
	if n, err := s.Hit(ctx, "loginip", ip, 60); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if n > 20 {
		return rateLimitedResp(60)
	}
	lockID := body.Username + "@" + ip
	if rem, err := s.LockedFor(ctx, "login", lockID); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if rem > 0 {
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
	// 值须 URL 解码:管理端 Uri.queryParameters 会百分号编码('=' → %3D、空格 → %20 等),
	// 不解码则带填充的旧游标/含空格的批次名全坏(审计发现 #7)。
	q := map[string]string{}
	if i := strings.Index(req.Path, "?"); i >= 0 {
		for _, kv := range strings.Split(req.Path[i+1:], "&") {
			if j := strings.Index(kv, "="); j >= 0 {
				k, err1 := url.QueryUnescape(kv[:j])
				v, err2 := url.QueryUnescape(kv[j+1:])
				if err1 == nil && err2 == nil {
					q[k] = v
				}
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
