package runtimeadapter

func init() {
	dialectAudioRoutes["dialect.s2s"] = dialectAudioRoute{
		componentID:      "dialect-s2s-runner",
		protocol:         "dialect_s2s/v1",
		engine:           "seedvc-v2",
		entryName:        "dialect-s2s-runner.exe",
		interpreterModel: "py-runtime-s2s",
		primaryDir:       "seed-vc-v2",
		expectedFiles: map[string][]string{
			"seed-vc-v2":              {"ar_base.pth", "cfm_small.pth", "vc_wrapper.yaml", "config.json", "bigvgan_generator.pt"},
			"seed-vc-v2-astral":       {"bsq32_light.pth", "bsq2048_light.pth"},
			"hubert-large-ll60k":      {"config.json", "preprocessor_config.json", "pytorch_model.bin"},
			"whisper-small-bpe":       {"vocab-config.json", "vocab.json", "merges.txt"},
			"campplus":                {"campplus_cn_common.bin"},
			"py-runtime-s2s":          {"runtime.json"},
		},
		stageLayout: map[string]string{
			"seed-vc-v2":              "seed-vc-v2",
			"seed-vc-v2-astral":       "seed-vc-v2-astral",
			"hubert-large-ll60k":      "hubert-large-ll60k",
			"whisper-small-bpe":       "whisper-small-bpe",
			"campplus":                "campplus",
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
