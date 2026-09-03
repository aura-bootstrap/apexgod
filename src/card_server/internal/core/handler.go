package core

import (
	"context"
	"encoding/json"
	"log"
)

// handler.go Function URL 统一入口:信封解析 + action 路由 + 统一错误/日志。
// /admin/* 前缀走管理 API(见 admin.go);其余按信封 action 分发。

// Request 本地入口与 Lambda 入口共用的请求抽象。
type Request struct {
	Method     string // GET/POST/PUT...
	Path       string // Function URL rawPath(可带 query);/admin/* 走管理路由
	Body       []byte
	SourceIP   string
	AuthHeader string // Authorization 头原文
}

// Strategy 项目插件接口(design 插件边界)。
type Strategy interface {
	Project() string
	ValidateTaskInfo(ti map[string]any) error
	GenerateParams(ti map[string]any, params *ParamsRow) (map[string]any, error)
}

// GetStrategyFunc 由 cmd 入口注入 internal/project 的注册表(避免 core→project 环依赖)。
type GetStrategyFunc func(project string) (Strategy, error)

// HandleRequest 统一处理:返回业务响应(序列化由入口完成)。
func (s *Server) HandleRequest(ctx context.Context, req Request, getStrategy GetStrategyFunc) Resp {
	if len(req.Path) >= 7 && req.Path[:7] == "/admin/" {
		return s.handleAdmin(ctx, req)
	}
	var env Envelope
	if err := json.Unmarshal(req.Body, &env); err != nil {
		return errResp(CodeBadRequest, "请求体不是合法 JSON 信封")
	}
	if env.Project == "" {
		return errResp(CodeBadRequest, "缺少项目号 project")
	}
	st, err := getStrategy(env.Project)
	if err != nil {
		return errResp(CodeProjectUnknown, "未知项目号")
	}
	_ = st
	if env.Auth.CardKey == "" {
		return errResp(CodeBadRequest, "缺少卡密 card_key")
	}
	key, err := NormalizeCardKey(env.Auth.CardKey)
	if err != nil {
		return errResp(CodeBadRequest, err.Error())
	}
	env.Auth.CardKey = key
	if env.Auth.MachineHash == "" {
		return errResp(CodeBadRequest, "缺少机器码 machine_hash")
	}

	// 防重放:所有带 auth 的请求统一过
	if err := s.CheckReplay(ctx, env.Project, env.Auth); err != nil {
		return toResp(err)
	}

	switch env.Action {
	case "activate":
		return s.handleActivate(ctx, env, req)
	case "verify":
		return s.handleVerify(ctx, env)
	case "verify-task":
		return s.handleVerifyTask(ctx, env, st)
	default:
		return errResp(CodeBadRequest, "未知 action: "+env.Action)
	}
}

func (s *Server) handleActivate(ctx context.Context, env Envelope, req Request) Resp {
	// 限频:激活按 IP 10/min + 连续失败 10 次锁 30min(需求 5.6)
	ip := req.SourceIP
	if rem, err := s.LockedFor(ctx, "activate", ip); err == nil && rem > 0 {
		return rateLimitedResp(rem)
	}
	if n, err := s.Hit(ctx, "activate", ip, 60); err == nil && n > 10 {
		return rateLimitedResp(60)
	}
	pk, expires, err := s.Activate(ctx, env.Project, env.Auth, "user")
	if err != nil {
		if ce, ok := err.(*codedError); ok && ce.code != CodeBadRequest {
			if lock, lerr := s.FailLock(ctx, "activate", ip, 10, 1800); lerr == nil && lock > 0 {
				r := toResp(err)
				r.Message += "(连续失败过多,已锁定 30 分钟)"
				return r
			}
		}
		return toResp(err)
	}
	_ = s.ResetFail(ctx, "activate", ip)
	return Resp{OK: true, ParamKey: b64(pk), ExpiresAt: expires}
}

func (s *Server) handleVerify(ctx context.Context, env Envelope) Resp {
	// 限频:verify 按卡密 60/min
	if n, err := s.Hit(ctx, "verify", env.Project+":"+env.Auth.CardKey, 60); err == nil && n > 60 {
		return rateLimitedResp(60)
	}
	c, err := s.Verify(ctx, env.Project, env.Auth)
	if err != nil {
		return toResp(err)
	}
	return Resp{OK: true, ExpiresAt: c.ExpiresAt}
}

func (s *Server) handleVerifyTask(ctx context.Context, env Envelope, st Strategy) Resp {
	if n, err := s.Hit(ctx, "verify", env.Project+":"+env.Auth.CardKey, 60); err == nil && n > 60 {
		return rateLimitedResp(60)
	}
	var ti map[string]any
	if len(env.TaskInfo) > 0 {
		if err := json.Unmarshal(env.TaskInfo, &ti); err != nil {
			return errResp(CodeTaskInfoInvalid, "task_info 不是合法 JSON 对象")
		}
	}
	if err := st.ValidateTaskInfo(ti); err != nil {
		return errResp(CodeTaskInfoInvalid, err.Error())
	}
	c, err := s.Verify(ctx, env.Project, env.Auth)
	if err != nil {
		return toResp(err)
	}
	row, err := s.GetParams(ctx, env.Project)
	if err != nil {
		return toResp(err)
	}
	params, err := st.GenerateParams(ti, row)
	if err != nil {
		return toResp(err)
	}
	key, err := OpenWithMaster(s.MasterKey, c.ParamKeyEnc)
	if err != nil {
		log.Printf("cardkey: param_key 解封失败 card=%s: %v", MaskCard(c.PK), err)
		return errResp(CodeServerBusy, "服务端错误,请稍后重试")
	}
	pack, err := PackParams(key, params, ParamAAD(env.Auth.CardKey, env.Auth.Nonce, row.Version))
	if err != nil {
		return errResp(CodeServerBusy, "服务端错误,请稍后重试")
	}
	return Resp{OK: true, ParamPack: pack, ParamVersion: row.Version, ExpiresAt: c.ExpiresAt}
}

func errResp(code, msg string) Resp { return Resp{OK: false, Code: code, Message: msg} }

func toResp(err error) Resp {
	if ce, ok := err.(*codedError); ok {
		return errResp(ce.code, ce.msg)
	}
	log.Printf("cardkey: 内部错误: %v", err)
	return errResp(CodeServerBusy, "服务端繁忙,请稍后重试")
}

func rateLimitedResp(rem int64) Resp {
	return errResp(CodeRateLimited, "操作过于频繁,请 "+itoa(rem)+" 秒后重试")
}
