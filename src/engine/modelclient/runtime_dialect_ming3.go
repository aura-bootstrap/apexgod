package modelclient

const (
	SceneDialectMing3    = "dialect.tts-ming3"
	DialectMing3Protocol = "dialect_tts_ming3/v1"
)

func modelDialectMing3Scenes() []SceneDefinition {
	return []SceneDefinition{{
		ID:             SceneDialectMing3,
		RequiredModels: []string{"ming3-tts-05b", "py-runtime-ming3"},
		Components:     []string{"dialect-ming3-runner"},
	}}
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectMing3Scenes)
	dialectRuntimeSceneContracts[SceneDialectMing3] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			return b.Component.Protocol == DialectMing3Protocol && d != nil &&
				opaqueRuntimeID(d.AssetID) && d.ReferenceAssetID == "" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && d.Dialect == "sichuan" && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}
