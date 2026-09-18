// 列表与密文边界集成测试(DDB Local,单表 redimo):ListCards 整卡 JSON 存储后无投影可言,
// 但 param_key_enc 在 HTTP 响应层(json:"-")仍不得外泄;GetCard 详情全量回读。
package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

func TestListCardsFullRowAndSecretBoundary(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)

	// 激活产生胖行:设备公钥/指纹/param_key 密文全量落库(整卡 JSON,单值项)
	res, err := s.Activate(ctx(), auth(key, strings.Repeat("ef", 32)), "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.ParamKey == "" {
		t.Fatal("激活应回传 param_key")
	}

	// 无筛选与 status 筛选两路都命中,列表字段完整
	for _, f := range []core.CardFilter{{Limit: 50}, {Status: core.StatusBound, Limit: 50}} {
		list, err := s.ListCards(ctx(), f)
		if err != nil {
			t.Fatalf("filter %+v: %v", f, err)
		}
		if len(list.Cards) != 1 {
			t.Fatalf("filter %+v 应命中 1 张,得 %d", f, len(list.Cards))
		}
		c := list.Cards[0]
		if c.PK != key || c.MachineHash == "" || c.Batch != "b1" || c.ValidDays != 30 {
			t.Fatalf("filter %+v 列表字段缺失: %+v", f, c)
		}
		if c.DevicePublicKey != "" || len(c.HardwareFingerprints) != 0 {
			t.Fatalf("filter %+v 列表不得返回设备公钥或硬件指纹: %+v", f, c)
		}
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"param_key_enc", "device_public_key", "hardware_fingerprints"} {
			if strings.Contains(string(b), field) {
				t.Fatalf("列表下发不得含 %s: %s", field, b)
			}
		}
	}

	// status+batch 同给取交集(原 GSI 互斥缺陷修复):命中与不命中两例
	if list, err := s.ListCards(ctx(), core.CardFilter{Status: core.StatusBound, Batch: "b1", Limit: 50}); err != nil || len(list.Cards) != 1 {
		t.Fatalf("status+batch 交集应命中 1 张: %v %d", err, len(list.Cards))
	}
	if list, err := s.ListCards(ctx(), core.CardFilter{Status: core.StatusBound, Batch: "nope", Limit: 50}); err != nil || len(list.Cards) != 0 {
		t.Fatalf("status+batch 交集应命中 0 张: %v %d", err, len(list.Cards))
	}

	// 详情路径:全量回读含密文(服务端内部可用,响应层拦截)
	c, err := s.GetCard(ctx(), key)
	if err != nil {
		t.Fatal(err)
	}
	if c.ParamKeyEnc == "" {
		t.Fatal("GetCard 应全量回读(含 param_key_enc)")
	}
}
