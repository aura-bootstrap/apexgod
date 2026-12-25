package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectVoxcpmModels(models []Model) []Model {
	return append(models,
		dialectCatalogModel("voxcpm2", "VoxCPM2 · 原生川话可控音色克隆", "VoxCPM2", "OpenBMB VoxCPM2 原生支持四川话可控生成与原声参考音色克隆（Apache-2.0，48kHz合成）。", "模型中心 shim → dialect-voxcpm-runner", "Python / PyTorch", "dialect-voxcpm-runner",
			[]string{"config.json", "model.safetensors", "audiovae.pth", "text-vocab.json", "text-vocab-config.json"}, []string{".json", ".safetensors", ".pth"}, nil),
		dialectCatalogModel("py-runtime-voxcpm", "VoxCPM2 方言克隆 Python 运行时", "Python Runtime", "VoxCPM2 隔离运行环境的解释器入口绑定。", "模型中心 shim → dialect-voxcpm-runner", "运行时描述 JSON", "dialect-voxcpm-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectVoxcpmModels)
	dialectSceneProtocols["dialect.tts-voxcpm"] = integration.DialectVoxcpmProtocol
	dialectGPUScenes["dialect.tts-voxcpm"] = true
	dialectComponentAdapters["dialect.tts-voxcpm"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-voxcpm-runner" && c.Protocol == integration.DialectVoxcpmProtocol
	}
}
