package core

import (
	"strings"
	"testing"
)

// 管理端界面只展示机器码前 16 位分组串,筛选必须能吃这个形态;64 位全长的前缀匹配
// 等价于精确匹配,既有行为不回归。展示优先 device_id、回退 machine_hash,筛选同则——
// 历史卡只有 machine_hash、新卡两者都有且互不相同,两个字段都得能命中。
func TestMachineHitPrefixAndDualField(t *testing.T) {
	dev := strings.Repeat("F70E111122223333", 4) // 64 位,前16 = F70E111122223333
	mh := strings.Repeat("CDA717B2E3F4A5B6", 4)  // 64 位,前16 = CDA717B2E3F4A5B6

	cases := []struct {
		name   string
		card   Card
		filter string
		want   bool
	}{
		{"16位分组串命中device_id", Card{DeviceID: dev, MachineHash: mh}, "F70E-1111-2222-3333", true},
		{"16位分组串命中machine_hash(device_id不同也须命中)", Card{DeviceID: dev, MachineHash: mh}, "CDA7-17B2-E3F4-A5B6", true},
		{"16位分组串两字段都不命中", Card{DeviceID: dev, MachineHash: mh}, "1234-5678-90AB-CDEF", false},
		{"64位全长精确命中", Card{DeviceID: dev, MachineHash: mh}, dev, true},
		{"小写输入被归一化", Card{DeviceID: dev, MachineHash: mh}, "f70e-1111-2222-3333", true},
		{"带空白且无横杠", Card{DeviceID: dev, MachineHash: mh}, "  F70E111122223333\t", true},
		{"只有machine_hash的历史卡", Card{MachineHash: mh}, "CDA7-17B2-E3F4-A5B6", true},
		{"只有device_id的新卡", Card{DeviceID: dev}, "F70E-1111-2222-3333", true},
		{"短前缀命中", Card{DeviceID: dev, MachineHash: mh}, "F70E-1111", true},
		{"库内旧小写行兼容", Card{DeviceID: strings.ToLower(dev)}, "F70E-1111-2222-3333", true},
		{"空串不过滤", Card{DeviceID: dev, MachineHash: mh}, "", true},
		{"全是分隔符归一化后为空", Card{DeviceID: dev, MachineHash: mh}, " - - ", true},
		{"垃圾输入不命中且不panic", Card{DeviceID: dev, MachineHash: mh}, "!!!not-hex!!!", false},
		{"未绑定卡不被任意筛选命中", Card{}, "F70E-1111-2222-3333", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			card := c.card
			if got := machineHit(&card, c.filter); got != c.want {
				t.Fatalf("machineHit(filter=%q) = %v, want %v", c.filter, got, c.want)
			}
		})
	}
}

// skip 是筛选的实际入口,确认 machineHit 被正确接线,且其它维度不受影响。
func TestCardFilterSkipMachineWiring(t *testing.T) {
	dev := strings.Repeat("F70E111122223333", 4)
	card := &Card{PK: "AAAA-BBBB-CCCC-DDDD", DeviceID: dev, CreatedAt: 500}

	if (CardFilter{Machine: "F70E-1111-2222-3333"}).skip(card) {
		t.Fatal("16 位分组串应命中,不该被 skip")
	}
	if !(CardFilter{Machine: "1234-5678-90AB-CDEF"}).skip(card) {
		t.Fatal("不相关的机器码应被 skip")
	}
	if (CardFilter{}).skip(card) {
		t.Fatal("空筛选不该 skip")
	}
	// KeyPrefix 与日期范围维度不受本次改动影响
	if !(CardFilter{Machine: "F70E-1111-2222-3333", KeyPrefix: "ZZZZ"}).skip(card) {
		t.Fatal("授权码前缀不符仍应被 skip")
	}
	if !(CardFilter{Machine: "F70E-1111-2222-3333", From: 600}).skip(card) {
		t.Fatal("created_at 早于下界仍应被 skip")
	}
	if (CardFilter{Machine: "F70E-1111-2222-3333", From: 100, To: 900}).skip(card) {
		t.Fatal("机器码命中且日期在范围内,不该被 skip")
	}
}
