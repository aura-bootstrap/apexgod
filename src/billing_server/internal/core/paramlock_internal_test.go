// 配置版本锁定的纯函数单测(内部包:直接覆盖未导出的比较/路由/规范化/取值四个原语)。
package core

import "testing"

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"2.12.16", "2.9.0", 1},  // 按段数值比,不是字典序("12" > "9")
		{"2.9.0", "2.12.16", -1}, //
		{"10.0.0", "9.9.9", 1},   // 主版本段数值比
		{"1.2", "1.2.0", 0},      // 段数不等以 0 补齐
		{"1.2", "1.2.1", -1},     //
		{"1.2.0", "1.2", 0},      // 补零后相等
		{"", "0.0.0", 0},         // 空串等同 0
		{"0.0.0", "2.12.16", -1}, // 老客户端缺省版本比任何真实版本小
		{"1.02.3", "1.2.3", 0},   // 前导零
		{"2.12.16", "2.12.16.1", -1},
		{"1.2.x", "1.2.y", -1}, // 非数字段退回字符串比较,保证确定性
		{"1.2.y", "1.2.x", 1},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Errorf("compareVersion(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPickLock(t *testing.T) {
	// 故意乱序传入:pickLock 自己挑阈值最小者,不依赖索引已排序
	locks := []ParamLockEntry{
		{ID: 2, MaxClientVersion: "1.3.4"},
		{ID: 1, MaxClientVersion: "1.2.3"},
	}
	cases := []struct {
		clientVer string
		wantID    int64
		wantOK    bool
	}{
		{"0.0.0", 1, true},    // 不上报版本的老客户端 → 最早的锁定线
		{"1.2.3", 1, true},    // 闭区间:阈值本身命中该线
		{"1.2.4", 2, true},    // 超过 v1 阈值,落到下一条
		{"1.3.4", 2, true},    //
		{"1.3.5", 0, false},   // 超出全部锁定线 → 当前线(最新)
		{"2.12.16", 0, false}, //
	}
	for _, c := range cases {
		id, ok := pickLock(locks, c.clientVer)
		if id != c.wantID || ok != c.wantOK {
			t.Errorf("pickLock(%q) = (%d, %v), want (%d, %v)", c.clientVer, id, ok, c.wantID, c.wantOK)
		}
	}
	if id, ok := pickLock(nil, "0.0.0"); ok || id != 0 {
		t.Errorf("无锁定线时应不命中: (%d, %v)", id, ok)
	}
}

// TestPickLockV22RoutingBoundary 是 v2.12.13 断供事故的回归线,禁止改动。
// 事故形态:删旧 schema 键后未先建锁定线,在网 2.12.13 客户端读到零值静默失效。
// 本用例锁死「阈值闭区间上界命中、越过阈值不命中」这一路由判据;任何断代删除
// (含模型中心唯一入口删 highlight.scoring/device)都必须先建锁定线再删字段,
// 不得为了让新用例通过而修改这里的期望值。
func TestPickLockV22RoutingBoundary(t *testing.T) {
	locks := []ParamLockEntry{
		{ID: 1, MaxClientVersion: "2.12.13", Version: 22},
	}
	cases := []struct {
		clientVer string
		wantID    int64
		wantOK    bool
	}{
		{unknownClientVersion, 1, true},
		{"2.12.13", 1, true},
		{"2.12.17", 0, false},
	}
	for _, c := range cases {
		id, ok := pickLock(locks, c.clientVer)
		if id != c.wantID || ok != c.wantOK {
			t.Errorf("pickLock(%q) = (%d, %v), want (%d, %v)", c.clientVer, id, ok, c.wantID, c.wantOK)
		}
	}
}

func TestNormalizeClientVersion(t *testing.T) {
	ok := map[string]string{
		"2.12.16":    "2.12.16",
		"  2.12.16 ": "2.12.16", // 去空白
		"2.012.3":    "2.12.3",  // 去前导零,防同阈值换写法绕过唯一性检查
		"2":          "2",
		"0.0.0":      "0.0.0",
		"1.2.3.4":    "1.2.3.4",
	}
	for in, want := range ok {
		got, err := normalizeClientVersion(in)
		if err != nil || got != want {
			t.Errorf("normalizeClientVersion(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	bad := []string{"", "   ", "abc", "2.12.x", "2.-1", "1.2.3.4.5", "v2.12.16", "99999999999999999999.1"}
	for _, in := range bad {
		if got, err := normalizeClientVersion(in); err == nil {
			t.Errorf("normalizeClientVersion(%q) 应拒,实得 %q", in, got)
		}
	}
}

func TestClientVersionFrom(t *testing.T) {
	cases := []struct {
		name string
		ti   map[string]any
		want string
	}{
		{"正常上报", map[string]any{"band": true, "ver": "2.12.16"}, "2.12.16"},
		{"缺失(老客户端)", map[string]any{"band": true}, unknownClientVersion},
		{"nil task_info", nil, unknownClientVersion},
		{"空串", map[string]any{"ver": ""}, unknownClientVersion},
		{"纯空白", map[string]any{"ver": "   "}, unknownClientVersion},
		{"类型不对", map[string]any{"ver": 212}, unknownClientVersion},
		{"带空白", map[string]any{"ver": " 2.12.16 "}, "2.12.16"},
	}
	for _, c := range cases {
		if got := clientVersionFrom(c.ti); got != c.want {
			t.Errorf("%s: clientVersionFrom(%v) = %q, want %q", c.name, c.ti, got, c.want)
		}
	}
}
