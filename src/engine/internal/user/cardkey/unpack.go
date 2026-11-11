package cardkey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"fengshen-slicer/engine/internal/user/config"
)

// reactivateProtocolTag 是 reactivateProof 消息体首段的冻结协议版本常量,**非租户项目号**。
// 去 project 重构(remove-project-concept)刻意保留此字节,使已激活客户端的重激活证明
// 迁移前后逐字节不变(须与 billingserver crypto.go 同名常量一致);不得以"清理 project"为名修改。
const reactivateProtocolTag = "fengshen"

// ParamAAD 参数包 AAD = card_key ‖ task_nonce ‖ param_version(与 billingserver 同式)。
func ParamAAD(cardKey, taskNonce string, paramVersion int64) string {
	return cardKey + "|" + taskNonce + "|" + strconv.FormatInt(paramVersion, 10)
}

// UnpackCoreProfile 用本地 param_key 解参数包为 CoreProfile(AAD 重组校验)。
// 与 billingserver PackParams 互逆;AAD/密文/tag 任一不匹配即失败。
func UnpackCoreProfile(paramKey []byte, p *ParamPack, cardKey, taskNonce string, paramVersion int64) (*config.CoreProfile, error) {
	iv, err := base64.StdEncoding.DecodeString(p.IV)
	if err != nil || len(iv) != 12 {
		return nil, errors.New("参数包 IV 非法")
	}
	ct, err := base64.StdEncoding.DecodeString(p.CT)
	if err != nil {
		return nil, errors.New("参数包密文非法")
	}
	tag, err := base64.StdEncoding.DecodeString(p.Tag)
	if err != nil || len(tag) != 16 {
		return nil, errors.New("参数包 tag 非法")
	}
	block, err := aes.NewCipher(paramKey)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	pt, err := g.Open(nil, iv, append(ct, tag...), []byte(ParamAAD(cardKey, taskNonce, paramVersion)))
	if err != nil {
		return nil, errors.New("参数包校验失败") // 密钥失配/篡改/AAD 错同此
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(pt, &object); err != nil || object == nil {
		return nil, errors.New("参数包内容非法")
	}
	cp := config.DefaultCoreProfile()
	if err := json.Unmarshal(pt, cp); err != nil {
		return nil, errors.New("参数包内容非法")
	}
	return cp, nil
}

// ---- 同机幂等重激活:持有证明 + 新 key 解封(与 billingserver crypto.go 同式互逆) ----

// reactivateProof 持有证明 = hex HMAC-SHA256(paramKey, "reactivate|fengshen|card|machine|ts|nonce")。
// 只有持有当前 param_key 的本机才能算出;服务端用存储 key 重算比对。
func reactivateProof(paramKey []byte, cardKey, machineHash string, ts int64, nonce string) string {
	mac := hmac.New(sha256.New, paramKey)
	fmt.Fprintf(mac, "reactivate|%s|%s|%s|%d|%s", reactivateProtocolTag, cardKey, machineHash, ts, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// wrapAAD 封装 AAD = "paramkey-wrap|" + cardKey + "|" + nonce(nonce 为本次成功尝试的 auth nonce)。
func wrapAAD(cardKey, nonce string) string { return "paramkey-wrap|" + cardKey + "|" + nonce }

// unpackParamKey 用旧 param_key 解封服务端回传的新 param_key:base64(iv12 ‖ ct ‖ tag16),AES-256-GCM。
func unpackParamKey(oldKey []byte, wrappedB64, aad string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(wrappedB64)
	if err != nil || len(raw) < 12+16 {
		return nil, errors.New("封装包形态非法")
	}
	iv, sealed := raw[:12], raw[12:]
	block, err := aes.NewCipher(oldKey)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	pt, err := g.Open(nil, iv, sealed, []byte(aad))
	if err != nil {
		return nil, errors.New("封装包校验失败") // 旧 key 不符/AAD 错/篡改同此
	}
	if len(pt) != 32 {
		return nil, errors.New("封装包内容非法")
	}
	return pt, nil
}

// Zeroize 尽力清零 CoreProfile 各字段(切片先置零元素再释放引用)。
// 诚实边界:Go GC 会复制内存,字符串中间副本不可尽清——承诺项限于字段主动置零。
func Zeroize(cp *config.CoreProfile) {
	if cp == nil {
		return
	}
	zeroSlice(cp.Dedup.TemporalProcessing.FrameRateCandidatesFPS)
	zeroSlice(cp.Dedup.TemporalProcessing.DropCandidatesFPS)
	zeroSlice(cp.Dedup.EncodingVariation.CRFCandidates)
	zeroSlice(cp.Overlay.TopBand.Colors)
	zeroSlice(cp.Overlay.BottomBand.Colors)
	zeroSlice(cp.Overlay.Title.FontColors)
	zeroSlice(cp.Overlay.ScrollingText.FontColors)
	zeroSlice(cp.Overlay.Title.Texts)
	zeroSlice(cp.Overlay.ScrollingText.Texts)
	*cp = config.CoreProfile{}
}

func zeroSlice[T any](s []T) {
	var z T
	for i := range s {
		s[i] = z
	}
}
