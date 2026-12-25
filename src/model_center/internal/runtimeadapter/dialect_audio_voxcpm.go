package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-voxcpm"] = dialectAudioRoute{
		componentID:      "dialect-voxcpm-runner",
		protocol:         "dialect_tts_voxcpm/v1",
		engine:           "voxcpm2",
		entryName:        "dialect-voxcpm-runner.exe",
		interpreterModel: "py-runtime-voxcpm",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"voxcpm2":           {"config.json", "model.safetensors", "audiovae.pth", "text-vocab.json", "text-vocab-config.json"},
			"py-runtime-voxcpm": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"voxcpm2": "model",
		},
		stageRename: map[string]map[string]string{
			"voxcpm2": {"text-vocab.json": "tokenizer.json", "text-vocab-config.json": "tokenizer_config.json"},
		},
	}
}
