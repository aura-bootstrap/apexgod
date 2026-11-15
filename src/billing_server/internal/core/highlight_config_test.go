package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// completedHighlightDomain 走统一 params 补全，取回 highlight 域(数字保留字面量)。
func completedHighlightDomain(t *testing.T, payload, previous string) map[string]any {
	t.Helper()
	raw, err := completeParamsPayload(json.RawMessage(payload), json.RawMessage(previous))
	if err != nil {
		t.Fatal(err)
	}
	root, err := decodeParamsObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	domain, ok := root[highlightDomainKey].(map[string]any)
	if !ok {
		t.Fatalf("补全后缺少 highlight 域: %s", raw)
	}
	return domain
}

func TestHighlightDomainFreezesHiddenEndpoint(t *testing.T) {
	const historical = "http://127.0.0.1:11434/historical/v1"
	previous := `{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"deepseek","base_url":"` + historical + `","model":"deepseek-chat","timeout_sec":120,"vision_enabled":false}}}`
	for _, scoring := range []string{
		`{"provider":"volcano","model":"new-model","timeout_sec":42}`,
		`{"provider":"volcano","model":"new-model","timeout_sec":42,"base_url":"` + historical + `"}`,
		`{"provider":"volcano","model":"new-model","timeout_sec":42,"base_url":null}`,
	} {
		domain := completedHighlightDomain(t, `{"highlight":{"scoring":`+scoring+`}}`, previous)
		got, ok := domain["scoring"].(map[string]any)
		if !ok {
			t.Fatalf("scoring 子域丢失: %v", domain)
		}
		if got["base_url"] != historical || got["provider"] != "volcano" || got["model"] != "new-model" || got["timeout_sec"] != json.Number("42") {
			t.Fatalf("隐藏服务地址或可编辑云端字段被改写: %v", got)
		}
	}
	// 统一 params 契约里 null 视为未填(补已存值)，故只有显式改地址才算编辑。
	for _, endpoint := range []string{`""`, `"https://custom.example/v1"`, `"https://api.deepseek.com/v1"`} {
		payload := json.RawMessage(`{"highlight":{"scoring":{"base_url":` + endpoint + `}}}`)
		if _, err := completeParamsPayload(payload, json.RawMessage(previous)); err == nil {
			t.Fatalf("隐藏服务地址编辑被接受: %s", endpoint)
		}
	}
}

func TestHighlightDomainNewProviderDefaultsAndStrictFields(t *testing.T) {
	for _, provider := range []HighlightProvider{HighlightProviderDeepSeek, HighlightProviderVolcano} {
		payload := `{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"` + string(provider) + `"}}}`
		domain := completedHighlightDomain(t, payload, "")
		scoring, ok := domain["scoring"].(map[string]any)
		if !ok || scoring["base_url"] != highlightProviderBaseURL(provider) {
			t.Fatalf("新 provider 规范地址未补全: %v", domain)
		}
	}
	for _, extra := range []string{
		`,"base_url":"https://custom.example/v1"`,
		`,"local_vision_enabled":false`,
		`,"local_vision_base_url":""`,
		`,"api_key":"secret"`,
	} {
		payload := json.RawMessage(`{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"deepseek"` + extra + `}}}`)
		if _, err := completeParamsPayload(payload, nil); err == nil {
			t.Fatalf("非法或非公开字段被接受: %s", extra)
		}
	}
}

