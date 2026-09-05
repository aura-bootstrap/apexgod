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

	"fengshen-slicer/internal/build"
	"fengshen-slicer/internal/config"
)

// Guard 引擎侧授权编排:机器码 + cardkey.json + 信封客户端 组合出
// Activate / Status / FetchCore(verify-task + 解包 + 密钥失配自愈)。
type Guard struct {
	ExeDir string
	Client *Client
	// MachineIDFunc 机器码采集(测试注入);nil = MachineID
	MachineIDFunc func() (string, bool, error)
	// VMHintFunc 虚拟机迹象检测(测试注入);nil = VMHint
	VMHintFunc func() bool
}

// ErrReactivate 密钥失配自愈信号:cardkey.json 已清除,引导用户重新激活。
var ErrReactivate = errors.New("本地授权数据已过期,请重新激活")

// ErrMachineChanged 机器指纹变更信号:当前采集与激活时落盘的机器码不一致
// (换网卡/硬盘,或采集降级翻转),cardkey.json 已清除,须重新激活。
var ErrMachineChanged = errors.New("本机硬件指纹已变化(更换网卡/硬盘?),本地授权已失效,请重新激活")

// ServerURL 授权码服务端线上默认地址(Lambda Function URL,ap-east-1 香港;根路径接受 POST 信封,结尾不加斜杠)。
// 环境变量 CARDKEY_URL 仅内部构建(build.IsInternal)生效(本地开发/拨测);
// 发布版忽略环境变量(防环境变量劫持把授权码/param_key 打到攻击者服务器),也可用
// -ldflags "-X fengshen-slicer/internal/cardkey.ServerURL=..." 覆盖此默认值。
var ServerURL = "https://ovxd6uvmeuto2icxuqtzjzrbpe0qmudq.lambda-url.ap-east-1.on.aws"

// NewGuard 按 exeDir + 服务端地址构造 Guard(项目固定 fengshen)。
// 地址优先级:内部构建读 CARDKEY_URL > 内置线上默认 ServerURL。
// 发布版强制 https:明文 http 会让授权码/param_key 在链路上裸奔。
func NewGuard(exeDir string) *Guard {
	base := ServerURL
	if build.IsInternal() {
		if env := os.Getenv("CARDKEY_URL"); env != "" {
			base = env
		}
	}
	return &Guard{ExeDir: exeDir, Client: &Client{BaseURL: base, Project: "fengshen"}}
}

func (g *Guard) machineID() (string, bool, error) {
	if g.MachineIDFunc != nil {
		return g.MachineIDFunc()
	}
	return MachineID()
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
	return &Client{Project: "fengshen"}
}

// errNoServer 服务端地址未配置(发布版须 ldflags 注入 ServerURL)。
var errNoServer = errors.New("授权码服务端地址未配置")

// checkServer 地址空时快败(否则打到空 URL 报一堆网络错);
// 发布版再强制 https(内部构建允许 http 本地 devlocal)。
func (g *Guard) checkServer() error {
	base := strings.TrimSpace(g.client().BaseURL)
	if base == "" {
		return errNoServer
	}
	if !build.IsInternal() && !strings.HasPrefix(base, "https://") {
		return errors.New("授权码服务端地址须为 https")
	}
	return nil
}

// checkMachineFresh 存储机器码与当前采集比对(审计发现:换硬件后本地凭据照用)。
// 采集成功且不一致 → 清除本地授权 + ErrMachineChanged;
// 采集失败(瞬态 WMI/网卡枚举故障)不清除,放行由服务端裁决。
func (g *Guard) checkMachineFresh(kf *KeyFile) error {
	mh, _, err := g.machineID()
	if err != nil || mh == "" || kf.MachineHash == "" {
		return nil
	}
	if kf.MachineHash != mh {
		ClearKeyFile(g.ExeDir)
		return ErrMachineChanged
	}
	return nil
}

// Status 当前授权状态(未激活返回 ErrNotActivated;机器指纹变更返回 ErrMachineChanged)。
func (g *Guard) Status() (*KeyFile, error) {
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, err
	}
	if err := g.checkMachineFresh(kf); err != nil {
		return nil, err
	}
	return kf, nil
}

// Clear 清除本地激活(cardkey.json);未激活时返回 ErrNotActivated。
func (g *Guard) Clear() error {
	if _, err := LoadKeyFile(g.ExeDir); err != nil {
		return err
	}
	return ClearKeyFile(g.ExeDir)
}

