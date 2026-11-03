package cardkey

import (
	"fmt"
	"strings"
)

// crockford 字母表:0-9 A-Z 去 I/L/O/U(与服务端 crypto.go 同表)。
const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NormalizeCardKey 与 billing_server NormalizeCardKey 逐字同则的客户端归一化:
// 去横杠/空格、大写、易混字符映射(O/o→0、I/i/L/l→1),返回带横杠标准形。
//
// 为什么客户端必须归一化(对抗评审发现):服务端先归一化再算 ReactivateProof /
// WrapAAD / ParamAAD;客户端若代入用户原始输入(如把数字 0 打成字母 O),
// 两端 HMAC/GCM 的输入串不同——首激活能成(服务端宽容),此后解包必败、
// 重激活 proof 恒不符,合法持码人被硬锁只能解绑。两端须代同一形态。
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
		if !strings.ContainsRune(crockfordAlphabet, r) {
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