func TestHighlightConfigDefaultsAndCanonicalHash(t *testing.T) {
	cfg := DefaultHighlightConfig()
	if cfg.AnalysisChain != HighlightAnalysisChainAudioTextV1 ||
		cfg.AudioFeatureSchema != HighlightAudioFeatureSchemaV1 ||
		cfg.Provider != HighlightProviderDeepSeek || cfg.BaseURL != "https://api.deepseek.com/v1" ||
		cfg.Model != "deepseek-chat" || cfg.VisionEnabled || cfg.CandidateWorkers != 2 || cfg.MinHighlightsPerEpisode != 1 {
		t.Fatalf("高光音频文本默认值错误: %+v", cfg)
	}
	first, hash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(first, &object); err != nil {
		t.Fatal(err)
	}
	if object["analysis_chain"] != HighlightAnalysisChainAudioTextV1 || object["audio_feature_schema"] != HighlightAudioFeatureSchemaV1 {
		t.Fatalf("新公开字段未进入 canonical JSON: %s", first)
	}
	for _, field := range []string{
		"candidate_min_sec", "candidate_target_sec", "candidate_max_sec", "long_shot_step_sec",
		"min_candidate_start_gap_sec", "statement_pause_sec", "max_context_expansion_sec",
		"max_event_duration_sec", "min_highlights_per_episode", "max_highlights_per_episode", "candidate_workers",
	} {
		if _, present := object[field]; !present {
			t.Errorf("既有音频候选公开参数 %s 丢失: %s", field, first)
		}
	}
	decoded, err := DecodeHighlightConfig(first)
	if err != nil {
		t.Fatal(err)
	}
	_, secondHash, err := CanonicalHighlightConfig(decoded)
	if err != nil || secondHash != hash || !highlightSHA256Pattern.MatchString(hash) {
		t.Fatalf("规范化哈希不稳定: %s %s %v", hash, secondHash, err)
	}

	legacyProjection := cfg
	legacyProjection.AnalysisChain = HighlightAnalysisChainLegacyContactSheetV1
	legacyProjection.AudioFeatureSchema = ""
	legacyPayload, legacyHash, err := CanonicalHighlightConfig(legacyProjection)
	if err != nil {
		t.Fatal(err)
	}
	if legacyHash == hash || bytes.Contains(legacyPayload, []byte("analysis_chain")) || bytes.Contains(legacyPayload, []byte("audio_feature_schema")) || bytes.Contains(legacyPayload, []byte("min_highlights_per_episode")) {
		t.Fatalf("新字段必须只影响新版本 canonical SHA/JSON: new=%s legacy=%s", first, legacyPayload)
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

	for _, provider := range []HighlightProvider{HighlightProviderVolcano, HighlightProviderDeepSeek} {
		cfg = DefaultHighlightConfig()
		cfg.Provider = provider
		cfg.VisionEnabled = true
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "vision_enabled") {
			t.Fatalf("新音频文本配置不得开启云端视觉 provider=%s: %v", provider, err)
		}
	}
	for _, chain := range []string{"", HighlightAnalysisChainLegacyContactSheetV1, "AUDIO_TEXT_V1", "audio_text_v2"} {
		cfg = DefaultHighlightConfig()
		cfg.AnalysisChain = chain
		raw, _ := json.Marshal(cfg)
		if _, err := DecodeHighlightConfig(raw); err == nil || !strings.Contains(err.Error(), "analysis_chain") {
			t.Errorf("非法新分析链 %q 应拒绝: %v", chain, err)
		}
	}
	for _, schema := range []string{"", "audio_feature_v1", "AUDIO_FEATURES_V1", "audio_features_v2"} {
		cfg = DefaultHighlightConfig()
		cfg.AudioFeatureSchema = schema
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "audio_feature_schema") {
			t.Errorf("非法音频 schema %q 应拒绝: %v", schema, err)
		}
	}
	for _, missing := range []string{"analysis_chain", "audio_feature_schema"} {
		var incomplete map[string]any
		if err := json.Unmarshal(payload, &incomplete); err != nil {
			t.Fatal(err)
		}
		delete(incomplete, missing)
		raw, _ := json.Marshal(incomplete)
		if _, err := DecodeHighlightConfig(raw); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("新配置缺少 %s 不得冒充 legacy: %v", missing, err)
		}
	}
	for _, field := range []string{"local_vision_enabled", "local_vision_base_url", "local_vision_api_key", "contact_sheet_path", "api_key"} {
		var forbidden map[string]any
		if err := json.Unmarshal(payload, &forbidden); err != nil {
			t.Fatal(err)
		}
		forbidden[field] = "must-not-be-accepted"
		raw, _ := json.Marshal(forbidden)
		if _, err := DecodeHighlightConfig(raw); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("本地视觉或秘密字段 %s 不得进入管理公开配置: %v", field, err)
		}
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
	for _, test := range []struct {
		name  string
		min   int
		max   int
		field string
	}{
		{name: "negative minimum", min: -1, max: 3, field: "min_highlights_per_episode"},
		{name: "minimum above range", min: 10000, max: 10000, field: "min_highlights_per_episode"},
		{name: "minimum exceeds maximum", min: 4, max: 3, field: "min_highlights_per_episode"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := DefaultHighlightConfig()
			cfg.MinHighlightsPerEpisode = test.min
			cfg.MaxHighlightsPerEpisode = test.max
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("每集保底校验应指出字段 %s: %v", test.field, err)
			}
		})
	}
	cfg = DefaultHighlightConfig()
	cfg.MinHighlightsPerEpisode = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("每集保底 0(不保底)被拒绝: %v", err)
	}
}

