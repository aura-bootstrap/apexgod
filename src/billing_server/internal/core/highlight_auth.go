package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	redimo "github.com/aura-studio/redimo/v2"
)

type HighlightAuthPurpose string

const (
	HighlightAuthPolicyResolve HighlightAuthPurpose = "policy-resolve"
	HighlightAuthResolve       HighlightAuthPurpose = "resolve"
	HighlightAuthScore         HighlightAuthPurpose = "score"

	CodeHighlightUnauthorized = "HIGHLIGHT_UNAUTHORIZED"
	CodeHighlightQuota        = "HIGHLIGHT_QUOTA_EXCEEDED"

	highlightTaskDailyQuota   = int64(1000)
	highlightDeviceDailyQuota = int64(10000)
)

// HighlightUsage 是允许持久化的评分元数据白名单，不含提示词、台词、图片或上游正文。
type HighlightUsage struct {
	Provider           HighlightProvider `json:"provider"`
	Model              string            `json:"model"`
	Episode            int               `json:"episode,omitempty"`
	CandidateIndex     int               `json:"candidate_index"`
	CandidateID        string            `json:"candidate_id,omitempty"`
	Result             string            `json:"result"`
	DurationMS         int64             `json:"duration_ms"`
	Retries            int               `json:"retries"`
	ImageBytes         int64             `json:"image_bytes,omitempty"`
	InputTokens        int64             `json:"input_tokens,omitempty"`
	OutputTokens       int64             `json:"output_tokens,omitempty"`
	AnalysisChain      string            `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string            `json:"audio_feature_schema,omitempty"`
}

type HighlightAuthRequest struct {
	SignedEnvelope json.RawMessage      `json:"signed_envelope"`
	SourceIP       string               `json:"source_ip"`
	Purpose        HighlightAuthPurpose `json:"purpose"`
	TaskID         string               `json:"task_id"`
	RequestID      string               `json:"request_id,omitempty"`
	ConfigRef      *HighlightConfigRef  `json:"config_ref,omitempty"`
	Usage          *HighlightUsage      `json:"usage,omitempty"`
}

// HighlightExecutionSnapshot 仅在 IAM 内部 highlightauth 响应中使用，不下发用户客户端。
type HighlightExecutionSnapshot struct {
	Config          HighlightConfig    `json:"config"`
	ConfigRef       HighlightConfigRef `json:"config_ref"`
	SecretARN       string             `json:"secret_arn"`
	SecretVersionID string             `json:"secret_version_id"`
}

type HighlightAuthResponse struct {
	PolicyRef  *HighlightExportPolicyRef   `json:"policy_ref,omitempty"`
	Policy     *HighlightExportPolicy      `json:"policy,omitempty"`
	OK         bool                        `json:"ok"`
	Code       string                      `json:"code,omitempty"`
	Message    string                      `json:"message,omitempty"`
	Principal  string                      `json:"principal,omitempty"`
	DeviceID   string                      `json:"device_id,omitempty"`
	ConfigRef  *HighlightConfigRef         `json:"config_ref,omitempty"`
	Config     *HighlightConfig            `json:"config,omitempty"`
	Execution  *HighlightExecutionSnapshot `json:"execution_snapshot,omitempty"`
	ExpiresAt  int64                       `json:"expires_at,omitempty"`
	Idempotent bool                        `json:"idempotent,omitempty"`
}

type highlightRequestRecord struct {
	TaskID    string             `json:"task_id"`
	DeviceID  string             `json:"device_id"`
	RequestID string             `json:"request_id"`
	ConfigRef HighlightConfigRef `json:"config_ref"`
	Provider  HighlightProvider  `json:"provider"`
	Model     string             `json:"model"`
	Status    string             `json:"status"`
	Usage     *HighlightUsage    `json:"usage,omitempty"`
	CreatedAt int64              `json:"created_at"`
	UpdatedAt int64              `json:"updated_at"`
}

func (s *Server) ResolveHighlightExecution(ctx context.Context, ref *HighlightConfigRef) (*HighlightExecutionSnapshot, error) {
	var version *highlightConfigStored
	var actualRef HighlightConfigRef
	var secret *highlightSecretRevision
	if ref == nil {
		current, found, err := s.store.getHighlightCurrent(ctx)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, cerr(HighlightConfigNotFound, "高光当前配置尚未设置")
		}
		stored, found, err := s.store.getHighlightVersion(ctx, current.Version)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, cerr(HighlightConfigNotFound, "高光当前配置版本不存在")
		}
		if current.SHA256 != stored.SHA256 {
			return nil, cerr(HighlightConfigChanged, "高光当前配置哈希不匹配")
		}
		version = stored
		cfg, err := decodeStoredHighlightConfig(stored.Config, stored.SHA256)
		if err != nil {
			return nil, cerr(HighlightConfigChanged, "高光配置内容无效")
		}
		secret, err = s.highlightCurrentSecret(ctx, cfg.Provider)
		if err != nil {
			return nil, err
		}
		actualRef = HighlightConfigRef{Track: HighlightTrackTraditional, Version: stored.Version, SHA256: stored.SHA256, SecretRevision: secret.Revision}
	} else {
		if err := ref.Validate(); err != nil {
			return nil, cerr(CodeBadRequest, "HighlightConfigRef 非法: "+err.Error())
		}
		stored, found, err := s.store.getHighlightVersion(ctx, ref.Version)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, cerr(HighlightConfigNotFound, "高光配置版本不存在")
		}
		if stored.SHA256 != ref.SHA256 {
			return nil, cerr(HighlightConfigChanged, "高光配置哈希不匹配")
		}
		version = stored
		cfg, err := decodeStoredHighlightConfig(stored.Config, stored.SHA256)
		if err != nil {
			return nil, cerr(HighlightConfigChanged, "高光配置内容无效")
		}
		secret, err = s.highlightExactSecret(ctx, cfg.Provider, ref.SecretRevision)
		if err != nil {
			return nil, err
		}
		actualRef = *ref
	}
	cfg, err := decodeStoredHighlightConfig(version.Config, version.SHA256)
	if err != nil {
		return nil, cerr(HighlightConfigChanged, "高光配置内容无效")
	}
	_, canonicalHash, err := CanonicalHighlightConfig(cfg)
	if err != nil || canonicalHash != version.SHA256 {
		return nil, cerr(HighlightConfigChanged, "高光配置内容哈希不匹配")
	}
	return &HighlightExecutionSnapshot{
		Config: cfg, ConfigRef: actualRef,
		SecretARN: secret.SecretARN, SecretVersionID: secret.SecretVersionID,
	}, nil
}

func (s *Server) AuthorizeHighlight(ctx context.Context, req HighlightAuthRequest) HighlightAuthResponse {
	env, err := decodeGenerationEnvelope(req.SignedEnvelope)
	if err != nil {
		return highlightAuthError(err)
	}
	req.SourceIP = strings.TrimSpace(req.SourceIP)
	if req.SourceIP == "" {
		return highlightAuthError(cerr(CodeBadRequest, "source_ip 必填"))
	}
	if req.Purpose != HighlightAuthResolve && req.Purpose != HighlightAuthScore && req.Purpose != HighlightAuthPolicyResolve {
		return highlightAuthError(cerr(CodeBadRequest, "highlightauth purpose 须为 resolve、score 或 policy-resolve"))
	}
	if !highlightIDPattern.MatchString(req.TaskID) {
		return highlightAuthError(cerr(CodeBadRequest, "task_id 非法"))
	}
	if req.Purpose == HighlightAuthScore && !highlightIDPattern.MatchString(req.RequestID) {
		return highlightAuthError(cerr(CodeBadRequest, "score request_id 非法"))
	}
	if req.Purpose == HighlightAuthPolicyResolve && req.ConfigRef != nil {
		return highlightAuthError(cerr(CodeBadRequest, "policy-resolve 不接受云配置引用"))
	}
	if (req.Purpose == HighlightAuthResolve || req.Purpose == HighlightAuthPolicyResolve) && (req.RequestID != "" || req.Usage != nil) {
		return highlightAuthError(cerr(CodeBadRequest, "resolve 不得携带 request_id 或 usage"))
	}
	if req.Purpose == HighlightAuthScore && req.ConfigRef == nil {
		return highlightAuthError(cerr(CodeBadRequest, "score 必须携带 HighlightConfigRef"))
	}
	key, err := NormalizeCardKey(env.Auth.CardKey)
	if err != nil {
		return highlightAuthError(cerr(CodeHighlightUnauthorized, "设备授权无效"))
	}
	machineHash, err := NormalizeMachineHash(env.Auth.MachineHash)
	if err != nil {
		return highlightAuthError(cerr(CodeHighlightUnauthorized, "设备授权无效"))
	}
	env.Auth.CardKey, env.Auth.MachineHash = key, machineHash
	if env.Action != "verify-task" {
		return highlightAuthError(cerr(CodeHighlightUnauthorized, "高光授权仅接受 verify-task 信封"))
	}
	if resp, limited := s.authorizeEnvelopeGates(ctx, env, req.SourceIP); limited {
		return HighlightAuthResponse{OK: false, Code: resp.Code, Message: resp.Message}
	}
	card, err := s.verifyAction(ctx, env.Auth, "verify-task", env.TaskInfo)
	if err != nil {
		return highlightAuthError(&codedError{code: CodeHighlightUnauthorized, msg: "高光设备授权失败"})
	}
	if card.DeviceVersion < 1 || !highlightIDPattern.MatchString(card.DeviceID) {
		return highlightAuthError(cerr(CodeHighlightUnauthorized, "高光授权要求已绑定签名设备"))
	}
	var taskInfo map[string]any
	if err := json.Unmarshal(env.TaskInfo, &taskInfo); err != nil {
		return highlightAuthError(cerr(CodeTaskInfoInvalid, "task_info 不是合法 JSON 对象"))
	}
	track, err := configTrackFromTaskInfo(taskInfo)
	if err != nil || track != ConfigTrackV2 {
		return highlightAuthError(cerr(CodeHighlightUnauthorized, "高光授权仅接受传统配置轨道"))
	}
	if err := ValidateTaskInfo(taskInfo); err != nil {
		return highlightAuthError(cerr(CodeTaskInfoInvalid, err.Error()))
	}
	mode, _ := taskInfo["task_mode"].(string)
	if mode != "highlight" {
		return highlightAuthError(cerr(CodeHighlightUnauthorized, "task_info.task_mode 须为 highlight"))
	}
	if err := highlightSignedID(taskInfo, "task_id", req.TaskID); err != nil {
		return highlightAuthError(err)
	}
	if req.Purpose == HighlightAuthScore {
		if err := highlightSignedID(taskInfo, "request_id", req.RequestID); err != nil {
			return highlightAuthError(err)
		}
	}
	if req.Purpose == HighlightAuthPolicyResolve {
		version, err := s.GetHighlightExportPolicy(ctx, 0)
		if err != nil {
			return highlightAuthError(err)
		}
		return HighlightAuthResponse{OK: true, Principal: card.PK, DeviceID: card.DeviceID, ExpiresAt: card.ExpiresAt,
			Policy: &version.Policy, PolicyRef: &HighlightExportPolicyRef{Kind: "highlight_export", Version: version.Version, SHA256: version.SHA256}}
	}
	execution, err := s.ResolveHighlightExecution(ctx, req.ConfigRef)
	if err != nil {
		return highlightAuthError(err)
	}
	response := HighlightAuthResponse{
		OK: true, Principal: card.PK, DeviceID: card.DeviceID,
		ConfigRef: &execution.ConfigRef, Config: &execution.Config,
		Execution: execution, ExpiresAt: card.ExpiresAt,
	}
	if req.Purpose == HighlightAuthScore {
		if req.Usage != nil {
			if err := validateHighlightUsageExecution(*req.Usage, execution.Config); err != nil {
				return highlightAuthError(err)
			}
		}
		idempotent, err := s.authorizeHighlightScore(ctx, card, req, *execution)
		if err != nil {
			return highlightAuthError(err)
		}
		response.Idempotent = idempotent
		if req.Usage != nil {
			if err := s.RecordHighlightUsage(ctx, req.TaskID, card.DeviceID, req.RequestID, *req.Usage); err != nil {
				return highlightAuthError(err)
			}
		}
	}
	return response
}

func highlightSignedID(taskInfo map[string]any, field, expected string) error {
	signed, ok := taskInfo[field].(string)
	if !ok || signed == "" || signed != expected {
		return cerr(CodeHighlightUnauthorized, field+" 必须与已签名 task_info 一致")
	}
	return nil
}

func highlightRequestKey(taskID, deviceID, requestID string) string {
	digest := sha256.Sum256([]byte(taskID + "\x00" + deviceID + "\x00" + requestID))
	return keyHighlightRequest + hex.EncodeToString(digest[:])
}

func highlightQuotaKey(scope, id, day string) string {
	digest := sha256.Sum256([]byte(id))
	return keyHighlightQuota + scope + ":" + day + ":" + hex.EncodeToString(digest[:16])
}

func (s *Server) authorizeHighlightScore(ctx context.Context, card *Card, req HighlightAuthRequest, execution HighlightExecutionSnapshot) (bool, error) {
	ref := execution.ConfigRef
	key := highlightRequestKey(req.TaskID, card.DeviceID, req.RequestID)
	value, err := s.store.cli.WithContext(ctx).GET(key)
	if err != nil {
		return false, err
	}
	now := s.Now().Unix()
	if !value.Empty() {
		var record highlightRequestRecord
		if err := json.Unmarshal([]byte(value.String()), &record); err != nil {
			return false, err
		}
		if record.TaskID != req.TaskID || record.DeviceID != card.DeviceID || record.RequestID != req.RequestID || !record.ConfigRef.Equal(ref) {
			return false, cerr(CodeConflict, "高光 request_id 已绑定其他任务、设备或配置")
		}
		if record.Status == "quota_exceeded" {
			return false, cerr(CodeHighlightQuota, "高光评分配额已用尽")
		}
		return true, nil
	}
	record := highlightRequestRecord{
		TaskID: req.TaskID, DeviceID: card.DeviceID, RequestID: req.RequestID,
		ConfigRef: ref, Provider: execution.Config.Provider, Model: execution.Config.Model,
		Status: "authorized", CreatedAt: now, UpdatedAt: now,
	}
	created, err := s.store.cli.WithContext(ctx).SET(key, mustMarshal(record), redimo.IfNotExists)
	if err != nil {
		return false, err
	}
	if !created {
		return false, cerr(CodeConflict, "高光评分请求并发冲突,请重试")
	}
	day := s.Now().UTC().Format("20060102")
	if err := s.incrementHighlightQuota(ctx, "task", req.TaskID, day, highlightTaskDailyQuota); err != nil {
		_ = s.markHighlightQuotaExceeded(ctx, key, record)
		return false, err
	}
	if err := s.incrementHighlightQuota(ctx, "device", card.DeviceID, day, highlightDeviceDailyQuota); err != nil {
		_ = s.markHighlightQuotaExceeded(ctx, key, record)
		return false, err
	}
	return false, nil
}

func (s *Server) incrementHighlightQuota(ctx context.Context, scope, id, day string, limit int64) error {
	key := highlightQuotaKey(scope, id, day)
	count, err := s.store.cli.WithContext(ctx).INCR(key)
	if err != nil {
		return err
	}
	if count == 1 {
		now := s.Now().Unix()
		if _, err := s.store.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, now); err != nil {
			return err
		}
		if _, err := s.store.cli.WithContext(ctx).SetExpire(key, now+3*86400); err != nil {
			return err
		}
	}
	if count > limit {
		return cerr(CodeHighlightQuota, "高光评分配额已用尽")
	}
	return nil
}

func (s *Server) markHighlightQuotaExceeded(ctx context.Context, key string, record highlightRequestRecord) error {
	record.Status = "quota_exceeded"
	record.UpdatedAt = s.Now().Unix()
	_, err := s.store.cli.WithContext(ctx).SET(key, mustMarshal(record))
	return err
}

func (s *Server) RecordHighlightUsage(ctx context.Context, taskID, deviceID, requestID string, usage HighlightUsage) error {
	if !highlightIDPattern.MatchString(taskID) || !highlightIDPattern.MatchString(deviceID) || !highlightIDPattern.MatchString(requestID) {
		return cerr(CodeBadRequest, "高光用量关联 ID 非法")
	}
	if err := validateHighlightUsage(usage); err != nil {
		return err
	}
	key := highlightRequestKey(taskID, deviceID, requestID)
	value, err := s.store.cli.WithContext(ctx).GET(key)
	if err != nil {
		return err
	}
	if value.Empty() {
		return cerr(HighlightConfigNotFound, "高光评分请求不存在")
	}
	var record highlightRequestRecord
	if err := json.Unmarshal([]byte(value.String()), &record); err != nil {
		return err
	}
	if record.TaskID != taskID || record.DeviceID != deviceID || record.RequestID != requestID {
		return cerr(CodeConflict, "高光用量关联不匹配")
	}
	if usage.Provider != record.Provider || usage.Model != record.Model {
		return cerr(CodeBadRequest, "高光用量 Provider/model 与授权配置不一致")
	}
	if record.Usage != nil {
		return nil
	}
	record.Usage = &usage
	record.UpdatedAt = s.Now().Unix()
	if _, err := s.store.cli.WithContext(ctx).SET(key, mustMarshal(record)); err != nil {
		return err
	}
	s.appendAuditLog(ctx, auditHighlightUsage+taskID, auditEntry{
		Actor: deviceID, Action: "highlight_score", CardKey: auditHighlightUsage + taskID,
		Detail: highlightUsageAuditDetail(taskID, deviceID, requestID, record.ConfigRef, usage),
	})
	return nil
}

func highlightUsageAuditDetail(taskID, deviceID, requestID string, ref HighlightConfigRef, usage HighlightUsage) string {
	detail := "task_id=" + taskID + " device_id=" + deviceID + " request_id=" + requestID +
		" track=traditional config_version=" + strconv.FormatInt(ref.Version, 10) +
		" config_sha256=" + ref.SHA256 + " secret_revision=" + ref.SecretRevision +
		" provider=" + string(usage.Provider) + " model=" + usage.Model +
		" candidate_index=" + strconv.Itoa(usage.CandidateIndex) + " result=" + usage.Result +
		" duration_ms=" + strconv.FormatInt(usage.DurationMS, 10) + " retries=" + strconv.Itoa(usage.Retries) +
		" image_bytes=" + strconv.FormatInt(usage.ImageBytes, 10) +
		" input_tokens=" + strconv.FormatInt(usage.InputTokens, 10) + " output_tokens=" + strconv.FormatInt(usage.OutputTokens, 10)
	if usage.AnalysisChain != "" {
		detail += " analysis_chain=" + usage.AnalysisChain + " audio_feature_schema=" + usage.AudioFeatureSchema
	}
	return detail
}

func validateHighlightUsageExecution(usage HighlightUsage, config HighlightConfig) error {
	switch config.AnalysisChain {
	case HighlightAnalysisChainAudioTextV1:
		if usage.AnalysisChain != HighlightAnalysisChainAudioTextV1 || usage.AudioFeatureSchema != config.AudioFeatureSchema || usage.ImageBytes != 0 {
			return cerr(CodeBadRequest, "高光音频文本用量链/schema/image_bytes 与固定配置不一致")
		}
	case HighlightAnalysisChainLegacyContactSheetV1:
		if usage.AnalysisChain != "" || usage.AudioFeatureSchema != "" {
			return cerr(CodeBadRequest, "legacy 高光用量不得包含音频文本元数据")
		}
	default:
		return cerr(CodeBadRequest, "高光用量固定配置分析链非法")
	}
	return nil
}

func validateHighlightUsage(usage HighlightUsage) error {
	if !validHighlightProvider(usage.Provider) {
		return cerr(CodeBadRequest, "高光用量 provider 非法")
	}
	if !highlightModelPattern.MatchString(usage.Model) {
		return cerr(CodeBadRequest, "高光用量 model 非法")
	}
	if usage.Episode < 0 || usage.Episode > 9999 || usage.CandidateIndex < 0 || usage.CandidateIndex > 1000000 {
		return cerr(CodeBadRequest, "高光用量候选标识越界")
	}
	if usage.CandidateID != "" && !highlightIDPattern.MatchString(usage.CandidateID) {
		return cerr(CodeBadRequest, "高光用量 candidate_id 非法")
	}
	if !highlightIDPattern.MatchString(usage.Result) {
		return cerr(CodeBadRequest, "高光用量 result 非法")
	}
	if usage.DurationMS < 0 || usage.DurationMS > 3600000 || usage.Retries < 0 || usage.Retries > 10 ||
		usage.ImageBytes < 0 || usage.ImageBytes > 2*1024*1024 || usage.InputTokens < 0 || usage.OutputTokens < 0 {
		return cerr(CodeBadRequest, "高光用量数值越界")
	}
	switch usage.AnalysisChain {
	case "":
		if usage.AudioFeatureSchema != "" {
			return cerr(CodeBadRequest, "高光用量 audio_feature_schema 不得脱离 analysis_chain")
		}
	case HighlightAnalysisChainAudioTextV1:
		if usage.AudioFeatureSchema != HighlightAudioFeatureSchemaV1 || usage.ImageBytes != 0 {
			return cerr(CodeBadRequest, "高光音频文本用量 schema/image_bytes 非法")
		}
	default:
		return cerr(CodeBadRequest, "高光用量 analysis_chain 非法")
	}
	return nil
}

func highlightAuthError(err error) HighlightAuthResponse {
	resp := toResp(err)
	return HighlightAuthResponse{OK: false, Code: resp.Code, Message: resp.Message}
}
