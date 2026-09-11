// 批次自动累加 + 参数历史/回滚 + 机器码大小写互通(DDB 集成测试)。
package core_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/testutil"
)

// ---- 批次自动累加 ----

func TestBatchAutoAssign(t *testing.T) {
	s := testutil.NewServer(t)
	if n, err := s.BatchNext(ctx()); err != nil || n != 1 {
		t.Fatalf("初始 next 应为 1,得 %d (%v)", n, err)
	}
	// 缺省 batch → 服务端分配 1
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, ValidDays: 1, Actor: "t"})
	if err != nil {
		t.Fatalf("缺省 batch 应自动分配: %v", err)
	}
	c, err := s.GetCard(ctx(), keys[0])
	if err != nil || c.Batch != "1" {
		t.Fatalf("自动批次应为 1,得 %q (%v)", c.Batch, err)
	}
	if n, _ := s.BatchNext(ctx()); n != 2 {
		t.Fatalf("分配后 next 应为 2,得 %d", n)
	}
	// 显式纯数字大于计数器 → 跟进
	if _, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "5", ValidDays: 1, Actor: "t"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.BatchNext(ctx()); n != 6 {
		t.Fatalf("数字批次 5 后 next 应为 6,得 %d", n)
	}
	// 显式非数字 → 计数器不动
	if _, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "online-smoke", ValidDays: 1, Actor: "t"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.BatchNext(ctx()); n != 6 {
		t.Fatalf("非数字批次不应动计数器,得 next=%d", n)
	}
	// 显式数字 ≤ 计数器 → 原样使用、计数器不动
	keys, _ = s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "3", ValidDays: 1, Actor: "t"})
	c, _ = s.GetCard(ctx(), keys[0])
	if c.Batch != "3" {
		t.Fatalf("显式 3 应原样,得 %q", c.Batch)
	}
	if n, _ := s.BatchNext(ctx()); n != 6 {
		t.Fatalf("显式小数字不应回退计数器,得 next=%d", n)
	}
}

// ---- 机器码大小写互通 ----

func TestMachineCaseInterop(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	lower := strings.Repeat("ab", 32)
	upper := strings.ToUpper(lower)

	// 归一化 canonical=大写
	got, err := core.NormalizeMachineHash(lower)
	if err != nil || got != upper {
		t.Fatalf("归一化应大写: %q (%v)", got, err)
	}
	// 小写激活 → 大写 verify 通(库内旧小写行同理兼容)
	if _, err := s.Activate(ctx(), auth(key, lower), "user"); err != nil {
		t.Fatalf("小写激活应通过: %v", err)
	}
	if _, err := s.Verify(ctx(), auth(key, upper)); err != nil {
		t.Fatalf("大写 verify 应通过: %v", err)
	}
	// 列表过滤大小写不敏感
	for _, m := range []string{upper, lower} {
		list, err := s.ListCards(ctx(), core.CardFilter{Machine: m})
		if err != nil || len(list.Cards) != 1 {
			t.Fatalf("machine=%s 过滤应命中 1 张,得 %d (%v)", m, len(list.Cards), err)
		}
	}
}

// ---- 参数历史与回滚 ----

func TestParamsHistoryAndRollback(t *testing.T) {
	s := testutil.NewServer(t)
	v1, err := s.PutParams(ctx(), json.RawMessage(`{"a":1}`), "admin", 0)
	if err != nil || v1 != 1 {
		t.Fatalf("首配应 v1,得 %d (%v)", v1, err)
	}
	v2, err := s.PutParams(ctx(), json.RawMessage(`{"a":2}`), "root", v1)
	if err != nil || v2 != 2 {
		t.Fatalf("二版应 v2,得 %d (%v)", v2, err)
	}
	hist, err := s.ParamsHistory(ctx())
	if err != nil || len(hist) != 2 {
		t.Fatalf("历史应 2 条,得 %d (%v)", len(hist), err)
	}
	if hist[0].Version != 2 || hist[0].Actor != "root" || hist[1].Version != 1 {
		t.Fatalf("历史应新→旧且带 actor,得 %+v", hist)
	}
	// 历史详情:完整 payload + 元数据
	d, err := s.GetParamsHistoryDetail(ctx(), 2)
	if err != nil || d.Version != 2 || d.Actor != "root" || string(d.Payload) != `{"a":2}` {
		t.Fatalf("详情应带完整 payload 与 actor,得 %+v (%v)", d, err)
	}
	if d.SavedAt <= 0 {
		t.Fatalf("详情应带 saved_at,得 %+v", d)
	}
	// 不存在/非法版本即拒
	if _, err := s.GetParamsHistoryDetail(ctx(), 99); err == nil {
		t.Fatal("读取不存在历史详情应报错")
	}
	if _, err := s.GetParamsHistoryDetail(ctx(), 0); err == nil {
		t.Fatal("version<1 应报错")
	}
	// 回滚到 v1 → 新版本 v3,payload 复原
	v3, err := s.RollbackParams(ctx(), 1, "root")
	if err != nil || v3 != 3 {
		t.Fatalf("回滚应产生 v3,得 %d (%v)", v3, err)
	}
	row, err := s.GetParams(ctx())
	if err != nil || string(row.Payload) != `{"a":1}` {
		t.Fatalf("回滚后 payload 应复原,得 %s (%v)", row.Payload, err)
	}
	hist, _ = s.ParamsHistory(ctx())
	if len(hist) != 3 || hist[0].Version != 3 {
		t.Fatalf("回滚应留新历史行,得 %+v", hist)
	}
	// 不存在的历史版本即拒
	if _, err := s.RollbackParams(ctx(), 99, "root"); err == nil {
		t.Fatal("回滚不存在版本应报错")
	}
}

