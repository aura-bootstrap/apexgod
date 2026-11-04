package cardkey

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Client 只提供本地授权信封所需的时钟与一次性 nonce;开发版不访问授权码服务端。
type Client struct {
	Now func() time.Time
}

type auth struct {
	CardKey              string `json:"card_key"`
	MachineHash          string `json:"machine_hash"`
	TS                   int64  `json:"ts"`
	Nonce                string `json:"nonce"`
	DevelopmentID        string `json:"development_id,omitempty"`
	DevelopmentSignature string `json:"development_signature,omitempty"`
}

type envelope struct {
	Action   string          `json:"action"`
	TaskInfo json.RawMessage `json:"task_info,omitempty"`
	Auth     auth            `json:"auth"`
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) newAuth(cardKey, machineHash string) (auth, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return auth{}, err
	}
	nonce := fmt.Sprintf("%d-%s", c.now().UnixNano()/1e6, hex.EncodeToString(b))
	return auth{CardKey: cardKey, MachineHash: machineHash, TS: c.now().Unix(), Nonce: nonce}, nil
}

var ErrNotActivated = errors.New("未激活")
var ErrCredentialInvalid = errors.New("本地授权数据无法读取")
var ErrReactivate = errors.New("本地授权密钥与服务端参数不匹配,请重新激活或联系发行方")
var ErrMachineChanged = errors.New("本机硬件与授权记录不匹配,请联系发行方处理")
var ErrDeviceIdentity = errors.New("设备身份无法读取")
var errNoServer = errors.New("授权码服务端地址未配置")

// CodedError 带错误码的业务错误(ChineseHint 给出用户提示)。
type CodedError struct {
	Code    string
	Message string
}

func (e *CodedError) Error() string { return e.Code + ": " + e.Message }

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

const (
	codeLocalNotActivated     = "LOCAL_NOT_ACTIVATED"
	codeLocalCredentialBroken = "LOCAL_CREDENTIAL_INVALID"
	codeLocalDeviceIdentity   = "LOCAL_DEVICE_IDENTITY"
	codeLocalMachineChanged   = "LOCAL_MACHINE_CHANGED"
	codeLocalReactivate       = "LOCAL_REACTIVATE"
	codeLocalNoServer         = "LOCAL_NO_SERVER"
	codeLocalNetwork          = "LOCAL_NETWORK"
)

// Hint 错误码的中文自救提示,末尾统一附 [错误码] 供报障定位;未知码回退原始 message。
func Hint(err error) string {
	text, code := hintParts(err)
	if code == "" {
		return text
	}
	return text + " [" + code + "]"
}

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
