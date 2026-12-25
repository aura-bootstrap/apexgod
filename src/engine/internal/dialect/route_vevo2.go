package dialect

func init() {
	registerRoute("vevo2", routeSpec{
		scene:          "dialect.tts-vevo2",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-vevo2", style: "sichuan_natural"},
		},
	})
}
