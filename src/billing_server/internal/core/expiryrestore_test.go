package core_test

import (
	"strings"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// 造一张「历史解绑抹期」卡:激活→解绑(新代码保留时长)→直接抹 0 模拟旧版遗迹。
func seedStrippedCard(t *testing.T, s *core.Server) (key string, activatedAt, expiresAt int64) {
	t.Helper()
	key = newCard(t, s)
	if _, err := s.Activate(ctx(), auth(key, "machineA"), "user"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCard(ctx(), key)
	if err := s.Unbind(ctx(), key, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	testutil.StripCardExpiry(t, s, key)
	return key, c.ActivatedAt, c.ExpiresAt
}

func TestPlanExpiryRestore(t *testing.T) {
	s := testutil.NewServer(t)
	base := time.Now()
	testutil.FixNow(s, base)
	key, activatedAt, expiresAt := seedStrippedCard(t, s)

	plan, ok, err := s.PlanExpiryRestore(ctx(), key)
	if err != nil || !ok || plan == nil {
		t.Fatalf("抹期卡应命中: plan=%+v ok=%v err=%v", plan, ok, err)
	}
	if plan.ActivatedAt != activatedAt || plan.ExpiresAt != expiresAt || plan.ValidDays != 30 {
		t.Fatalf("恢复值错误: plan=%+v want act=%d exp=%d", plan, activatedAt, expiresAt)
	}

	// 非候选:bound 卡 / 全新 inactive 卡 / 现行语义解绑(时长仍在)的卡
	bound := newCard(t, s)
	if _, err := s.Activate(ctx(), auth(bound, "machineB"), "user"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PlanExpiryRestore(ctx(), bound); ok {
		t.Fatal("bound 卡不应命中")
	}
	if _, ok, _ := s.PlanExpiryRestore(ctx(), newCard(t, s)); ok {
		t.Fatal("全新卡不应命中")
	}
	kept := newCard(t, s)
	if _, err := s.Activate(ctx(), auth(kept, "machineC"), "user"); err != nil {
		t.Fatal(err)
	}
	if err := s.Unbind(ctx(), kept, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PlanExpiryRestore(ctx(), kept); ok {
		t.Fatal("现行语义解绑卡(时长未抹)不应命中")
	}
	if _, ok, _ := s.PlanExpiryRestore(ctx(), "ZZZZ-ZZZZ-ZZZZ-ZZZ0"); ok {
		t.Fatal("不存在的卡不应命中")
	}
}

func TestApplyExpiryRestore(t *testing.T) {
	s := testutil.NewServer(t)
	base := time.Now()
	testutil.FixNow(s, base)
	key, activatedAt, expiresAt := seedStrippedCard(t, s)

	plan, ok, err := s.ApplyExpiryRestore(ctx(), key, "ops")
	if err != nil || !ok {
		t.Fatalf("订正应成功: plan=%+v ok=%v err=%v", plan, ok, err)
	}
	c, _ := s.GetCard(ctx(), key)
	if c.ExpiresAt != expiresAt || c.ActivatedAt != activatedAt || c.Status != core.StatusInactive {
		t.Fatalf("订正后字段异常: %+v", c)
	}

	// 重复订正不再命中
	if _, ok, _ := s.PlanExpiryRestore(ctx(), key); ok {
		t.Fatal("订正后不应再命中")
	}

	// 审计链追加 restore_expiry
	audit, err := s.AuditList(ctx(), key)
	if err != nil {
		t.Fatal(err)
	}
	last := audit[len(audit)-1]
	if last["action"] != "restore_expiry" || last["actor"] != "ops" {
		t.Fatalf("审计尾条应为 restore_expiry/ops: %v", last)
	}

	// 订正后重激活沿用恢复的到期点(而非重算)
	if _, err := s.Activate(ctx(), auth(key, "machineD"), "user"); err != nil {
		t.Fatalf("订正后重激活应通: %v", err)
	}
	c2, _ := s.GetCard(ctx(), key)
	if c2.ExpiresAt != expiresAt || c2.ActivatedAt != activatedAt {
		t.Fatalf("订正后重激活不得改时长: %+v", c2)
	}
}

// 恢复出来的到期点已过:照实恢复(重激活会被 CARD_EXPIRED 拒,语义诚实)。
func TestApplyExpiryRestoreExpiredPlan(t *testing.T) {
	s := testutil.NewServer(t)
	advance := testutil.FixNow(s, time.Now())
	key, _, expiresAt := seedStrippedCard(t, s)
	advance(40 * 24 * time.Hour)

	if _, ok, err := s.ApplyExpiryRestore(ctx(), key, "ops"); err != nil || !ok {
		t.Fatalf("过期订正也应成功: ok=%v err=%v", ok, err)
	}
	if _, err := s.Activate(ctx(), auth(key, "machineE"), "user"); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardExpired) {
		t.Fatalf("恢复后已过期的卡重激活应 CARD_EXPIRED: %v", err)
	}
	c, _ := s.GetCard(ctx(), key)
	if c.ExpiresAt != expiresAt {
		t.Fatalf("恢复值应照实落库: got %d want %d", c.ExpiresAt, expiresAt)
	}
}
