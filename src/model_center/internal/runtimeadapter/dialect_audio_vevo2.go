package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.tts-vevo2"] = dialectAudioRoute{
		componentID:      "dialect-vevo2-runner",
		protocol:         "dialect_tts_vevo2/v1",
		engine:           "vevo2",
		entryName:        "dialect-vevo2-runner.exe",
		interpreterModel: "py-runtime-vevo2",
		primaryDir:       "ar",
		expectedFiles: map[string][]string{
			"vevo2-ar": {
				"config.json", "generation_config.json", "model.safetensors", "amphion_config.json",
				"merges.txt", "vocab.json", "text-vocab.json", "text-vocab-config.json",
				"added-vocab.json", "special-vocab-map.json",
			},
			"vevo2-fm":         {"config.json", "model.safetensors", "whisper_stats.pt"},
			"vevo2-cs-tok":     {"model.safetensors"},
			"vevo2-pr-tok":     {"model.safetensors"},
			"vevo2-vocoder":    {"config.json", "model.safetensors"},
			"vevo2-whisper":    {"medium.pt"},
			"vevo2-sc-style":   {"refs.json", "sc_ref_00.wav", "sc_ref_01.wav", "sc_ref_02.wav", "sc_ref_03.wav", "sc_ref_04.wav", "sc_ref_05.wav", "sc_ref_06.wav", "sc_ref_07.wav"},
			"py-runtime-vevo2": {"runtime.json"},
		},
		stageLayout: map[string]string{
			"vevo2-ar":       "ar",
			"vevo2-fm":       "fm",
			"vevo2-cs-tok":   "cs",
			"vevo2-pr-tok":   "pr",
			"vevo2-vocoder":  "voc",
			"vevo2-whisper":  "whisper",
			"vevo2-sc-style": "sc_style",
		},
		extraDirs: map[string]string{
			"fm":       "vevo2-fm",
			"cs":       "vevo2-cs-tok",
			"pr":       "vevo2-pr-tok",
			"voc":      "vevo2-vocoder",
			"whisper":  "vevo2-whisper",
			"sc_style": "vevo2-sc-style",
		},
		stageRename: map[string]map[string]string{
			"vevo2-ar": {
				"text-vocab.json":        "tokenizer.json",
				"text-vocab-config.json": "tokenizer_config.json",
				"added-vocab.json":       "added_tokens.json",
				"special-vocab-map.json": "special_tokens_map.json",
			},
		},
	}
}
