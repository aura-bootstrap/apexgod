package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectQwen3Models(models []Model) []Model {
	return append(models,
		dialectCatalogModel("qwen3-tts-cv", "Qwen3-TTS 1.7B CustomVoice · 原生方言音色", "Qwen3-TTS", "内置方言音色（Eric 四川话、Dylan 北京话）与指令情绪控制配音。", "模型中心 shim → dialect-qwen3-runner", "Python / PyTorch", "dialect-qwen3-runner",
			[]string{"config.json", "generation_config.json", "merges.txt", "model.safetensors", "preprocessor_config.json", "text-vocab-config.json", "vocab.json"}, []string{".json", ".txt", ".safetensors"}, nil),
		dialectCatalogModel("qwen3-tts-codec", "Qwen3-TTS 12Hz Speech Codec", "Qwen3-TTS", "Qwen3-TTS 12Hz 语音分词与声学解码器权重。", "模型中心 shim → dialect-qwen3-runner", "Python / PyTorch", "dialect-qwen3-runner",
			[]string{"config.json", "model.safetensors", "preprocessor_config.json"}, []string{".json", ".safetensors"}, []string{"qwen3-tts-cv"}),
		dialectCatalogModel("py-runtime-qwen3", "方言原生音色 TTS Python 运行时", "Python Runtime", "Qwen3-TTS 隔离运行环境的解释器入口绑定。", "模型中心 shim → dialect-qwen3-runner", "运行时描述 JSON", "dialect-qwen3-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectQwen3Models)
	dialectSceneProtocols["dialect.tts-native"] = integration.DialectQwen3TTSProtocol
	dialectGPUScenes["dialect.tts-native"] = true
	dialectComponentAdapters["dialect.tts-native"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-qwen3-runner" && c.Protocol == integration.DialectQwen3TTSProtocol
	}
	dialectSceneProtocols["dialect.rewrite"] = integration.DialectRewriteProtocol
	dialectComponentAdapters["dialect.rewrite"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "llama-runtime" && c.Protocol == integration.DialectRewriteProtocol
	}
}
