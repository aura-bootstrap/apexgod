package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectSoulxModels(models []Model) []Model {
	return append(models,
		dialectCatalogModel("soulx-podcast-dialect", "SoulX-Podcast-1.7B-dialect · 跨方言桥接音色克隆", "SoulX-Podcast", "以原声普通话prompt与<|Sichuan|>方言桥接prompt实现跨方言保音色川话克隆（Apache-2.0，24kHz）。", "模型中心 shim → dialect-soulx-runner", "Python / Transformers", "dialect-soulx-runner",
			[]string{
				"config.json", "generation_config.json", "soulxpodcast_config.json",
				"model-00001-of-00003.safetensors", "model-00002-of-00003.safetensors", "model-00003-of-00003.safetensors",
				"model.safetensors.index.json", "flow.pt", "hift.pt", "campplus.onnx",
				"added-vocab.json", "special-vocab-map.json", "merges.txt", "vocab.json",
				"text-vocab.json", "text-vocab-config.json",
			}, []string{".json", ".safetensors", ".pt", ".onnx", ".txt"}, nil),
		dialectCatalogModel("s3speech-codec", "S3 Speech Codec V2 25Hz · 语音离散编码器", "S3SpeechCodec", "SoulX-Podcast 提示语音离散化编码器（ONNX 本地加载，Apache-2.0）。", "模型中心 shim → dialect-soulx-runner", "Python / ONNX / PyTorch", "dialect-soulx-runner",
			[]string{"speech-codec-v2.onnx"}, []string{".onnx"}, nil),
		dialectCatalogModel("py-runtime-soulx", "SoulX 方言克隆 Python 运行时", "Python Runtime", "SoulX 隔离运行环境的解释器入口绑定。", "模型中心 shim → dialect-soulx-runner", "运行时描述 JSON", "dialect-soulx-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectSoulxModels)
	dialectSceneProtocols["dialect.tts-soulx"] = integration.DialectSoulxProtocol
	dialectGPUScenes["dialect.tts-soulx"] = true
	dialectComponentAdapters["dialect.tts-soulx"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-soulx-runner" && c.Protocol == integration.DialectSoulxProtocol
	}
}
