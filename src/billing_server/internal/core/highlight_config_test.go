package core

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"strconv"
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

// TestHighlightDomainDropsLegacyScoring 断代删除后:已存历史当前线仍带 scoring,
// 但补全不得把它带进新提交,显式提交则一律拒绝。
func TestHighlightDomainDropsLegacyScoring(t *testing.T) {
	const historical = "http://127.0.0.1:11434/historical/v1"
	previous := `{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"deepseek","base_url":"` + historical + `","model":"deepseek-chat","timeout_sec":120,"vision_enabled":false}}}`
	domain := completedHighlightDomain(t, `{"master":{}}`, previous)
	if _, present := domain["scoring"]; present {
		t.Fatalf("已存历史 scoring 被补进新提交: %v", domain)
	}
	for _, scoring := range []string{
		`{"provider":"volcano","model":"new-model","timeout_sec":42}`,
		`{"provider":"volcano","model":"new-model","timeout_sec":42,"base_url":"` + historical + `"}`,
		`{"provider":"volcano","model":"new-model","timeout_sec":42,"base_url":null}`,
	} {
		payload := json.RawMessage(`{"highlight":{"scoring":` + scoring + `}}`)
		if _, err := completeParamsPayload(payload, json.RawMessage(previous)); err == nil {
			t.Fatalf("显式提交 scoring 被接受: %s", scoring)
		}
	}
}

func TestHighlightDomainRejectsModelDirectFields(t *testing.T) {
	const identity = `"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1"`
	for _, extra := range []string{
		`,"base_url":"https://custom.example/v1"`,
		`,"local_vision_enabled":false`,
		`,"local_vision_base_url":""`,
		`,"api_key":"secret"`,
	} {
		payload := json.RawMessage(`{"highlight":{` + identity + `,"scoring":{"provider":"deepseek"` + extra + `}}}`)
		if _, err := completeParamsPayload(payload, nil); err == nil {
			t.Fatalf("非法或非公开字段被接受: %s", extra)
		}
	}
	// 五个历史 wire 字段夹带进 analysis 同样拒,否则绕过域根白名单。
	for _, field := range []string{"provider", "base_url", "model", "timeout_sec", "vision_enabled"} {
		payload := json.RawMessage(`{"highlight":{` + identity + `,"analysis":{"` + field + `":"x"}}}`)
		if _, err := completeParamsPayload(payload, nil); err == nil {
			t.Fatalf("analysis 夹带模型直连字段被接受: %s", field)
		}
	}
}

