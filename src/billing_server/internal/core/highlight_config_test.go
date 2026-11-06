package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHighlightConfigDefaultsAndCanonicalHash(t *testing.T) {
	cfg := DefaultHighlightConfig()
	if cfg.Provider != HighlightProviderVolcano || !cfg.VisionEnabled || cfg.CandidateWorkers != 2 {
		t.Fatalf("高光默认值错误: %+v", cfg)
	}
	first, hash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeHighlightConfig(first)
	if err != nil {
		t.Fatal(err)
	}
	_, secondHash, err := CanonicalHighlightConfig(decoded)
	if err != nil || secondHash != hash || !highlightSHA256Pattern.MatchString(hash) {
		t.Fatalf("规范化哈希不稳定: %s %s %v", hash, secondHash, err)
	}
}

func TestHighlightConfigStrictValidation(t *testing.T) {
	cfg := DefaultHighlightConfig()
	payload, _, _ := CanonicalHighlightConfig(cfg)
	var object map[string]any
	if err := json.Unmarshal(payload, &object); err != nil {
		t.Fatal(err)
	}
	object["secret_arn"] = "must-not-be-accepted"
	unknown, _ := json.Marshal(object)
	if _, err := DecodeHighlightConfig(unknown); err == nil || !strings.Contains(err.Error(), "secret_arn") {
		t.Fatalf("未知服务器字段应指出唯一字段: %v", err)
	}
	if _, err := DecodeHighlightConfig(json.RawMessage(`{"min_highlight_score":0.7,"min_highlight_score":0.8}`)); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复字段应拒绝: %v", err)
	}
	cfg.Provider = HighlightProviderDeepSeek
	cfg.VisionEnabled = true
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "vision_enabled") {
		t.Fatalf("DeepSeek 纯文本视觉组合应拒绝: %v", err)
	}
	cfg = DefaultHighlightConfig()
	cfg.CandidateWorkers = 5
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "candidate_workers") {
		t.Fatalf("并发越界应指出字段: %v", err)
	}
	cfg = DefaultHighlightConfig()
	cfg.CandidateMinSec = 121
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "candidate_min_sec") {
		t.Fatalf("候选窗口越界应指出字段: %v", err)
	}
}

func TestHighlightConfigRefIsNotV3ConfigRef(t *testing.T) {
	ref := HighlightConfigRef{Track: HighlightTrackTraditional, Version: 7, SHA256: strings.Repeat("a", 64), SecretRevision: "revision-1"}
	if err := ref.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []HighlightConfigRef{
		{Track: "v3", Version: 7, SHA256: ref.SHA256, SecretRevision: ref.SecretRevision},
		{Track: ref.Track, Version: 0, SHA256: ref.SHA256, SecretRevision: ref.SecretRevision},
		{Track: ref.Track, Version: 7, SHA256: strings.Repeat("A", 64), SecretRevision: ref.SecretRevision},
		{Track: ref.Track, Version: 7, SHA256: ref.SHA256, SecretRevision: "../current"},
	} {
		if err := invalid.Validate(); err == nil {
			t.Fatalf("非法 HighlightConfigRef 被接受: %+v", invalid)
		}
	}
	v3Wire, err := json.Marshal(ConfigRef{Track: ConfigTrackV3, ParamVersion: 7, ContractVersion: V3ContractVersion})
	if err != nil {
		t.Fatal(err)
	}
	if string(v3Wire) != `{"track":"v3","param_version":7,"contract_version":2}` {
		t.Fatalf("V3 ConfigRef wire 改变: %s", v3Wire)
	}
	highlightWire, _ := json.Marshal(ref)
	if string(highlightWire) != `{"track":"traditional","version":7,"sha256":"`+ref.SHA256+`","secret_revision":"revision-1"}` {
		t.Fatalf("高光 ref wire 错误: %s", highlightWire)
	}
	var v3 ConfigRef
	if err := json.Unmarshal(highlightWire, &v3); err != nil {
		t.Fatal(err)
	}
	if v3.Track == ConfigTrackV3 || v3.ParamVersion != 0 || v3.ContractVersion != 0 {
		t.Fatalf("高光 ref 不应可解释为 V3 ref: %+v", v3)
	}
	if validProvider(Provider(HighlightProviderVolcano)) {
		t.Fatal("Volcano 不得进入 V3 Provider 枚举")
	}
	if HighlightSecretMask != "********" || strings.Contains(HighlightSecretMask, "abcd") {
		t.Fatal("高光状态掩码必须为纯星号")
	}
}
