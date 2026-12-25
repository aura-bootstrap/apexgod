package registry

func init() {
	for _, id := range []string{
		"vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok",
		"vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style", "py-runtime-vevo2",
	} {
		dialectModelIDs[id] = true
	}
}
