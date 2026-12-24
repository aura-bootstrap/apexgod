package modelclient

const (
	SceneDialectS2S    = "dialect.s2s"
	DialectS2SProtocol = "dialect_s2s/v1"
)

func modelDialectS2SScenes() []SceneDefinition {
	return []SceneDefinition{{
		ID: SceneDialectS2S,
		RequiredModels: []string{
			"seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus", "py-runtime-s2s",
		},
		Components: []string{"dialect-s2s-runner"},
	}}
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectS2SScenes)
	dialectRuntimeSceneContracts[SceneDialectS2S] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			return b.Component.Protocol == DialectS2SProtocol && d != nil &&
				opaqueRuntimeID(d.AssetID) && opaqueRuntimeID(d.ReferenceAssetID) && d.AssetID != d.ReferenceAssetID &&
				d.Speaker == "" && dialectStyleValid(d.Style) && dialectS2SDialectAllowed(d.Dialect) && dialectSegmentsValid(d.Segments, false)
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}

func dialectS2SDialectAllowed(d string) bool {
	switch d {
	case "sichuan", "cantonese", "dongbei", "beijing", "tianjin", "shanghai":
		return true
	}
	return false
}
