package cardkey

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"

	"fengshen-slicer/internal/config"
)

// ParamAAD 参数包 AAD = card_key ‖ task_nonce ‖ param_version(与 cardserver 同式)。
func ParamAAD(cardKey, taskNonce string, paramVersion int64) string {
	return cardKey + "|" + taskNonce + "|" + strconv.FormatInt(paramVersion, 10)
}

// UnpackCoreProfile 用本地 param_key 解参数包为 CoreProfile(AAD 重组校验)。
// 与 cardserver PackParams 互逆;AAD/密文/tag 任一不匹配即失败。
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
	var cp config.CoreProfile
	if err := json.Unmarshal(pt, &cp); err != nil {
		return nil, errors.New("参数包内容非法")
	}
	return &cp, nil
}

// Zeroize 尽力清零 CoreProfile 各字段(切片先置零元素再释放引用)。
// 诚实边界:Go GC 会复制内存,字符串中间副本不可尽清——承诺项限于字段主动置零。
func Zeroize(cp *config.CoreProfile) {
	if cp == nil {
		return
	}
	zeroSlice(cp.Params.FPSChoices)
	zeroSlice(cp.Params.CRFChoices)
	*cp = config.CoreProfile{}
}

func zeroSlice[T any](s []T) {
	var z T
	for i := range s {
		s[i] = z
	}
}
