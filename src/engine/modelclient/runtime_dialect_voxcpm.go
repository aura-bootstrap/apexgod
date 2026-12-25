package modelclient

const (
	SceneDialectVoxcpm    = "dialect.tts-voxcpm"
	DialectVoxcpmProtocol = "dialect_tts_voxcpm/v1"
)

func modelDialectVoxcpmScenes() []SceneDefinition {
	return []SceneDefinition{{
		ID:             SceneDialectVoxcpm,
		RequiredModels: []string{"voxcpm2", "py-runtime-voxcpm"},
		Components:     []string{"dialect-voxcpm-runner"},
	}}
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectVoxcpmScenes)
	dialectRuntimeSceneContracts[SceneDialectVoxcpm] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			return b.Component.Protocol == DialectVoxcpmProtocol && d != nil &&
				opaqueRuntimeID(d.AssetID) && d.ReferenceAssetID == "" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && d.Dialect == "sichuan" && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}
