package core

import (
	"context"
	"encoding/json"
	"strings"
)

// admin.go /admin/* 管理 API:Bearer 口令(恒定时间比较)+ IP 限频/爆破锁 + 路由。
// 全部管理操作写审计,actor=admin(单口令,无多人区分——design 已注明接受)。

// AdminReq 管理端请求体(ban/unban/unbind 原因、generate 参数、params 更新)。
type AdminReq struct {
	Project   string          `json:"project"`
	Reason    string          `json:"reason"`
	Count     int             `json:"count"`
	Batch     string          `json:"batch"`
	ValidDays int64           `json:"valid_days"`
	Note      string          `json:"note"`
	Payload   json.RawMessage `json:"payload"`
}

// handleAdmin 鉴权 + 路由。path 形态:
// POST /admin/cards/generate,GET /admin/cards,GET /admin/cards/{key},
// POST /admin/cards/{key}/ban|unban|unbind,GET/PUT /admin/params,GET /admin/audit。
func (s *Server) handleAdmin(ctx context.Context, req Request) Resp {
	ip := req.SourceIP
	if rem, err := s.LockedFor(ctx, "admin", ip); err == nil && rem > 0 {
		return rateLimitedResp(rem)
	}
	if n, err := s.Hit(ctx, "admin", ip, 60); err == nil && n > 60 {
		return rateLimitedResp(60)
	}
	tok := strings.TrimPrefix(req.AuthHeader, "Bearer ")
	if s.AdminToken == "" || !ConstantTimeEqual(tok, s.AdminToken) {
		if lock, err := s.FailLock(ctx, "admin", ip, 10, 1800); err == nil && lock > 0 {
			return rateLimitedResp(lock)
		}
		return errResp(CodeUnauthorized, "管理口令错误或缺失")
	}
	_ = s.ResetFail(ctx, "admin", ip)

	rest := strings.TrimPrefix(req.Path, "/admin/")
	if i := strings.Index(rest, "?"); i >= 0 {
		rest = rest[:i] // 路径段不含 query(query 由 parseQuery 解析)
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	var body AdminReq
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return errResp(CodeBadRequest, "请求体不是合法 JSON")
		}
	}
	q := parseQuery(req)

	switch {
	case len(parts) == 2 && parts[0] == "cards" && parts[1] == "generate":
		keys, err := s.GenerateCards(ctx, GenerateSpec{
			Project: body.Project, Count: body.Count, Batch: body.Batch,
			ValidDays: body.ValidDays, Note: body.Note, Actor: "admin",
		})
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: strings.Join(keys, "\n")}
	case len(parts) == 1 && parts[0] == "cards":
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
	case len(parts) == 2 && parts[0] == "cards":
		c, err := s.GetCard(ctx, q["project"], parts[1])
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(c)
		return Resp{OK: true, Message: string(b)}
	case len(parts) == 3 && parts[0] == "cards":
		var err error
		switch parts[2] {
		case "ban":
			err = s.Ban(ctx, body.Project, parts[1], body.Reason, "admin")
		case "unban":
			err = s.Unban(ctx, body.Project, parts[1], body.Reason, "admin")
		case "unbind":
			err = s.Unbind(ctx, body.Project, parts[1], body.Reason, "admin")
		default:
			return errResp(CodeBadRequest, "未知管理操作: "+parts[2])
		}
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true}
	case len(parts) == 1 && parts[0] == "params" && req.Method == "PUT":
		v, err := s.PutParams(ctx, body.Project, body.Payload, "admin")
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: v}
	case len(parts) == 1 && parts[0] == "params" && req.Method == "GET":
		row, err := s.GetParams(ctx, q["project"])
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: row.Version, Message: string(row.Payload)}
	case len(parts) == 1 && parts[0] == "audit":
		list, err := s.AuditList(ctx, q["project"], q["card_key"])
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, Message: string(b)}
	case len(parts) == 1 && parts[0] == "projects":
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
