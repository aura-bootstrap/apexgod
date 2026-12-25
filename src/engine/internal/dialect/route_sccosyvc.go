package dialect

func init() {
	registerRoute("sccosyvc", routeSpec{
		scene:          "dialect.tts-sccosy-src",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-sccosy-src", speaker: "uncle_ins"},
			{scene: "dialect.vc-sccosy", refOrigVocals: true},
		},
	})
}
