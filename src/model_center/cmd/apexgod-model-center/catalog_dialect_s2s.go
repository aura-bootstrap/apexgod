package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectS2SModels(models []Model) []Model {
	return append(models,
		dialectCatalogModel("seed-vc-v2", "Seed-VC V2 · 方言口音与风格直转", "Seed-VC", "以目标方言参考语音为条件直接迁移口音与情绪风格。", "模型中心 shim → dialect-s2s-runner", "Python / PyTorch", "dialect-s2s-runner",
			[]string{"ar_base.pth", "cfm_small.pth", "vc_wrapper.yaml", "config.json", "bigvgan_generator.pt"}, []string{".pth", ".yaml", ".json"},
			[]string{"seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus"}),
		dialectCatalogModel("seed-vc-v2-astral", "ASTRAL · Seed-VC V2 内容量化器", "Seed-VC", "Seed-VC V2 窄带与宽带语音内容量化器权重。", "模型中心 shim → dialect-s2s-runner", "Python / PyTorch", "dialect-s2s-runner",
			[]string{"bsq32_light.pth", "bsq2048_light.pth"}, []string{".pth"}, []string{"seed-vc-v2"}),
		dialectCatalogModel("hubert-large-ll60k", "HuBERT Large · Seed-VC V2 SSL 特征", "HuBERT", "为 Seed-VC V2 提供 16kHz 自监督语音特征提取。", "模型中心 shim → dialect-s2s-runner", "Python / Transformers", "dialect-s2s-runner",
			[]string{"config.json", "preprocessor_config.json", "pytorch_model.bin"}, []string{".json", ".bin"}, []string{"seed-vc-v2"}),
		dialectCatalogModel("whisper-small-bpe", "Whisper Small BPE · V2 词表", "Whisper", "Seed-VC V2 窄带内容量化器所需的 Whisper 分词器词表。", "模型中心 shim → dialect-s2s-runner", "Python / Transformers", "dialect-s2s-runner",
			[]string{"vocab-config.json", "vocab.json", "merges.txt"}, []string{".json", ".txt"}, []string{"seed-vc-v2"}),
		dialectCatalogModel("py-runtime-s2s", "方言 S2S Python 运行时", "Python Runtime", "Seed-VC V2 隔离运行环境的解释器入口绑定。", "模型中心 shim → dialect-s2s-runner", "运行时描述 JSON", "dialect-s2s-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectS2SModels)
	dialectSceneProtocols["dialect.s2s"] = integration.DialectS2SProtocol
	dialectGPUScenes["dialect.s2s"] = true
	dialectComponentAdapters["dialect.s2s"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-s2s-runner" && c.Protocol == integration.DialectS2SProtocol
	}
}