func TestLegacyHighlightConfigDecodeIsReadOnlyAndHashStable(t *testing.T) {
	old := DefaultHighlightConfig()
	old.AnalysisChain = ""
	old.AudioFeatureSchema = ""
	old.Provider = HighlightProviderVolcano
	old.BaseURL = "https://ark.cn-beijing.volces.com/api/v3"
	old.Model = "doubao-vision-pro-32k"
	old.VisionEnabled = true
	oldPayload, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(oldPayload, []byte("analysis_chain")) || bytes.Contains(oldPayload, []byte("audio_feature_schema")) {
		t.Fatalf("旧 fixture 不得包含新字段: %s", oldPayload)
	}
	if _, err := DecodeHighlightConfig(oldPayload); err == nil || !strings.Contains(err.Error(), "analysis_chain") {
		t.Fatalf("旧 JSON 不得通过新写入解码器: %v", err)
	}
	decoded, err := DecodeLegacyHighlightConfig(oldPayload)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.AnalysisChain != HighlightAnalysisChainLegacyContactSheetV1 || decoded.AudioFeatureSchema != "" || !decoded.VisionEnabled {
		t.Fatalf("旧视觉配置只读身份错误: %+v", decoded)
	}
	canonical, hash, err := CanonicalHighlightConfig(decoded)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(oldPayload)
	if !bytes.Equal(canonical, oldPayload) || hash != hex.EncodeToString(digest[:]) {
		t.Fatalf("旧 canonical JSON/SHA 改变:\n got=%s %s\nwant=%s %x", canonical, hash, oldPayload, digest)
	}

	var withNewField map[string]any
	if err := json.Unmarshal(oldPayload, &withNewField); err != nil {
		t.Fatal(err)
	}
	withNewField["analysis_chain"] = ""
	mixed, _ := json.Marshal(withNewField)
	if _, err := DecodeLegacyHighlightConfig(mixed); err == nil || !strings.Contains(err.Error(), "analysis_chain") {
		t.Fatalf("新旧字段混合不得由 legacy 吞入: %v", err)
	}
	delete(withNewField, "analysis_chain")
	withNewField["min_highlights_per_episode"] = 1
	mixed, _ = json.Marshal(withNewField)
	if _, err := DecodeLegacyHighlightConfig(mixed); err == nil || !strings.Contains(err.Error(), "min_highlights_per_episode") {
		t.Fatalf("旧视觉配置不得接受音频文本保底字段: %v", err)
	}

	legacyDeepSeek := decoded
	legacyDeepSeek.Provider = HighlightProviderDeepSeek
	legacyDeepSeek.BaseURL = "https://api.deepseek.com/v1"
	legacyDeepSeek.Model = "deepseek-chat"
	if err := legacyDeepSeek.Validate(); err == nil || !strings.Contains(err.Error(), "deepseek") {
		t.Fatalf("旧 DeepSeek 视觉校验不得放宽: %v", err)
	}
}

