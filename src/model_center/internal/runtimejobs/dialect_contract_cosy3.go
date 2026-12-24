package runtimejobs

func init() {
	dialectSceneContracts["dialect.tts-clone"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_tts_clone/v1" && d != nil &&
				opaque(d.AssetID) && d.ReferenceAssetID == "" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && dialectCosy3DialectOK(d.Dialect) && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
}

func dialectCosy3DialectOK(d string) bool {
	switch d {
	case "sichuan", "cantonese", "dongbei", "tianjin", "shanghai":
		return true
	}
	return false
}
