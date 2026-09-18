package core

import (
	"context"
)

// ratelimit.go 固定窗口限频(窗口序号编进键 rl:<scope>:<id>:<win>,INCR 原子计数,
// 旧窗键 TTL 自然过期)+ 连续失败锁(rl:fail:<scope>:<id>,JSON 整值 CAS)。

// Hit 固定窗口计数:windowSec 内第 n 次返回当前计数;超限由调用方判定。
func (s *Server) Hit(ctx context.Context, scope, id string, windowSec int64) (int64, error) {
	return s.store.hit(ctx, scope, id, windowSec)
}

// FailLock 连续失败锁:记录一次失败,达到 limit 返回锁定秒(>0);
// 未达返回 0。成功路径调 ResetFail 清零。
func (s *Server) FailLock(ctx context.Context, scope, id string, limit, lockSec int64) (int64, error) {
	return s.store.failLock(ctx, scope, id, limit, lockSec)
}

// LockedFor 查询锁定剩余秒(0=未锁)。
func (s *Server) LockedFor(ctx context.Context, scope, id string) (int64, error) {
	return s.store.lockedFor(ctx, scope, id)
}

// ResetFail 成功路径清零失败计数。
func (s *Server) ResetFail(ctx context.Context, scope, id string) error {
	return s.store.resetFail(ctx, scope, id)
}
