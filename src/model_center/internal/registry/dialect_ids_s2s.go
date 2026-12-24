package registry

func init() {
	for _, id := range []string{"seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "py-runtime-s2s"} {
		dialectModelIDs[id] = true
	}
}
