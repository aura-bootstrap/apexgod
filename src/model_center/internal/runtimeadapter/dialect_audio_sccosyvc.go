package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-sccosy-src"] = dialectAudioRoute{
		componentID:      "dialect-sccosy-src-runner",
		protocol:         "dialect_sccosy_src/v1",
		engine:           "qwen3-tts",
		entryName:        "dialect-sccosy-src-runner.exe",
		interpreterModel: "py-runtime-sccosy-src",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"qwen3-tts-cv":          {"config.json", "generation_config.json", "merges.txt", "model.safetensors", "preprocessor_config.json", "text-vocab-config.json", "vocab.json"},
			"qwen3-tts-codec":       {"config.json", "model.safetensors", "preprocessor_config.json"},
			"py-runtime-sccosy-src": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"qwen3-tts-cv":    "model",
			"qwen3-tts-codec": "model/speech_tokenizer",
		},
		stageRename: map[string]map[string]string{
			"qwen3-tts-cv": {"text-vocab-config.json": "tokenizer_config.json"},
		},
	}
	dialectAudioRoutes["dialect.vc-sccosy"] = dialectAudioRoute{
		componentID:      "dialect-sccosy-vc-runner",
		protocol:         "dialect_sccosy_vc/v1",
		engine:           "cosyvoice3",
		entryName:        "dialect-sccosy-vc-runner.exe",
		interpreterModel: "py-runtime-sccosy-vc",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"cosyvoice3":           {"cosyvoice3.yaml", "llm.pt", "flow.pt", "hift.pt", "campplus.onnx", "speech-frontend.onnx"},
			"cosyvoice3-blanken":   {"config.json", "generation_config.json", "merges.txt", "model.safetensors", "text-vocab-config.json", "vocab.json"},
			"py-runtime-sccosy-vc": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"cosyvoice3":         "model",
			"cosyvoice3-blanken": "model/CosyVoice-BlankEN",
		},
		stageRename: map[string]map[string]string{
			"cosyvoice3":         {"speech-frontend.onnx": "speech_tokenizer_v3.onnx"},
			"cosyvoice3-blanken": {"text-vocab-config.json": "tokenizer_config.json"},
		},
	}
}
