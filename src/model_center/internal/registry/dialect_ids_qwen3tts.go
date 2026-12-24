package registry

func init() {
	for _, id := range []string{"qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-qwen3"} {
		dialectModelIDs[id] = true
	}
}
