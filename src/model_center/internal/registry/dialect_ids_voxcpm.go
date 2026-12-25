package registry

func init() {
	for _, id := range []string{"voxcpm2", "py-runtime-voxcpm"} {
		dialectModelIDs[id] = true
	}
}
