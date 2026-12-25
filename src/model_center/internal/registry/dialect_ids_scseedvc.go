package registry

func init() {
	for _, id := range []string{"py-runtime-scseed-src", "py-runtime-scseed-vc"} {
		dialectModelIDs[id] = true
	}
}
