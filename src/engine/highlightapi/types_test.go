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