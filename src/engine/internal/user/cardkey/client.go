package cardkey

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Client 授权码服务端(Function URL)客户端信封:activate/verify/verify-task。
// 普通网络错误按 1s/2s/4s 退避；verify-task 单次 10 秒，超时最多重试 100 次。
// 安全不变量:每次尝试(含重试)都重新生成 ts+nonce——nonce 是一次性的,
// 服务端见后即焚;复用已发出的 nonce 只会吃到 REPLAY(审计发现:重试烧 nonce)。
type Client struct {
	BaseURL string       // Function URL(根路径接受 POST 信封)
	HTTP    *http.Client // 可注入(测试/自定义超时)
	// Sleep 退避等待(测试注入);nil = time.Sleep
	Sleep func(time.Duration)
	// Now 时钟(测试注入);nil = time.Now
	Now func() time.Time
}

// auth 请求认证段(与 billingserver internal/core Auth 同构)。
// degraded/vm_hint 仅 activate 有意义(服务端落卡记录,运营可见);proof 仅同机幂等重激活携带。
type auth struct {
	CardKey              string                `json:"card_key"`
	MachineHash          string                `json:"machine_hash"`
	TS                   int64                 `json:"ts"`
	Nonce                string                `json:"nonce"`
	Degraded             bool                  `json:"degraded,omitempty"`
	VMHint               bool                  `json:"vm_hint,omitempty"`
	Proof                string                `json:"proof,omitempty"`
	DeviceVersion        int                   `json:"device_version,omitempty"`
	DeviceID             string                `json:"device_id,omitempty"`
	DevicePublicKey      string                `json:"device_public_key,omitempty"`
	HardwareFingerprints []HardwareFingerprint `json:"hardware_fingerprints,omitempty"`
	DeviceSignature      string                `json:"device_signature,omitempty"`
	MigrationProof       string                `json:"migration_proof,omitempty"`
}

type envelope struct {
	Action   string          `json:"action"`
	TaskInfo json.RawMessage `json:"task_info,omitempty"`
	Auth     auth            `json:"auth"`
}

// Resp 服务端统一响应(与 billingserver Resp 同构)。
type Resp struct {
	OK              bool       `json:"ok"`
	Code            string     `json:"code,omitempty"`
	Message         string     `json:"message,omitempty"`
	ParamKey        string     `json:"param_key,omitempty"` // activate 回传;wrapped 时为旧 key 封装的密文
	ExpiresAt       int64      `json:"expires_at,omitempty"`
	ParamPack       *ParamPack `json:"param_pack,omitempty"`
	ParamVersion    int64      `json:"param_version,omitempty"`
	ConfigTrack     string     `json:"config_track,omitempty"`
	ContractVersion int        `json:"contract_version,omitempty"`
	// ParamKeyWrapped true 时 ParamKey 须用本地旧 param_key 解封(同机幂等重激活轮换)
	ParamKeyWrapped bool           `json:"param_key_wrapped,omitempty"`
	Extra           map[string]any `json:"-"` // 预留
}

// ParamPack 参数包(v/iv/ct/tag,与 billingserver types 同构)。
type ParamPack struct {
	V   int    `json:"v"`
	IV  string `json:"iv"`
	CT  string `json:"ct"`
	Tag string `json:"tag"`
}

// 可重试的服务端错误码(网络层重试之外的软失败)。
// REPLAY 在列:重试已换新 ts+nonce,偶发 nonce 碰撞/乱序到达时重试即恢复。
// DEVICE_MIGRATION_CONFLICT 在列:并发版本授权同卡 verify 撞 CAS 读改写窗口时
// 服务端返回瞬态冲突(明示"请重试"),退避后并发写已落定即恢复;永久性迁移冲突
// (绑旧卡/绑他机)重试耗尽仍报错,与 REPLAY 同语义。
var retryableCodes = map[string]bool{
	"SERVER_BUSY":               true,
	"RATE_LIMITED":              true,
	"REPLAY":                    true,
	"DEVICE_MIGRATION_CONFLICT": true,
}

