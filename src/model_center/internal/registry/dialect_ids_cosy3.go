package registry

func init() {
	for _, id := range []string{"cosyvoice3", "cosyvoice3-blanken", "py-runtime-cosy3"} {
		dialectModelIDs[id] = true
	}
}
