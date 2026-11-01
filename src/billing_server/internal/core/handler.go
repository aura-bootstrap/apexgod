package core

import (
	"context"
	"encoding/json"
	"log"
)

// handler.go Function URL 统一入口。verify-task 与 generation_auth 共用
// 原始 task_info 验签、TS/nonce、卡/设备授权、track 选择与配置解析管线。

// Request 本地入口与 Lambda 入口共用的请求抽象。
type Request struct {
	Method     string
	Path       string
	Body       []byte
	SourceIP   string
	AuthHeader string
}

// HandleRequest 统一处理:返回业务响应(序列化由入口完成)。
func (s *Server) HandleRequest(ctx context.Context, req Request) Resp {
	if len(req.Path) >= 7 && req.Path[:7] == "/admin/" {
		return s.handleAdmin(ctx, req)
	}
	var env Envelope
	if err := json.Unmarshal(req.Body, &env); err != nil {
		return errResp(CodeBadRequest, "请求体不是合法 JSON 信封")
	}
	if env.Action == "development-v3" {
		return s.handleDevelopmentV3(ctx, env, req.SourceIP)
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
	if env.Action != "activate" && env.Action != "verify" && env.Action != "verify-task" && env.Action != "migrate-device" {
		return errResp(CodeBadRequest, "未知 action: "+env.Action)
	}

	if env.Action == "verify-task" {
		resolved, err := s.verifyAndResolveConfig(ctx, env, req.SourceIP)
		if err != nil {
			return toResp(err)
		}
		if resolved.Unchanged {
			return Resp{
				OK: true, ParamVersion: resolved.ParamVersion,
				ConfigTrack: resolved.Track, ContractVersion: resolved.ContractVersion,
				ExpiresAt: resolved.ExpiresAt,
			}
		}
		paramKey, err := OpenWithMaster(s.MasterKey, resolved.ParamKeyEnc)
		if err != nil {
			log.Printf("cardkey: param_key 解封失败 card=%s: %v", MaskCard(env.Auth.CardKey), err)
			return errResp(CodeServerBusy, "服务端错误,请稍后重试")
		}
		defer ZeroizeBytes(paramKey)
		aad, err := ParamAADForTrack(resolved.Track, env.Auth.CardKey, env.Auth.Nonce, resolved.ParamVersion)
		if err != nil {
			return toResp(err)
		}
		pack, err := PackParams(paramKey, resolved.ClientParams, aad)
		if err != nil {
			return errResp(CodeServerBusy, "服务端错误,请稍后重试")
		}
		return Resp{
			OK: true, ParamPack: pack, ParamVersion: resolved.ParamVersion,
			ConfigTrack: resolved.Track, ContractVersion: resolved.ContractVersion,
			ExpiresAt: resolved.ExpiresAt,
		}
	}

	if resp, limited := s.authorizeEnvelopeGates(ctx, env, req.SourceIP); limited {
		return resp
	}
	switch env.Action {
	case "activate":
		return s.handleActivate(ctx, env, req)
	case "verify":
		return s.handleVerify(ctx, env)
	default:
		return s.handleMigrateDevice(ctx, env)
	}
}

// authorizeEnvelopeGates 保持旧顺序:TS → 卡预读 → 限频 → nonce 烧写。
func (s *Server) authorizeEnvelopeGates(ctx context.Context, env Envelope, sourceIP string) (Resp, bool) {
	if err := s.CheckTS(env.Auth); err != nil {
		return toResp(err), true
	}
	pre, err := s.store.getCard(ctx, env.Auth.CardKey)
	if err != nil {
		return errResp(CodeServerBusy, "服务端繁忙,请稍后重试"), true
	}
	if pre == nil {
		return errResp(CodeCardNotFound, "授权码不存在,请核对后重试"), true
	}
	if r, limited := s.envelopeRateLimit(ctx, env.Action, env.Auth.CardKey, sourceIP); limited {
		return r, true
	}
	if err := s.CheckNonce(ctx, env.Auth); err != nil {
		return toResp(err), true
	}
	return Resp{}, false
}

// envelopeRateLimit 信封限频闸门。返回 (Resp, true) 表示被限/异常。
func (s *Server) envelopeRateLimit(ctx context.Context, action, key, ip string) (Resp, bool) {
	busy := func(err error) (Resp, bool) {
		log.Printf("cardkey: 限频存储异常 action=%s: %v", action, err)
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试"), true
	}
	switch action {
	case "activate":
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
	case "migrate-device":
		if n, err := s.Hit(ctx, "migrate-device", key+":"+ip, 60); err != nil {
			return busy(err)
		} else if n > 10 {
			return rateLimitedResp(60), true
		}
	case "verify":
		if n, err := s.Hit(ctx, "verify", key+":"+ip, 60); err != nil {
			return busy(err)
		} else if n > 120 {
			return rateLimitedResp(60), true
		}
	case "verify-task":
		if n, err := s.Hit(ctx, "verify-task", key+":"+ip, 60); err != nil {
			return busy(err)
		} else if n > 30 {
			return rateLimitedResp(60), true
		}
	case "development-v3-preauth":
		if n, err := s.Hit(ctx, "development-v3-preauth", ip, 60); err != nil {
			return busy(err)
		} else if n > 60 {
			return rateLimitedResp(60), true
		}
	case "development-v3":
		if n, err := s.Hit(ctx, "development-v3", key+":"+ip, 60); err != nil {
			return busy(err)
		} else if n > 30 {
			return rateLimitedResp(60), true
		}
	}
	return Resp{}, false
}

func (s *Server) handleActivate(ctx context.Context, env Envelope, req Request) Resp {
	res, err := s.Activate(ctx, env.Auth, "user")
	if err != nil {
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
	c, err := s.Verify(ctx, env.Auth)
	if err != nil {
		return toResp(err)
	}
	return Resp{OK: true, ExpiresAt: c.ExpiresAt}
}

func (s *Server) handleMigrateDevice(ctx context.Context, env Envelope) Resp {
	c, err := s.MigrateDevice(ctx, env.Auth, "user")
	if err != nil {
		return toResp(err)
	}
	return Resp{OK: true, ExpiresAt: c.ExpiresAt}
}

func errResp(code, msg string) Resp { return Resp{OK: false, Code: code, Message: msg} }

func toResp(err error) Resp {
	if ce, ok := err.(*codedError); ok {
		return Resp{OK: false, Code: ce.code, Message: ce.msg, ConfigTrack: ce.track}
	}
	log.Printf("cardkey: 内部错误: %v", err)
	return errResp(CodeServerBusy, "服务端繁忙,请稍后重试")
}

func toRespForTrack(err error, track ConfigTrack) Resp {
	resp := toResp(err)
	resp.ConfigTrack = track
	resp.ContractVersion = contractVersionForTrack(track)
	return resp
}

func contractVersionForTrack(track ConfigTrack) int {
	if track == ConfigTrackV3 {
		return V3ContractVersion
	}
	return 0
}

func rateLimitedResp(rem int64) Resp {
	return errResp(CodeRateLimited, "操作过于频繁,请 "+itoa(rem)+" 秒后重试")
}
