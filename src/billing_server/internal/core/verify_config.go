package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// verifyAndResolveConfig 是公共 verify-task 与内部 generation_auth 共用的授权+配置解析。
// 原始 task_info 字节先进入设备签名验证，随后才解析 track/contract；因此新增字段自动纳入既有签名。
func (s *Server) verifyAndResolveConfig(ctx context.Context, env Envelope, sourceIP string) (*resolvedConfig, error) {
	return s.verifyAndResolveConfigForClient(ctx, env, sourceIP, "")
}

// verifyAndResolveConfigForClient 在 generation_auth 场景额外核对未签名的 client_version
// 与已签名 task_info.ver 一致，防止调用方用外部字段绕过版本锁路由。
func (s *Server) verifyAndResolveConfigForClient(ctx context.Context, env Envelope, sourceIP, requiredClientVersion string) (*resolvedConfig, error) {
	development := env.Action == "development-v3"
	var developmentID, principal, paramKeyEnc string
	var generationDev bool
	var expiresAt int64
	if development {
		var err error
		developmentID, expiresAt, err = s.authorizeDevelopmentV3(ctx, env, sourceIP)
		if err != nil {
			return nil, err
		}
		principal = "dev:" + developmentID
		generationDev = true
	} else {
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
		principal, paramKeyEnc, generationDev, expiresAt = c.PK, c.ParamKeyEnc, c.GenerationDev, c.ExpiresAt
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
	if development && track != ConfigTrackV3 {
		return nil, cerr(CodeForbidden, "开发凭证仅接受 V3 配置轨道")
	}
	if requiredClientVersion != "" {
		signedVersion, ok := ti["ver"].(string)
		if !ok || strings.TrimSpace(signedVersion) != requiredClientVersion {
			return nil, cerr(CodeTaskInfoInvalid, "client_version 必须与已签名 task_info.ver 一致")
		}
	}

	var paramVersion int64
	var contractVersion int
	var unchanged bool
	var clientParams map[string]any
	var serverPolicy V3ServerPolicy
	switch track {
	case ConfigTrackV2:
		if err := ValidateTaskInfo(ti); err != nil {
			return nil, cerr(CodeTaskInfoInvalid, err.Error())
		}
		row, err := s.GetParamsForClient(ctx, clientVersionFrom(ti), track)
		if err != nil {
			return nil, err
		}
		clientParams, err = GenerateParams(ti, row, env.Auth.CardKey)
		if err != nil {
			return nil, err
		}
		paramVersion = row.Version
	case ConfigTrackV3:
		if err := validateV3TaskInfo(ti); err != nil {
			return nil, cerr(CodeTaskInfoInvalid, err.Error())
		}
		row, err := s.GetParamsForClient(ctx, clientVersionFrom(ti), track)
		if err != nil {
			return nil, err
		}
		gen, present, err := generationDomainPayload(row.Payload)
		if err != nil {
			return nil, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
		}
		if !present {
			return nil, &codedError{code: CodeNoParams, msg: "V3 锁定配置快照不可用,请重建锁定线", track: ConfigTrackV3}
		}
		row = &ParamsRow{Version: row.Version, Payload: gen}
		paramVersion = row.Version
		contractVersion = V3ContractVersion
		if rawBase, present := ti["base_param_version"]; present {
			base, _ := positiveInt64(rawBase)
			unchanged = base == row.Version
		}
		templateQuery, _ := ti["template_query"].(string)
		templateID, _ := ti["template_id"].(string)
		if templateQuery == "" {
			clientParams, err = V3ClientParams(row)
		} else {
			clientParams, err = V3ClientTemplateParams(row, templateQuery, templateID)
		}
		if err != nil {
			return nil, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
		}
		if templateQuery == "" {
			runtimeRow, err := s.v3RowWithSystem(ctx, row)
			if err != nil {
				return nil, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
			}
			serverPolicy, err = V3ServerPolicyForRow(runtimeRow)
			if err != nil {
				return nil, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
			}
		}
	default:
		return nil, cerr(CodeBadRequest, "config_track 非法")
	}
	return &resolvedConfig{
		Track: track, ParamVersion: paramVersion, ContractVersion: contractVersion, Unchanged: unchanged,
		ClientParams: clientParams, ServerPolicy: serverPolicy,
		ParamKeyEnc: paramKeyEnc, GenerationDev: generationDev, Principal: principal, ExpiresAt: expiresAt,
		DevelopmentID: developmentID,
	}, nil
}

func validateV3TaskInfo(ti map[string]any) error {
	if ti == nil {
		return fmt.Errorf("task_info 缺失")
	}
	rawTrack, ok := ti["config_track"]
	if !ok {
		return fmt.Errorf("V3 请求必须显式携带 config_track")
	}
	track, ok := rawTrack.(string)
	if !ok || track != string(ConfigTrackV3) {
		return fmt.Errorf("V3 请求 config_track 须为 v3")
	}
	rawContract, ok := ti["contract_version"]
	if !ok {
		return fmt.Errorf("V3 请求必须携带 contract_version")
	}
	contract, ok := rawContract.(float64)
	if !ok || contract != V3ContractVersion {
		return fmt.Errorf("V3 contract_version 须为 %d", V3ContractVersion)
	}
	ver, ok := ti["ver"].(string)
	if !ok || strings.TrimSpace(ver) == "" {
		return fmt.Errorf("V3 请求必须携带非空 task_info.ver 字符串")
	}
	if rawBase, present := ti["base_param_version"]; present {
		if _, ok := positiveInt64(rawBase); !ok {
			return fmt.Errorf("V3 base_param_version 须为正整数")
		}
	}
	templateQuery := ""
	if rawQuery, present := ti["template_query"]; present {
		var ok bool
		templateQuery, ok = rawQuery.(string)
		if !ok {
			return fmt.Errorf("V3 template_query 须为字符串")
		}
	}
	templateID := ""
	if rawID, present := ti["template_id"]; present {
		var ok bool
		templateID, ok = rawID.(string)
		if !ok {
			return fmt.Errorf("V3 template_id 须为字符串")
		}
	}
	return validateV3TemplateQuery(templateQuery, templateID)
}

// AuthorizeGeneration 复用 verify-task 的授权/TS/nonce/配置解析，并核对 ConfigRef。
// generation_auth 只返回 principal/server policy/内部执行快照/expiresAt，不返回参数包或 Key 明文。
func (s *Server) AuthorizeGeneration(ctx context.Context, req GenerationAuthRequest) GenerationAuthResponse {
	env, err := decodeGenerationEnvelope(req.SignedEnvelope)
	if err != nil {
		return generationAuthError(err)
	}
	if req.SourceIP = strings.TrimSpace(req.SourceIP); req.SourceIP == "" {
		return generationAuthError(cerr(CodeBadRequest, "source_ip 必填"))
	}
	if req.ClientVersion = strings.TrimSpace(req.ClientVersion); req.ClientVersion == "" {
		return generationAuthError(cerr(CodeBadRequest, "client_version 必填"))
	}
	if req.ConfigRef.Track != ConfigTrackV3 {
		return generationAuthError(cerr(CodeForbidden, "generation_auth 仅接受 V3 配置轨道"))
	}
	if req.ConfigRef.ContractVersion != V3ContractVersion || req.ConfigRef.ParamVersion < 1 {
		return generationAuthError(cerr(CodeBadRequest, fmt.Sprintf("ConfigRef 须包含 V3 正整数 param_version 和 contract_version=%d", V3ContractVersion)))
	}
	switch req.Purpose {
	case GenerationAuthCreateJob:
		if !v3TemplateIDPattern.MatchString(req.TemplateID) || req.TemplateVersion < 1 {
			return generationAuthError(cerr(CodeTemplateInvalid, "模板 ID 或版本非法"))
		}
		if !v3GenerationResolutionAllowed(req.Resolution) || req.DurationSeconds < 4 || req.DurationSeconds > 30 ||
			!v3GenerationRatioAllowed(req.Ratio) {
			return generationAuthError(cerr(CodeBadRequest, "创建任务授权必须携带合法生成分辨率、时长和画面比例"))
		}
	case GenerationAuthImageUpload:
		if req.TemplateID != "" || req.TemplateVersion != 0 || req.DevelopmentTemplate != nil {
			return generationAuthError(cerr(CodeBadRequest, "图片上传授权不得携带模板"))
		}
		if req.Resolution != "" || req.DurationSeconds != 0 || req.Ratio != "" {
			return generationAuthError(cerr(CodeBadRequest, "图片上传授权不得携带生成参数"))
		}
	default:
		return generationAuthError(cerr(CodeBadRequest, "generation_auth purpose 非法"))
	}
	resolved, err := s.verifyAndResolveConfigForClient(ctx, env, req.SourceIP, req.ClientVersion)
	if err != nil {
		return generationAuthError(err)
	}
	if resolved.Track != ConfigTrackV3 {
		return generationAuthError(cerr(CodeForbidden, "generation_auth 仅接受 V3 配置轨道"))
	}
	if req.DevelopmentTemplate != nil && !resolved.GenerationDev {
		return generationAuthError(cerr(CodeForbidden, "当前授权码没有开发生成资格"))
	}
	if req.ConfigRef.ParamVersion != resolved.ParamVersion || req.ConfigRef.ContractVersion != resolved.ContractVersion {
		return generationAuthError(&codedError{code: CodeConfigStale, msg: "配置引用已过期,请重新获取 V3 配置", track: ConfigTrackV3})
	}
	actualRef := ConfigRef{Track: resolved.Track, ParamVersion: resolved.ParamVersion, ContractVersion: resolved.ContractVersion}
	if req.Purpose == GenerationAuthImageUpload {
		policy := resolved.ServerPolicy
		return GenerationAuthResponse{
			OK: true, Principal: resolved.Principal, ConfigRef: &actualRef,
			ServerPolicy: &policy, ExpiresAt: resolved.ExpiresAt,
		}
	}
	row, err := s.v3RowForVersion(ctx, resolved.ParamVersion)
	if err != nil {
		return generationAuthError(err)
	}
	row, err = s.v3RowWithSystem(ctx, row)
	if err != nil {
		return generationAuthError(cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error()))
	}
	var execution V3ExecutionSnapshot
	if req.DevelopmentTemplate != nil {
		if req.DevelopmentTemplate.ID != req.TemplateID || req.DevelopmentTemplate.Version != req.TemplateVersion {
			return generationAuthError(cerr(CodeTemplateInvalid, "开发模板与生成输入的模板 ID 或版本不一致"))
		}
		if err := validateDevelopmentV3Template(*req.DevelopmentTemplate); err != nil {
			return generationAuthError(cerr(CodeTemplateInvalid, "开发模板校验失败: "+err.Error()))
		}
		execution, err = v3ExecutionSnapshotForDevelopmentRow(row, *req.DevelopmentTemplate)
	} else {
		execution, err = v3ExecutionSnapshotForRow(row, req.TemplateID, req.TemplateVersion)
	}
	if err != nil {
		return generationAuthError(err)
	}
	policy, err := V3ServerPolicyForGeneration(row, req.Resolution, req.DurationSeconds, req.Ratio)
	if err != nil {
		return generationAuthError(err)
	}
	execution.DeepSeek.SecretARN, err = s.providerExecutionSecretARN(ctx, ProviderDeepSeek)
	if err != nil {
		return generationAuthError(err)
	}
	execution.MiniMax.SecretARN, err = s.providerExecutionSecretARN(ctx, ProviderMiniMax)
	if err != nil {
		return generationAuthError(err)
	}
	return GenerationAuthResponse{
		OK: true, Principal: resolved.Principal, ConfigRef: &actualRef,
		ServerPolicy: &policy, Execution: &execution, ExpiresAt: resolved.ExpiresAt,
	}
}

// decodeGenerationEnvelope 只接受 signed_envelope 一个信封来源，且支持 JSON 对象/字符串两种直连载荷。
func decodeGenerationEnvelope(raw json.RawMessage) (Envelope, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return Envelope{}, cerr(CodeBadRequest, "signed_envelope 必填")
	}
	if raw[0] == '"' {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return Envelope{}, cerr(CodeBadRequest, "signed_envelope JSON 字符串非法")
		}
		raw = bytes.TrimSpace([]byte(encoded))
	}
	if len(raw) == 0 || raw[0] != '{' {
		return Envelope{}, cerr(CodeBadRequest, "signed_envelope 须为 JSON 对象")
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, cerr(CodeBadRequest, "signed_envelope 不是合法 JSON 信封")
	}
	return env, nil
}

func generationAuthError(err error) GenerationAuthResponse {
	resp := toResp(err)
	return GenerationAuthResponse{OK: false, Code: resp.Code, Message: resp.Message, ConfigRef: nil}
}
