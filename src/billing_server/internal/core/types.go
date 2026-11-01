// Package core 授权码平台共用内核:信封/路由/状态机/加密/限频/审计/管理 API。
// 去 project 重构(remove-project-concept)后本服务为峰神单项目专用,不再有项目插件注册表;
// 参数生成逻辑塔缩为包级函数(见 params_gen.go)。
package core

import (
	"encoding/json"
	"strings"
)

// Envelope 客户端统一请求信封(activate / verify / verify-task)。
// Project 为历史多租户字段,去 project 重构后服务端一律忽略(仅保留 omitempty 兼容老客户端上行)。
type Envelope struct {
	Project  string          `json:"project,omitempty"`
	Action   string          `json:"action"`
	TaskInfo json.RawMessage `json:"task_info,omitempty"`
	Auth     Auth            `json:"auth"`
}

// HardwareFingerprint 是经客户端 SHA256 后上送的稳定硬件摘要。
type HardwareFingerprint struct {
	Type string `json:"type" dynamodbav:"type"`
	Hash string `json:"hash" dynamodbav:"hash"`
}

// Auth 鉴权与防重放段。nonce 随机 16 字节 base64;ts 为 Unix 秒。
// 旧字段保持不变；device_version=1 时启用 Ed25519 设备身份协议。
type Auth struct {
	CardKey     string `json:"card_key"`
	MachineHash string `json:"machine_hash"`
	TS          int64  `json:"ts"`
	Nonce       string `json:"nonce"`
	// Degraded 机器码降级标记(磁盘序列号采集失败,仅 MAC 派生);仅 activate 落库,运营可见性用
	Degraded bool `json:"degraded,omitempty"`
	// VMHint 客户端自检疑似虚拟机/虚拟网卡指纹;仅 activate 落库 + 审计,不强制拒绝
	VMHint bool `json:"vm_hint,omitempty"`
	// Proof 同机幂等重激活的持有证明:HMAC-SHA256(当前 param_key, reactivate|...)。
	// 仅 activate 用;已绑定卡无证明一律拒(不轮换),仅凭授权码+机器码无法夺号换 key。
	Proof string `json:"proof,omitempty"`

	DeviceVersion        int                   `json:"device_version,omitempty"`
	DeviceID             string                `json:"device_id,omitempty"`
	DevicePublicKey      string                `json:"device_public_key,omitempty"`
	HardwareFingerprints []HardwareFingerprint `json:"hardware_fingerprints,omitempty"`
	DeviceSignature      string                `json:"device_signature,omitempty"`
	MigrationProof       string                `json:"migration_proof,omitempty"`

	DevelopmentID        string `json:"development_id,omitempty"`
	DevelopmentSignature string `json:"development_signature,omitempty"`
}

// Resp 统一响应:成功 ok=true 带业务字段;失败 ok=false 带 code+中文 message。
type Resp struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`

	// activate / verify 成功字段
	ParamKey  string `json:"param_key,omitempty"` // base64,仅 activate 回传
	ExpiresAt int64  `json:"expires_at,omitempty"`
	// ParamKeyWrapped=true 表示 param_key 是用旧 param_key 封装的密文(同机幂等重激活),
	// 客户端须用本地旧 key 解封;false 为明文(新激活)。
	ParamKeyWrapped bool `json:"param_key_wrapped,omitempty"`

	// verify-task 成功字段
	ParamPack       *ParamPack  `json:"param_pack,omitempty"`
	ParamVersion    int64       `json:"param_version,omitempty"`
	ConfigTrack     ConfigTrack `json:"config_track,omitempty"`
	ContractVersion int         `json:"contract_version,omitempty"`

	Provider             Provider                `json:"provider,omitempty"`
	IsSet                bool                    `json:"is_set,omitempty"`
	MaskedKey            string                  `json:"masked_key,omitempty"`
	UpdatedAt            int64                   `json:"updated_at,omitempty"`
	ProviderSecretStatus *ProviderSecretStatuses `json:"provider_secret_status,omitempty"`
}

// ParamPack AES-256-GCM 参数包(字段全 base64)。
type ParamPack struct {
	V   int    `json:"v"` // 协议版本,当前 3
	IV  string `json:"iv"`
	CT  string `json:"ct"`
	Tag string `json:"tag"`
}

// 错误码(与 design.md 错误表一致)。
const (
	CodeCardNotFound            = "CARD_NOT_FOUND"
	CodeCardNotActivated        = "CARD_NOT_ACTIVATED" // 卡存在但未绑定(含解绑后):与卡号打错区分,客户端据此自愈清本地凭据
	CodeCardBanned              = "CARD_BANNED"
	CodeCardBoundOther          = "CARD_BOUND_OTHER"
	CodeCardExpired             = "CARD_EXPIRED"
	CodeReplay                  = "REPLAY"
	CodeTSSkew                  = "TS_SKEW"
	CodeRateLimited             = "RATE_LIMITED"
	CodeTaskInfoInvalid         = "TASK_INFO_INVALID"
	CodeUnauthorized            = "UNAUTHORIZED"
	CodeForbidden               = "FORBIDDEN" // 已认证但角色/权限不足(如 admin 碰账号管理、root 碰业务)
	CodeConflict                = "CONFLICT"  // 乐观锁版本冲突:数据已被他人修改,提示刷新后重试
	CodeServerBusy              = "SERVER_BUSY"
	CodeBadRequest              = "BAD_REQUEST"
	CodeNoParams                = "NO_PARAMS" // 参数库未配置,提示管理员先配参数
	CodeDeviceProofRequired     = "DEVICE_PROOF_REQUIRED"
	CodeDeviceProofInvalid      = "DEVICE_PROOF_INVALID"
	CodeHardwareUnavailable     = "HARDWARE_UNAVAILABLE"
	CodeHardwareMismatch        = "HARDWARE_MISMATCH"
	CodeDeviceMigrationConflict = "DEVICE_MIGRATION_CONFLICT"
)

// codedError 带错误码的服务端错误,handler 统一翻译为 Resp。
type codedError struct {
	code  string
	msg   string
	track ConfigTrack
}

func (e *codedError) Error() string { return e.code + ": " + e.msg }

func cerr(code, msg string) error { return &codedError{code: code, msg: msg} }

// 授权码保留前4后4脱敏(需求 13.4);机器码按用户拍板三处统一(两端前端 + 审计)
// 显示前 16 位分组明文 XXXX-XXXX-XXXX-XXXX,不打码。
func MaskCard(k string) string {
	if len(k) <= 9 {
		return "****"
	}
	return k[:4] + "..." + k[len(k)-4:]
}

// MachineLabel 机器码审计展示值:取前 16 位四位一分组明文,与两端前端同则、
// 不打码,便于与用户在授权卡上看到的串逐字核对。仅作用于审计 Detail 展示;
// 协议信封与存储仍为全长 64 位。不足 16 位按实际长度分组、末组可短。
func MachineLabel(h string) string {
	s := strings.ToUpper(strings.TrimSpace(h))
	if len(s) > 16 {
		s = s[:16]
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
