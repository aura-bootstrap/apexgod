package modelclient

const (
	SceneDialectVevo2    = "dialect.tts-vevo2"
	DialectVevo2Protocol = "dialect_tts_vevo2/v1"
)

func modelDialectVevo2Scenes() []SceneDefinition {
	return []SceneDefinition{{
		ID: SceneDialectVevo2,
		RequiredModels: []string{
			"vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok",
			"vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style", "py-runtime-vevo2",
		},
		Components: []string{"dialect-vevo2-runner"},
	}}
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectVevo2Scenes)
	dialectRuntimeSceneContracts[SceneDialectVevo2] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			return b.Component.Protocol == DialectVevo2Protocol && d != nil &&
				opaqueRuntimeID(d.AssetID) && (d.ReferenceAssetID == "" || opaqueRuntimeID(d.ReferenceAssetID)) && d.Speaker == "" &&
				dialectStyleValid(d.Style) && d.Dialect == "sichuan" && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}
