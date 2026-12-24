package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectCosy3Models(models []Model) []Model {
	return append(models,
		dialectCatalogModel("cosyvoice3", "Fun-CosyVoice3-0.5B · 方言指令克隆合成", "CosyVoice", "以原说话人参考音频与方言指令合成方言配音。", "模型中心 shim → dialect-cosy3-runner", "Python / PyTorch", "dialect-cosy3-runner",
			[]string{"cosyvoice3.yaml", "llm.pt", "flow.pt", "hift.pt", "campplus.onnx", "speech-frontend.onnx"}, []string{".yaml", ".pt", ".onnx"}, nil),
		dialectCatalogModel("cosyvoice3-blanken", "CosyVoice3 BlankEN · Qwen 底座与分词", "CosyVoice", "Fun-CosyVoice3 的 Qwen2 文本编码底座与 BPE 词表。", "模型中心 shim → dialect-cosy3-runner", "Python / Transformers", "dialect-cosy3-runner",
			[]string{"config.json", "generation_config.json", "merges.txt", "model.safetensors", "text-vocab-config.json", "vocab.json"}, []string{".json", ".txt", ".safetensors"}, []string{"cosyvoice3"}),
		dialectCatalogModel("py-runtime-cosy3", "方言克隆 TTS Python 运行时", "Python Runtime", "CosyVoice3 隔离运行环境的解释器入口绑定。", "模型中心 shim → dialect-cosy3-runner", "运行时描述 JSON", "dialect-cosy3-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectCosy3Models)
	dialectSceneProtocols["dialect.tts-clone"] = integration.DialectCosy3Protocol
	dialectGPUScenes["dialect.tts-clone"] = true
	dialectComponentAdapters["dialect.tts-clone"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-cosy3-runner" && c.Protocol == integration.DialectCosy3Protocol
	}
}
