package modelclient

const (
	SceneDialectSCCosySrc    = "dialect.tts-sccosy-src"
	SceneDialectSCCosyVC     = "dialect.vc-sccosy"
	DialectSCCosySrcProtocol = "dialect_sccosy_src/v1"
	DialectSCCosyVCProtocol  = "dialect_sccosy_vc/v1"
)

func modelDialectSCCosyScenes() []SceneDefinition {
	return []SceneDefinition{
		{
			ID:             SceneDialectSCCosySrc,
			RequiredModels: []string{"qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-sccosy-src"},
			Components:     []string{"dialect-sccosy-src-runner"},
		},
		{
			ID:             SceneDialectSCCosyVC,
			RequiredModels: []string{"cosyvoice3", "cosyvoice3-blanken", "py-runtime-sccosy-vc"},
			Components:     []string{"dialect-sccosy-vc-runner"},
		},
	}
}

func dialectSCCosySourceSpeakerOK(s string) bool {
	switch s {
	case "", "eric", "vivian_tag", "vivian_tag_ins", "uncle_tag", "serena_ins", "uncle_ins":
		return true
	}
	return false
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectSCCosyScenes)
	dialectRuntimeSceneContracts[SceneDialectSCCosySrc] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			if b.Component.Protocol != DialectSCCosySrcProtocol || d == nil || !opaqueRuntimeID(d.AssetID) ||
				d.ReferenceAssetID != "" || d.Dialect != "sichuan" || !dialectSCCosySourceSpeakerOK(d.Speaker) ||
				!dialectStyleValid(d.Style) || !dialectSegmentsValid(d.Segments, true) {
				return false
			}
			return true
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
	dialectRuntimeSceneContracts[SceneDialectSCCosyVC] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			if b.Component.Protocol != DialectSCCosyVCProtocol || d == nil || !opaqueRuntimeID(d.AssetID) ||
				!opaqueRuntimeID(d.ReferenceAssetID) || d.AssetID == d.ReferenceAssetID ||
				d.Dialect != "sichuan" || d.Speaker != "" || !dialectStyleValid(d.Style) || !dialectSegmentsValid(d.Segments, false) {
				return false
			}
			return true
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}
