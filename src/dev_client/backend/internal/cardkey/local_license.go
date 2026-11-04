package cardkey

// 开发版本地授权(spec 需求 5.2/5.3、附录 B、tasks T4.01-T4.04)。
//
// 开发版不连任何远端授权服务:其「授权」语义即「这是一份合法构建的内部版二进制
// (build.DevelopmentKey 在场)且已就地绑定本机设备身份」。本地 license 记录把开发密钥
// 指纹与 device_identity 的 device_id 绑定落盘,激活/校验全在本地完成,零 billing/cardkey
// 云往返——与远端 Guard(Activate/Reconcile/Check/FetchCore 都要打服务端)彻底分离。
//
// 记录不含机密:device_id 由设备公钥派生、key_fingerprint 为开发密钥的 SHA-256(不可逆,
// 且开发密钥本为构建常量),activated_at 为本地激活时刻。落盘仍走 DPAPI 保护,与
// device_identity.json/cardkey.json 同约定,拷到异机因 device_id 不匹配而失效。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const localLicenseVersion = 1

// 本地授权就绪判据失败时的中文原因。开发版依赖详单/门禁经 err.Error() 直接展示
// (见 internal/deps localProbe),不走远端 cardkey 的 Hint 错误码体系。
var (
	ErrLocalAuthNoKey          = errors.New("开发版授权密钥缺失(非 internal 构建)")
	ErrLocalAuthNotActivated   = errors.New("本地授权记录缺失")
	ErrLocalAuthDeviceMismatch = errors.New("本地授权与本机设备身份不匹配")
	ErrLocalAuthKeyMismatch    = errors.New("本地授权与构建密钥不匹配")
)

// LocalLicense 开发版本地授权记录(落盘 dataRoot/license.json,DPAPI 保护)。
type LocalLicense struct {
	Version        int    `json:"version"`
	DeviceID       string `json:"device_id"`
	KeyFingerprint string `json:"key_fingerprint"`
	ActivatedAt    int64  `json:"activated_at"`
}

type localLicenseDiskV1 struct {
	V    int    `json:"v"`
	Blob string `json:"blob"`
}

// LocalLicensePath 本地授权记录落盘位置(与 device_identity.json 同目录=dataRoot)。
func LocalLicensePath(exeDir string) string { return filepath.Join(exeDir, "license.json") }

// DevelopmentKeyFingerprint 由开发密钥派生稳定指纹(不存密钥本身)。
func DevelopmentKeyFingerprint(developmentKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(developmentKey)))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func saveLocalLicense(exeDir string, license LocalLicense) error {
	inner, err := json.Marshal(license)
	if err != nil {
		return err
	}
	blob, err := protect(inner)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(localLicenseDiskV1{
		V: localLicenseVersion, Blob: base64.StdEncoding.EncodeToString(blob),
	}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(LocalLicensePath(exeDir), data, 0o600)
}

// LoadLocalLicense 读取本地授权记录;缺失返回 ErrLocalAuthNotActivated,损坏返回 ErrCredentialInvalid。
func LoadLocalLicense(exeDir string) (*LocalLicense, error) {
	data, err := os.ReadFile(LocalLicensePath(exeDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrLocalAuthNotActivated
		}
		return nil, err
	}
	var env localLicenseDiskV1
	if err := json.Unmarshal(data, &env); err != nil || env.V != localLicenseVersion || env.Blob == "" {
		return nil, fmt.Errorf("%w: 本地授权记录非法", ErrCredentialInvalid)
	}
	blob, err := base64.StdEncoding.DecodeString(env.Blob)
	if err != nil {
		return nil, fmt.Errorf("%w: 本地授权记录非法", ErrCredentialInvalid)
	}
	plain, err := unprotect(blob)
	if err != nil {
		return nil, fmt.Errorf("%w: 本地授权记录解密失败", ErrCredentialInvalid)
	}
	var license LocalLicense
	if err := json.Unmarshal(plain, &license); err != nil || license.Version != localLicenseVersion {
		return nil, fmt.Errorf("%w: 本地授权记录非法", ErrCredentialInvalid)
	}
	return &license, nil
}

// ValidateLocalLicense 本地授权校验(T4.02):开发密钥在场 + 本机设备身份可读 +
// 本地授权记录与两者一致。任一不满足返回对应中文原因。纯本地读,不创建、不连远端。
func ValidateLocalLicense(exeDir, developmentKey string) (*LocalLicense, error) {
	if strings.TrimSpace(developmentKey) == "" {
		return nil, ErrLocalAuthNoKey
	}
	identity, err := LoadDeviceIdentity(exeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrLocalAuthNotActivated
		}
		return nil, fmt.Errorf("%w: %v", ErrDeviceIdentity, err)
	}
	license, err := LoadLocalLicense(exeDir)
	if err != nil {
		return nil, err
	}
	if license.DeviceID != identity.DeviceID {
		return nil, ErrLocalAuthDeviceMismatch
	}
	if license.KeyFingerprint != DevelopmentKeyFingerprint(developmentKey) {
		return nil, ErrLocalAuthKeyMismatch
	}
	return license, nil
}

// ActivateLocalLicense 本地激活/绑定(T4.04):把构建注入的开发密钥与本机设备身份就地
// 绑定落盘,全本地完成、零 billing/cardkey 云往返。幂等:已存在且仍有效(同机同钥)则
// 保留原激活时刻不重写;否则(缺失/换机/换钥)按当前设备身份与密钥重新绑定。
func ActivateLocalLicense(exeDir, developmentKey string) (*LocalLicense, error) {
	if strings.TrimSpace(developmentKey) == "" {
		return nil, ErrLocalAuthNoKey
	}
	identity, err := LoadOrCreateDeviceIdentity(exeDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDeviceIdentity, err)
	}
	if existing, verr := ValidateLocalLicense(exeDir, developmentKey); verr == nil {
		return existing, nil
	}
	license := LocalLicense{
		Version:        localLicenseVersion,
		DeviceID:       identity.DeviceID,
		KeyFingerprint: DevelopmentKeyFingerprint(developmentKey),
		ActivatedAt:    time.Now().Unix(),
	}
	if err := saveLocalLicense(exeDir, license); err != nil {
		return nil, err
	}
	return &license, nil
}

// ClearLocalLicense 清除本地授权记录(本地去激活);记录缺失视为已清除。
// device_identity.json 是稳定设备身份,不在此清除(与远端 Clear 只删 cardkey.json 同理)。
func ClearLocalLicense(exeDir string) error {
	if err := os.Remove(LocalLicensePath(exeDir)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
