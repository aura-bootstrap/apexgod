package dialect

func init() {
	registerRoute("cosy3", routeSpec{
		scene:          "dialect.tts-clone",
		needsRef:       false,
		speakerAllowed: false,
	})
}
