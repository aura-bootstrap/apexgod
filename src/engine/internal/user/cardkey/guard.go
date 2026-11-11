package cardkey

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"fengshen-slicer/engine/internal/user/config"
)

// Guard orchestrates the legacy machine hash, stable device identity, native hardware,
// cardkey.json, and the signed service protocol.
type Guard struct {
	ExeDir string
	Client *Client
	// MachineIDFunc is retained solely for the legacy machine_hash protocol field.
	MachineIDFunc func() (string, bool, error)
	VMHintFunc    func() bool
	HardwareFunc  func() ([]HardwareFingerprint, error)
}

// These errors no longer imply that any local file was deleted.
var ErrReactivate = errors.New("本地授权密钥与服务端参数不匹配,请重新激活或联系发行方")
var ErrMachineChanged = errors.New("本机硬件与授权记录不匹配,请联系发行方处理")
var ErrDeviceIdentity = errors.New("设备身份无法读取")

const ServerURL = "https://ovxd6uvmeuto2icxuqtzjzrbpe0qmudq.lambda-url.ap-east-1.on.aws"

const (
	runtimeEnvironmentVariable = "FENGSHEN_SLICER_RUNTIME"
	sandboxURLEnv              = "FENGSHEN_CARDKEY_URL"
	localServerURL             = "http://127.0.0.1:18090"
)

func IsTestRuntime() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(runtimeEnvironmentVariable)), "test")
}

func NewGuard(exeDir string) *Guard {
	base := ServerURL
	if IsTestRuntime() {
		base = localServerURL
		if override := strings.TrimSpace(os.Getenv(sandboxURLEnv)); override != "" {
			base = override
		}
	}
	return &Guard{ExeDir: exeDir, Client: &Client{BaseURL: base}}
}

func (g *Guard) machineID() (string, bool, error) {
	if g.MachineIDFunc != nil {
		return g.MachineIDFunc()
	}
	return MachineID()
}

func (g *Guard) hardware() ([]HardwareFingerprint, error) {
	if g.HardwareFunc != nil {
		fingerprints, err := g.HardwareFunc()
		fingerprints = NormalizeHardwareFingerprints(fingerprints)
		if len(fingerprints) == 0 && err == nil {
			err = ErrHardwareUnavailable
		}
		return fingerprints, err
	}
	return HardwareFingerprints()
}

func (g *Guard) vmHint() bool {
	if g.VMHintFunc != nil {
		return g.VMHintFunc()
	}
	return VMHint()
}

func (g *Guard) client() *Client {
	if g.Client != nil {
		return g.Client
	}
	return &Client{}
}

var errNoServer = errors.New("授权码服务端地址未配置")

func (g *Guard) checkServer() error {
	base := strings.TrimSpace(g.client().BaseURL)
	if base == "" {
		return errNoServer
	}
	if !strings.HasPrefix(base, "https://") && !IsTestRuntime() {
		return errors.New("授权码服务端地址须为 https")
	}
	return nil
}

// Status is intentionally local-only: it does not collect hardware, create identity,
// contact the service, or mutate either credential file.
func (g *Guard) Status() (*KeyFile, error) { return LoadKeyFile(g.ExeDir) }

// Clear removes cardkey.json only, including a damaged/unreadable record.
// Stable device_identity.json is never inspected or deleted.
func (g *Guard) Clear() error { return ClearKeyFile(g.ExeDir) }

// unbindCodes 服务端「该卡已不绑本机」的明确判据,收到才清本地凭据回落未激活。
// 白名单而非黑名单:网络不可达/限频/服务端故障/时间偏移一律落在表外,凭据必须留着。
// CARD_NOT_FOUND 在对账场景安全——卡号取自本地凭据而非手输,不可能打错,只可能卡被删。
// 刻意不含:CARD_EXPIRED(仍绑本机,应显示已过期且离线要能读到期日)、CARD_BANNED、
// DEVICE_PROOF_INVALID/HARDWARE_MISMATCH(须客服介入,清了反而丢线索)。
var unbindCodes = map[string]bool{
	"CARD_NOT_ACTIVATED": true,
	"CARD_BOUND_OTHER":   true,
	"CARD_NOT_FOUND":     true,
}

// Reconcile 与服务端对账一次绑定关系:管理端解绑后本地凭据仍在,Status 纯本地读不出来,
// 靠这里打一次 verify 把凭据自愈清除,UI 下一次刷新即回落未激活并露出激活入口。
// 返回 (nil, ErrNotActivated) = 已清除或本来就未激活;返回 (kf, nil) = 绑定仍有效;
// 其余错误 = 无法判定,凭据保留,调用方按原状态展示。
func (g *Guard) Reconcile(ctx context.Context) (*KeyFile, error) {
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, err
	}
	if err := g.checkServer(); err != nil {
		return kf, err
	}
	// 旧卡(DeviceVersion=0)先过 migrate-device,解绑后这一步就会带码失败;
	// 两步共用同一套判据,旧卡与新卡都能回落未激活。
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err == nil {
		err = g.client().VerifyDevice(ctx, kf.CardKey, kf.MachineHash, identity, fingerprints)
	}
	if err == nil {
		return kf, nil
	}
	var ce *CodedError
	if errors.As(err, &ce) && unbindCodes[ce.Code] {
		if clearErr := ClearKeyFile(g.ExeDir); clearErr != nil {
			return kf, clearErr
		}
		return nil, ErrNotActivated
	}
	return kf, err
}

