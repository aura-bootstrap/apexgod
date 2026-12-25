package runtimejobs

func init() {
	dialectSceneContracts["dialect.tts-vevo2"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			return b.Component.Protocol == "dialect_tts_vevo2/v1" && d != nil &&
				opaque(d.AssetID) && (d.ReferenceAssetID == "" || opaque(d.ReferenceAssetID)) && d.Speaker == "" &&
				dialectStyleValid(d.Style) && d.Dialect == "sichuan" && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
}
