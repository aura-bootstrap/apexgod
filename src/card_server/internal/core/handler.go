package core

import (
	"context"
	"encoding/json"
	"log"
)

// handler.go Function URL 统一入口:信封解析 + action 路由 + 统一错误/日志。
// /admin/* 前缀走管理 API(见 admin.go);其余按信封 action 分发。
//
// 信封管线顺序(安全关键,勿乱):
//  1. 信封解析/项目注册表/授权码归一化/机器码形态校验/action 白名单(纯 CPU,零 DDB)
//  2. CheckTS(无状态 ts 窗,零 DDB)
//  3. 卡存在性预读(一致性读 1 RCU;不存在即拒——未认证写放大到此为止)
//  4. 限频/爆破锁闸门(fail-closed:DDB 抖动 → SERVER_BUSY,不静默放行)
//  5. CheckNonce(nonce 条件写烧写;过闸后才消耗写)
//  6. 业务分发(状态机事务写)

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
	// GenerateParams 产出下发对象;cardKey 用于按卡确定性收窄范围参数(泄露溯源水印)。
	GenerateParams(ti map[string]any, params *ParamsRow, cardKey string) (map[string]any, error)
}

// GetStrategyFunc 由 cmd 入口注入 internal/project 的注册表(避免 core→project 环依赖)。
type GetStrategyFunc func(project string) (Strategy, error)

// HandleRequest 统一处理:返回业务响应(序列化由入口完成)。
func (s *Server) HandleRequest(ctx context.Context, req Request, getStrategy GetStrategyFunc) Resp {
	if len(req.Path) >= 7 && req.Path[:7] == "/admin/" {
		return s.handleAdmin(ctx, req, getStrategy)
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
	if env.Auth.CardKey == "" {
		return errResp(CodeBadRequest, "缺少授权码 card_key")
	}
	key, err := NormalizeCardKey(env.Auth.CardKey)
	if err != nil {
		return errResp(CodeBadRequest, err.Error())
	}
	env.Auth.CardKey = key
	mh, err := NormalizeMachineHash(env.Auth.MachineHash)
	if err != nil {
		return errResp(CodeBadRequest, err.Error())
	}
	env.Auth.MachineHash = mh
	if env.Action != "activate" && env.Action != "verify" && env.Action != "verify-task" {
		return errResp(CodeBadRequest, "未知 action: "+env.Action)
	}

	// ts 窗(无状态):先挡掉时钟漂移/重放老请求,不产生任何 DDB 读写
	if err := s.CheckTS(env.Auth); err != nil {
		return toResp(err)
	}

	// 卡存在性预读:不存在的卡直接拒,限频行/nonce 行一个字节都不写
	pre, err := s.getCard(ctx, env.Project, key, true)
	if err != nil {
		return errResp(CodeServerBusy, "服务端繁忙,请稍后重试")
	}
	if pre == nil {
		return errResp(CodeCardNotFound, "授权码不存在,请核对后重试")
	}

	// 限频闸门(fail-closed):按动作分桶
	if r, limited := s.envelopeRateLimit(ctx, env.Action, env.Project, key, req.SourceIP); limited {
		return r
	}

	// 防重放:过闸后烧 nonce(此后失败也消耗 nonce,客户端重试须换新 nonce)
	if err := s.CheckNonce(ctx, env.Project, env.Auth); err != nil {
		return toResp(err)
	}

	switch env.Action {
	case "activate":
		return s.handleActivate(ctx, env, req)
	case "verify":
		return s.handleVerify(ctx, env)
	default: // verify-task
		return s.handleVerifyTask(ctx, env, st)
	}
}

// envelopeRateLimit 信封限频闸门。返回 (Resp, true) 表示被限/异常,调用方直接回。
// fail-closed:DDB 抖动时限频不可信,宁可拒绝也不静默放行(与 CheckReplay 同策略;
// 这些路径反正离不开 DDB,拒绝不扩大故障面)。
func (s *Server) envelopeRateLimit(ctx context.Context, action, project, key, ip string) (Resp, bool) {
	busy := func(err error) (Resp, bool) {
		log.Printf("cardkey: 限频存储异常 action=%s: %v", action, err)
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试"), true
	}
	switch action {
	case "activate":
		// 激活按 IP:10/min + 连续失败 10 次锁 30min(需求 5.6)
		if rem, err := s.LockedFor(ctx, "activate", ip); err != nil {
			return busy(err)
		} else if rem > 0 {
			return rateLimitedResp(rem), true
		}
		if n, err := s.Hit(ctx, "activate", ip, 60); err != nil {
			return busy(err)
		} else if n > 10 {
			return rateLimitedResp(60), true
		}
	case "verify":
		// 轻量校验:每授权码+每源 IP 120/min。带 IP 分量:持码攻击者烧不了受害者桶。
		if n, err := s.Hit(ctx, "verify", project+":"+key+":"+ip, 60); err != nil {
			return busy(err)
		} else if n > 120 {
			return rateLimitedResp(60), true
		}
	case "verify-task":
		// 参数下发独立小桶:每授权码+每源 IP 30/min(秘方出口,从严)。
		if n, err := s.Hit(ctx, "verify-task", project+":"+key+":"+ip, 60); err != nil {
			return busy(err)
		} else if n > 30 {
			return rateLimitedResp(60), true
		}
	}
	return Resp{}, false
}

func (s *Server) handleActivate(ctx context.Context, env Envelope, req Request) Resp {
	res, err := s.Activate(ctx, env.Project, env.Auth, "user")
	if err != nil {
		// 失败记账(best-effort):计数丢失不改变业务结果;闸门在 envelopeRateLimit。
		if ce, ok := err.(*codedError); ok && ce.code != CodeBadRequest {
			if lock, lerr := s.FailLock(ctx, "activate", req.SourceIP, 10, 1800); lerr == nil && lock > 0 {
				r := toResp(err)
				r.Message += "(连续失败过多,已锁定 30 分钟)"
				return r
			}
		}
		return toResp(err)
	}
	_ = s.ResetFail(ctx, "activate", req.SourceIP)
	return Resp{OK: true, ParamKey: res.ParamKey, ParamKeyWrapped: res.Wrapped, ExpiresAt: res.ExpiresAt}
}

func (s *Server) handleVerify(ctx context.Context, env Envelope) Resp {
	c, err := s.Verify(ctx, env.Project, env.Auth)
	if err != nil {
		return toResp(err)
	}
	return Resp{OK: true, ExpiresAt: c.ExpiresAt}
}

func (s *Server) handleVerifyTask(ctx context.Context, env Envelope, st Strategy) Resp {
	// 先验授权码(状态机裁决),再解析 task_info:未持码者探测不到 schema 校验行为。
	c, err := s.Verify(ctx, env.Project, env.Auth)
	if err != nil {
		return toResp(err)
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
	row, err := s.GetParams(ctx, env.Project)
	if err != nil {
		return toResp(err)
	}
	params, err := st.GenerateParams(ti, row, env.Auth.CardKey)
	if err != nil {
		return toResp(err)
	}
	key, err := OpenWithMaster(s.MasterKey, c.ParamKeyEnc)
	if err != nil {
		log.Printf("cardkey: param_key 解封失败 card=%s: %v", MaskCard(c.PK), err)
		return errResp(CodeServerBusy, "服务端错误,请稍后重试")
	}
	defer ZeroizeBytes(key)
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
