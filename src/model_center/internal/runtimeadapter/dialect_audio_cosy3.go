package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-clone"] = dialectAudioRoute{
		componentID:      "dialect-cosy3-runner",
		protocol:         "dialect_tts_clone/v1",
		engine:           "cosyvoice3",
		entryName:        "dialect-cosy3-runner.exe",
		interpreterModel: "py-runtime-cosy3",
		primaryDir:       "model",
		expectedFiles: map[string][]string{
			"cosyvoice3":         {"cosyvoice3.yaml", "llm.pt", "flow.pt", "hift.pt", "campplus.onnx", "speech-frontend.onnx"},
			"cosyvoice3-blanken": {"config.json", "generation_config.json", "merges.txt", "model.safetensors", "text-vocab-config.json", "vocab.json"},
			"py-runtime-cosy3":   {"runtime.json"},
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