// Activate collects hardware exactly once and uses device_id as the compatibility
// machine_hash for a new card. An existing legacy card migrates in place first;
// an existing device card keeps its stored machine_hash for idempotent reactivation.
func (g *Guard) Activate(ctx context.Context, cardKey string) (*KeyFile, error) {
	if err := g.checkServer(); err != nil {
		return nil, err
	}
	ck, err := NormalizeCardKey(cardKey)
	if err != nil {
		return nil, err
	}
	fingerprints, err := g.hardware()
	if err != nil {
		return nil, err
	}
	identity, err := LoadOrCreateDeviceIdentity(g.ExeDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDeviceIdentity, err)
	}

	machineHash := identity.DeviceID
	var old *KeyFile
	var oldPK []byte
	defer func() { zeroBytes(oldPK) }()
	if loaded, loadErr := LoadKeyFile(g.ExeDir); loadErr == nil && sameCardKey(loaded.CardKey, ck) {
		old = loaded
		machineHash = old.MachineHash
		oldPK, err = old.ParamKey()
		if err != nil {
			return nil, fmt.Errorf("%w: param_key DPAPI 解密失败", ErrCredentialInvalid)
		}
		if old.DeviceVersion == 0 {
			if err := g.client().MigrateDevice(ctx, ck, machineHash, oldPK, identity, fingerprints); err != nil {
				return nil, err
			}
			old.DeviceVersion = deviceIdentityVersion
			old.DeviceID = identity.DeviceID
			if err := SaveKeyFile(g.ExeDir, old); err != nil {
				return nil, err
			}
			return old, nil
		}
		if old.DeviceVersion != deviceIdentityVersion || old.DeviceID != identity.DeviceID {
			return nil, fmt.Errorf("%w: 本地授权与设备身份不一致", ErrDeviceIdentity)
		}
	}

	pkB64, expiresAt, err := g.client().ActivateDevice(ctx, ck, machineHash, false, g.vmHint(), oldPK, identity, fingerprints)
	if err != nil {
		return nil, err
	}
	pk, err := base64.StdEncoding.DecodeString(pkB64)
	if err != nil {
		return nil, fmt.Errorf("param_key 回传非法")
	}
	defer zeroBytes(pk)
	kf, err := NewKeyFile(ck, machineHash, pk, time.Now().Unix(), expiresAt, 0)
	if err != nil {
		return nil, fmt.Errorf("密钥落盘加密失败: %v", err)
	}
	kf.DeviceVersion = deviceIdentityVersion
	kf.DeviceID = identity.DeviceID
	if err := SaveKeyFile(g.ExeDir, kf); err != nil {
		return nil, err
	}
	return kf, nil
}

func sameCardKey(a, b string) bool {
	na, ea := NormalizeCardKey(a)
	nb, eb := NormalizeCardKey(b)
	if ea == nil && eb == nil {
		return na == nb
	}
	strip := func(s string) string { return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", "")) }
	return strip(a) == strip(b)
}

// prepareDevice loads identity and hardware, and migrates a legacy KeyFile once.
// No failure path deletes or rewrites either credential except a successful migration.
func (g *Guard) prepareDevice(ctx context.Context, kf *KeyFile) (*DeviceIdentity, []HardwareFingerprint, error) {
	fingerprints, err := g.hardware()
	if err != nil {
		return nil, nil, err
	}
	identity, err := LoadOrCreateDeviceIdentity(g.ExeDir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrDeviceIdentity, err)
	}
	switch kf.DeviceVersion {
	case 0:
		pk, err := kf.ParamKey()
		if err != nil {
			return nil, nil, fmt.Errorf("%w: param_key DPAPI 解密失败", ErrCredentialInvalid)
		}
		err = g.client().MigrateDevice(ctx, kf.CardKey, kf.MachineHash, pk, identity, fingerprints)
		zeroBytes(pk)
		if err != nil {
			return nil, nil, err
		}
		kf.DeviceVersion = deviceIdentityVersion
		kf.DeviceID = identity.DeviceID
		if err := SaveKeyFile(g.ExeDir, kf); err != nil {
			return nil, nil, err
		}
	case deviceIdentityVersion:
		if kf.DeviceID == "" || kf.DeviceID != identity.DeviceID {
			return nil, nil, fmt.Errorf("%w: device_id 不一致", ErrDeviceIdentity)
		}
	default:
		return nil, nil, fmt.Errorf("不支持的设备协议版本: %d", kf.DeviceVersion)
	}
	return identity, fingerprints, nil
}

func (g *Guard) Check(ctx context.Context) error {
	if err := g.checkServer(); err != nil {
		return err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return err
	}
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err != nil {
		return err
	}
	return g.client().VerifyDevice(ctx, kf.CardKey, kf.MachineHash, identity, fingerprints)
}

func (g *Guard) FetchCore(ctx context.Context, taskInfo json.RawMessage) (*config.CoreProfile, int64, error) {
	if err := g.checkServer(); err != nil {
		return nil, 0, err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, 0, err
	}
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err != nil {
		return nil, 0, err
	}
	pk, err := kf.ParamKey()
	if err != nil {
		return nil, 0, fmt.Errorf("%w: param_key DPAPI 解密失败", ErrCredentialInvalid)
	}
	pack, nonce, ver, err := g.client().FetchParamsDevice(ctx, kf.CardKey, kf.MachineHash, identity, fingerprints, taskInfo)
	if err != nil {
		zeroBytes(pk)
		return nil, 0, err
	}
	cp, err := UnpackCoreProfile(pk, pack, kf.CardKey, nonce, ver)
	zeroBytes(pk)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrReactivate, err)
	}
	if ver != kf.ParamVersion {
		kf.ParamVersion = ver
		if err := SaveKeyFile(g.ExeDir, kf); err != nil {
			Zeroize(cp)
			return nil, 0, err
		}
	}
	return cp, ver, nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func (g *Guard) Fetch(ctx context.Context, taskInfo json.RawMessage) (*config.CoreProfile, int64, error) {
	return g.FetchCore(ctx, taskInfo)
}
