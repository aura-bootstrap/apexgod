package dialect

func init() {
	registerRoute("s2s", routeSpec{
		scene:          "dialect.s2s",
		needsRef:       true,
		speakerAllowed: false,
	})
}
