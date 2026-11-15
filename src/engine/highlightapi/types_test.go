package highlightapi

import (
	"bytes"
	"encoding/json"
	"testing"
)

// 管理版下发的跳过评分开关只在开启时进入 resolve wire：关闭态与两条历史 wire
// 逐字不变，旧客户端的严格解码与已签发快照哈希不受影响。
func TestPublicConfigScoringSelectionDisabledWire(t *testing.T) {
	off := DefaultStreamPublicConfig()
	offWire, err := json.Marshal(off)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(offWire, []byte("scoring_selection_disabled")) {
		t.Fatalf("关闭态不得进入 wire: %s", offWire)
	}
	var offDecoded PublicConfig
	if err := json.Unmarshal(offWire, &offDecoded); err != nil || offDecoded.ScoringSelectionDisabled {
		t.Fatalf("不含该键的流式 wire 解码失败: %v", err)
	}
	on := off
	on.ScoringSelectionDisabled = true
	onWire, err := json.Marshal(on)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(onWire, []byte(`"scoring_selection_disabled":true`)) {
		t.Fatalf("开启态未进入 wire: %s", onWire)
	}
	var onDecoded PublicConfig
	if err := json.Unmarshal(onWire, &onDecoded); err != nil || !onDecoded.ScoringSelectionDisabled {
		t.Fatalf("开启态往返丢失: %v", err)
	}
	for _, chain := range []string{"", AnalysisChainLegacyContactSheetV1, AnalysisChainAudioTextV1} {
		frozen := on
		frozen.AnalysisChain = chain
		if chain == "" || chain == AnalysisChainLegacyContactSheetV1 {
			frozen.AudioFeatureSchema = ""
		}
		wire, err := json.Marshal(frozen)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(wire, []byte("scoring_selection_disabled")) {
			t.Fatalf("历史 wire 被新字段污染(chain=%q): %s", chain, wire)
		}
	}
}

// 每集保底 0 表示不保底：两条音频文本链都必须接受，且显式 0 要留在 resolve wire 上
// （省略会被下游按"缺项=旧档"补 1）。旧视觉链不校验该字段，wire 也不得携带它。
func TestPublicConfigEpisodeMinimumZero(t *testing.T) {
	for _, chain := range []string{AnalysisChainAudioTextV1, AnalysisChainAudioTextStreamV1} {
		t.Run(chain, func(t *testing.T) {
			base := DefaultPublicConfig()
			base.AnalysisChain = chain
			for _, test := range []struct {
				name    string
				minimum int
				wantErr bool
			}{
				{"zero", 0, false},
				{"one", 1, false},
				{"negative", -1, true},
				{"above range", 10000, true},
				{"exceeds maximum", 4, true},
			} {
				t.Run(test.name, func(t *testing.T) {
					cfg := base
					cfg.MinHighlightsPerEpisode = test.minimum
					err := cfg.Validate()
					if (err != nil) != test.wantErr {
						t.Fatalf("保底 %d 校验结果不符: %v", test.minimum, err)
					}
				})
			}
			zero := base
			zero.MinHighlightsPerEpisode = 0
			wire, err := json.Marshal(zero)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(wire, []byte(`"min_highlights_per_episode":0`)) {
				t.Fatalf("显式保底 0 未进入 wire: %s", wire)
			}
			var decoded PublicConfig
			if err := json.Unmarshal(wire, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.MinHighlightsPerEpisode != 0 {
				t.Fatalf("wire 往返把保底 0 补成 %d", decoded.MinHighlightsPerEpisode)
			}
		})
	}
	legacy := DefaultPublicConfig()
	legacy.AnalysisChain = AnalysisChainLegacyContactSheetV1
	legacy.AudioFeatureSchema = ""
	legacy.MinHighlightsPerEpisode = 0
	if err := legacy.Validate(); err != nil {
		t.Fatalf("旧视觉链不校验每集保底: %v", err)
	}
	wire, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wire, []byte("min_highlights_per_episode")) {
		t.Fatalf("旧视觉 wire 被保底字段污染: %s", wire)
	}
}