// backoff 重试间隔(失败后等待):1s/2s/4s,共重试 3 次(总尝试 4 次)。
var backoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

const (
	verifyTaskTimeout    = 10 * time.Second
	verifyTaskMaxRetries = 100
)

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *Client) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// call 发信封请求；verify-task 超时最多重试 100 次，其他重试仍限 3 次。
// mk 每次尝试调用一次,产出全新 ts+nonce(及 proof 等派生字段)——
// 上一次尝试的 nonce 可能已被服务端焚烧,绝不可复用。
// 返回成功那次实际使用的 auth(AAD 重组/封装解封要锚定其 nonce)。
func (c *Client) call(ctx context.Context, action string, taskInfo json.RawMessage, mk func() (auth, error)) (*Resp, auth, error) {
	var lastErr error
	var lastAuth auth
	retries := 0
	timeoutRetries := 0
	for {
		a, err := mk()
		if err != nil {
			return nil, auth{}, err
		}
		lastAuth = a
		requestCtx := ctx
		cancel := context.CancelFunc(func() {})
		if action == "verify-task" {
			requestCtx, cancel = context.WithTimeout(ctx, verifyTaskTimeout)
		}
		resp, retry, err := c.callOnce(requestCtx, action, taskInfo, a)
		timedOut := action == "verify-task" && err != nil && ctx.Err() == nil && isTimeoutError(err)
		cancel()
		if err != nil {
			lastErr = err
			if !retry {
				return nil, auth{}, err
			}
			if timedOut {
				if timeoutRetries >= verifyTaskMaxRetries {
					return nil, lastAuth, fmt.Errorf("授权参数下发请求重试 %d 次后仍超时: %w", verifyTaskMaxRetries, lastErr)
				}
				timeoutRetries++
				continue
			}
		} else {
			if resp.OK || !retryableCodes[resp.Code] {
				return resp, a, nil
			}
			lastErr = &CodedError{Code: resp.Code, Message: resp.Message}
		}
		if retries >= len(backoff) {
			return nil, lastAuth, fmt.Errorf("重试 %d 次后仍失败: %w", len(backoff), lastErr)
		}
		c.sleep(backoff[retries])
		retries++
	}
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (c *Client) callOnce(ctx context.Context, action string, taskInfo json.RawMessage, a auth) (resp *Resp, retry bool, err error) {
	body, err := json.Marshal(envelope{Action: action, TaskInfo: taskInfo, Auth: a})
	if err != nil {
		return nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	hr, err := c.httpClient().Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("网络连接失败: %w", err) // 网络错误可重试
	}
	defer hr.Body.Close()
	data, err := io.ReadAll(io.LimitReader(hr.Body, 1<<20))
	if err != nil {
		return nil, true, err
	}
	if hr.StatusCode >= 500 {
		return nil, true, fmt.Errorf("服务端 %d", hr.StatusCode)
	}
	var r Resp
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, false, fmt.Errorf("响应解析失败: %v", err)
	}
	return &r, false, nil
}

// newAuth 构造认证段(实时钟 + crypto/rand nonce)。
func (c *Client) newAuth(cardKey, machineHash string) (auth, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return auth{}, err
	}
	nonce := fmt.Sprintf("%d-%s", c.now().UnixNano()/1e6, hex.EncodeToString(b))
	return auth{CardKey: cardKey, MachineHash: machineHash, TS: c.now().Unix(), Nonce: nonce}, nil
}

