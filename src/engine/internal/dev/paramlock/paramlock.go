// Package paramlock 是开发版本地参数库的锁定线路由原语。
//
// 语义逐条移植服务端 src/billing_server/internal/core/paramlock.go:开发版把服务端
// 参数库的角色就地实现,锁定线模型必须与线上完全一致,否则开发版验证过的路由行为
// 不等于用户版的行为。服务端代码不动,本包由镜像测试(paramlock_mirror_test.go)
// 用服务端同一组用例表守护一致性。
//
// 锁定线是只读快照:可看、可拷贝,不能改、不能回滚——改它等于把新 schema 写回给老客户端,
// 正是本机制要防的事。要变更就删掉重锁一条。
package paramlock

import (
	"fmt"
	"strconv"
	"strings"
)

// Entry 锁定线索引条目(不含 payload,列表与路由用)。
type Entry struct {
	ID               int64  `json:"id"`
	MaxClientVersion string `json:"max_client_version"` // 闭区间上界:客户端版本 <= 此值命中本线
	Version          int64  `json:"version"`            // 快照来源的参数版本号
	CreatedAt        int64  `json:"created_at"`
	Actor            string `json:"actor"`
}

// Detail 单条锁定线详情(含 payload;只读查看/拷贝用)。
type Detail struct {
	Entry
	Payload []byte `json:"payload"`
}

// UnknownClientVersion 客户端未上报版本时的统一取值:比任何真实版本都小 → 命中最早的锁定线。
const UnknownClientVersion = "0.0.0"

// CompareVersion 比较点分版本号:逐段按整数比,段数不等以 0 补齐(缺段与空段都算 0);
// 某段两侧不都是纯数字时退回字符串比较(容忍 "2.12.16-beta" 这类尾缀)。返回 -1/0/1。
func CompareVersion(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	seg := func(parts []string, i int) (int, bool) {
		if i >= len(parts) || parts[i] == "" {
			return 0, true // 缺段/空段按 0,使 "1.2" == "1.2.0"
		}
		v, err := strconv.Atoi(parts[i])
		return v, err == nil
	}
	for i := 0; i < n; i++ {
		ai, aNum := seg(as, i)
		bi, bNum := seg(bs, i)
		if aNum && bNum {
			switch {
			case ai < bi:
				return -1
			case ai > bi:
				return 1
			}
			continue
		}
		var av, bv string
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if c := strings.Compare(av, bv); c != 0 {
			return c
		}
	}
	return 0
}

// ClientVersionFrom 取 task_info.ver;缺失/空/非字符串一律按 0.0.0(存量老客户端不上报版本)。
func ClientVersionFrom(ti map[string]any) string {
	if v, ok := ti["ver"].(string); ok {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return UnknownClientVersion
}

// NormalizeClientVersion 校验并规范化阈值:点分非负整数,最多 4 段。
// 规范化去掉前导零与空白("2.012.3 " → "2.12.3"),保证同阈值不因写法不同而绕过唯一性检查。
func NormalizeClientVersion(v string) (string, error) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", fmt.Errorf("客户端版本阈值必填")
	}
	segs := strings.Split(s, ".")
	if len(segs) > 4 {
		return "", fmt.Errorf("客户端版本阈值最多 4 段")
	}
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		n, err := strconv.Atoi(seg)
		if err != nil || n < 0 {
			return "", fmt.Errorf("客户端版本阈值须为点分非负整数(如 2.12.16)")
		}
		out = append(out, strconv.Itoa(n))
	}
	return strings.Join(out, "."), nil
}

// PickLock 路由决策:在阈值 >= clientVer 的锁定线里取阈值最小的一条。纯函数,便于单测。
func PickLock(locks []Entry, clientVer string) (int64, bool) {
	var (
		bestID  int64
		bestVer string
		found   bool
	)
	for _, l := range locks {
		if CompareVersion(l.MaxClientVersion, clientVer) < 0 {
			continue // 阈值低于客户端版本:该线服务更老的客户端
		}
		if !found || CompareVersion(l.MaxClientVersion, bestVer) < 0 {
			bestID, bestVer, found = l.ID, l.MaxClientVersion, true
		}
	}
	return bestID, found
}
