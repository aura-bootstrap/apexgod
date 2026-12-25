package dialect

func init() {
	registerRoute("ming3", routeSpec{
		scene:          "dialect.tts-ming3",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-ming3", style: "sichuan_natural"},
		},
	})
}
