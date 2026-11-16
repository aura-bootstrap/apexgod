package highlight

import (
	"encoding/json"
	"strings"
	"testing"
)

// legacyArchiveWithoutNewKeys 把一份完整历史档退化成真正的旧文件:删掉旧视觉
// 协议里不存在的键。解码基线必须自行补齐这些键,否则历史档身份会漂移。
func legacyArchiveWithoutNewKeys(t *testing.T, legacy legacyArchiveWire) []byte {
	t.Helper()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"analysis_chain", "audio_feature_schema", "prompt_version", "model_execution", "score_route", "export"} {
		delete(object, key)
	}
	var nested map[string]json.RawMessage
	if err := json.Unmarshal(object["analysis"], &nested); err != nil {
		t.Fatal(err)
	}
	delete(nested, "min_highlights_per_episode")
	for _, quoted := range newStreamJSONKeys {
		delete(nested, strings.Trim(quoted, `"`))
	}
	object["analysis"], err = json.Marshal(nested)
	if err != nil {
		t.Fatal(err)
	}
	partial, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return partial
}

func TestLegacyDefaultsAreMinimalDecodeCompatSet(t *testing.T) {
	legacy := legacyConfigDefaults()
	partial := legacyArchiveWithoutNewKeys(t, legacy)

	// 历史身份钉在只读线型上:投影后的 Config 属于新 schema,不再承载旧档哈希。
	decoded, err := decodeStoredWire(partial)
	if err != nil {
		t.Fatalf("旧视觉档解码失败: %v", err)
	}
	if decoded.Ref() != legacy.Ref() {
		t.Fatalf("解码基线未能还原历史身份:\n got=%+v\nwant=%+v", decoded.Ref(), legacy.Ref())
	}
	live, err := decodeStored(partial)
	if err != nil {
		t.Fatalf("旧视觉档投影失败: %v", err)
	}
	if live.ModelExecution != "cloud" || live.ScoreRoute != "direct" || live.AnalysisChain != "" {
		t.Fatalf("投影改写了历史身份字面量: %+v", live)
	}
	if err := live.Validate(); err == nil {
		t.Fatal("历史视觉档投影后仍可运行")
	}

	// 基线若退回运行默认值,同一份旧档会解码出不同身份——证明覆写不是冗余。
	runtime := DefaultConfig()
	streamBaseline := legacy
	streamBaseline.Analysis, streamBaseline.Export = runtime.Analysis, runtime.Export
	streamBaseline.AnalysisChain, streamBaseline.AudioFeatureSchema, streamBaseline.PromptVersion = runtime.AnalysisChain, runtime.AudioFeatureSchema, runtime.PromptVersion
	streamBaseline.ModelExecution, streamBaseline.ScoreRoute = runtime.ModelExecution, runtime.ScoreRoute
	if err := json.Unmarshal(partial, &streamBaseline); err != nil {
		t.Fatal(err)
	}
	if streamBaseline.Ref() == legacy.Ref() {
		t.Fatal("DefaultConfig 基线与 legacy 基线不可区分,覆写集失去意义")
	}

	// 旧视觉档恒带 scoring 键,故 scoring 覆写不参与解码补齐;它服务的是历史
	// canonical 字节本身——退回零值会让同一份旧档算出不同的 Ref 哈希。
	t.Run("scoring", func(t *testing.T) {
		reduced := legacy
		reduced.Scoring = legacyScoringWire{}
		if reduced.Ref() == legacy.Ref() {
			t.Fatal("scoring 覆写冗余:退回零值后历史身份不变")
		}
		baseline := reduced
		if err := json.Unmarshal(partial, &baseline); err != nil {
			t.Fatal(err)
		}
		if baseline.Ref() != legacy.Ref() {
			t.Fatal("旧档恒带 scoring 键,该覆写不应参与解码补齐")
		}
	})

	// 其余覆写对应的键在旧档里不存在,必须由基线补齐,否则历史身份漂移。
	for _, test := range []struct {
		name   string
		revert func(*legacyArchiveWire)
	}{
		{"analysis", func(c *legacyArchiveWire) { c.Analysis = DefaultConfig().Analysis }},
		{"min_highlights_per_episode", func(c *legacyArchiveWire) {
			c.Analysis.MinHighlightsPerEpisode = DefaultConfig().Analysis.MinHighlightsPerEpisode
		}},
		{"export", func(c *legacyArchiveWire) { c.Export = DefaultConfig().Export }},
		{"analysis_chain", func(c *legacyArchiveWire) { c.AnalysisChain = DefaultConfig().AnalysisChain }},
		{"audio_feature_schema", func(c *legacyArchiveWire) { c.AudioFeatureSchema = DefaultConfig().AudioFeatureSchema }},
		{"prompt_version", func(c *legacyArchiveWire) { c.PromptVersion = DefaultConfig().PromptVersion }},
		{"model_execution", func(c *legacyArchiveWire) { c.ModelExecution = DefaultConfig().ModelExecution }},
		{"score_route", func(c *legacyArchiveWire) { c.ScoreRoute = DefaultConfig().ScoreRoute }},
	} {
		t.Run(test.name, func(t *testing.T) {
			reduced := legacy
			test.revert(&reduced)
			if reduced.Ref() == legacy.Ref() {
				t.Fatalf("覆写 %s 冗余:退回 DefaultConfig 后历史身份不变", test.name)
			}
			baseline := reduced
			if err := json.Unmarshal(partial, &baseline); err != nil {
				t.Fatal(err)
			}
			if baseline.Ref() == legacy.Ref() {
				t.Fatalf("覆写 %s 不参与解码:退回后旧档仍还原同一身份", test.name)
			}
		})
	}
}
