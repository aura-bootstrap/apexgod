package dialect

func init() {
	registerRoute("scclone", routeSpec{
		scene:          "dialect.tts-clone",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-clone", style: "sichuan_natural"},
		},
	})
}
