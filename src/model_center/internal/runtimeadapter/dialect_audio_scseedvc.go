package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-scseed-src"] = dialectAudioRoute{
		componentID:      "dialect-scseed-src-runner",
		protocol:         "dialect_scseed_src/v1",
		engine:           "qwen3-tts",
		entryName:        "dialect-scseed-src-runner.exe",
		interpreterModel: "py-runtime-scseed-src",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"qwen3-tts-cv":          {"config.json", "generation_config.json", "merges.txt", "model.safetensors", "preprocessor_config.json", "text-vocab-config.json", "vocab.json"},
			"qwen3-tts-codec":       {"config.json", "model.safetensors", "preprocessor_config.json"},
			"py-runtime-scseed-src": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"qwen3-tts-cv":    "model",
			"qwen3-tts-codec": "model/speech_tokenizer",
		},
		stageRename: map[string]map[string]string{
			"qwen3-tts-cv": {"text-vocab-config.json": "tokenizer_config.json"},
		},
	}
	dialectAudioRoutes["dialect.vc-scseed"] = dialectAudioRoute{
		componentID:      "dialect-scseed-vc-runner",
		protocol:         "dialect_scseed_vc/v1",
		engine:           "seedvc-v2",
		entryName:        "dialect-scseed-vc-runner.exe",
		interpreterModel: "py-runtime-scseed-vc",
		primaryDir:       "seed-vc-v2",
		expectedFiles: map[string][]string{
			"seed-vc-v2":           {"ar_base.pth", "cfm_small.pth", "vc_wrapper.yaml", "config.json", "bigvgan_generator.pt"},
			"seed-vc-v2-astral":    {"bsq32_light.pth", "bsq2048_light.pth"},
			"hubert-large-ll60k":   {"config.json", "preprocessor_config.json", "pytorch_model.bin"},
			"whisper-small-bpe":    {"vocab-config.json", "vocab.json", "merges.txt"},
			"campplus":             {"campplus_cn_common.bin"},
			"py-runtime-scseed-vc": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"seed-vc-v2":         "seed-vc-v2",
			"seed-vc-v2-astral":  "seed-vc-v2-astral",
			"hubert-large-ll60k": "hubert-large-ll60k",
			"whisper-small-bpe":  "whisper-small-bpe",
			"campplus":           "campplus",
		},
		extraDirs: map[string]string{
			"hubert": "hubert-large-ll60k", "whisper_tok": "whisper-small-bpe",
			"astral": "seed-vc-v2-astral", "campplus": "campplus",
		},
		stageRename: map[string]map[string]string{
			"whisper-small-bpe": {"vocab-config.json": "tokenizer_config.json"},
		},
	}
}
