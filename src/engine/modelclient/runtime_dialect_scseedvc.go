package modelclient

const (
	SceneDialectSCSeedSrc    = "dialect.tts-scseed-src"
	SceneDialectSCSeedVC     = "dialect.vc-scseed"
	DialectSCSeedSrcProtocol = "dialect_scseed_src/v1"
	DialectSCSeedVCProtocol  = "dialect_scseed_vc/v1"
)

func modelDialectSCSeedScenes() []SceneDefinition {
	return []SceneDefinition{
		{
			ID:             SceneDialectSCSeedSrc,
			RequiredModels: []string{"qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-scseed-src"},
			Components:     []string{"dialect-scseed-src-runner"},
		},
		{
			ID:             SceneDialectSCSeedVC,
			RequiredModels: []string{"seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus", "py-runtime-scseed-vc"},
			Components:     []string{"dialect-scseed-vc-runner"},
		},
	}
}

func dialectSCSeedSourceSpeakerOK(s string) bool {
	switch s {
	case "", "eric", "vivian_tag", "vivian_tag_ins", "uncle_tag", "serena_ins", "uncle_ins":
		return true
	}
	return false
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectSCSeedScenes)
	dialectRuntimeSceneContracts[SceneDialectSCSeedSrc] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			if b.Component.Protocol != DialectSCSeedSrcProtocol || d == nil || !opaqueRuntimeID(d.AssetID) ||
				d.ReferenceAssetID != "" || d.Dialect != "sichuan" || !dialectSCSeedSourceSpeakerOK(d.Speaker) ||
				!dialectStyleValid(d.Style) || !dialectSegmentsValid(d.Segments, true) {
				return false
			}
			return true
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
	dialectRuntimeSceneContracts[SceneDialectSCSeedVC] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			if b.Component.Protocol != DialectSCSeedVCProtocol || d == nil || !opaqueRuntimeID(d.AssetID) ||
				!opaqueRuntimeID(d.ReferenceAssetID) || d.AssetID == d.ReferenceAssetID ||
				d.Dialect != "sichuan" || d.Speaker != "" || !dialectStyleValid(d.Style) || !dialectSegmentsValid(d.Segments, false) {
				return false
			}
			return true
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
}