// Activate 激活:采机器码(+降级/虚拟机提示)→ 服务端 activate → param_key DPAPI 落盘 cardkey.json。
// 授权码先做与服务端同则的归一化(O→0、I/L→1 等):proof/WrapAAD/ParamAAD 两端须代同一形态。
// 本机已持有同一授权码的旧 param_key 时携带持有证明走同机幂等重激活
// (服务端轮换 key 并封装回传,客户端解封后落盘)。
func (g *Guard) Activate(ctx context.Context, cardKey string) (*KeyFile, error) {
	if err := g.checkServer(); err != nil {
		return nil, err
	}
	ck, err := NormalizeCardKey(cardKey)
	if err != nil {
		return nil, err
	}
	mh, degraded, err := g.machineID()
	if err != nil {
		return nil, err
	}
	// 同授权码重激活的证明材料:本地旧 param_key(须在请求成功前一直持有)
	var oldPK []byte
	defer func() { zeroBytes(oldPK) }() // 闭包延迟求值:直接 defer zeroBytes(oldPK) 会在此刻固化 nil
	if old, err := LoadKeyFile(g.ExeDir); err == nil && sameCardKey(old.CardKey, ck) {
		if pk, perr := old.ParamKey(); perr == nil {
			oldPK = pk
		}
	}
	pkB64, expiresAt, err := g.client().Activate(ctx, ck, mh, degraded, g.vmHint(), oldPK)
	if err != nil {
		return nil, err
	}
	pk, err := base64.StdEncoding.DecodeString(pkB64)
	if err != nil {
		return nil, fmt.Errorf("param_key 回传非法")
	}
	kf, err := NewKeyFile(ck, mh, pk, time.Now().Unix(), expiresAt, 0)
	if err != nil {
		return nil, fmt.Errorf("密钥落盘加密失败: %v", err)
	}
	if err := SaveKeyFile(g.ExeDir, kf); err != nil {
		return nil, err
	}
	zeroBytes(pk)
	return kf, nil
}

// sameCardKey 归一化比较(与服务端 NormalizeCardKey 同则:大小写/横杠/易混字符不敏感)。
func sameCardKey(a, b string) bool {
	na, ea := NormalizeCardKey(a)
	nb, eb := NormalizeCardKey(b)
	if ea == nil && eb == nil {
		return na == nb
	}
	// 非法形态兜底(理论上 LoadKeyFile 已归一化,此处只是双保险)
	strip := func(s string) string {
		return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
	}
	return strip(a) == strip(b)
}

// Check 轻量校验(关键节点闸门):verify 动作。
func (g *Guard) Check(ctx context.Context) error {
	if err := g.checkServer(); err != nil {
		return err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return err
	}
	if err := g.checkMachineFresh(kf); err != nil {
		return err
	}
	return g.client().Verify(ctx, kf.CardKey, kf.MachineHash)
}

// FetchCore verify-task + 解包:成功返回内存态 CoreProfile(不落盘)。
// 解包失败(本地 param_key 与服务端失配:他机重激活/服务端重签)时自愈:
// 清 cardkey.json 并返回 ErrReactivate 引导重新激活,而非仅中止任务。
// 机器指纹变更先行拦下(ErrMachineChanged),不把旧机器码发去服务端碰 CARD_BOUND_OTHER。
func (g *Guard) FetchCore(ctx context.Context, taskInfo json.RawMessage) (*config.CoreProfile, int64, error) {
	if err := g.checkServer(); err != nil {
		return nil, 0, err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, 0, err
	}
	if err := g.checkMachineFresh(kf); err != nil {
		return nil, 0, err
	}
	pk, err := kf.ParamKey()
	if err != nil {
		// DPAPI 解不出(跨机拷贝/用户变更)= 本地凭据无效,同样走自愈
		ClearKeyFile(g.ExeDir)
		return nil, 0, ErrReactivate
	}
	pack, nonce, ver, err := g.client().FetchParams(ctx, kf.CardKey, kf.MachineHash, taskInfo)
	if err != nil {
		zeroBytes(pk)
		return nil, 0, err
	}
	cp, err := UnpackCoreProfile(pk, pack, kf.CardKey, nonce, ver)
	zeroBytes(pk)
	if err != nil {
		ClearKeyFile(g.ExeDir)
		return nil, 0, ErrReactivate
	}
	// 参数版本回填(下次请求/审计参考)
	if ver != kf.ParamVersion {
		kf.ParamVersion = ver
		SaveKeyFile(g.ExeDir, kf)
	}
	return cp, ver, nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// Fetch 实现 engine.Verifier 接口(等价 FetchCore)。
func (g *Guard) Fetch(ctx context.Context, taskInfo json.RawMessage) (*config.CoreProfile, int64, error) {
	return g.FetchCore(ctx, taskInfo)
}
