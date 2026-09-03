package cardkey

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Client 卡密服务端(Function URL)客户端信封:activate/verify/verify-task。
// 所有请求带 auth{card_key,machine_hash,ts,nonce};网络层错误指数退避重试(1s/2s/4s)。
type Client struct {
	BaseURL string       // Function URL(根路径接受 POST 信封)
	Project string       // 项目标识(fengshen)
	HTTP    *http.Client // 可注入(测试/自定义超时)
	// Sleep 退避等待(测试注入);nil = time.Sleep
	Sleep func(time.Duration)
	// Now 时钟(测试注入);nil = time.Now
	Now func() time.Time
}

// auth 请求认证段(与 cardserver internal/core Auth 同构)。
type auth struct {
	CardKey     string `json:"card_key"`
	MachineHash string `json:"machine_hash"`
	TS          int64  `json:"ts"`
	Nonce       string `json:"nonce"`
}

type envelope struct {
	Project  string          `json:"project"`
	Action   string          `json:"action"`
	TaskInfo json.RawMessage `json:"task_info,omitempty"`
	Auth     auth            `json:"auth"`
}

// Resp 服务端统一响应(与 cardserver Resp 同构)。
type Resp struct {
	OK           bool           `json:"ok"`
	Code         string         `json:"code,omitempty"`
	Message      string         `json:"message,omitempty"`
	ParamKey     string         `json:"param_key,omitempty"` // base64,仅 activate 回传
	ExpiresAt    int64          `json:"expires_at,omitempty"`
	ParamPack    *ParamPack     `json:"param_pack,omitempty"`
	ParamVersion int64          `json:"param_version,omitempty"`
	Extra        map[string]any `json:"-"` // 预留
}

// ParamPack 参数包(v/iv/ct/tag,与 cardserver types 同构)。
type ParamPack struct {
	V   int    `json:"v"`
	IV  string `json:"iv"`
	CT  string `json:"ct"`
	Tag string `json:"tag"`
}

// 可重试的服务端错误码(网络层重试之外的软失败)。
var retryableCodes = map[string]bool{
	"SERVER_BUSY":  true,
	"RATE_LIMITED": true,
}

// backoff 重试间隔(失败后等待):1s/2s/4s,共重试 3 次(总尝试 4 次)。
var backoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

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

// call 发一次信封请求;网络错误/5xx/可重试错误码按 1s/2s/4s 退避重试 3 次。
// 返回的 Resp.OK=false 时即终态业务错误(不再重试)。
func (c *Client) call(ctx context.Context, action string, taskInfo json.RawMessage, a auth) (*Resp, error) {
	var lastErr error
	for attempt := 0; attempt <= len(backoff); attempt++ {
		if attempt > 0 {
			c.sleep(backoff[attempt-1])
		}
		resp, retry, err := c.callOnce(ctx, action, taskInfo, a)
		if err != nil {
			lastErr = err
			if !retry {
				return nil, err
			}
			continue
		}
		if resp.OK || !retryableCodes[resp.Code] {
			return resp, nil
		}
		lastErr = fmt.Errorf("%s: %s", resp.Code, resp.Message)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("请求失败")
	}
	return nil, fmt.Errorf("重试 %d 次后仍失败: %v", len(backoff), lastErr)
}

func (c *Client) callOnce(ctx context.Context, action string, taskInfo json.RawMessage, a auth) (resp *Resp, retry bool, err error) {
	body, err := json.Marshal(envelope{Project: c.Project, Action: action, TaskInfo: taskInfo, Auth: a})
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
		return nil, true, fmt.Errorf("网络连接失败: %v", err) // 网络错误可重试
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

// Activate 激活:成功返回(param_key 明文, expires_at)。
func (c *Client) Activate(ctx context.Context, cardKey, machineHash string) (paramKeyB64 string, expiresAt int64, err error) {
	a, err := c.newAuth(cardKey, machineHash)
	if err != nil {
		return "", 0, err
	}
	r, err := c.call(ctx, "activate", nil, a)
	if err != nil {
		return "", 0, err
	}
	if !r.OK {
		return "", 0, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ParamKey == "" {
		return "", 0, fmt.Errorf("服务端未回传 param_key")
	}
	return r.ParamKey, r.ExpiresAt, nil
}

// Verify 轻量校验(关键节点调用):nil=通过;否则 *CodedError。
func (c *Client) Verify(ctx context.Context, cardKey, machineHash string) error {
	a, err := c.newAuth(cardKey, machineHash)
	if err != nil {
		return err
	}
	r, err := c.call(ctx, "verify", nil, a)
	if err != nil {
		return err
	}
	if !r.OK {
		return &CodedError{Code: r.Code, Message: r.Message}
	}
	return nil
}

// FetchParams verify-task:拿参数包。返回参数包 + 本次 nonce(AAD 重组要用) + param_version。
func (c *Client) FetchParams(ctx context.Context, cardKey, machineHash string, taskInfo json.RawMessage) (*ParamPack, string, int64, error) {
	a, err := c.newAuth(cardKey, machineHash)
	if err != nil {
		return nil, "", 0, err
	}
	r, err := c.call(ctx, "verify-task", taskInfo, a)
	if err != nil {
		return nil, "", 0, err
	}
	if !r.OK {
		return nil, "", 0, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ParamPack == nil {
		return nil, "", 0, fmt.Errorf("服务端未回传参数包")
	}
	return r.ParamPack, a.Nonce, r.ParamVersion, nil
}

// CodedError 带错误码的业务错误(ChineseHint 给出用户提示)。
type CodedError struct {
	Code    string
	Message string
}

func (e *CodedError) Error() string { return e.Code + ": " + e.Message }

// codeHints 错误码 → 中文自救提示(与 Flutter 侧 cardkey.dart 同表)。
var codeHints = map[string]string{
	"CARD_NOT_FOUND":    "卡密不存在,请核对后重新输入",
	"CARD_BANNED":       "该卡密已被封禁,请联系发行方",
	"CARD_BOUND_OTHER":  "该卡密已绑定其他电脑,请联系发行方解绑或换卡",
	"CARD_EXPIRED":      "卡密已到期,请续期或购买新卡",
	"REPLAY":            "请求被拒绝(防重放),请重试",
	"TS_SKEW":           "本机时间与服务器偏差过大,请校准系统时间后重试",
	"RATE_LIMITED":      "操作过于频繁,请稍后再试",
	"TASK_INFO_INVALID": "任务参数非法(客户端版本过旧),请升级软件",
	"PROJECT_UNKNOWN":   "项目未注册(客户端版本过旧),请升级软件",
	"UNAUTHORIZED":      "未授权访问",
	"SERVER_BUSY":       "服务繁忙,请稍后再试",
	"NO_PARAMS":         "参数库未配置,请联系发行方",
	"BAD_REQUEST":       "请求非法(客户端版本过旧),请升级软件",
}

// Hint 错误码的中文自救提示;未知码回退服务端原始 message。
func Hint(err error) string {
	switch {
	case errors.Is(err, ErrNotActivated):
		return "尚未激活卡密,请先激活"
	case errors.Is(err, ErrReactivate):
		return ErrReactivate.Error()
	case errors.Is(err, errNoServer):
		return errNoServer.Error() + "(请升级或联系发行方)"
	}
	var ce *CodedError
	if errors.As(err, &ce) {
		if h, ok := codeHints[ce.Code]; ok {
			return h
		}
		return ce.Message
	}
	return "网络连接失败,请检查网络或代理后重试"
}
