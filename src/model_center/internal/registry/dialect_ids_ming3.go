package registry

func init() {
	for _, id := range []string{"ming3-tts-05b", "py-runtime-ming3"} {
		dialectModelIDs[id] = true
	}
}
