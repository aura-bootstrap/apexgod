package core

import (
	"context"
)

// expiryrestore.go 历史「解绑抹期」卡的一次性核查/订正。
// 旧版 Unbind 把 ExpiresAt/ActivatedAt 一并清零,换机重激活等于白送整期;
// 现行语义为「时长从首次绑定起算,解绑/换绑不重算」。已抹期的存量卡靠审计链
// 恢复:最早一条 activate 的 TS 即首次绑定时刻,+ValidDays 即原到期点。

// ExpiryRestorePlan 订正计划:命中卡的恢复值(只读计算,不写库)。
type ExpiryRestorePlan struct {
	CardKey     string
	ValidDays   int64
	ActivatedAt int64 // 审计链最早 activate 时间(首次绑定时刻)
	ExpiresAt   int64 // ActivatedAt + ValidDays*86400
}

// PlanExpiryRestore 判定 key 是否为待订正卡并给出恢复值。
// 命中条件:卡存在且 status=inactive && unbind_count>0 && expires_at=0。
// ok=false 表示非候选;候选但审计链缺 activate 记录时返回 plan=nil, ok=true(跳过并报告)。
func (s *Server) PlanExpiryRestore(ctx context.Context, key string) (plan *ExpiryRestorePlan, ok bool, err error) {
	c, err := s.store.getCard(ctx, key)
	if err != nil {
		return nil, false, err
	}
	if c == nil || c.Status != StatusInactive || c.UnbindCount == 0 || c.ExpiresAt != 0 {
		return nil, false, nil
	}
	entries, err := s.store.auditList(ctx, key)
	if err != nil {
		return nil, false, err
	}
	var firstActivate int64
	for _, e := range entries {
		if e["action"] != "activate" {
			continue
		}
		ts, _ := e["ts"].(float64)
		if ts <= 0 {
			continue
		}
		if firstActivate == 0 || int64(ts) < firstActivate {
			firstActivate = int64(ts)
		}
	}
	if firstActivate == 0 {
		return nil, true, nil
	}
	return &ExpiryRestorePlan{
		CardKey:     key,
		ValidDays:   c.ValidDays,
		ActivatedAt: firstActivate,
		ExpiresAt:   firstActivate + c.ValidDays*86400,
	}, true, nil
}

// ApplyExpiryRestore 订正单卡:前置条件在 CAS 内复核(并发改动则拒),恢复值现场重算,
// 审计追加 restore_expiry。非候选返回 ok=false。
func (s *Server) ApplyExpiryRestore(ctx context.Context, key, actor string) (*ExpiryRestorePlan, bool, error) {
	plan, ok, err := s.PlanExpiryRestore(ctx, key)
	if err != nil || !ok || plan == nil {
		return plan, ok, err
	}
	err = s.cardOp(ctx, key, "历史解绑抹期订正(时长从首次绑定起算)", actor, "restore_expiry",
		func(c *Card, n *Card) error {
			if c.Status != StatusInactive || c.UnbindCount == 0 || c.ExpiresAt != 0 {
				return cerr(CodeBadRequest, "授权码不存在或当前状态不允许该操作(可能已被并发变更)")
			}
			n.ExpiresAt = plan.ExpiresAt
			n.ActivatedAt = plan.ActivatedAt
			n.Gen++
			return nil
		})
	if err != nil {
		return nil, false, err
	}
	return plan, true, nil
}
