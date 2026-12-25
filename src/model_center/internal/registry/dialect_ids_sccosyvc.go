package registry

func init() {
	for _, id := range []string{"py-runtime-sccosy-src", "py-runtime-sccosy-vc"} {
		dialectModelIDs[id] = true
	}
}
