package runtimejobs

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

type dialectSceneContract struct {
	body   func(*Body) bool
	result func(*Result, *Body) bool
}

var dialectSceneContracts = map[string]dialectSceneContract{}

type DialectSegment struct {
	ID       string `json:"id"`
	StartMS  int64  `json:"start_ms"`
	EndMS    int64  `json:"end_ms"`
	Text     string `json:"text,omitempty"`
	OrigText string `json:"orig_text,omitempty"`
}

type DialectInput struct {
	AssetID          string           `json:"asset_id"`
	ReferenceAssetID string           `json:"reference_asset_id,omitempty"`
	Dialect          string           `json:"dialect"`
	Speaker          string           `json:"speaker,omitempty"`
	Style            string           `json:"style,omitempty"`
	Segments         []DialectSegment `json:"segments"`
}

func dialectTextClean(s string, maxBytes int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && len(s) <= maxBytes && !strings.ContainsAny(s, "\r\n\x00")
}

func dialectSegmentsValid(segs []DialectSegment, needText bool) bool {
	if len(segs) == 0 || len(segs) > 128 {
		return false
	}
	seen := map[string]bool{}
	var lastEnd int64
	for i, s := range segs {
		if !safeID(s.ID) || seen[s.ID] || s.StartMS < 0 || s.EndMS <= s.StartMS || s.EndMS-s.StartMS < 200 || s.EndMS > 86400000 {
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

func dialectMediaSingleOK(r *Result) bool {
	if len(r.Media) != 1 || r.Items != nil || r.Stream != nil || r.Events != nil || r.Face != "" || r.Video != nil {
		return false
	}
	v := r.Media[0]
	size, err := strconv.ParseInt(v.Bytes, 10, 64)
	return err == nil && strconv.FormatInt(size, 10) == v.Bytes && size > 0 && size <= 1<<30 &&
		opaque(v.ID) && digest(v.SHA256) && v.SampleRate == 44100 && v.Channels == 2 && v.DurationMS > 0 && v.DurationMS <= 86400000
}
