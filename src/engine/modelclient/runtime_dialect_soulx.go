package modelclient

const (
	SceneDialectSoulx    = "dialect.tts-soulx"
	DialectSoulxProtocol = "dialect_tts_soulx/v1"
)

func modelDialectSoulxScenes() []SceneDefinition {
	return []SceneDefinition{{
		ID:             SceneDialectSoulx,
		RequiredModels: []string{"soulx-podcast-dialect", "s3speech-codec", "py-runtime-soulx"},
		Components:     []string{"dialect-soulx-runner"},
	}}
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectSoulxScenes)
	dialectRuntimeSceneContracts[SceneDialectSoulx] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			return b.Component.Protocol == DialectSoulxProtocol && d != nil &&
				opaqueRuntimeID(d.AssetID) && d.ReferenceAssetID == "" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && d.Dialect == "sichuan" && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}
