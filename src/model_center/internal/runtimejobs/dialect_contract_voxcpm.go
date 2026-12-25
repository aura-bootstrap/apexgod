package runtimejobs

func init() {
	dialectSceneContracts["dialect.tts-voxcpm"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_tts_voxcpm/v1" && d != nil &&
				opaque(d.AssetID) && d.ReferenceAssetID == "" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && d.Dialect == "sichuan" && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
}
