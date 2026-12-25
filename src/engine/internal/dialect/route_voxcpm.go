package dialect

func init() {
	registerRoute("voxcpm", routeSpec{
		scene:          "dialect.tts-voxcpm",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-voxcpm", style: "sichuan_natural"},
		},
	})
}
