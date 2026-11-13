package devapp

// 开发版本地 Verifier:与用户版 userapp.prefetchedVerifier 同构,区别只在参数来源
// (本地参数库而非服务端下发)与授权判据(development.key 本地绑定而非卡密云校验)。
//
// 启动任务时先取一次参数并 MergeCore 校验,随后把预取结果交给引擎——引擎在 Run 开头
// 再 Fetch 一次拿到同一份 core,结束时 ZeroizeCore 清零内存秘方。

import (
	"context"
	"encoding/json"

	"fengshen-slicer/engine/internal/dev/config"
)

type localParamsVerifier struct {
	check   func(context.Context) error
	core    *config.CoreProfile
	version int64
}

func (v *localParamsVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	return v.core, v.version, nil
}

func (v *localParamsVerifier) Check(ctx context.Context) error {
	return v.check(ctx)
}

func (v *localParamsVerifier) zeroize(local *config.Config) {
	if v.core == nil {
		return
	}
	merged := config.MergeCore(local, v.core)
	merged.ZeroizeCore()
	local.Concurrency = config.ConcurrencyCfg{}
	*v.core = config.CoreProfile{}
	v.core = nil
}
