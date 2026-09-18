package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"sync/atomic"
)

// 审计条目(单表 redimo:audit:<pk> Hash,field=auditSK(ts),只增)。
// 去 project 重构后 pk 直接取 CardKey:业务审计=裸授权码(或 "*"/"__params__"),
// 账号管理审计=adminAuditPrefix#username("__admin__#<user>");二者由 CardKey 承载完整 pk。
type auditEntry struct {
	Actor   string `json:"actor"`
	Action  string `json:"action"` // generate/ban/unban/unbind/params_update/activate
	CardKey string `json:"card_key"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
	TS      int64  `json:"ts"` // 单表 redimo 审计元素内嵌时间戳(原 sk 首段上移进值体)
}

// 同秒内的插入序靠进程内单调序号保证(秒级 ts 在快速连续操作下会撞,
// 纯随机后缀会把审计链打乱);随机尾防多实例同秒同序号撞键。
var auditSeq atomic.Int64

func auditSK(ts int64) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%013d#%010d#%s", ts, auditSeq.Add(1), hex.EncodeToString(b))
}

// appendAuditLog 业务态落库后的审计追加(D1=A):失败仅记日志,不回滚业务态。
func (s *Server) appendAuditLog(ctx context.Context, pk string, e auditEntry) {
	if err := s.store.appendAudit(ctx, pk, e); err != nil {
		log.Printf("cardkey: 审计追加失败 pk=%s action=%s: %v", MaskCard(pk), e.Action, err)
	}
}

// AuditList 按 pk 时间序返回审计链(需求 4.2)。pk 即完整分区键:业务审计传裸授权码,
// 账号审计传 adminAuditPrefix#username。store 层 HScanPage 翻页取尽,不丢尾部。
func (s *Server) AuditList(ctx context.Context, pk string) ([]map[string]any, error) {
	return s.store.auditList(ctx, pk)
}