func TestHighlightConfigDefaultsAndCanonicalHash(t *testing.T) {
	cfg := DefaultHighlightConfig()
	if cfg.AnalysisChain != HighlightAnalysisChainAudioTextV1 ||
		cfg.AudioFeatureSchema != HighlightAudioFeatureSchemaV1 ||
		cfg.Quality.CandidateWorkers != 2 || cfg.Quality.MinHighlightsPerEpisode != 1 {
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
	for _, field := range []string{"provider", "base_url", "model", "timeout_sec", "vision_enabled"} {
		if _, present := object[field]; present {
			t.Errorf("模型直连字段 %s 不得进入 canonical JSON: %s", field, first)
		}
	}
	quality, _ := object["quality"].(map[string]any)
	window, _ := object["window"].(map[string]any)
	for _, field := range []string{"min_highlights_per_episode", "max_highlights_per_episode", "candidate_workers"} {
		if _, present := quality[field]; !present {
			t.Errorf("quality 公开参数 %s 丢失: %s", field, first)
		}
	}
	for _, field := range []string{
		"candidate_min_sec", "candidate_target_sec", "candidate_max_sec", "long_shot_step_sec",
		"min_candidate_start_gap_sec", "statement_pause_sec", "max_context_expansion_sec", "max_event_duration_sec",
	} {
		if _, present := window[field]; !present {
			t.Errorf("window 公开参数 %s 丢失: %s", field, first)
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
}

func TestHighlightMediaDecodeDefaultsAndStrictValidation(t *testing.T) {
	cfg := DefaultStreamHighlightConfig()
	if cfg.Media != (HighlightMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3}) {
		t.Fatalf("媒体默认值错误: %+v", cfg.Media)
	}
	payload, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(payload, &object); err != nil {
		t.Fatal(err)
	}
	delete(object, "media")
	withoutMedia, _ := json.Marshal(object)
	decoded, err := DecodeHighlightConfig(withoutMedia)
	if err != nil || decoded.Media != cfg.Media {
		t.Fatalf("旧配置缺少 media 应补默认值: %+v err=%v", decoded.Media, err)
	}
	object["media"] = map[string]any{"subtitle_enabled": false, "scene_threshold": 0.42}
	explicit, _ := json.Marshal(object)
	decoded, err = DecodeHighlightConfig(explicit)
	if err != nil || decoded.Media != (HighlightMediaConfig{SubtitleEnabled: false, SceneThreshold: 0.42}) {
		t.Fatalf("显式媒体值未原样保留: %+v err=%v", decoded.Media, err)
	}
	for _, raw := range []string{`null`, `false`, `{"subtitle_enabled":false,"unknown":1}`} {
		object["media"] = json.RawMessage(raw)
		invalid, _ := json.Marshal(object)
		if _, err := DecodeHighlightConfig(invalid); err == nil {
			t.Errorf("非法 media 应拒绝: %s", raw)
		}
	}
	for _, threshold := range []float64{0, 0.049999, 0.950001, 1, math.NaN(), math.Inf(1)} {
		candidate := DefaultStreamHighlightConfig()
		candidate.Media.SceneThreshold = threshold
		if err := candidate.Validate(); err == nil || !strings.Contains(err.Error(), "media.scene_threshold") {
			t.Errorf("媒体阈值 %v 应指出字段: %v", threshold, err)
		}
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

	for _, chain := range []string{"", "legacy_contact_sheet_v1", "AUDIO_TEXT_V1", "audio_text_v2"} {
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
	cfg.Quality.CandidateWorkers = 5
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "candidate_workers") {
		t.Fatalf("并发越界应指出字段: %v", err)
	}
	cfg = DefaultHighlightConfig()
	cfg.Window.CandidateMinSec = 121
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
			cfg.Quality.MinHighlightsPerEpisode = test.min
			cfg.Quality.MaxHighlightsPerEpisode = test.max
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("每集保底校验应指出字段 %s: %v", test.field, err)
			}
		})
	}
	cfg = DefaultHighlightConfig()
	cfg.Quality.MinHighlightsPerEpisode = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("每集保底 0(不保底)被拒绝: %v", err)
	}
}

