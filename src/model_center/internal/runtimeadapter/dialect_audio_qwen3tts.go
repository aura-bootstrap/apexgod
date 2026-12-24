package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-native"] = dialectAudioRoute{
		componentID:      "dialect-qwen3-runner",
		protocol:         "dialect_tts_native/v1",
		engine:           "qwen3-tts",
		entryName:        "dialect-qwen3-runner.exe",
		interpreterModel: "py-runtime-qwen3",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"qwen3-tts-cv":      {"config.json", "generation_config.json", "merges.txt", "model.safetensors", "preprocessor_config.json", "text-vocab-config.json", "vocab.json"},
			"qwen3-tts-codec":   {"config.json", "model.safetensors", "preprocessor_config.json"},
			"py-runtime-qwen3":  {"runtime.json"},
		},
		stageLayout: map[string]string{
			"qwen3-tts-cv":    "model",
			"qwen3-tts-codec": "model/speech_tokenizer",
		},
		stageRename: map[string]map[string]string{
			"qwen3-tts-cv": {"text-vocab-config.json": "tokenizer_config.json"},
		},
	}
}
