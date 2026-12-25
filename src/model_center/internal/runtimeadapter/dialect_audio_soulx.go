package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-soulx"] = dialectAudioRoute{
		componentID:      "dialect-soulx-runner",
		protocol:         "dialect_tts_soulx/v1",
		engine:           "soulx-podcast",
		entryName:        "dialect-soulx-runner.exe",
		interpreterModel: "py-runtime-soulx",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"soulx-podcast-dialect": {
				"config.json", "generation_config.json", "soulxpodcast_config.json",
				"model-00001-of-00003.safetensors", "model-00002-of-00003.safetensors", "model-00003-of-00003.safetensors",
				"model.safetensors.index.json", "flow.pt", "hift.pt", "campplus.onnx",
				"added-vocab.json", "special-vocab-map.json", "merges.txt", "vocab.json",
				"text-vocab.json", "text-vocab-config.json",
			},
			"s3speech-codec":   {"speech-codec-v2.onnx"},
			"py-runtime-soulx": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"soulx-podcast-dialect": "model",
			"s3speech-codec":        "s3tok",
		},
		extraDirs: map[string]string{
			"s3tok": "s3speech-codec",
		},
		stageRename: map[string]map[string]string{
			"soulx-podcast-dialect": {"text-vocab.json": "tokenizer.json", "text-vocab-config.json": "tokenizer_config.json", "added-vocab.json": "added_tokens.json", "special-vocab-map.json": "special_tokens_map.json"},
			"s3speech-codec":        {"speech-codec-v2.onnx": "speech_tokenizer_v2.onnx"},
		},
	}
}