func TestHighlightDomainEntersTraditionalPayloadOnly(t *testing.T) {
	v2, err := completeParamsPayload(json.RawMessage(`{}`), nil)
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
	if cfg.Quality.MinHighlightScore != 0.60 || cfg.Quality.MinCompletenessScore != 0.70 || cfg.Quality.MinHighlightsPerEpisode != 1 || cfg.Quality.MaxHighlightsPerEpisode != 5 {
		t.Fatalf("管理版流式高光默认门槛不是宽松标准: %+v", cfg)
	}
	expected := map[string]map[string]float64{
		"quality": {"max_candidates_per_episode": 0},
		"stream": {
			"stream_window_sec": 30, "stream_step_sec": 2, "stream_stable_rounds": 2,
			"stream_timestamp_tolerance_sec": 0.20, "stream_finalize_delay_sec": 2,
		},
		"local_audio": {
			"vad_noise_floor_percentile": 20, "vad_enter_offset_db": 10, "vad_exit_offset_db": 6,
			"vad_absolute_enter_dbfs": -50, "vad_absolute_exit_dbfs": -55,
			"vad_enter_frames": 2, "vad_exit_frames": 3,
			"vad_min_speech_duration_sec": 0.06, "vad_merge_speech_gap_sec": 0.20, "vad_pause_threshold_sec": 0.35,
			"pitch_min_hz": 70, "pitch_max_hz": 350, "pitch_min_rms": 0.003,
			"pitch_min_confidence": 0.55, "pitch_max_zero_crossing_rate": 0.30,
			"overlap_min_consecutive_frames": 3, "overlap_min_confidence": 0.60,
		},
	}
	for group, fields := range expected {
		var groupObject map[string]json.RawMessage
		raw, present := object[group]
		if !present {
			t.Errorf("流式 canonical JSON 缺分组 %s: %s", group, canonical)
			continue
		}
		if err := json.Unmarshal(raw, &groupObject); err != nil {
			t.Fatal(err)
		}
		for field, want := range fields {
			raw, present := groupObject[field]
			if !present {
				t.Errorf("流式 canonical JSON 缺少 %s.%s: %s", group, field, canonical)
				continue
			}
			var got float64
			if err := json.Unmarshal(raw, &got); err != nil || got != want {
				t.Errorf("%s.%s = %v, want %v (err=%v)", group, field, got, want, err)
			}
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
	for group, fields := range map[string][]string{
		"quality": {"min_highlight_score", "min_completeness_score", "max_candidates_per_episode"},
		"stream":  {"stream_timestamp_tolerance_sec", "stream_finalize_delay_sec"},
		"local_audio": {
			"vad_enter_offset_db", "vad_exit_offset_db", "vad_absolute_enter_dbfs", "vad_absolute_exit_dbfs",
			"vad_min_speech_duration_sec", "vad_merge_speech_gap_sec", "vad_pause_threshold_sec",
		},
	} {
		groupObject := object[group].(map[string]any)
		for _, field := range fields {
			groupObject[field] = 0
		}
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
		"min_highlight_score": cfg.Quality.MinHighlightScore, "min_completeness_score": cfg.Quality.MinCompletenessScore,
		"stream_timestamp_tolerance_sec": cfg.Stream.StreamTimestampToleranceSec,
		"stream_finalize_delay_sec":      cfg.Stream.StreamFinalizeDelaySec,
		"vad_enter_offset_db":            cfg.LocalAudio.VADEnterOffsetDB, "vad_exit_offset_db": cfg.LocalAudio.VADExitOffsetDB,
		"vad_absolute_enter_dbfs": cfg.LocalAudio.VADAbsoluteEnterDBFS, "vad_absolute_exit_dbfs": cfg.LocalAudio.VADAbsoluteExitDBFS,
		"vad_min_speech_duration_sec": cfg.LocalAudio.VADMinSpeechDurationSec,
		"vad_merge_speech_gap_sec":    cfg.LocalAudio.VADMergeSpeechGapSec, "vad_pause_threshold_sec": cfg.LocalAudio.VADPauseThresholdSec,
	} {
		if value != 0 {
			t.Errorf("显式零值 %s 被默认值覆盖: %v", field, value)
		}
	}
	if cfg.Quality.MaxCandidatesPerEpisode != 0 {
		t.Fatalf("显式候选限额零值被覆盖: %d", cfg.Quality.MaxCandidatesPerEpisode)
	}
	if _, _, err := CanonicalHighlightConfig(cfg); err != nil {
		t.Fatalf("合法显式零值未通过校验: %v", err)
	}
}

func TestStreamHighlightConfigRejectsNonFiniteAndCrossFieldConflicts(t *testing.T) {
	cfgValue := reflect.ValueOf(DefaultStreamHighlightConfig())
	for _, group := range []string{"Quality", "Window", "Stream", "LocalAudio"} {
		groupValue := cfgValue.FieldByName(group)
		for index := 0; index < groupValue.NumField(); index++ {
			field := groupValue.Type().Field(index)
			if field.Type.Kind() != reflect.Float64 {
				continue
			}
			for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
				cfg := DefaultStreamHighlightConfig()
				reflect.ValueOf(&cfg).Elem().FieldByName(group).Field(index).SetFloat(invalid)
				if err := cfg.Validate(); err == nil {
					t.Errorf("%s.%s 接受非有限值 %v", group, field.Name, invalid)
				}
			}
		}
	}
	for _, test := range []struct {
		name   string
		mutate func(*HighlightConfig)
	}{
		{name: "stream step exceeds window", mutate: func(cfg *HighlightConfig) { cfg.Stream.StreamWindowSec, cfg.Stream.StreamStepSec = 5, 10 }},
		{name: "long shot gap", mutate: func(cfg *HighlightConfig) { cfg.Window.LongShotStepSec = cfg.Window.CandidateTargetSec + 1 }},
		{name: "VAD offsets reversed", mutate: func(cfg *HighlightConfig) { cfg.LocalAudio.VADExitOffsetDB = cfg.LocalAudio.VADEnterOffsetDB + 1 }},
		{name: "VAD absolute thresholds reversed", mutate: func(cfg *HighlightConfig) {
			cfg.LocalAudio.VADAbsoluteExitDBFS = cfg.LocalAudio.VADAbsoluteEnterDBFS + 1
		}},
		{name: "pitch bounds equal", mutate: func(cfg *HighlightConfig) { cfg.LocalAudio.PitchMaxHz = cfg.LocalAudio.PitchMinHz }},
		{name: "invalid candidate limit", mutate: func(cfg *HighlightConfig) { cfg.Quality.MaxCandidatesPerEpisode = -1 }},
		{name: "invalid stable rounds", mutate: func(cfg *HighlightConfig) { cfg.Stream.StreamStableRounds = 0 }},
		{name: "invalid noise percentile", mutate: func(cfg *HighlightConfig) { cfg.LocalAudio.VADNoiseFloorPercentile = 100 }},
		{name: "invalid pitch confidence", mutate: func(cfg *HighlightConfig) { cfg.LocalAudio.PitchMinConfidence = 0 }},
		{name: "invalid overlap confidence", mutate: func(cfg *HighlightConfig) { cfg.LocalAudio.OverlapMinConfidence = 0 }},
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

func TestStreamHighlightConfigHashAndAudioTextWireFrozen(t *testing.T) {
	cfg := DefaultStreamHighlightConfig()
	_, streamHash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changed.LocalAudio.PitchMinConfidence = 0.56
	_, changedHash, err := CanonicalHighlightConfig(changed)
	if err != nil || changedHash == streamHash {
		t.Fatalf("完整公开音频参数未进入版本哈希: %s/%s err=%v", streamHash, changedHash, err)
	}
}

func TestHighlightConfigMinimumJSONRoundTrip(t *testing.T) {
	for _, analysisChain := range []string{HighlightAnalysisChainAudioTextV1, HighlightAnalysisChainAudioTextStreamV1} {
		t.Run(analysisChain, func(t *testing.T) {
			// 显式 0(不保底)必须扛住 marshal→decode 往返,不得被当成缺项补成默认 1。
			for _, minimum := range []int{2, 0} {
				cfg := DefaultHighlightConfig()
				cfg.AnalysisChain = analysisChain
				cfg.Quality.MinHighlightsPerEpisode = minimum
				payload, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if minimum == 0 && !bytes.Contains(payload, []byte(`"min_highlights_per_episode":0`)) {
					t.Fatalf("显式保底 0 未落进 canonical bytes: %s", payload)
				}
				decoded, err := DecodeHighlightConfig(payload)
				if err != nil {
					t.Fatal(err)
				}
				if decoded.Quality.MinHighlightsPerEpisode != minimum {
					t.Fatalf("MinHighlightsPerEpisode = %d, want %d", decoded.Quality.MinHighlightsPerEpisode, minimum)
				}
			}
		})
	}
}

// 界面不再提供分析链选择，身份字段走内置流式档：保存是唯一改写点，且必须幂等。
func TestHighlightIdentityNormalizesToBuiltinStream(t *testing.T) {
	const batch = `{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1"}}`
	const stream = `{"highlight":{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"audio_features_v1"}}`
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
	stale := completedHighlightDomain(t, `{"highlight":{"analysis_chain":"audio_text_stream_v1","audio_feature_schema":"stale_schema"}}`, "")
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
		payload := json.RawMessage(`{"highlight":{"analysis_chain":` + chain + `,"audio_feature_schema":"audio_features_v1"}}`)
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
// 解码保持不变；开启后归 quality 分组（存储域与 UI 卡片同构）并可往返。
func TestHighlightScoringSelectionDisabledDelivery(t *testing.T) {
	off := DefaultStreamHighlightConfig()
	offPayload, offHash, err := CanonicalHighlightConfig(off)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(offPayload, []byte("scoring_selection_disabled")) {
		t.Fatalf("关闭态不得进入 canonical JSON: %s", offPayload)
	}
	if _, err := DecodeHighlightConfig(offPayload); err != nil {
		t.Fatalf("不含该键的流式快照解码失败: %v", err)
	}
	on := off
	on.Quality.ScoringSelectionDisabled = true
	onPayload, onHash, err := CanonicalHighlightConfig(on)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(onPayload, []byte(`"scoring_selection_disabled":true`)) || onHash == offHash {
		t.Fatalf("开启态未进入 canonical JSON 或哈希未变: %s", onPayload)
	}
	decoded, err := DecodeHighlightConfig(onPayload)
	if err != nil || !decoded.Quality.ScoringSelectionDisabled {
		t.Fatalf("开启态往返丢失: %+v %v", decoded, err)
	}
	domain, err := HighlightParamsDomain(on, DraftHighlightExportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	quality, _ := domain["quality"].(map[string]any)
	if quality["scoring_selection_disabled"] != true {
		t.Fatalf("开关未落 quality 分组: %v", domain)
	}
	if _, present := domain["scoring"]; present {
		t.Fatalf("scoring 子域已下线,不得再构造: %v", domain)
	}
	for _, value := range []string{"true", "false"} {
		payload := `{"highlight":{"quality":{"scoring_selection_disabled":` + value + `}}}`
		quality, _ := completedHighlightDomain(t, payload, "")["quality"].(map[string]any)
		if got, ok := quality["scoring_selection_disabled"].(bool); !ok || got != (value == "true") {
			t.Fatalf("统一 params 写入未保留开关 %s: %v", value, quality)
		}
	}
}

// 存储域、管理版 UI 与 canonical JSON 均为同一嵌套分组；
// 嵌套已存当前线与显式提交按字段合并，显式值恒胜。
func TestHighlightNestedStorageAndExplicitOverlay(t *testing.T) {
	cfg := DefaultStreamHighlightConfig()
	cfg.Quality.ScoringSelectionDisabled = true
	domain, err := HighlightParamsDomain(cfg, DraftHighlightExportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, present := domain["analysis"]; present {
		t.Fatalf("存储域不得保留扁平 analysis: %v", domain)
	}
	for _, group := range highlightGroups {
		if _, ok := domain[group].(map[string]any); !ok {
			t.Fatalf("存储域缺分组 %s: %v", group, domain)
		}
	}
	back, err := highlightConfigFromDomain(domain)
	if err != nil || back != cfg {
		t.Fatalf("嵌套域往返丢值: %+v %v", back, err)
	}
	_, nestedHash, err := CanonicalHighlightConfig(back)
	if err != nil {
		t.Fatal(err)
	}
	_, cfgHash, err := CanonicalHighlightConfig(cfg)
	if err != nil || nestedHash != cfgHash {
		t.Fatalf("嵌套存储往返不得改变 canonical 哈希: %s vs %s (%v)", nestedHash, cfgHash, err)
	}

	// 嵌套已存当前线 + 嵌套显式提交:fillMissing 键级合并,显式恒胜。
	prevCfg := cfg
	prevCfg.Quality.MinHighlightScore = 0.9
	prevRaw, err := json.Marshal(prevCfg)
	if err != nil {
		t.Fatal(err)
	}
	var prevDomain map[string]any
	if err := json.Unmarshal(prevRaw, &prevDomain); err != nil {
		t.Fatal(err)
	}
	prevDomain["export"] = map[string]any{"schema": 1, "export_duration_seconds": map[string]any{"min": 3, "max": 60, "default": 60}}
	prevPayload, err := json.Marshal(map[string]any{highlightDomainKey: prevDomain})
	if err != nil {
		t.Fatal(err)
	}
	curPayload, err := json.Marshal(map[string]any{highlightDomainKey: map[string]any{
		"quality": map[string]any{"min_highlight_score": 0.6},
	}})
	if err != nil {
		t.Fatal(err)
	}
	completed, err := completeParamsPayload(curPayload, prevPayload)
	if err != nil {
		t.Fatal(err)
	}
	root, err := decodeParamsObject(completed)
	if err != nil {
		t.Fatal(err)
	}
	quality := root[highlightDomainKey].(map[string]any)["quality"].(map[string]any)
	if quality["min_highlight_score"] != json.Number("0.6") {
		t.Fatalf("显式提交未胜已存值: %v", quality)
	}
	if quality["candidate_workers"] != json.Number(strconv.Itoa(cfg.Quality.CandidateWorkers)) {
		t.Fatalf("已存当前线未补进嵌套分组: %v", quality)
	}
}