// ---- 版本生成剔除已下线键 ----

func TestParamsPruneRetiredKeys(t *testing.T) {
	s := testutil.NewServer(t)
	// ①携带已下线开关(曲线调色/色彩平衡,b0d6403 下线)写版本 → 主行与历史行均剔除,存活键保留
	v1, err := s.PutParams(ctx(), json.RawMessage(
		`{"concat":{"target_length":900},"params":{"curves_enable":true,"colorbalance_enable":false,"noise":{"min":1,"max":3}}}`),
		"admin", 0)
	if err != nil {
		t.Fatalf("写版本失败: %v", err)
	}
	row, err := s.GetParams(ctx())
	if err != nil {
		t.Fatal(err)
	}
	for _, dead := range []string{"curves_enable", "colorbalance_enable"} {
		if strings.Contains(string(row.Payload), dead) {
			t.Fatalf("主行应剔除已下线键 %s,得 %s", dead, row.Payload)
		}
	}
	if !strings.Contains(string(row.Payload), `"noise"`) || !strings.Contains(string(row.Payload), `"target_length":900`) {
		t.Fatalf("存活键应原样保留,得 %s", row.Payload)
	}
	d, err := s.GetParamsHistoryDetail(ctx(), v1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(d.Payload), "curves_enable") {
		t.Fatalf("历史行应同步剔除已下线键,得 %s", d.Payload)
	}
	// ②无残留时 payload 字节不变(回归历史详情精确匹配语义)
	v2, err := s.PutParams(ctx(), json.RawMessage(`{"a":1}`), "admin", v1)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := s.GetParamsHistoryDetail(ctx(), v2)
	if err != nil || string(d2.Payload) != `{"a":1}` {
		t.Fatalf("无残留 payload 应字节不变,得 %s (%v)", d2.Payload, err)
	}
	// ③直接落一条下线前的脏历史行(模拟 b0d6403 之前写入),回滚产生的新版本同样剔除
	dirty := `{"params":{"curves_enable":true,"noise":{"min":1,"max":3}}}`
	now := s.Now().Unix()
	_, err = s.DB.PutItem(ctx(), &dynamodb.PutItemInput{
		TableName: aws.String(s.TableParamsHist),
		Item: map[string]types.AttributeValue{
			"pk":       &types.AttributeValueMemberS{Value: "__params__"},
			"sk":       &types.AttributeValueMemberS{Value: fmt.Sprintf("%020d", 9)},
			"payload":  &types.AttributeValueMemberS{Value: dirty},
			"version":  &types.AttributeValueMemberN{Value: "9"},
			"saved_at": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", now)},
			"actor":    &types.AttributeValueMemberS{Value: "admin"},
		},
	})
	if err != nil {
		t.Fatalf("落脏历史行失败: %v", err)
	}
	v3, err := s.RollbackParams(ctx(), 9, "root")
	if err != nil {
		t.Fatalf("回滚脏版本失败: %v", err)
	}
	row, err = s.GetParams(ctx())
	if err != nil || row.Version != v3 {
		t.Fatal(err)
	}
	if strings.Contains(string(row.Payload), "curves_enable") || !strings.Contains(string(row.Payload), `"noise"`) {
		t.Fatalf("回滚新版本应剔除已下线键且保留存活键,得 %s", row.Payload)
	}
}
