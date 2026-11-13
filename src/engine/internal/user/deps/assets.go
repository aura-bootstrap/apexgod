package deps

import (
	"context"
	"fmt"

	"fengshen-slicer/engine/assetclient"
)

// IDAssets 资源清单探针:启动期 LoadDefault 快照 + 检查期五类目录真 stat。
// 永不 fail:清单缺失回落 exeDir 属降级语义,避免与 mask/voices/fonts 双重门禁。
const IDAssets = "assets"

func registerAssets(r *Registry, env Env) {
	r.Register(IDAssets, assetsProbe(env.Assets, env.AssetsErr))
}

func assetsProbe(assets assetclient.Assets, manifestErr error) Probe {
	return func(_ context.Context) Result {
		if manifestErr != nil {
			return Result{ID: IDAssets, Status: StatusDegraded, Detail: "资源清单不可用，回落安装目录: " + manifestErr.Error()}
		}
		if err := assets.Validate(); err != nil {
			return Result{ID: IDAssets, Status: StatusDegraded, Detail: err.Error()}
		}
		return Result{ID: IDAssets, Status: StatusPass, Detail: fmt.Sprintf("资源清单就绪: %s · 五类资源定位", assets.Root)}
	}
}