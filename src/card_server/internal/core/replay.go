package core

import (
	"context"
)

// replay.go 防重放:ts 偏差 ±300s + nonce 烧写(nonce:<n> meta-only,600s 过期)。
// 所有带 auth 的请求(activate/verify/verify-task)都过此道。
//
// 不变量:nonceTTLSec ≥ 2×tsSkewSec(600 = 2×300)。ts 在窗内的请求其 nonce 键
// 必须活过整个可接受时间窗,否则旧 nonce 过期后同 (ts,nonce) 可二次通过。

const (
	tsSkewSec   = 300
	nonceTTLSec = 600 // 不许小于 2×tsSkewSec
)

// CheckTS ts 窗判定(无状态,不落库)。HandleRequest 在任何 DDB 写之前先过这道。
func (s *Server) CheckTS(a Auth) error {
	now := s.Now().Unix()
	if a.TS < now-tsSkewSec || a.TS > now+tsSkewSec {
		return cerr(CodeTSSkew, "请求时间偏差过大,请校准系统时间后重试")
	}
	return nil
}

// CheckNonce nonce 烧写:CreateTypeIfAbsent 已存在即 REPLAY。须在限频之后、业务副作用之前调用。
func (s *Server) CheckNonce(ctx context.Context, a Auth) error {
	if a.Nonce == "" || len(a.Nonce) > 64 {
		return cerr(CodeBadRequest, "nonce 缺失或非法")
	}
	created, err := s.store.burnNonce(ctx, a.Nonce)
	if err != nil {
		return err
	}
	if !created {
		return cerr(CodeReplay, "请求已使用(疑似重放),请重新发起")
	}
	return nil
}
