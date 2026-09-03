package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 卡密字母表:Crockford base32(0-9 A-Z 去 I/L/O/U),16 符号 = 80 bit 熵。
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
			return "", fmt.Errorf("卡密含非法字符 %q", string(r))
		}
		sb.WriteRune(r)
	}
	raw := sb.String()
	if len(raw) != 16 {
		return "", fmt.Errorf("卡密长度须为 16 位(当前 %d 位)", len(raw))
	}
	return raw[0:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:16], nil
}

// DecodeKey 解析环境变量密钥:base64(解后须 32 字节)或 32 字节原样字符串。
func DecodeKey(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("MASTER_KEY 未配置")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if len(s) == 32 {
		return []byte(s), nil
	}
	return nil, errors.New("MASTER_KEY 须为 32 字节原文或 base64(32 字节)")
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

// ConstantTimeEqual 恒定时间比较(Bearer 口令用,防时序侧信道)。
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
