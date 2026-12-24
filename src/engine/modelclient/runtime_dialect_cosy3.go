package modelclient

const (
	SceneDialectCosy3     = "dialect.tts-clone"
	DialectCosy3Protocol  = "dialect_tts_clone/v1"
)

func modelDialectCosy3Scenes() []SceneDefinition {
	return []SceneDefinition{{
		ID:             SceneDialectCosy3,
		RequiredModels: []string{"cosyvoice3", "cosyvoice3-blanken", "py-runtime-cosy3"},
		Components:     []string{"dialect-cosy3-runner"},
	}}
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectCosy3Scenes)
	dialectRuntimeSceneContracts[SceneDialectCosy3] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			return b.Component.Protocol == DialectCosy3Protocol && d != nil &&
				opaqueRuntimeID(d.AssetID) && d.ReferenceAssetID == "" && d.Speaker == "" &&
				dialectStyleValid(d.Style) && dialectCosy3DialectAllowed(d.Dialect) && dialectSegmentsValid(d.Segments, true)
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}

func dialectCosy3DialectAllowed(d string) bool {
	switch d {
	case "sichuan", "cantonese", "dongbei", "tianjin", "shanghai":
		return true
	}
	return false
}
