package core

import (
	"context"
	"encoding/json"
)

// verifyAndResolveConfig 是 verify-task 的授权+配置解析。
// 原始 task_info 字节先进入设备签名验证，随后才解析 track；因此新增字段自动纳入既有签名。
func (s *Server) verifyAndResolveConfig(ctx context.Context, env Envelope, sourceIP string) (*resolvedConfig, error) {
	key, err := NormalizeCardKey(env.Auth.CardKey)
	if err != nil {
		return nil, cerr(CodeBadRequest, err.Error())
	}
	env.Auth.CardKey = key
	mh, err := NormalizeMachineHash(env.Auth.MachineHash)
	if err != nil {
		return nil, cerr(CodeBadRequest, err.Error())
	}
	env.Auth.MachineHash = mh
	if env.Action != "verify-task" {
		return nil, cerr(CodeBadRequest, "配置解析仅接受 verify-task")
	}
	if resp, limited := s.authorizeEnvelopeGates(ctx, env, sourceIP); limited {
		return nil, &codedError{code: resp.Code, msg: resp.Message}
	}
	c, err := s.verifyAction(ctx, env.Auth, "verify-task", env.TaskInfo)
	if err != nil {
		return nil, err
	}

	var ti map[string]any
	if len(env.TaskInfo) > 0 {
		if err := json.Unmarshal(env.TaskInfo, &ti); err != nil {
			return nil, cerr(CodeTaskInfoInvalid, "task_info 不是合法 JSON 对象")
		}
	}
	track, err := configTrackFromTaskInfo(ti)
	if err != nil {
		return nil, cerr(CodeTaskInfoInvalid, err.Error())
	}
	if err := ValidateTaskInfo(ti); err != nil {
		return nil, cerr(CodeTaskInfoInvalid, err.Error())
	}
	row, err := s.GetParamsForClient(ctx, clientVersionFrom(ti), track)
	if err != nil {
		return nil, err
	}
	clientParams, err := GenerateParams(ti, row, env.Auth.CardKey)
	if err != nil {
		return nil, err
	}
	return &resolvedConfig{
		Track: track, ParamVersion: row.Version,
		ClientParams: clientParams,
		ParamKeyEnc:  c.ParamKeyEnc, Principal: c.PK, ExpiresAt: c.ExpiresAt,
	}, nil
}
