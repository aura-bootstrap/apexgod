package cardkey

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

type DevelopmentGuard struct {
	ExeDir string
	Client *Client
	key    []byte
}

func NewDevelopmentGuard(exeDir, encodedKey string) (*DevelopmentGuard, error) {
	guard := &DevelopmentGuard{ExeDir: exeDir, Client: &Client{BaseURL: ServerURL}}
	if override := strings.TrimSpace(os.Getenv(sandboxURLEnv)); override != "" {
		guard.Client.BaseURL = override
	}
	if encodedKey == "" {
		return guard, nil
	}
	if key, err := base64.StdEncoding.DecodeString(encodedKey); err == nil && len(key) == 32 {
		guard.key = key
		return guard, nil
	}
	if len(encodedKey) != 32 {
		return nil, errors.New("开发生成凭证须为 32 字节原文或 base64(32 字节)")
	}
	guard.key = []byte(encodedKey)
	return guard, nil
}

func (g *DevelopmentGuard) client() *Client {
	if g.Client != nil {
		return g.Client
	}
	return &Client{}
}

func (g *DevelopmentGuard) checkServer() error {
	if len(g.key) != 32 {
		return errors.New("开发生成凭证未配置")
	}
	base := strings.TrimSpace(g.client().BaseURL)
	if base == "" {
		return errors.New("生成服务地址未配置")
	}
	if !strings.HasPrefix(base, "https://") && strings.TrimSpace(os.Getenv(sandboxURLEnv)) == "" {
		return errors.New("生成服务地址须为 https")
	}
	return nil
}

func developmentV3Proof(key []byte, installationID string, ts int64, nonce string, taskInfo json.RawMessage) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "development-v3\x00%s\x00%d\x00%s\x00", installationID, ts, nonce)
	_, _ = mac.Write(taskInfo)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func developmentV3ParamKey(key []byte, installationID string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("fengshen-slicer:development:param:v3\x00" + installationID))
	return mac.Sum(nil)
}

func (g *DevelopmentGuard) newAuth(installationID string, taskInfo json.RawMessage) (auth, error) {
	a, err := g.client().newAuth("", "")
	if err != nil {
		return auth{}, err
	}
	a.DevelopmentID = installationID
	a.DevelopmentSignature = developmentV3Proof(g.key, installationID, a.TS, a.Nonce, taskInfo)
	return a, nil
}

func (g *DevelopmentGuard) prepare(taskInfo json.RawMessage) (*DeviceIdentity, error) {
	if err := g.checkServer(); err != nil {
		return nil, err
	}
	if len(taskInfo) == 0 {
		return nil, fmt.Errorf("%w: task_info 缺失", ErrV3Config)
	}
	identity, err := LoadOrCreateDeviceIdentity(g.ExeDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDeviceIdentity, err)
	}
	return identity, nil
}

func (g *DevelopmentGuard) FetchV3(ctx context.Context, clientVersion string) (*V3Config, *V3ConfigRef, error) {
	return g.fetchV3(ctx, clientVersion, 0)
}

func (g *DevelopmentGuard) fetchV3(ctx context.Context, clientVersion string, baseParamVersion int64) (*V3Config, *V3ConfigRef, error) {
	taskInfo, err := V3TaskInfoAt(clientVersion, baseParamVersion)
	if err != nil {
		return nil, nil, err
	}
	identity, err := g.prepare(taskInfo)
	if err != nil {
		return nil, nil, err
	}
	r, used, err := g.client().call(ctx, "development-v3", taskInfo, func() (auth, error) {
		return g.newAuth(identity.DeviceID, taskInfo)
	})
	if err != nil {
		return nil, nil, err
	}
	if !r.OK {
		return nil, nil, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ConfigTrack != V3ConfigTrack || r.ContractVersion != V3ContractVersion || r.ParamVersion < 1 {
		return nil, nil, fmt.Errorf("%w: 服务端配置引用非法", ErrV3Config)
	}
	ref := &V3ConfigRef{Track: V3ConfigTrack, ParamVersion: r.ParamVersion, ContractVersion: r.ContractVersion}
	if r.ParamPack == nil {
		if baseParamVersion > 0 && r.ParamVersion == baseParamVersion {
			return nil, ref, nil
		}
		return nil, nil, fmt.Errorf("%w: 服务端未回传参数包", ErrV3Config)
	}
	paramKey := developmentV3ParamKey(g.key, identity.DeviceID)
	defer zeroBytes(paramKey)
	config, err := unpackV3Config(paramKey, r.ParamPack, identity.DeviceID, used.Nonce, r.ParamVersion)
	if err != nil {
		return nil, nil, err
	}
	return config, ref, nil
}

func (g *DevelopmentGuard) GenerationEnvelope(_ context.Context, clientVersion string, ref *V3ConfigRef) (json.RawMessage, error) {
	taskInfo, err := V3TaskInfo(clientVersion)
	if err != nil {
		return nil, err
	}
	if ref == nil || ref.Track != V3ConfigTrack || ref.ParamVersion < 1 || ref.ContractVersion != V3ContractVersion {
		return nil, fmt.Errorf("%w: generation ConfigRef 非法", ErrV3Config)
	}
	identity, err := g.prepare(taskInfo)
	if err != nil {
		return nil, err
	}
	a, err := g.newAuth(identity.DeviceID, taskInfo)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(envelope{Action: "development-v3", TaskInfo: taskInfo, Auth: a})
	if err != nil {
		return nil, fmt.Errorf("generation 授权信封序列化失败: %w", err)
	}
	return json.RawMessage(raw), nil
}