func TestHighlightDomainEntersTraditionalPayloadOnly(t *testing.T) {
	v2, err := completeParamsPayloadForTrack(ConfigTrackV2, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	root, err := decodeParamsObject(v2)
	if err != nil {
		t.Fatal(err)
	}
	domain, present, err := highlightDomainOf(root)
	if err != nil || !present {
		t.Fatalf("传统参数 JSON 缺少 highlight 域: present=%v err=%v", present, err)
	}
	for _, field := range []string{"analysis_chain", "audio_feature_schema"} {
		if _, ok := domain[field]; !ok {
			t.Errorf("highlight 域缺少链标识 %s: %v", field, domain)
		}
	}
	if _, ok := domain["export"]; !ok {
		t.Errorf("highlight 域缺少导出时长策略: %v", domain)
	}
	v3, err := completeParamsPayloadForTrack(ConfigTrackV3, json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"highlight"`, `"analysis_chain"`, `"audio_feature_schema"`} {
		if bytes.Contains(v3, []byte(field)) {
			t.Errorf("高光字段 %s 污染 V3 参数 JSON: %s", field, v3)
		}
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

func TestHighlightUsageAuditDetailLegacyBytesAndAudioSuffix(t *testing.T) {
	ref := HighlightConfigRef{Track: HighlightTrackTraditional, Version: 7, SHA256: strings.Repeat("b", 64), SecretRevision: "revision-1"}
	legacy := HighlightUsage{
		Provider: HighlightProviderVolcano, Model: "doubao-vision-pro-32k", Episode: 1,
		CandidateIndex: 2, CandidateID: "candidate-2", Result: "accepted", DurationMS: 125,
		Retries: 1, ImageBytes: 4, InputTokens: 20, OutputTokens: 8,
	}
	legacyWant := "task_id=task-old device_id=device-old request_id=request-old" +
		" track=traditional config_version=7 config_sha256=" + ref.SHA256 + " secret_revision=revision-1" +
		" provider=volcano model=doubao-vision-pro-32k candidate_index=2 result=accepted" +
		" duration_ms=125 retries=1 image_bytes=4 input_tokens=20 output_tokens=8"
	if got := highlightUsageAuditDetail("task-old", "device-old", "request-old", ref, legacy); got != legacyWant {
		t.Fatalf("legacy 审计 detail 字节改变:\n got=%s\nwant=%s", got, legacyWant)
	}
	legacyWire, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(legacyWire, []byte("analysis_chain")) || bytes.Contains(legacyWire, []byte("audio_feature_schema")) {
		t.Fatalf("legacy 用量 JSON 增加新字段: %s", legacyWire)
	}

	audio := legacy
	audio.ImageBytes = 0
	audio.AnalysisChain = HighlightAnalysisChainAudioTextV1
	audio.AudioFeatureSchema = HighlightAudioFeatureSchemaV1
	audioWant := strings.Replace(legacyWant, "image_bytes=4", "image_bytes=0", 1) +
		" analysis_chain=audio_text_v1 audio_feature_schema=audio_features_v1"
	got := highlightUsageAuditDetail("task-old", "device-old", "request-old", ref, audio)
	if got != audioWant {
		t.Fatalf("音频文本审计只能在末尾追加白名单字段:\n got=%s\nwant=%s", got, audioWant)
	}
	for _, forbidden := range []string{"prompt", "dialogue", "raw_response", "data_base64", "audio_features", "candidate-2"} {
		if forbidden == "audio_features" {
			continue // audio_feature_schema 是精确白名单字段，不是特征正文。
		}
		if strings.Contains(got, forbidden) {
			t.Fatalf("审计 detail 泄漏 %q: %s", forbidden, got)
		}
	}
}

func TestHighlightUsageAnalysisMetadataValidation(t *testing.T) {
	audioConfig := DefaultHighlightConfig()
	legacyConfig := DefaultHighlightConfig()
	legacyConfig.AnalysisChain = HighlightAnalysisChainLegacyContactSheetV1
	legacyConfig.AudioFeatureSchema = ""
	base := HighlightUsage{
		Provider: audioConfig.Provider, Model: audioConfig.Model, CandidateIndex: 1,
		Result: "accepted", AnalysisChain: HighlightAnalysisChainAudioTextV1,
		AudioFeatureSchema: HighlightAudioFeatureSchemaV1,
	}
	for _, test := range []struct {
		name   string
		config HighlightConfig
		mutate func(*HighlightUsage)
		valid  bool
	}{
		{name: "audio accepted", config: audioConfig, valid: true},
		{name: "audio failed", config: audioConfig, valid: true, mutate: func(usage *HighlightUsage) { usage.Result = "failed" }},
		{name: "missing chain", config: audioConfig, mutate: func(usage *HighlightUsage) { usage.AnalysisChain = "" }},
		{name: "missing schema", config: audioConfig, mutate: func(usage *HighlightUsage) { usage.AudioFeatureSchema = "" }},
		{name: "unknown chain", config: audioConfig, mutate: func(usage *HighlightUsage) { usage.AnalysisChain = "audio_text_v2" }},
		{name: "wrong schema", config: audioConfig, mutate: func(usage *HighlightUsage) { usage.AudioFeatureSchema = "audio_features_v2" }},
		{name: "image forbidden", config: audioConfig, mutate: func(usage *HighlightUsage) { usage.ImageBytes = 1 }},
		{name: "legacy unchanged", config: legacyConfig, valid: true, mutate: func(usage *HighlightUsage) {
			usage.AnalysisChain, usage.AudioFeatureSchema, usage.ImageBytes = "", "", 4
		}},
		{name: "legacy cannot gain metadata", config: legacyConfig, mutate: func(usage *HighlightUsage) { usage.ImageBytes = 4 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			usage := base
			if test.mutate != nil {
				test.mutate(&usage)
			}
			genericErr := validateHighlightUsage(usage)
			executionErr := validateHighlightUsageExecution(usage, test.config)
			if test.valid && (genericErr != nil || executionErr != nil) {
				t.Fatalf("合法用量被拒绝: generic=%v execution=%v", genericErr, executionErr)
			}
			if !test.valid && genericErr == nil && executionErr == nil {
				t.Fatal("非法链/schema/image_bytes 用量被接受")
			}
		})
	}
}

func TestStreamHighlightConfigDefaultsAndFieldPresenceMerge(t *testing.T) {
	cfg := DefaultStreamHighlightConfig()
	canonical, hash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(canonical, &object); err != nil {
		t.Fatal(err)
	}
	if cfg.MinHighlightScore != 0.60 || cfg.MinCompletenessScore != 0.70 || cfg.MinHighlightsPerEpisode != 1 || cfg.MaxHighlightsPerEpisode != 5 {
		t.Fatalf("管理版流式高光默认门槛不是宽松标准: %+v", cfg)
	}
	expected := map[string]float64{
		"max_candidates_per_episode": 0,
		"stream_window_sec":          30, "stream_step_sec": 2, "stream_stable_rounds": 2,
		"stream_timestamp_tolerance_sec": 0.20, "stream_finalize_delay_sec": 2,
		"vad_noise_floor_percentile": 20, "vad_enter_offset_db": 10, "vad_exit_offset_db": 6,
		"vad_absolute_enter_dbfs": -50, "vad_absolute_exit_dbfs": -55,
		"vad_enter_frames": 2, "vad_exit_frames": 3,
		"vad_min_speech_duration_sec": 0.06, "vad_merge_speech_gap_sec": 0.20, "vad_pause_threshold_sec": 0.35,
		"pitch_min_hz": 70, "pitch_max_hz": 350, "pitch_min_rms": 0.003,
		"pitch_min_confidence": 0.55, "pitch_max_zero_crossing_rate": 0.30,
		"overlap_min_consecutive_frames": 3, "overlap_min_confidence": 0.60,
	}
	if len(expected) != len(highlightStreamOnlyFieldNames) {
		t.Fatalf("流式字段测试清单不完整: test=%d production=%d", len(expected), len(highlightStreamOnlyFieldNames))
	}
	for field, want := range expected {
		raw, present := object[field]
		if !present {
			t.Errorf("流式 canonical JSON 缺少 %s: %s", field, canonical)
			continue
		}
		var got float64
		if err := json.Unmarshal(raw, &got); err != nil || got != want {
			t.Errorf("%s = %v, want %v (err=%v)", field, got, want, err)
		}
	}

	sparse := json.RawMessage(`{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"audio_features_v1"}`)
	merged, err := DecodeHighlightConfig(sparse)
	if err != nil {
		t.Fatal(err)
	}
	mergedCanonical, mergedHash, err := CanonicalHighlightConfig(merged)
	if err != nil || mergedHash != hash || !bytes.Equal(mergedCanonical, canonical) {
		t.Fatalf("缺省指标未按字段存在性补默认值: hash=%s/%s err=%v", mergedHash, hash, err)
	}
	for _, field := range []string{"analysis_chain", "audio_feature_schema"} {
		var missing map[string]json.RawMessage
		if err := json.Unmarshal(sparse, &missing); err != nil {
			t.Fatal(err)
		}
		delete(missing, field)
		raw, _ := json.Marshal(missing)
		if _, err := DecodeHighlightConfig(raw); err == nil {
			t.Errorf("缺少版本身份字段 %s 被接受", field)
		}
	}
}

func TestStreamHighlightConfigPreservesExplicitZeroValues(t *testing.T) {
	canonical, _, err := CanonicalHighlightConfig(DefaultStreamHighlightConfig())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(canonical, &object); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		"min_highlight_score", "min_completeness_score", "max_candidates_per_episode",
		"stream_timestamp_tolerance_sec", "stream_finalize_delay_sec",
		"vad_enter_offset_db", "vad_exit_offset_db", "vad_absolute_enter_dbfs", "vad_absolute_exit_dbfs",
		"vad_min_speech_duration_sec", "vad_merge_speech_gap_sec", "vad_pause_threshold_sec",
	} {
		object[field] = 0
	}
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := DecodeHighlightConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	for field, value := range map[string]float64{
		"min_highlight_score": cfg.MinHighlightScore, "min_completeness_score": cfg.MinCompletenessScore,
		"stream_timestamp_tolerance_sec": cfg.StreamTimestampToleranceSec,
		"stream_finalize_delay_sec":      cfg.StreamFinalizeDelaySec,
		"vad_enter_offset_db":            cfg.VADEnterOffsetDB, "vad_exit_offset_db": cfg.VADExitOffsetDB,
		"vad_absolute_enter_dbfs": cfg.VADAbsoluteEnterDBFS, "vad_absolute_exit_dbfs": cfg.VADAbsoluteExitDBFS,
		"vad_min_speech_duration_sec": cfg.VADMinSpeechDurationSec,
		"vad_merge_speech_gap_sec":    cfg.VADMergeSpeechGapSec, "vad_pause_threshold_sec": cfg.VADPauseThresholdSec,
	} {
		if value != 0 {
			t.Errorf("显式零值 %s 被默认值覆盖: %v", field, value)
		}
	}
	if cfg.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("显式候选限额零值被覆盖: %d", cfg.MaxCandidatesPerEpisode)
	}
	if _, _, err := CanonicalHighlightConfig(cfg); err != nil {
		t.Fatalf("合法显式零值未通过校验: %v", err)
	}
}

func TestStreamHighlightConfigRejectsNonFiniteAndCrossFieldConflicts(t *testing.T) {
	cfgType := reflect.TypeOf(DefaultStreamHighlightConfig())
	for index := 0; index < cfgType.NumField(); index++ {
		field := cfgType.Field(index)
		if field.Type.Kind() != reflect.Float64 {
			continue
		}
		for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			cfg := DefaultStreamHighlightConfig()
			reflect.ValueOf(&cfg).Elem().Field(index).SetFloat(invalid)
			if err := cfg.Validate(); err == nil {
				t.Errorf("%s 接受非有限值 %v", field.Name, invalid)
			}
		}
	}
	for _, test := range []struct {
		name   string
		mutate func(*HighlightConfig)
	}{
		{name: "stream step exceeds window", mutate: func(cfg *HighlightConfig) { cfg.StreamWindowSec, cfg.StreamStepSec = 5, 10 }},
		{name: "long shot gap", mutate: func(cfg *HighlightConfig) { cfg.LongShotStepSec = cfg.CandidateTargetSec + 1 }},
		{name: "VAD offsets reversed", mutate: func(cfg *HighlightConfig) { cfg.VADExitOffsetDB = cfg.VADEnterOffsetDB + 1 }},
		{name: "VAD absolute thresholds reversed", mutate: func(cfg *HighlightConfig) { cfg.VADAbsoluteExitDBFS = cfg.VADAbsoluteEnterDBFS + 1 }},
		{name: "pitch bounds equal", mutate: func(cfg *HighlightConfig) { cfg.PitchMaxHz = cfg.PitchMinHz }},
		{name: "invalid candidate limit", mutate: func(cfg *HighlightConfig) { cfg.MaxCandidatesPerEpisode = -1 }},
		{name: "invalid stable rounds", mutate: func(cfg *HighlightConfig) { cfg.StreamStableRounds = 0 }},
		{name: "invalid noise percentile", mutate: func(cfg *HighlightConfig) { cfg.VADNoiseFloorPercentile = 100 }},
		{name: "invalid pitch confidence", mutate: func(cfg *HighlightConfig) { cfg.PitchMinConfidence = 0 }},
		{name: "invalid overlap confidence", mutate: func(cfg *HighlightConfig) { cfg.OverlapMinConfidence = 0 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := DefaultStreamHighlightConfig()
			test.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("非法流式配置被接受")
			}
		})
	}
}

func TestStreamHighlightConfigHashAndLegacyProjection(t *testing.T) {
	cfg := DefaultStreamHighlightConfig()
	_, streamHash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changed.PitchMinConfidence = 0.56
	_, changedHash, err := CanonicalHighlightConfig(changed)
	if err != nil || changedHash == streamHash {
		t.Fatalf("完整公开音频参数未进入版本哈希: %s/%s err=%v", streamHash, changedHash, err)
	}

	legacy := cfg
	legacy.AnalysisChain = HighlightAnalysisChainLegacyContactSheetV1
	legacy.AudioFeatureSchema = ""
	legacyPayload, _, err := CanonicalHighlightConfig(legacy)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range append([]string{"analysis_chain", "audio_feature_schema"}, highlightStreamOnlyFieldNames...) {
		if bytes.Contains(legacyPayload, []byte(`"`+field+`"`)) {
			t.Errorf("legacy wire 泄漏新字段 %s: %s", field, legacyPayload)
		}
	}
	oldAudioPayload, _, err := CanonicalHighlightConfig(DefaultHighlightConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range highlightStreamOnlyFieldNames {
		if bytes.Contains(oldAudioPayload, []byte(`"`+field+`"`)) {
			t.Errorf("旧 audio_text_v1 wire 增加字段 %s: %s", field, oldAudioPayload)
		}
	}
}

func TestHighlightConfigMinimumJSONRoundTrip(t *testing.T) {
	for _, analysisChain := range []string{HighlightAnalysisChainAudioTextV1, HighlightAnalysisChainAudioTextStreamV1} {
		t.Run(analysisChain, func(t *testing.T) {
			cfg := DefaultHighlightConfig()
			cfg.AnalysisChain = analysisChain
			cfg.MinHighlightsPerEpisode = 2
			payload, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeHighlightConfig(payload)
			if err != nil {
				t.Fatal(err)
			}
			if decoded.MinHighlightsPerEpisode != 2 {
				t.Fatalf("MinHighlightsPerEpisode = %d, want 2", decoded.MinHighlightsPerEpisode)
			}
		})
	}
}

func TestStoredAudioTextConfigWithoutMinimumKeepsHistoricalHashAndDefaultsToOne(t *testing.T) {
	for _, analysisChain := range []string{HighlightAnalysisChainAudioTextV1, HighlightAnalysisChainAudioTextStreamV1} {
		t.Run(analysisChain, func(t *testing.T) {
			cfg := DefaultHighlightConfig()
			cfg.AnalysisChain = analysisChain
			cfg.MinHighlightsPerEpisode = 0
			// 历史 bytes 显式构造:当前 wire 恒输出 min(0 已是合法保底值),
			// 不能再用它生成"该字段加入前"的载荷。
			payload, err := marshalHistoricalHighlightConfig(cfg)
			if err != nil {
				t.Fatalf("marshal historical config: %v", err)
			}
			if strings.Contains(string(payload), "min_highlights_per_episode") {
				t.Fatalf("historical payload unexpectedly contains minimum: %s", payload)
			}
			// 独立钉住字节:历史载荷必须等于当前 canonical 去掉 min 这一项,
			// 其余字段顺序逐字不变——否则已存配置的哈希会被悄悄改写。
			current, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(string(current), `"min_highlights_per_episode":0,`, "", 1)
			if string(payload) != want {
				t.Fatalf("历史 canonical bytes 漂移:\n got=%s\nwant=%s", payload, want)
			}
			digest := sha256.Sum256(payload)
			decoded, err := decodeStoredHighlightConfig(payload, hex.EncodeToString(digest[:]))
			if err != nil {
				t.Fatalf("decode historical config: %v", err)
			}
			if decoded.MinHighlightsPerEpisode != 1 {
				t.Fatalf("MinHighlightsPerEpisode = %d, want 1", decoded.MinHighlightsPerEpisode)
			}
		})
	}
}

// 保底 0 现在可持久化:显式 0 必须扛住 marshal→decode 往返,且不得被当成
// "缺项=旧配置"补成 1。
func TestStoredAudioTextConfigKeepsExplicitZeroMinimum(t *testing.T) {
	for _, analysisChain := range []string{HighlightAnalysisChainAudioTextV1, HighlightAnalysisChainAudioTextStreamV1} {
		t.Run(analysisChain, func(t *testing.T) {
			cfg := DefaultHighlightConfig()
			cfg.AnalysisChain = analysisChain
			cfg.MinHighlightsPerEpisode = 0
			canonical, hash, err := CanonicalHighlightConfig(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(canonical), `"min_highlights_per_episode":0`) {
				t.Fatalf("显式保底 0 未落进 canonical bytes: %s", canonical)
			}
			decoded, err := decodeStoredHighlightConfig(canonical, hash)
			if err != nil {
				t.Fatalf("decode explicit zero: %v", err)
			}
			if decoded.MinHighlightsPerEpisode != 0 {
				t.Fatalf("MinHighlightsPerEpisode = %d, want 0", decoded.MinHighlightsPerEpisode)
			}
		})
	}
}

func TestStoredStreamHighlightConfigRejectsMissingRequiredFields(t *testing.T) {
	canonical, hash, err := CanonicalHighlightConfig(DefaultStreamHighlightConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeStoredHighlightConfig(canonical, hash); err != nil {
		t.Fatalf("完整流式快照读取失败: %v", err)
	}
	for _, field := range highlightStreamRequiredFieldNames {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(canonical, &object); err != nil {
			t.Fatal(err)
		}
		delete(object, field)
		raw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeStoredHighlightConfig(raw, hash); err == nil {
			t.Errorf("缺少必需字段 %s 的流式快照被接受", field)
		}
	}
}

// 界面不再提供分析链选择，身份字段走内置流式档：保存是唯一改写点，且必须幂等。
func TestHighlightIdentityNormalizesToBuiltinStream(t *testing.T) {
	const batch = `{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"deepseek"}}}`
	const stream = `{"highlight":{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"deepseek"}}}`
	for _, payload := range []string{batch, stream} {
		domain := completedHighlightDomain(t, payload, "")
		if domain["analysis_chain"] != HighlightAnalysisChainAudioTextStreamV1 ||
			domain["audio_feature_schema"] != HighlightAudioFeatureSchemaV1 {
			t.Fatalf("身份字段未收敛到内置流式档: %v", domain)
		}
	}
	// 已存批处理档 + 本次提交不含 highlight:补全后仍须收敛。
	if domain := completedHighlightDomain(t, `{}`, batch); domain["analysis_chain"] != HighlightAnalysisChainAudioTextStreamV1 {
		t.Fatalf("已存批处理档未在保存时收敛: %v", domain)
	}
	// 陈旧 schema 一并补正。
	stale := completedHighlightDomain(t, `{"highlight":{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"stale_schema","scoring":{"provider":"deepseek"}}}`, "")
	if stale["audio_feature_schema"] != HighlightAudioFeatureSchemaV1 {
		t.Fatalf("陈旧 schema 未被补正: %v", stale)
	}
	once, err := completeParamsPayload(json.RawMessage(batch), nil)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := completeParamsPayload(once, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(once, twice) {
		t.Fatalf("规范化不幂等:\n%s\n%s", once, twice)
	}
	// legacy 与空链不得被静默迁移,仍由严格解码拒绝,迫使显式修订。
	for _, chain := range []string{`"legacy_contact_sheet_v1"`, `""`} {
		payload := json.RawMessage(`{"highlight":{"analysis_chain":` + chain + `,"audio_feature_schema":"audio_features_v1","scoring":{"provider":"deepseek"}}}`)
		if _, err := completeParamsPayload(payload, nil); err == nil {
			t.Errorf("legacy/空链被静默接受: %s", chain)
		}
	}
}

// fillMissing 按引用拷入默认表/已存 payload，规范化必须复制后再写，否则污染只读源。
func TestNormalizeHighlightIdentityDoesNotMutateSourceDomain(t *testing.T) {
	source := map[string]any{
		"analysis_chain":       HighlightAnalysisChainAudioTextV1,
		"audio_feature_schema": HighlightAudioFeatureSchemaV1,
		"analysis":             map[string]any{"min_highlight_score": json.Number("0.7")},
	}
	payload := map[string]any{highlightDomainKey: source}
	next := normalizeHighlightIdentity(payload, source)
	if source["analysis_chain"] != HighlightAnalysisChainAudioTextV1 {
		t.Fatalf("只读源域被就地改写: %v", source)
	}
	if next["analysis_chain"] != HighlightAnalysisChainAudioTextStreamV1 {
		t.Fatalf("返回域未规范化: %v", next)
	}
	if payload[highlightDomainKey] == nil {
		t.Fatal("规范化结果未写回 payload")
	}
}

// 跳过评分开关只在显式开启时下发：关闭态不得出现在任何 wire 上，历史哈希与旧快照
// 解码保持不变；开启后归 analysis 子域并可往返。
func TestHighlightScoringSelectionDisabledDelivery(t *testing.T) {
	off := DefaultStreamHighlightConfig()
	offPayload, offHash, err := CanonicalHighlightConfig(off)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(offPayload, []byte("scoring_selection_disabled")) {
		t.Fatalf("关闭态不得进入 canonical JSON: %s", offPayload)
	}
	if _, err := decodeStoredHighlightConfig(offPayload, offHash); err != nil {
		t.Fatalf("不含该键的流式快照解码失败: %v", err)
	}
	on := off
	on.ScoringSelectionDisabled = true
	onPayload, onHash, err := CanonicalHighlightConfig(on)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(onPayload, []byte(`"scoring_selection_disabled":true`)) || onHash == offHash {
		t.Fatalf("开启态未进入 canonical JSON 或哈希未变: %s", onPayload)
	}
	decoded, err := DecodeHighlightConfig(onPayload)
	if err != nil || !decoded.ScoringSelectionDisabled {
		t.Fatalf("开启态往返丢失: %+v %v", decoded, err)
	}
	domain, err := HighlightParamsDomain(on, DraftHighlightExportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	analysis, _ := domain["analysis"].(map[string]any)
	scoring, _ := domain["scoring"].(map[string]any)
	if analysis["scoring_selection_disabled"] != true {
		t.Fatalf("开关未落 analysis 子域: %v", domain)
	}
	if _, present := scoring["scoring_selection_disabled"]; present {
		t.Fatalf("开关不得落 scoring 子域: %v", scoring)
	}
	for _, value := range []string{"true", "false"} {
		payload := `{"highlight":{"analysis":{"scoring_selection_disabled":` + value + `}}}`
		analysis, _ := completedHighlightDomain(t, payload, "")["analysis"].(map[string]any)
		if got, ok := analysis["scoring_selection_disabled"].(bool); !ok || got != (value == "true") {
			t.Fatalf("统一 params 写入未保留开关 %s: %v", value, analysis)
		}
	}
	// legacy 与批处理 wire 已冻结，开关只随内置流式档下发。
	for _, chain := range []string{HighlightAnalysisChainLegacyContactSheetV1, HighlightAnalysisChainAudioTextV1} {
		frozen := on
		frozen.AnalysisChain = chain
		if chain == HighlightAnalysisChainLegacyContactSheetV1 {
			frozen.AudioFeatureSchema = ""
		}
		wire, err := json.Marshal(frozen)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(wire, []byte("scoring_selection_disabled")) {
			t.Fatalf("历史 wire 被新字段污染: %s", wire)
		}
	}
}
