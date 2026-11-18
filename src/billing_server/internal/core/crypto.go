package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 授权码字母表:Crockford base32(0-9 A-Z 去 I/L/O/U),16 符号 = 80 bit 熵。
// 解码侧归一化:O/o→0、I/i/L/l→1、大小写不敏感、横杠空格忽略(需求 1.4)。
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// GenerateCardKey crypto/rand 取 10 字节 → 16 个 base32 符号 → XXXX-XXXX-XXXX-XXXX。
func GenerateCardKey() (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	var sb strings.Builder
	for i := 0; i < 16; i++ {
		// 依次取 5 bit:bit 序 = i*5 .. i*5+4;跨字节才读下一字节
		bit := i * 5
		v := uint(b[bit/8]) << 8
		if bit/8+1 < len(b) {
			v |= uint(b[bit/8+1])
		}
		idx := (v >> (11 - (bit % 8))) & 0x1f
		sb.WriteByte(crockford[idx])
		if i%4 == 3 && i != 15 {
			sb.WriteByte('-')
		}
	}
	return sb.String(), nil
}

// NormalizeCardKey 用户输入归一化:去横杠/空格、大写、易混字符映射;
// 返回带横杠标准形,非法长度/字符报错。
func NormalizeCardKey(in string) (string, error) {
	up := strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, in))
	var sb strings.Builder
	for _, r := range up {
		switch r {
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if !strings.ContainsRune(crockford, r) {
			return "", fmt.Errorf("授权码含非法字符 %q", string(r))
		}
		sb.WriteRune(r)
	}
	raw := sb.String()
	if len(raw) != 16 {
		return "", fmt.Errorf("授权码长度须为 16 位(当前 %d 位)", len(raw))
	}
	return raw[0:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:16], nil
}

