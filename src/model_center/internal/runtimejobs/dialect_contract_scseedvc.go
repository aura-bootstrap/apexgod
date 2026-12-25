package runtimejobs

func dialectSCSeedSourceSpeakerOK(s string) bool {
	switch s {
	case "", "eric", "vivian_tag", "vivian_tag_ins", "uncle_tag", "serena_ins", "uncle_ins":
		return true
	}
	return false
}

func init() {
	dialectSceneContracts["dialect.tts-scseed-src"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_scseed_src/v1" && d != nil &&
				opaque(d.AssetID) && d.ReferenceAssetID == "" && d.Dialect == "sichuan" &&
				dialectSCSeedSourceSpeakerOK(d.Speaker) && dialectStyleValid(d.Style) && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
	dialectSceneContracts["dialect.vc-scseed"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_scseed_vc/v1" && d != nil &&
				opaque(d.AssetID) && opaque(d.ReferenceAssetID) && d.AssetID != d.ReferenceAssetID &&
				d.Dialect == "sichuan" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && dialectSegmentsValid(d.Segments, false)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
}
