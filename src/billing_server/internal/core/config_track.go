package core

import (
	"encoding/json"
	"fmt"
)

// ConfigTrack 是配置的唯一命名空间标识。ParamPack.V 和客户端版本号都不参与选轨。
type ConfigTrack string

const (
	ConfigTrackV2 ConfigTrack = "v2"
	ConfigTrackV3 ConfigTrack = "v3"

	// V3ContractVersion 是截图模板生成链的配置及投影协议版本。
	V3ContractVersion = 2
	// V3ParamAADPrefix 在 legacy ParamAAD 前做域分离，防止跨轨重放密文。
	V3ParamAADPrefix = "fengshen-slicer:param:v3\x00"
)

// ConfigRef 以轨道内版本定位配置；param_version 不能脱离 track 使用。
type ConfigRef struct {
	Track           ConfigTrack `json:"track"`
	ParamVersion    int64       `json:"param_version"`
	ContractVersion int         `json:"contract_version"`
}

func validConfigTrack(track ConfigTrack) bool {
	return track == ConfigTrackV2 || track == ConfigTrackV3
}

// ParseConfigTrack 只接受精确的 v2/v3；兼容缺省由调用方显式处理。
func ParseConfigTrack(raw string) (ConfigTrack, error) {
	track := ConfigTrack(raw)
	if !validConfigTrack(track) {
		return "", cerr(CodeBadRequest, "config_track/track 须为 v2 或 v3")
	}
	return track, nil
}

func validateConfigTrack(track ConfigTrack) error {
	if !validConfigTrack(track) {
		return cerr(CodeBadRequest, "config_track 须为 v2 或 v3")
	}
	return nil
}

func configTrackFromTaskInfo(ti map[string]any) (ConfigTrack, error) {
	raw, present := ti["config_track"]
	if !present {
		return ConfigTrackV2, nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("task_info.config_track 须为 v2 或 v3 字符串")
	}
	track, err := ParseConfigTrack(text)
	if err != nil {
		return "", fmt.Errorf("task_info.config_track 非法")
	}
	return track, nil
}

// ParamAADForTrack 保留 V2 legacy AAD；V3 在相同 legacy 字节前增加域分隔。
func ParamAADForTrack(track ConfigTrack, cardKey, taskNonce string, paramVersion int64) (string, error) {
	if !validConfigTrack(track) {
		return "", cerr(CodeBadRequest, "config_track 非法")
	}
	legacy := ParamAAD(cardKey, taskNonce, paramVersion)
	if track == ConfigTrackV3 {
		return V3ParamAADPrefix + legacy, nil
	}
	return legacy, nil
}

const (
	CodeConfigStale           = "CONFIG_STALE"
	CodeTemplateInvalid       = "TEMPLATE_INVALID"
	CodeProviderNotConfigured = "PROVIDER_NOT_CONFIGURED"
)

type GenerationAuthPurpose string

const (
	GenerationAuthCreateJob   GenerationAuthPurpose = "create_job"
	GenerationAuthImageUpload GenerationAuthPurpose = "image_upload"
)

// GenerationAuthRequest 是 generation API 经 IAM invoke 发送的直连请求。
// SignedEnvelope 可为原始 JSON 对象或 JSON 字符串；task_info 在解码后仍保留原始字节。
type GenerationAuthRequest struct {
	SignedEnvelope      json.RawMessage       `json:"signed_envelope"`
	ConfigRef           ConfigRef             `json:"config_ref"`
	SourceIP            string                `json:"source_ip"`
	ClientVersion       string                `json:"client_version"`
	Purpose             GenerationAuthPurpose `json:"purpose"`
	TemplateID          string                `json:"template_id"`
	TemplateVersion     int64                 `json:"template_version"`
	Resolution          string                `json:"resolution,omitempty"`
	DurationSeconds     int                   `json:"duration_seconds,omitempty"`
	Ratio               string                `json:"ratio,omitempty"`
	DevelopmentTemplate *V3TextTemplate       `json:"development_template,omitempty"`
}

// GenerationAuthResponse 只暴露 principal、ConfigRef、server 策略和内部执行快照。
// 不包含 param_pack、param_key、master key、client 投影或上游认证材料。
type GenerationAuthResponse struct {
	OK           bool                 `json:"ok"`
	Code         string               `json:"code,omitempty"`
	Message      string               `json:"message,omitempty"`
	Principal    string               `json:"principal,omitempty"`
	ConfigRef    *ConfigRef           `json:"config_ref,omitempty"`
	ServerPolicy *V3ServerPolicy      `json:"server_policy_snapshot,omitempty"`
	Execution    *V3ExecutionSnapshot `json:"execution_snapshot,omitempty"`
	ExpiresAt    int64                `json:"expires_at,omitempty"`
}

// resolvedConfig 是 verify-task 与 generation_auth 共用的授权/配置解析结果。
type resolvedConfig struct {
	Track           ConfigTrack
	ParamVersion    int64
	ContractVersion int
	Unchanged       bool
	ClientParams    map[string]any
	ServerPolicy    V3ServerPolicy
	ParamKeyEnc     string
	GenerationDev   bool
	Principal       string
	ExpiresAt       int64
	DevelopmentID   string
}
