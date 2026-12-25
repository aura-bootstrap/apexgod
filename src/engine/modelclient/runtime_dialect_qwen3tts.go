package modelclient

import (
	"strings"
	"unicode/utf8"
)

const (
	SceneDialectQwen3TTS    = "dialect.tts-native"
	SceneDialectRewrite     = "dialect.rewrite"
	DialectQwen3TTSProtocol = "dialect_tts_native/v1"
	DialectRewriteProtocol  = "subtitle_rewrite/v1"
)

func modelDialectQwen3TTSScenes() []SceneDefinition {
	return []SceneDefinition{
		{
			ID:             SceneDialectQwen3TTS,
			RequiredModels: []string{"qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-qwen3"},
			Components:     []string{"dialect-qwen3-runner"},
		},
		{
			ID:             SceneDialectRewrite,
			RequiredModels: []string{"local-text"},
			Components:     []string{"llama-runtime"},
		},
	}
}

type RuntimeDialectRewriteCue struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type RuntimeDialectRewriteInput struct {
	Dialect       string                     `json:"dialect"`
	Cues          []RuntimeDialectRewriteCue `json:"cues"`
	PromptVariant string                     `json:"prompt_variant,omitempty"`
}

type RuntimeDialectRewriteItem struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type RuntimeDialectRewriteResult struct {
	Items []RuntimeDialectRewriteItem `json:"items"`
}

func init() {
	dialectSceneProviders = append(dialectSceneProviders, modelDialectQwen3TTSScenes)
	dialectRuntimeSceneContracts[SceneDialectQwen3TTS] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			d := b.Dialect
			if b.Component.Protocol != DialectQwen3TTSProtocol || d == nil || !opaqueRuntimeID(d.AssetID) ||
				d.ReferenceAssetID != "" || !dialectStyleValid(d.Style) || !dialectSegmentsValid(d.Segments, true) {
				return false
			}
			speaker := "Eric"
			if d.Dialect == "beijing" {
				speaker = "Dylan"
			} else if d.Dialect != "sichuan" {
				return false
			}
			return d.Speaker == "" || d.Speaker == speaker
		},
		result: func(r *RuntimeResult, _ *RuntimeBody) bool { return dialectMediaSingleValid(r) },
	}
	dialectRuntimeSceneContracts[SceneDialectRewrite] = dialectRuntimeContract{
		body: func(b *RuntimeBody) bool {
			return b.Component.Protocol == DialectRewriteProtocol && b.DialectRewrite != nil && DialectRewriteInputValid(b.DialectRewrite)
		},
		result: func(r *RuntimeResult, b *RuntimeBody) bool {
			return b.DialectRewrite != nil && DialectRewriteResultValid(b.DialectRewrite, r.DialectRewrite)
		},
	}
}

func dialectRewriteText(s string, maxBytes int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && len(s) <= maxBytes && !strings.ContainsAny(s, "\r\n\x00")
}

func dialectRewriteVariantOK(dialect, variant string) bool {
	if variant == "" {
		return true
	}
	return dialect == "sichuan" && variant == "rich"
}

func DialectRewriteInputValid(in *RuntimeDialectRewriteInput) bool {
	if in == nil || len(in.Cues) == 0 || len(in.Cues) > 64 {
		return false
	}
	switch in.Dialect {
	case "sichuan", "cantonese", "dongbei", "beijing":
	default:
		return false
	}
	if !dialectRewriteVariantOK(in.Dialect, in.PromptVariant) {
		return false
	}
	seen := map[string]bool{}
	for _, c := range in.Cues {
		if !runtimeSafeID(c.ID) || seen[c.ID] || !dialectRewriteText(c.Text, 1024) {
			return false
		}
		seen[c.ID] = true
	}
	return true
}

func DialectRewriteResultValid(in *RuntimeDialectRewriteInput, out *RuntimeDialectRewriteResult) bool {
	if !DialectRewriteInputValid(in) || out == nil || len(out.Items) != len(in.Cues) {
		return false
	}
	for i, item := range out.Items {
		if item.ID != in.Cues[i].ID || !dialectRewriteText(item.Text, 2048) {
			return false
		}
	}
	return true
}
