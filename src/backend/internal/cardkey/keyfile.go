package cardkey

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// KeyFile cardkey.json 落盘形态(design 8.8):
// card_key 明文(请求要用)+ param_key DPAPI 密文(b64)+ 到期/参数版本。
type KeyFile struct {
	CardKey       string `json:"card_key"`
	MachineHash   string `json:"machine_hash"`
	ParamKeyDPAPI string `json:"param_key_dpapi"` // base64(DPAPI(param_key))
	ActivatedAt   int64  `json:"activated_at"`
	ExpiresAt     int64  `json:"expires_at"`
	ParamVersion  int64  `json:"param_version"`
}

// ErrNotActivated 未激活(cardkey.json 缺失/损坏)。
var ErrNotActivated = errors.New("未激活")

// KeyPath cardkey.json 路径(exe 旁)。
func KeyPath(exeDir string) string { return filepath.Join(exeDir, "cardkey.json") }

// LoadKeyFile 读取 cardkey.json;缺失返回 ErrNotActivated。
// 旧 license.json(桩文件,无卡密)识别为历史残留:删除并按未激活处理。
func LoadKeyFile(exeDir string) (*KeyFile, error) {
	data, err := os.ReadFile(KeyPath(exeDir))
	if err != nil {
		if os.IsNotExist(err) {
			// 旧 license.json 升级:桩阶段文件不含任何可迁移凭据,直接清除
			legacy := filepath.Join(exeDir, "license.json")
			if _, lerr := os.Stat(legacy); lerr == nil {
				os.Remove(legacy)
			}
			return nil, ErrNotActivated
		}
		return nil, err
	}
	var kf KeyFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return nil, ErrNotActivated // 损坏按未激活处理(引导重新激活)
	}
	return &kf, nil
}

// SaveKeyFile 写 cardkey.json(0600;param_key 须先 DPAPI 加密再传 b64)。
func SaveKeyFile(exeDir string, kf *KeyFile) error {
	data, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(KeyPath(exeDir), data, 0o600)
}

// ClearKeyFile 删除 cardkey.json(密钥失配自愈/用户主动解除激活)。
func ClearKeyFile(exeDir string) error {
	err := os.Remove(KeyPath(exeDir))
	if err != nil && os.IsNotExist(err) {
		return nil
	}
	return err
}

// ParamKey 解出 param_key 明文(DPAPI unprotect);失败返回错误。
func (kf *KeyFile) ParamKey() ([]byte, error) {
	enc, err := base64.StdEncoding.DecodeString(kf.ParamKeyDPAPI)
	if err != nil {
		return nil, errors.New("cardkey.json 密钥字段损坏")
	}
	return unprotect(enc)
}

// NewKeyFile 构造落盘记录(paramKey 明文经 DPAPI 加密后存 b64)。
func NewKeyFile(cardKey, machineHash string, paramKey []byte, activatedAt, expiresAt, paramVersion int64) (*KeyFile, error) {
	enc, err := protect(paramKey)
	if err != nil {
		return nil, err
	}
	return &KeyFile{
		CardKey: cardKey, MachineHash: machineHash,
		ParamKeyDPAPI: base64.StdEncoding.EncodeToString(enc),
		ActivatedAt:   activatedAt, ExpiresAt: expiresAt, ParamVersion: paramVersion,
	}, nil
}
