package deps

import (
	"context"
	"fmt"

	"fengshen-slicer/engine/assetclient"
)

// IDAssets 资源清单探针:启动期 LoadDefault 快照 + 检查期五类目录真 stat。
// 清单缺失只显示降级,绝不回退 exeDir 或自行推导资源目录。
const IDAssets = "assets"

func registerAssets(r *Registry, env Env) {
	r.Register(IDAssets, assetsProbe(env.Assets, env.AssetsErr))
}

func assetsProbe(assets assetclient.Assets, manifestErr error) Probe {
	return func(_ context.Context) Result {
		if manifestErr != nil {
			return Result{ID: IDAssets, Status: StatusDegraded, Detail: "资源清单不可用，清单资源已禁用: " + manifestErr.Error()}
		}
		if err := assets.Validate(); err != nil {
			return Result{ID: IDAssets, Status: StatusDegraded, Detail: err.Error()}
		}
		return Result{ID: IDAssets, Status: StatusPass, Detail: fmt.Sprintf("资源清单就绪: %s · 五类资源定位", assets.Root)}
	}
}
