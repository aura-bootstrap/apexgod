package integration

import (
	"strings"
	"unicode/utf8"
)

type dialectRuntimeContract struct {
	body   func(*RuntimeBody) bool
	result func(*RuntimeResult, *RuntimeBody) bool
}

var dialectRuntimeSceneContracts = map[string]dialectRuntimeContract{}
var dialectSceneProviders []func() []SceneDefinition

func extraDialectScenes() []SceneDefinition {
	var out []SceneDefinition
	for _, fn := range dialectSceneProviders {
		out = append(out, fn()...)
	}
	return out
}

type RuntimeDialectSegment struct {
	ID       string `json:"id"`
	StartMS  int64  `json:"start_ms"`
	EndMS    int64  `json:"end_ms"`
	Text     string `json:"text,omitempty"`
	OrigText string `json:"orig_text,omitempty"`
}

type RuntimeDialectInput struct {
	AssetID          string                  `json:"asset_id"`
	ReferenceAssetID string                  `json:"reference_asset_id,omitempty"`
	Dialect          string                  `json:"dialect"`
	Speaker          string                  `json:"speaker,omitempty"`
	Style            string                  `json:"style,omitempty"`
	Segments         []RuntimeDialectSegment `json:"segments"`
}

func dialectTextClean(s string, maxBytes int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && len(s) <= maxBytes && !strings.ContainsAny(s, "\r\n\x00")
}

func dialectSegmentsValid(segs []RuntimeDialectSegment, needText bool) bool {
	if len(segs) == 0 || len(segs) > 128 {
		return false
	}
	seen := map[string]bool{}
	var lastEnd int64
	for i, s := range segs {
		if !runtimeSafeID(s.ID) || seen[s.ID] || s.StartMS < 0 || s.EndMS <= s.StartMS || s.EndMS-s.StartMS < 200 || s.EndMS > 86400000 {
			return false
		}
		if i > 0 && s.StartMS < lastEnd {
			return false
		}
		lastEnd = s.EndMS
		seen[s.ID] = true
		if needText && !dialectTextClean(s.Text, 1024) || len(s.Text) > 4096 || strings.ContainsRune(s.Text, '\x00') {
			return false
		}
		if len(s.OrigText) > 4096 || strings.ContainsAny(s.OrigText, "\r\n\x00") {
			return false
		}
	}
	return true
}

func dialectStyleValid(s string) bool {
	switch s {
	case "", "happy", "angry", "sad", "excited", "serious", "sichuan_natural":
		return true
	}
	return false
}

func dialectMediaSingleValid(r *RuntimeResult) bool {
	if len(r.Media) != 1 {
		return false
	}
	v := r.Media[0]
	return v.valid() && v.SampleRate == 44100 && v.Channels == 2
}
