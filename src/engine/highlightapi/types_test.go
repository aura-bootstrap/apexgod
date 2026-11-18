package highlightapi

import (
	"bytes"
	"encoding/json"
	"testing"
)

// 管理版下发的跳过评分开关只在开启时进入 resolve wire：关闭态省略，
// 开启态必须扛住 quality 分组内的 marshal→unmarshal 往返。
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
	if err := json.Unmarshal(offWire, &offDecoded); err != nil || offDecoded.Quality.ScoringSelectionDisabled {
		t.Fatalf("不含该键的流式 wire 解码失败: %v", err)
	}
	on := off
	on.Quality.ScoringSelectionDisabled = true
	onWire, err := json.Marshal(on)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(onWire, []byte(`"scoring_selection_disabled":true`)) {
		t.Fatalf("开启态未进入 wire: %s", onWire)
	}
	var onDecoded PublicConfig
	if err := json.Unmarshal(onWire, &onDecoded); err != nil || !onDecoded.Quality.ScoringSelectionDisabled {
		t.Fatalf("开启态往返丢失: %v", err)
	}
}

// 每集保底 0 表示不保底：两条音频文本链都必须接受，且显式 0 要留在 resolve wire 上
// （min_highlights_per_episode 不带 omitempty，省略与显式 0 语义不同）。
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
					cfg.Quality.MinHighlightsPerEpisode = test.minimum
					err := cfg.Validate()
					if (err != nil) != test.wantErr {
						t.Fatalf("保底 %d 校验结果不符: %v", test.minimum, err)
					}
				})
			}
			zero := base
			zero.Quality.MinHighlightsPerEpisode = 0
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
			if decoded.Quality.MinHighlightsPerEpisode != 0 {
				t.Fatalf("wire 往返把保底 0 补成 %d", decoded.Quality.MinHighlightsPerEpisode)
			}
		})
	}
	legacy := DefaultPublicConfig()
	legacy.AnalysisChain = AnalysisChainLegacyContactSheetV1
	legacy.AudioFeatureSchema = ""
	legacy.Quality.MinHighlightsPerEpisode = 0
	if err := legacy.Validate(); err != nil {
		t.Fatalf("旧视觉链不校验每集保底: %v", err)
	}
}