// DecodeKey 解析 profile 里的密钥:base64(解后须 32 字节)或 32 字节原样字符串。
// name 为配置键名,仅用于生成可读错误(secrets.masterKey / secrets.sessionKey 共用)。
func DecodeKey(name, s string) ([]byte, error) {
	if s == "" {
		return nil, fmt.Errorf("%s 未配置", name)
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if len(s) == 32 {
		return []byte(s), nil
	}
	return nil, fmt.Errorf("%s 须为 32 字节原文或 base64(32 字节)", name)
}

// IssueParamKey 激活签发:32 字节随机参数密钥(一机一密,每次激活重签)。
func IssueParamKey() ([]byte, error) {
	k := make([]byte, 32)
	_, err := rand.Read(k)
	return k, err
}

// SealWithMaster 主密钥信封加密:返回 base64(iv‖ct‖tag)。落库 param_key_enc 用。
func SealWithMaster(master, plain []byte) (string, error) {
	g, err := gcm(master)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	ct := g.Seal(nil, iv, plain, nil)
	return base64.StdEncoding.EncodeToString(append(iv, ct...)), nil
}

// OpenWithMaster SealWithMaster 的逆操作。
func OpenWithMaster(master []byte, enc string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(raw) < 12+16 {
		return nil, errors.New("param_key_enc 形态非法")
	}
	g, err := gcm(master)
	if err != nil {
		return nil, err
	}
	return g.Open(nil, raw[:12], raw[12:], nil)
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("密钥须 32 字节")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// ParamAAD 参数包 AAD = card_key ‖ task_nonce ‖ param_version(design 安全协议)。
func ParamAAD(cardKey, taskNonce string, paramVersion int64) string {
	return cardKey + "|" + taskNonce + "|" + strconv.FormatInt(paramVersion, 10)
}

// PackParams AES-256-GCM 加密参数对象:随机 12 字节 IV,同明文每次密文不同。
func PackParams(key []byte, obj any, aad string) (*ParamPack, error) {
	pt, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	g, err := gcm(key)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}
	sealed := g.Seal(nil, iv, pt, []byte(aad))
	ct, tag := sealed[:len(sealed)-16], sealed[len(sealed)-16:]
	return &ParamPack{
		V:   3,
		IV:  base64.StdEncoding.EncodeToString(iv),
		CT:  base64.StdEncoding.EncodeToString(ct),
		Tag: base64.StdEncoding.EncodeToString(tag),
	}, nil
}

// UnpackParams PackParams 的逆操作;AAD/密文/tag 任一被篡改即失败。
// 供集成测试与客户端参考实现复现(客户端 Go 另有自己的实现)。
func UnpackParams(key []byte, p *ParamPack, aad string, out any) error {
	iv, err := base64.StdEncoding.DecodeString(p.IV)
	if err != nil || len(iv) != 12 {
		return errors.New("IV 非法")
	}
	ct, err := base64.StdEncoding.DecodeString(p.CT)
	if err != nil {
		return errors.New("密文非法")
	}
	tag, err := base64.StdEncoding.DecodeString(p.Tag)
	if err != nil || len(tag) != 16 {
		return errors.New("tag 非法")
	}
	g, err := gcm(key)
	if err != nil {
		return err
	}
	pt, err := g.Open(nil, iv, append(ct, tag...), []byte(aad))
	if err != nil {
		return errors.New("参数包校验失败")
	}
	return json.Unmarshal(pt, out)
}

// ---- 同机幂等重激活:持有证明 + 新 key 封装(S1 协议)----
// 防夺号/防乒乓:仅凭 授权码+机器码 不能让服务端轮换 param_key;
// 必须证明持有当前 param_key(HMAC),新 key 用旧 key 加密回传,明文不再过网。

// reactivateProtocolTag 是 ReactivateProof 消息体首段的冻结协议版本常量,**非租户项目号**。
// 历史遗留:去 project 重构(remove-project-concept)刻意保留此字节,以使已激活客户端持有的
// 重激活证明在迁移前后逐字节不变。任何人不得以"清理 project"为名修改它——
// 改动 = 全体已激活用户的 proof 失配 = 被迫重新激活。守卫测试见 TestReactivateProofFrozenProtocolTag。
const reactivateProtocolTag = "fengshen"

// ReactivateProof 持有证明 = hex HMAC-SHA256(paramKey, "reactivate|fengshen|card|machine|ts|nonce")。
// 消息体首段是冻结协议常量 reactivateProtocolTag(非租户项目号,详见其注释);
// ts/nonce 取自本次信封(服务端已先过 ts 窗与 nonce 烧写),证明不可跨请求重放。
func ReactivateProof(paramKey []byte, cardKey, machineHash string, ts int64, nonce string) string {
	mac := hmac.New(sha256.New, paramKey)
	fmt.Fprintf(mac, "reactivate|%s|%s|%s|%d|%s", reactivateProtocolTag, cardKey, machineHash, ts, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// WrapAAD 新 param_key 封装的 GCM 附加数据:绑定授权码与本次 nonce。
func WrapAAD(cardKey, nonce string) string { return "paramkey-wrap|" + cardKey + "|" + nonce }

// WrapParamKey 用旧 param_key 把新 param_key AES-256-GCM 封装,回 base64(iv‖ct‖tag)。
func WrapParamKey(oldKey, newKey []byte, aad string) (string, error) {
	g, err := gcm(oldKey)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(iv, g.Seal(nil, iv, newKey, []byte(aad))...)), nil
}

// UnpackParamKey WrapParamKey 的逆操作(客户端/冒烟工具用)。
func UnpackParamKey(oldKey []byte, wrappedB64, aad string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(wrappedB64)
	if err != nil || len(raw) < 12+16+1 {
		return nil, errors.New("封装 key 形态非法")
	}
	g, err := gcm(oldKey)
	if err != nil {
		return nil, err
	}
	pt, err := g.Open(nil, raw[:12], raw[12:], []byte(aad))
	if err != nil {
		return nil, errors.New("封装 key 校验失败")
	}
	return pt, nil
}

// NormalizeMachineHash 机器码归一化:须为 64 位十六进制(SHA256 输出),统一大写(canonical)。
// 挡住 "shared01" 这类共享占位符——机器码形态不合法即视为伪造。
// 大小写互通:比对侧 EqualFold 兼容库内旧版客户端留下的小写行。
func NormalizeMachineHash(in string) (string, error) {
	h := strings.ToUpper(strings.TrimSpace(in))
	if len(h) != 64 {
		return "", fmt.Errorf("机器码形态非法(须 64 位十六进制,当前 %d 字符)", len(h))
	}
	for _, r := range h {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'F') {
			return "", fmt.Errorf("机器码形态非法(含非十六进制字符 %q)", string(r))
		}
	}
	return h, nil
}

// ConstantTimeEqual 恒定时间比较(Bearer 口令用,防时序侧信道)。
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// ZeroizeBytes 原地清零敏感密钥材料(param_key 明文等),缩短内存驻留窗口。
func ZeroizeBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// ---- 管理员密码哈希:PBKDF2-HMAC-SHA256(标准库 crypto/pbkdf2,零外部依赖)----

const (
	pbkdf2Iter    = 210000          // 迭代次数(OWASP 量级;仅登录/改密时计算,会话期不重复)
	pbkdf2KeyLen  = 32              // 派生密钥字节数
	pbkdf2Prefix  = "pbkdf2-sha256" // pass_hash 编码前缀
	pbkdf2SaltLen = 16              // 每用户随机盐字节数
)

// GenSalt crypto/rand 取 16 字节盐(每用户独立,防彩虹表)。
func GenSalt() ([]byte, error) {
	s := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(s); err != nil {
		return nil, err
	}
	return s, nil
}

// NewPassEpoch 账号新建(含删后同名重建)的初始 pass_epoch:随机值而非恒 1。
// 会话令牌只锚定 (username, pass_epoch);硬删后重建若 epoch 归 1,
// 上一化身 12h 内签发的旧令牌会静默复活(含已被 logout 吊销的),删号即不再等于吊销。
// 随机初值使 epoch 实际锚定当前化身。改密/重置仍走 bump(+1),语义不变。
func NewPassEpoch() (int64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	// [2, 2^62):避开历史初值 1,恒正(DDB Number 直存)
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return int64(v>>2) + 2, nil
}

// HashPassword PBKDF2-HMAC-SHA256 派生,编码为 "pbkdf2-sha256$<iter>$<salt_b64>$<hash_b64>"。
func HashPassword(pw string, salt []byte) (string, error) {
	dk, err := pbkdf2.Key(sha256.New, pw, salt, pbkdf2Iter, pbkdf2KeyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s$%d$%s$%s", pbkdf2Prefix, pbkdf2Iter,
		base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(dk)), nil
}

// VerifyPassword 解析编码串重算 PBKDF2,恒定时间比对。形态/迭代/盐非法即失败(不报错,返回 false)。
func VerifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != pbkdf2Prefix {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	dk, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(dk, want) == 1
}

// ---- 无状态签名会话令牌:mini-JWT,HMAC-SHA256(标准库)----

// sessionPayload 令牌载荷:用户名 + 口令纪元(改密/重置即 bump,旧令牌随之失效)+ 到期 Unix 秒。
// K=令牌类型:空=普通会话(兼容在途旧令牌);KindRemember=记住令牌(长效,仅 renew 端点可换发)。
type sessionPayload struct {
	U     string `json:"u"`
	Epoch int64  `json:"e"`
	Exp   int64  `json:"exp"`
	K     string `json:"k,omitempty"`
}

// KindRemember 记住令牌类型标记:会话校验拒绝它,renew 端点只接受它(双向隔离)。
const KindRemember = "r"

// SignSession 签发 "base64url(payload).base64url(HMAC-SHA256(payload_b64, secret))"。
func SignSession(secret []byte, user string, epoch, exp int64) (string, error) {
	return signPayload(secret, sessionPayload{U: user, Epoch: epoch, Exp: exp})
}

// SignRemember 签发记住令牌:与 SignSession 同构,仅 K=KindRemember。
func SignRemember(secret []byte, user string, epoch, exp int64) (string, error) {
	return signPayload(secret, sessionPayload{U: user, Epoch: epoch, Exp: exp, K: KindRemember})
}

func signPayload(secret []byte, pl sessionPayload) (string, error) {
	pt, err := json.Marshal(pl)
	if err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(pt)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// VerifySession 验签 + 反序列化;签名不符或形态非法即 ok=false。
// 到期(exp)与口令纪元(epoch)由调用方结合 s.Now() 与用户记录核对(便于禁用/改密即时失效)。
func VerifySession(secret []byte, token string) (sessionPayload, bool) {
	i := strings.IndexByte(token, '.')
	if i <= 0 || i == len(token)-1 {
		return sessionPayload{}, false
	}
	p, sig := token[:i], token[i+1:]
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return sessionPayload{}, false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(p))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return sessionPayload{}, false
	}
	pt, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return sessionPayload{}, false
	}
	var pl sessionPayload
	if err := json.Unmarshal(pt, &pl); err != nil {
		return sessionPayload{}, false
	}
	return pl, true
}
