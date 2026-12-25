package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-ming3"] = dialectAudioRoute{
		componentID:      "dialect-ming3-runner",
		protocol:         "dialect_tts_ming3/v1",
		engine:           "ming3-tts",
		entryName:        "dialect-ming3-runner.exe",
		interpreterModel: "py-runtime-ming3",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"ming3-tts-05b":    {"config.json", "model.safetensors", "campplus.onnx", "text-vocab.json", "text-vocab-config.json", "vocab.json", "merges.txt", "added-vocab.json", "special-vocab-map.json"},
			"py-runtime-ming3": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"ming3-tts-05b": "model",
		},
		stageRename: map[string]map[string]string{
			"ming3-tts-05b": {"text-vocab.json": "tokenizer.json", "text-vocab-config.json": "tokenizer_config.json", "added-vocab.json": "added_tokens.json", "special-vocab-map.json": "special_tokens_map.json"},
		},
	}
}
