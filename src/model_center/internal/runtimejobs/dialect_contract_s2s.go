package runtimejobs

func init() {
	dialectSceneContracts["dialect.s2s"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_s2s/v1" && d != nil &&
				opaque(d.AssetID) && opaque(d.ReferenceAssetID) && d.AssetID != d.ReferenceAssetID &&
				d.Speaker == "" && dialectStyleValid(d.Style) && dialectS2SDialectOK(d.Dialect) && dialectSegmentsValid(d.Segments, false)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
}

func dialectS2SDialectOK(d string) bool {
	switch d {
	case "sichuan", "cantonese", "dongbei", "beijing", "tianjin", "shanghai":
		return true
	}
	return false
}
