package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectVevo2Models(models []Model) []Model {
	const inv = "模型中心 shim → dialect-vevo2-runner"
	return append(models,
		dialectCatalogModel("vevo2-ar", "Vevo2 AR 内容与风格建模权重（川话风格解耦）", "Vevo2", "RMSnow/Vevo2 自回归内容风格模型（Qwen2 架构，原生解耦音色参考与川话风格参考；权重 CC BY-NC-ND 4.0，仅限非商业研究）。Amphion 代码 MIT。", inv, "Python / PyTorch safetensors", "dialect-vevo2-runner",
			[]string{"config.json", "generation_config.json", "model.safetensors", "amphion_config.json", "merges.txt", "vocab.json", "text-vocab.json", "text-vocab-config.json", "added-vocab.json", "special-vocab-map.json"}, []string{".json", ".safetensors", ".txt"}, nil),
		dialectCatalogModel("vevo2-fm", "Vevo2 Flow Matching 声学模型", "Vevo2", "RMSnow/Vevo2 流匹配梅尔谱生成模型（cond_scale_factor=4，50Hz 梅尔；权重 CC BY-NC-ND 4.0，仅限非商业研究）。", inv, "Python / PyTorch safetensors", "dialect-vevo2-runner",
			[]string{"config.json", "model.safetensors", "whisper_stats.pt"}, []string{".json", ".safetensors", ".pt"}, nil),
		dialectCatalogModel("vevo2-cs-tok", "Vevo2 内容-风格离散编码器", "Vevo2", "RMSnow/Vevo2 CocoContentStyle FVQ 量化器（16384 码本，12.5Hz；权重 CC BY-NC-ND 4.0，仅限非商业研究）。", inv, "Python / PyTorch safetensors", "dialect-vevo2-runner",
			[]string{"model.safetensors"}, []string{".safetensors"}, nil),
		dialectCatalogModel("vevo2-pr-tok", "Vevo2 韵律离散编码器", "Vevo2", "RMSnow/Vevo2 CocoStyle 韵律量化器（512 码本，6.25Hz，色度图输入；权重 CC BY-NC-ND 4.0，仅限非商业研究）。", inv, "Python / PyTorch safetensors", "dialect-vevo2-runner",
			[]string{"model.safetensors"}, []string{".safetensors"}, nil),
		dialectCatalogModel("vevo2-vocoder", "Vevo2 Vocos 声码器", "Vevo2", "RMSnow/Vevo2 Vocos 声码器（24kHz 梅尔到波形；权重 CC BY-NC-ND 4.0，仅限非商业研究）。", inv, "Python / PyTorch safetensors", "dialect-vevo2-runner",
			[]string{"config.json", "model.safetensors"}, []string{".json", ".safetensors"}, nil),
		dialectCatalogModel("vevo2-whisper", "OpenAI Whisper medium 特征提取模型", "Whisper", "OpenAI Whisper medium（MIT，用于 Vevo2 内容-风格编码器的语义特征；32 层 1024 维）。", inv, "Python / PyTorch checkpoint", "dialect-vevo2-runner",
			[]string{"medium.pt"}, []string{".pt"}, nil),
		dialectCatalogModel("vevo2-sc-style", "川话风格参考音频包（8 条带精确文本）", "Vevo2 Sichuan Style Refs", "精选 8 条川话风格参考（Apache-2.0 Qwen3-TTS 固定外部川话说话人 Eric / Uncle_Fu 合成非剧情日常川语句，人工交错固定槽序（非按语速或F0排序），8条全部自然语速未重采样且文本互不相同，fixed模式固定选用槽位5，零短剧演员克隆音泄漏、零 MagicData 非商业素材），配合 Vevo2 音色解耦保留演员原音色；Vevo2 权重本身为 CC BY-NC-ND 4.0 仅限非商业研究。", inv, "WAV + 参考文本 JSON", "dialect-vevo2-runner",
			[]string{"refs.json", "sc_ref_00.wav", "sc_ref_01.wav", "sc_ref_02.wav", "sc_ref_03.wav", "sc_ref_04.wav", "sc_ref_05.wav", "sc_ref_06.wav", "sc_ref_07.wav"}, []string{".json", ".wav"}, nil),
		dialectCatalogModel("py-runtime-vevo2", "Vevo2 川话合成 Python 运行时", "Python Runtime", "Vevo2 隔离运行环境的解释器入口绑定（torch 2.7.1+cu126 / transformers 4.57.1 / librosa / openai-whisper 本地源码）。", inv, "运行时描述 JSON", "dialect-vevo2-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectVevo2Models)
	dialectSceneProtocols["dialect.tts-vevo2"] = integration.DialectVevo2Protocol
	dialectGPUScenes["dialect.tts-vevo2"] = true
	dialectComponentAdapters["dialect.tts-vevo2"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-vevo2-runner" && c.Protocol == integration.DialectVevo2Protocol
	}
}
