package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectMing3Models(models []Model) []Model {
	return append(models,
		dialectCatalogModel("ming3-tts-05b", "Ming-3.0-tts-0.5B · 川渝方言音色嵌入克隆", "MingTTS", "DIALECT chuanyu方言控制与CAM++纯音色嵌入跨方言克隆（MIT许可，原生44.1kHz）。", "模型中心 shim → dialect-ming3-runner", "Python / PyTorch", "dialect-ming3-runner",
			[]string{"config.json", "model.safetensors", "campplus.onnx", "text-vocab.json", "text-vocab-config.json", "vocab.json", "merges.txt", "added-vocab.json", "special-vocab-map.json"}, []string{".json", ".safetensors", ".onnx", ".txt"}, nil),
		dialectCatalogModel("py-runtime-ming3", "Ming3 方言克隆 Python 运行时", "Python Runtime", "Ming3 隔离运行环境的解释器入口绑定。", "模型中心 shim → dialect-ming3-runner", "运行时描述 JSON", "dialect-ming3-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectMing3Models)
	dialectSceneProtocols["dialect.tts-ming3"] = integration.DialectMing3Protocol
	dialectGPUScenes["dialect.tts-ming3"] = true
	dialectComponentAdapters["dialect.tts-ming3"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-ming3-runner" && c.Protocol == integration.DialectMing3Protocol
	}
}
