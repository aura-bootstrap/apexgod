package dialect

func init() {
	registerRoute("scseedvc", routeSpec{
		scene:          "dialect.tts-scseed-src",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: false,
		dialectFixed:   "sichuan",
		rewrite:        rewriteDialectCues,
		steps: []routeStep{
			{scene: "dialect.tts-scseed-src", speaker: "uncle_ins"},
			{scene: "dialect.vc-scseed", refOrigVocals: true},
		},
	})
}
