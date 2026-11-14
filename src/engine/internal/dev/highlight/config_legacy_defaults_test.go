package highlight

import (
	"encoding/json"
	"strings"
	"testing"
)

// legacyArchiveWithoutNewKeys 把一份完整 legacy 档退化成真正的旧文件:删掉旧视觉
// 协议里不存在的键。解码基线必须自行补齐这些键,否则历史档身份会漂移。
func legacyArchiveWithoutNewKeys(t *testing.T, legacy Config) []byte {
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
	for _, field := range []string{"analysis", "local"} {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(object[field], &nested); err != nil {
			t.Fatal(err)
		}
		if field == "analysis" {
			delete(nested, "min_highlights_per_episode")
		}
		for _, quoted := range newStreamJSONKeys {
			key := strings.Trim(quoted, `"`)
			if field == "local" {
				if key == "whisper_stream_cli_path" {
					delete(nested, key)
				}
				continue
			}
			if key != "whisper_stream_cli_path" {
				delete(nested, key)
			}
		}
		encoded, err := json.Marshal(nested)
		if err != nil {
			t.Fatal(err)
		}
		object[field] = encoded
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

	decoded, err := decodeStored(partial)
	if err != nil {
		t.Fatalf("旧视觉档解码失败: %v", err)
	}
	if decoded.Ref() != legacy.Ref() {
		t.Fatalf("解码基线未能还原历史身份:\n got=%+v\nwant=%+v", decoded.Ref(), legacy.Ref())
	}

	// 基线若退回运行默认值,同一份旧档会解码出不同身份——证明覆写不是冗余。
	var streamBaseline Config = DefaultConfig()
	if err := json.Unmarshal(partial, &streamBaseline); err != nil {
		t.Fatal(err)
	}
	if streamBaseline.Ref() == legacy.Ref() {
		t.Fatal("DefaultConfig 基线与 legacy 基线不可区分,覆写集失去意义")
	}

	// 旧视觉档恒带 scoring 键,故 scoring 覆写不参与解码补齐;它服务的是基线自身
	// 合法性——退回运行默认值会让 legacy 档过不了校验(本地 provider + 空模型名)。
	t.Run("scoring", func(t *testing.T) {
		reduced := legacy
		reduced.Scoring = DefaultConfig().Scoring
		if reduced.Ref() == legacy.Ref() {
			t.Fatal("scoring 覆写冗余:退回 DefaultConfig 后历史身份不变")
		}
		var baseline Config = reduced
		if err := json.Unmarshal(partial, &baseline); err != nil {
			t.Fatal(err)
		}
		if baseline.Ref() != legacy.Ref() {
			t.Fatal("旧档恒带 scoring 键,该覆写不应参与解码补齐")
		}
		if err := reduced.Validate(); err == nil {
			t.Fatal("scoring 覆写被删后 legacy 基线仍合法,覆写失去意义")
		}
	})

	// 其余覆写对应的键在旧档里不存在,必须由基线补齐,否则历史身份漂移。
	for _, test := range []struct {
		name   string
		revert func(*Config)
	}{
		{"analysis", func(c *Config) { c.Analysis = DefaultConfig().Analysis }},
		{"min_highlights_per_episode", func(c *Config) {
			c.Analysis.MinHighlightsPerEpisode = DefaultConfig().Analysis.MinHighlightsPerEpisode
		}},
		{"export", func(c *Config) { c.Export = DefaultConfig().Export }},
		{"analysis_chain", func(c *Config) { c.AnalysisChain = DefaultConfig().AnalysisChain }},
		{"audio_feature_schema", func(c *Config) { c.AudioFeatureSchema = DefaultConfig().AudioFeatureSchema }},
		{"prompt_version", func(c *Config) { c.PromptVersion = DefaultConfig().PromptVersion }},
		{"model_execution", func(c *Config) { c.ModelExecution = DefaultConfig().ModelExecution }},
		{"score_route", func(c *Config) { c.ScoreRoute = DefaultConfig().ScoreRoute }},
	} {
		t.Run(test.name, func(t *testing.T) {
			reduced := legacy
			test.revert(&reduced)
			if reduced.Ref() == legacy.Ref() {
				t.Fatalf("覆写 %s 冗余:退回 DefaultConfig 后历史身份不变", test.name)
			}
			var baseline Config = reduced
			if err := json.Unmarshal(partial, &baseline); err != nil {
				t.Fatal(err)
			}
			if baseline.Ref() == legacy.Ref() {
				t.Fatalf("覆写 %s 不参与解码:退回后旧档仍还原同一身份", test.name)
			}
		})
	}
}
