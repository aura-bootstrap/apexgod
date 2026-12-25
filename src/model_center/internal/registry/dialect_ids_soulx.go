package registry

func init() {
	for _, id := range []string{"soulx-podcast-dialect", "s3speech-codec", "py-runtime-soulx"} {
		dialectModelIDs[id] = true
	}
}
