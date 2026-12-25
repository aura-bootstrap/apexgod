package runtimejobs

func dialectSCCosySourceSpeakerOK(s string) bool {
	switch s {
	case "", "eric", "vivian_tag", "vivian_tag_ins", "uncle_tag", "serena_ins", "uncle_ins":
		return true
	}
	return false
}

func init() {
	dialectSceneContracts["dialect.tts-sccosy-src"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_sccosy_src/v1" && d != nil &&
				opaque(d.AssetID) && d.ReferenceAssetID == "" && d.Dialect == "sichuan" &&
				dialectSCCosySourceSpeakerOK(d.Speaker) && dialectStyleValid(d.Style) && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
	dialectSceneContracts["dialect.vc-sccosy"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_sccosy_vc/v1" && d != nil &&
				opaque(d.AssetID) && opaque(d.ReferenceAssetID) && d.AssetID != d.ReferenceAssetID &&
				d.Dialect == "sichuan" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && dialectSegmentsValid(d.Segments, false)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
}
