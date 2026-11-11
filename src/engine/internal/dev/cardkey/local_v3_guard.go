package cardkey

// 开发版本地 V3 授权面(spec 需求 5、附录 B;tasks T4.05/T4.09;设计决策 #3)。
//
// 用户版的 V3Config 由服务端 development-v3/verify-task 下发、生成信封经远端校验;开发版
// 反转此链路,做到全本地:
//   - FetchV3:从数据根 generation-config.json 投影 V3Config(生成允许范围 + UI),无任何
//     服务端往返;参数版本取本地单调 Version,充当 V3ConfigRef.ParamVersion。
//   - GenerationEnvelope:复用与远端同构的本地 HMAC 开发凭证签名(developmentV3Proof),
//     产出 action=development-v3 的信封,交本地生成服务(devlocal)验签——不做 checkServer
//     (无远端服务地址/https 门禁),开发版离线可签。
//
// LocalV3Guard 满足 v3engine.Guard(FetchV3/GenerationEnvelope),直接作为引擎 Guard 使用;
// 开发版不缓存或拉取远端配置。

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// developmentV3Proof 本地 development-v3 信封的 HMAC-SHA256 持有证明
// (与远端同构:installationID/ts/nonce/taskInfo 绑定,供本地生成服务验签)。
func developmentV3Proof(key []byte, installationID string, ts int64, nonce string, taskInfo json.RawMessage) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "development-v3\x00%s\x00%d\x00%s\x00", installationID, ts, nonce)
	_, _ = mac.Write(taskInfo)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// LocalV3Guard 开发版本地生成授权面(替代远端 DevelopmentGuard)。
// ExeDir 为引擎数据根(generation-config.json / device_identity.json 同根);
// key 为 32 字节开发生成凭证(空=未配置,可只读生成参数,但不可签名信封)。
type LocalV3Guard struct {
	ExeDir string
	key    []byte
}

// decodeDevelopmentKey 解析开发生成凭证:base64(32 字节) 或 32 字节原文;
// 空串返回 (nil, nil) 表示未配置(非 internal 构建)。
func decodeDevelopmentKey(encodedKey string) ([]byte, error) {
	if encodedKey == "" {
		return nil, nil
	}
	if key, err := base64.StdEncoding.DecodeString(encodedKey); err == nil && len(key) == 32 {
		return key, nil
	}
	if len(encodedKey) != 32 {
		return nil, errors.New("开发生成凭证须为 32 字节原文或 base64(32 字节)")
	}
	return []byte(encodedKey), nil
}

// NewLocalV3Guard 构造本地授权面;encodedKey 为 32 字节开发凭证原文或其 base64。
func NewLocalV3Guard(exeDir, encodedKey string) (*LocalV3Guard, error) {
	key, err := decodeDevelopmentKey(encodedKey)
	if err != nil {
		return nil, err
	}
	return &LocalV3Guard{ExeDir: exeDir, key: key}, nil
}

// HasCredential 报告是否已注入开发生成凭证(签名信封的前置)。
func (g *LocalV3Guard) HasCredential() bool { return len(g.key) == 32 }

// FetchV3 读取本地生成配置并投影为出片链消费的 V3Config + 本地引用(纯本地,无远端)。
// clientVersion 仅用于日志语义,本地配置不随客户端版本分档,故忽略。
func (g *LocalV3Guard) FetchV3(_ context.Context, _ string) (*V3Config, *V3ConfigRef, error) {
	local, err := LoadLocalGenerationConfig(g.ExeDir)
	if err != nil {
		return nil, nil, err
	}
	config, err := local.ToV3Config()
	if err != nil {
		return nil, nil, err
	}
	ref := &V3ConfigRef{Track: V3ConfigTrack, ParamVersion: local.Version, ContractVersion: V3ContractVersion}
	return config, ref, nil
}

// GenerationEnvelope 用本地开发凭证对 task_info 签名,产出与远端同构的 development-v3 信封。
// 不做 checkServer:开发版全本地,信封交本地生成服务验签,离线可签。
func (g *LocalV3Guard) GenerationEnvelope(_ context.Context, clientVersion string, ref *V3ConfigRef) (json.RawMessage, error) {
	if len(g.key) != 32 {
		return nil, errors.New("开发生成凭证未配置")
	}
	taskInfo, err := V3TaskInfo(clientVersion)
	if err != nil {
		return nil, err
	}
	if ref == nil || ref.Track != V3ConfigTrack || ref.ParamVersion < 1 || ref.ContractVersion != V3ContractVersion {
		return nil, fmt.Errorf("%w: generation ConfigRef 非法", ErrV3Config)
	}
	identity, err := LoadOrCreateDeviceIdentity(g.ExeDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDeviceIdentity, err)
	}
	// newAuth 仅生成本地 nonce+时间戳(无网络);随后附本机设备身份与 HMAC 开发签名。
	a, err := (&Client{}).newAuth("", "")
	if err != nil {
		return nil, err
	}
	a.DevelopmentID = identity.DeviceID
	a.DevelopmentSignature = developmentV3Proof(g.key, identity.DeviceID, a.TS, a.Nonce, taskInfo)
	raw, err := json.Marshal(envelope{Action: "development-v3", TaskInfo: taskInfo, Auth: a})
	if err != nil {
		return nil, fmt.Errorf("generation 授权信封序列化失败: %w", err)
	}
	return json.RawMessage(raw), nil
}
