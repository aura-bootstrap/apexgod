package cardkey

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// KeyFile cardkey.json 内存形态(design 8.8):
// card_key 明文(请求要用)+ param_key DPAPI 密文(b64)+ 到期/参数版本。
//
// 落盘为 v2 形态(审计发现:授权码/机器码明文落盘可被直接读取):
//
//	{"v":2, "blob": base64(DPAPI(innerJSON))}
//
// innerJSON 为 v1 字段全集——整个授权记录(含授权码/机器码)都在 DPAPI 保护内,
// 跨机/跨用户拷贝一律解不出。v1 旧文件读取时自动迁移重写为 v2。
type KeyFile struct {
	CardKey       string `json:"card_key"`
	MachineHash   string `json:"machine_hash"`
	ParamKeyDPAPI string `json:"param_key_dpapi"` // base64(DPAPI(param_key))
	ActivatedAt   int64  `json:"activated_at"`
	ExpiresAt     int64  `json:"expires_at"`
	ParamVersion  int64  `json:"param_version"`
}

// diskV2 落盘外壳:整体 DPAPI  blob。
type diskV2 struct {
	V    int    `json:"v"`
	Blob string `json:"blob"`
}

// ErrNotActivated 未激活(cardkey.json 缺失/损坏)。
var ErrNotActivated = errors.New("未激活")

// KeyPath cardkey.json 路径(exe 旁)。
func KeyPath(exeDir string) string { return filepath.Join(exeDir, "cardkey.json") }

// LoadKeyFile 读取 cardkey.json;缺失返回 ErrNotActivated。
// v2 整体 DPAPI 解封;v1 旧文件兼容读取并尽力原地迁移为 v2。
// 旧 license.json(桩文件,无授权码)识别为历史残留:删除并按未激活处理。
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
	// 先探 v2 外壳
	var env diskV2
	if err := json.Unmarshal(data, &env); err == nil && env.V == 2 && env.Blob != "" {
		blob, err := base64.StdEncoding.DecodeString(env.Blob)
		if err != nil {
			return nil, ErrNotActivated
		}
		pt, err := unprotect(blob)
		if err != nil {
			return nil, ErrNotActivated // 跨机/跨用户/篡改一律按未激活(引导重激活)
		}
		var kf KeyFile
		if err := json.Unmarshal(pt, &kf); err != nil {
			return nil, ErrNotActivated
		}
		normalizeLoaded(&kf)
		return &kf, nil
	}
	// v1 旧形态:字段平铺,param_key 单独 DPAPI
	var kf KeyFile
	if err := json.Unmarshal(data, &kf); err != nil || kf.ParamKeyDPAPI == "" {
		return nil, ErrNotActivated // 损坏按未激活处理(引导重新激活)
	}
	normalizeLoaded(&kf)
	// 尽力迁移重写为 v2(失败不影响本次读取:文件只读等场景下次启动还会再试)
	_ = SaveKeyFile(exeDir, &kf)
	return &kf, nil
}

// normalizeLoaded 落盘授权码统一为归一化形态:旧版本可能存了容错输入的原始串
// (如把 0 打成 O),而服务端一切 HMAC/AAD 均用归一化形,客户端必须代同一形态。
func normalizeLoaded(kf *KeyFile) {
	if nk, err := NormalizeCardKey(kf.CardKey); err == nil {
		kf.CardKey = nk
	}
}

// SaveKeyFile 写 cardkey.json v2:内层 JSON 整体 DPAPI 后包外壳(0600)。
// 原子写:先写 .tmp 再 rename,避免崩溃/断电留下半写文件
// (cardkey.json 是同机重激活的唯一持有证明,半写=只能管理端解绑)。
func SaveKeyFile(exeDir string, kf *KeyFile) error {
	inner, err := json.Marshal(kf)
	if err != nil {
		return err
	}
	blob, err := protect(inner)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(diskV2{V: 2, Blob: base64.StdEncoding.EncodeToString(blob)}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(KeyPath(exeDir), data, 0o600)
}

// writeFileAtomic tmp+rename 原子替换;Windows 的 os.Rename 不能覆盖已存在目标,先删再换。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// 目标已存在(Windows):删掉旧文件后重试
		if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) {
			os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	return nil
}

// ClearKeyFile 删除 cardkey.json(密钥失配自愈/机器指纹变更/用户主动解除激活)。
func ClearKeyFile(exeDir string) error {
	os.Remove(KeyPath(exeDir) + ".tmp") // 顺带清原子写残留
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