// Activate 激活:成功返回(param_key 明文 base64, expires_at)。
// degraded/vmHint 落卡记录(运营可见,不作裁决)。
// oldParamKey 非 nil 表示同机幂等重激活:逐次尝试携带持有证明(HMAC(旧 key, 本次 ts/nonce));
// 服务端轮换 param_key 并以旧 key 封装回传(param_key_wrapped),此处在发送前解封为明文。
func (c *Client) Activate(ctx context.Context, cardKey, machineHash string, degraded, vmHint bool, oldParamKey []byte) (paramKeyB64 string, expiresAt int64, err error) {
	mk := func() (auth, error) {
		a, err := c.newAuth(cardKey, machineHash)
		if err != nil {
			return auth{}, err
		}
		a.Degraded, a.VMHint = degraded, vmHint
		if len(oldParamKey) > 0 {
			a.Proof = reactivateProof(oldParamKey, cardKey, machineHash, a.TS, a.Nonce)
		}
		return a, nil
	}
	r, used, err := c.call(ctx, "activate", nil, mk)
	if err != nil {
		return "", 0, err
	}
	return activateResult(r, used, cardKey, oldParamKey)
}

func activateResult(r *Resp, used auth, cardKey string, oldParamKey []byte) (string, int64, error) {
	if !r.OK {
		return "", 0, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ParamKey == "" {
		return "", 0, fmt.Errorf("服务端未回传 param_key")
	}
	if r.ParamKeyWrapped {
		if len(oldParamKey) == 0 {
			return "", 0, fmt.Errorf("服务端回传封装 param_key 但本地无旧密钥")
		}
		pk, err := unpackParamKey(oldParamKey, r.ParamKey, wrapAAD(cardKey, used.Nonce))
		if err != nil {
			return "", 0, fmt.Errorf("param_key 解封失败(本地授权数据异常,请重新激活)")
		}
		defer zeroBytes(pk)
		return base64.StdEncoding.EncodeToString(pk), r.ExpiresAt, nil
	}
	return r.ParamKey, r.ExpiresAt, nil
}

func (c *Client) newDeviceAuth(action, cardKey, machineHash string, identity *DeviceIdentity, fingerprints []HardwareFingerprint, taskInfo json.RawMessage, migrationKey []byte) (auth, error) {
	a, err := c.newAuth(cardKey, machineHash)
	if err != nil {
		return auth{}, err
	}
	fingerprints = NormalizeHardwareFingerprints(fingerprints)
	a.DeviceVersion = deviceIdentityVersion
	a.DeviceID = identity.DeviceID
	a.DevicePublicKey = identity.PublicKey
	a.HardwareFingerprints = fingerprints
	a.DeviceSignature, err = signDevice(identity, action, cardKey, machineHash, fingerprints, a.TS, a.Nonce, taskInfo)
	if err != nil {
		return auth{}, err
	}
	if len(migrationKey) > 0 {
		a.MigrationProof = MigrationProof(migrationKey, action, cardKey, machineHash, identity.DeviceID, identity.PublicKey, fingerprints, a.TS, a.Nonce, taskInfo)
	}
	return a, nil
}

// ActivateDevice activates directly into device protocol v1.
func (c *Client) ActivateDevice(ctx context.Context, cardKey, machineHash string, degraded, vmHint bool, oldParamKey []byte, identity *DeviceIdentity, fingerprints []HardwareFingerprint) (string, int64, error) {
	mk := func() (auth, error) {
		a, err := c.newDeviceAuth("activate", cardKey, machineHash, identity, fingerprints, nil, nil)
		if err != nil {
			return auth{}, err
		}
		a.Degraded, a.VMHint = degraded, vmHint
		if len(oldParamKey) > 0 {
			a.Proof = reactivateProof(oldParamKey, cardKey, machineHash, a.TS, a.Nonce)
		}
		return a, nil
	}
	r, used, err := c.call(ctx, "activate", nil, mk)
	if err != nil {
		return "", 0, err
	}
	return activateResult(r, used, cardKey, oldParamKey)
}

// MigrateDevice proves possession of the legacy param_key and binds the new public identity.
func (c *Client) MigrateDevice(ctx context.Context, cardKey, machineHash string, paramKey []byte, identity *DeviceIdentity, fingerprints []HardwareFingerprint) error {
	r, _, err := c.call(ctx, "migrate-device", nil, func() (auth, error) {
		return c.newDeviceAuth("migrate-device", cardKey, machineHash, identity, fingerprints, nil, paramKey)
	})
	if err != nil {
		return err
	}
	if !r.OK {
		return &CodedError{Code: r.Code, Message: r.Message}
	}
	return nil
}

// VerifyDevice verifies a migrated device with fresh hardware and signature.
func (c *Client) VerifyDevice(ctx context.Context, cardKey, machineHash string, identity *DeviceIdentity, fingerprints []HardwareFingerprint) error {
	r, _, err := c.call(ctx, "verify", nil, func() (auth, error) {
		return c.newDeviceAuth("verify", cardKey, machineHash, identity, fingerprints, nil, nil)
	})
	if err != nil {
		return err
	}
	if !r.OK {
		return &CodedError{Code: r.Code, Message: r.Message}
	}
	return nil
}

// FetchParamsDevice performs signed verify-task and binds the SHA-256 of the exact
// task_info JSON representation emitted by encoding/json.
func (c *Client) FetchParamsDevice(ctx context.Context, cardKey, machineHash string, identity *DeviceIdentity, fingerprints []HardwareFingerprint, taskInfo json.RawMessage) (*ParamPack, string, int64, error) {
	wireTaskInfo, err := json.Marshal(taskInfo)
	if err != nil {
		return nil, "", 0, fmt.Errorf("task_info 序列化失败: %v", err)
	}
	r, used, err := c.call(ctx, "verify-task", json.RawMessage(wireTaskInfo), func() (auth, error) {
		return c.newDeviceAuth("verify-task", cardKey, machineHash, identity, fingerprints, wireTaskInfo, nil)
	})
	if err != nil {
		return nil, "", 0, err
	}
	if !r.OK {
		return nil, "", 0, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ParamPack == nil {
		return nil, "", 0, fmt.Errorf("服务端未回传参数包")
	}
	return r.ParamPack, used.Nonce, r.ParamVersion, nil
}

// Verify 轻量校验(关键节点调用):nil=通过;否则 *CodedError。
func (c *Client) Verify(ctx context.Context, cardKey, machineHash string) error {
	r, _, err := c.call(ctx, "verify", nil, func() (auth, error) { return c.newAuth(cardKey, machineHash) })
	if err != nil {
		return err
	}
	if !r.OK {
		return &CodedError{Code: r.Code, Message: r.Message}
	}
	return nil
}

// FetchParams verify-task:拿参数包。返回参数包 + 本次成功尝试的 nonce(AAD 重组要用) + param_version。
func (c *Client) FetchParams(ctx context.Context, cardKey, machineHash string, taskInfo json.RawMessage) (*ParamPack, string, int64, error) {
	r, used, err := c.call(ctx, "verify-task", taskInfo, func() (auth, error) { return c.newAuth(cardKey, machineHash) })
	if err != nil {
		return nil, "", 0, err
	}
	if !r.OK {
		return nil, "", 0, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ParamPack == nil {
		return nil, "", 0, fmt.Errorf("服务端未回传参数包")
	}
	return r.ParamPack, used.Nonce, r.ParamVersion, nil
}

// CodedError 带错误码的业务错误(ChineseHint 给出用户提示)。
type CodedError struct {
	Code    string
	Message string
}

func (e *CodedError) Error() string { return e.Code + ": " + e.Message }

// codeHints 错误码 → 中文自救提示(与 Flutter 侧 cardkey.dart 同表)。
var codeHints = map[string]string{
	"CARD_NOT_FOUND":            "授权码不存在,请核对后重新输入",
	"CARD_NOT_ACTIVATED":        "该授权码未激活或已被解绑,请重新激活",
	"CARD_BANNED":               "该授权码已被封禁,请联系发行方",
	"CARD_BOUND_OTHER":          "该授权码已绑定其他电脑,或本机授权数据已丢失;请联系发行方解绑后重新激活",
	"CARD_EXPIRED":              "授权码已到期,请续期或购买新授权码",
	"REPLAY":                    "请求被拒绝(防重放),请重试",
	"TS_SKEW":                   "本机时间与服务器偏差过大,请校准系统时间后重试",
	"RATE_LIMITED":              "操作过于频繁,请稍后再试",
	"TASK_INFO_INVALID":         "任务参数非法(客户端版本过旧),请升级软件",
	"UNAUTHORIZED":              "未授权访问",
	"SERVER_BUSY":               "服务繁忙,请稍后再试",
	"NO_PARAMS":                 "参数库未配置,请联系发行方",
	"BAD_REQUEST":               "请求非法(客户端版本过旧),请升级软件",
	"DEVICE_PROOF_REQUIRED":     "设备身份凭据缺失,请重启软件后重试",
	"DEVICE_PROOF_INVALID":      "设备身份校验失败,请联系发行方处理",
	"HARDWARE_UNAVAILABLE":      "无法采集有效硬件信息,请检查系统权限后重试",
	"HARDWARE_MISMATCH":         "当前硬件与授权记录不匹配,请联系发行方处理",
	"DEVICE_MIGRATION_CONFLICT": "设备身份迁移冲突,请重试或联系发行方",
}

// 本地态伪码:服务端不会下发,仅用于让一机一码校验失败的提示也能带码定位。
const (
	codeLocalNotActivated     = "LOCAL_NOT_ACTIVATED"
	codeLocalCredentialBroken = "LOCAL_CREDENTIAL_INVALID"
	codeLocalDeviceIdentity   = "LOCAL_DEVICE_IDENTITY"
	codeLocalMachineChanged   = "LOCAL_MACHINE_CHANGED"
	codeLocalReactivate       = "LOCAL_REACTIVATE"
	codeLocalNoServer         = "LOCAL_NO_SERVER"
	codeLocalNetwork          = "LOCAL_NETWORK"
)

// Hint 错误码的中文自救提示,末尾统一附 [错误码] 供报障定位;未知码回退服务端原始 message。
func Hint(err error) string {
	text, code := hintParts(err)
	if code == "" {
		return text
	}
	return text + " [" + code + "]"
}

// hintParts 拆出中文提示与错误码两段。设备身份/硬件不一致这类失败同样带码,
// 否则用户截图里只有"请联系发行方",发行方无从判断是哪一道校验挂的。
func hintParts(err error) (string, string) {
	switch {
	case errors.Is(err, ErrNotActivated):
		return "尚未激活授权码,请先激活", codeLocalNotActivated
	case errors.Is(err, ErrCredentialInvalid):
		return "本地授权数据无法读取,请联系发行方处理", codeLocalCredentialBroken
	case errors.Is(err, ErrDeviceIdentity):
		return "设备身份无法读取,请保留本地文件并联系发行方处理", codeLocalDeviceIdentity
	case errors.Is(err, ErrMachineChanged):
		return ErrMachineChanged.Error(), codeLocalMachineChanged
	case errors.Is(err, ErrReactivate):
		return ErrReactivate.Error(), codeLocalReactivate
	case errors.Is(err, errNoServer):
		return errNoServer.Error() + "(请升级或联系发行方)", codeLocalNoServer
	case errors.Is(err, ErrV3ServerUpgrade):
		return ErrV3ServerUpgrade.Error(), codeLocalV3ServerUpgrade
	case errors.Is(err, ErrV3Config):
		return "V3 配置校验失败,请升级软件或联系发行方", codeLocalV3Config
	}
	var ce *CodedError
	if errors.As(err, &ce) {
		if h, ok := codeHints[ce.Code]; ok {
			return h, ce.Code
		}
		return ce.Message, ce.Code
	}
	return "网络连接失败,请检查网络或代理后重试", codeLocalNetwork
}
