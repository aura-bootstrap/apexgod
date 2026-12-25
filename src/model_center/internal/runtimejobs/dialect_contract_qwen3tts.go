package runtimejobs

type DialectRewriteCue struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type DialectRewriteInput struct {
	Dialect       string              `json:"dialect"`
	Cues          []DialectRewriteCue `json:"cues"`
	PromptVariant string              `json:"prompt_variant,omitempty"`
}

type DialectRewriteItem struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type DialectRewriteResult struct {
	Items []DialectRewriteItem `json:"items"`
}

func init() {
	dialectSceneContracts["dialect.tts-native"] = dialectSceneContract{
		body: func(b *Body) bool {
			d := b.Dialect
			if b.Component.Protocol != "dialect_tts_native/v1" || d == nil || !opaque(d.AssetID) ||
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
		result: func(r *Result, _ *Body) bool { return dialectMediaSingleOK(r) },
	}
	dialectSceneContracts["dialect.rewrite"] = dialectSceneContract{
		body: func(b *Body) bool {
			return b.Component.Protocol == "subtitle_rewrite/v1" && b.DialectRewrite != nil && DialectRewriteInputValid(b.DialectRewrite)
		},
		result: func(r *Result, b *Body) bool {
			return b.DialectRewrite != nil && DialectRewriteResultValid(b.DialectRewrite, r.DialectRewrite)
		},
	}
}

func dialectRewriteVariantOK(dialect, variant string) bool {
	if variant == "" {
		return true
	}
	return dialect == "sichuan" && variant == "rich"
}

func DialectRewriteInputValid(in *DialectRewriteInput) bool {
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
		if !safeID(c.ID) || seen[c.ID] || !dialectTextClean(c.Text, 1024) {
			return false
		}
		seen[c.ID] = true
	}
	return true
}

func DialectRewriteResultValid(in *DialectRewriteInput, out *DialectRewriteResult) bool {
	if !DialectRewriteInputValid(in) || out == nil || len(out.Items) != len(in.Cues) {
		return false
	}
	for i, item := range out.Items {
		if item.ID != in.Cues[i].ID || !dialectTextClean(item.Text, 2048) {
			return false
		}
	}
	return true
}

func DecodeDialectRewriteResult(data []byte) (DialectRewriteResult, error) {
	var out DialectRewriteResult
	if len(data) == 0 || len(data) > MaxResultBytes || decodeStrict(data, &out) != nil {
		return out, failure(422, "dialect_rewrite_invalid")
	}
	return out, nil
}
