package dialect

func init() {
	registerRoute("soulx", routeSpec{
		scene:          "dialect.tts-soulx",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-soulx", style: "sichuan_natural"},
		},
	})
}
