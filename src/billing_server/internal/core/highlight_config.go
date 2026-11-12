package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	HighlightTrackTraditional = "traditional"
	HighlightConfigNotFound   = "HIGHLIGHT_CONFIG_NOT_FOUND"
	HighlightConfigChanged    = "HIGHLIGHT_CONFIG_CHANGED"

	HighlightAnalysisChainAudioTextV1          = "audio_text_v1"
	HighlightAnalysisChainAudioTextStreamV1    = "audio_text_stream_v1"
	HighlightAnalysisChainLegacyContactSheetV1 = "legacy_contact_sheet_v1"
	HighlightAudioFeatureSchemaV1              = "audio_features_v1"
)

type HighlightProvider string

const (
	HighlightProviderVolcano  HighlightProvider = "volcano"
	HighlightProviderDeepSeek HighlightProvider = "deepseek"
)

// HighlightConfigRef 是传统高光执行引用，与 V3 ConfigRef 的字段和语义均不兼容。
type HighlightConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

func (r HighlightConfigRef) Validate() error {
	if r.Track != HighlightTrackTraditional {
		return fmt.Errorf("track 须为 traditional")
	}
	if r.Version < 1 {
		return fmt.Errorf("version 须为正整数")
	}
	if !highlightSHA256Pattern.MatchString(r.SHA256) {
		return fmt.Errorf("sha256 须为 64 位小写十六进制")
	}
	if !highlightRevisionPattern.MatchString(r.SecretRevision) {
		return fmt.Errorf("secret_revision 非法")
	}
	return nil
}

func (r HighlightConfigRef) Equal(other HighlightConfigRef) bool {
	return r.Track == other.Track && r.Version == other.Version &&
		r.SHA256 == other.SHA256 && r.SecretRevision == other.SecretRevision
}

var (
	highlightSHA256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	highlightRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	highlightIDPattern       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	highlightModelPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
)

// HighlightConfig 只含可公开下发的执行参数。秘密材料与 SecretARN 永远不属于该结构。
type HighlightConfig struct {
	AnalysisChain               string            `json:"analysis_chain,omitempty"`
	AudioFeatureSchema          string            `json:"audio_feature_schema,omitempty"`
	MinHighlightScore           float64           `json:"min_highlight_score"`
	MinCompletenessScore        float64           `json:"min_completeness_score"`
	CandidateMinSec             float64           `json:"candidate_min_sec"`
	CandidateTargetSec          float64           `json:"candidate_target_sec"`
	CandidateMaxSec             float64           `json:"candidate_max_sec"`
	LongShotStepSec             float64           `json:"long_shot_step_sec"`
	MinCandidateStartGapSec     float64           `json:"min_candidate_start_gap_sec"`
	StatementPauseSec           float64           `json:"statement_pause_sec"`
	MaxContextExpansionSec      float64           `json:"max_context_expansion_sec"`
	MaxEventDurationSec         float64           `json:"max_event_duration_sec"`
	MaxLeadSec                  float64           `json:"max_lead_sec"`
	MaxTrailSec                 float64           `json:"max_trail_sec"`
	MinMeanWordProbability      float64           `json:"min_mean_word_probability"`
	MinBoundaryWordProbability  float64           `json:"min_boundary_word_probability"`
	DuplicateOverlapRatio       float64           `json:"duplicate_overlap_ratio"`
	MinHighlightsPerEpisode     int               `json:"min_highlights_per_episode,omitempty"`
	MaxHighlightsPerEpisode     int               `json:"max_highlights_per_episode"`
	MaxCandidatesPerEpisode     int               `json:"max_candidates_per_episode"`
	CandidateWorkers            int               `json:"candidate_workers"`
	StreamWindowSec             float64           `json:"stream_window_sec"`
	StreamStepSec               float64           `json:"stream_step_sec"`
	StreamStableRounds          int               `json:"stream_stable_rounds"`
	StreamTimestampToleranceSec float64           `json:"stream_timestamp_tolerance_sec"`
	StreamFinalizeDelaySec      float64           `json:"stream_finalize_delay_sec"`
	VADNoiseFloorPercentile     float64           `json:"vad_noise_floor_percentile"`
	VADEnterOffsetDB            float64           `json:"vad_enter_offset_db"`
	VADExitOffsetDB             float64           `json:"vad_exit_offset_db"`
	VADAbsoluteEnterDBFS        float64           `json:"vad_absolute_enter_dbfs"`
	VADAbsoluteExitDBFS         float64           `json:"vad_absolute_exit_dbfs"`
	VADEnterFrames              int               `json:"vad_enter_frames"`
	VADExitFrames               int               `json:"vad_exit_frames"`
	VADMinSpeechDurationSec     float64           `json:"vad_min_speech_duration_sec"`
	VADMergeSpeechGapSec        float64           `json:"vad_merge_speech_gap_sec"`
	VADPauseThresholdSec        float64           `json:"vad_pause_threshold_sec"`
	PitchMinHz                  float64           `json:"pitch_min_hz"`
	PitchMaxHz                  float64           `json:"pitch_max_hz"`
	PitchMinRMS                 float64           `json:"pitch_min_rms"`
	PitchMinConfidence          float64           `json:"pitch_min_confidence"`
	PitchMaxZeroCrossingRate    float64           `json:"pitch_max_zero_crossing_rate"`
	OverlapMinConsecutiveFrames int               `json:"overlap_min_consecutive_frames"`
	OverlapMinConfidence        float64           `json:"overlap_min_confidence"`
	Provider                    HighlightProvider `json:"provider"`
	BaseURL                     string            `json:"base_url"`
	Model                       string            `json:"model"`
	TimeoutSec                  int               `json:"timeout_sec"`
	VisionEnabled               bool              `json:"vision_enabled"`
}

func DefaultHighlightConfig() HighlightConfig {
	return HighlightConfig{
		AnalysisChain: HighlightAnalysisChainAudioTextV1, AudioFeatureSchema: HighlightAudioFeatureSchemaV1,
		MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
		CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
		LongShotStepSec: 30, MinCandidateStartGapSec: 20,
		StatementPauseSec: 0.6, MaxContextExpansionSec: 8, MaxEventDurationSec: 136,
		MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
		DuplicateOverlapRatio: 0.5, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3, MaxCandidatesPerEpisode: 0, CandidateWorkers: 2,
		StreamWindowSec: 30, StreamStepSec: 2, StreamStableRounds: 2,
		StreamTimestampToleranceSec: 0.20, StreamFinalizeDelaySec: 2,
		VADNoiseFloorPercentile: 20, VADEnterOffsetDB: 10, VADExitOffsetDB: 6,
		VADAbsoluteEnterDBFS: -50, VADAbsoluteExitDBFS: -55,
		VADEnterFrames: 2, VADExitFrames: 3,
		VADMinSpeechDurationSec: 0.06, VADMergeSpeechGapSec: 0.20, VADPauseThresholdSec: 0.35,
		PitchMinHz: 70, PitchMaxHz: 350, PitchMinRMS: 0.003,
		PitchMinConfidence: 0.55, PitchMaxZeroCrossingRate: 0.30,
		OverlapMinConsecutiveFrames: 3, OverlapMinConfidence: 0.60,
		Provider: HighlightProviderDeepSeek,
		BaseURL:  "https://api.deepseek.com/v1", Model: "deepseek-chat",
		TimeoutSec: 120, VisionEnabled: false,
	}
}

// DefaultStreamHighlightConfig returns the relaxed management defaults for a
// newly selected streaming chain. Stored audio_text_v1 versions keep their own
// immutable thresholds; only new or unstored management configurations use it.
func DefaultStreamHighlightConfig() HighlightConfig {
	cfg := DefaultHighlightConfig()
	cfg.AnalysisChain = HighlightAnalysisChainAudioTextStreamV1
	cfg.MinHighlightScore = 0.60
	cfg.MinCompletenessScore = 0.70
	cfg.MaxHighlightsPerEpisode = 5
	cfg.CandidateMinSec = 10
	cfg.CandidateTargetSec = 12
	cfg.CandidateMaxSec = 15
	cfg.LongShotStepSec = 10
	cfg.MinCandidateStartGapSec = 5
	return cfg
}

// legacyHighlightConfigWire is byte-compatible with the pre-audio-text JSON.
// Keep its field order stable: historical hashes cover the canonical bytes.
type legacyHighlightConfigWire struct {
	MinHighlightScore          float64           `json:"min_highlight_score"`
	MinCompletenessScore       float64           `json:"min_completeness_score"`
	CandidateMinSec            float64           `json:"candidate_min_sec"`
	CandidateTargetSec         float64           `json:"candidate_target_sec"`
	CandidateMaxSec            float64           `json:"candidate_max_sec"`
	LongShotStepSec            float64           `json:"long_shot_step_sec"`
	MinCandidateStartGapSec    float64           `json:"min_candidate_start_gap_sec"`
	StatementPauseSec          float64           `json:"statement_pause_sec"`
	MaxContextExpansionSec     float64           `json:"max_context_expansion_sec"`
	MaxEventDurationSec        float64           `json:"max_event_duration_sec"`
	MaxLeadSec                 float64           `json:"max_lead_sec"`
	MaxTrailSec                float64           `json:"max_trail_sec"`
	MinMeanWordProbability     float64           `json:"min_mean_word_probability"`
	MinBoundaryWordProbability float64           `json:"min_boundary_word_probability"`
	DuplicateOverlapRatio      float64           `json:"duplicate_overlap_ratio"`
	MaxHighlightsPerEpisode    int               `json:"max_highlights_per_episode"`
	CandidateWorkers           int               `json:"candidate_workers"`
	Provider                   HighlightProvider `json:"provider"`
	BaseURL                    string            `json:"base_url"`
	Model                      string            `json:"model"`
	TimeoutSec                 int               `json:"timeout_sec"`
	VisionEnabled              bool              `json:"vision_enabled"`
}

type audioTextHighlightConfigWire struct {
	AnalysisChain           string `json:"analysis_chain"`
	AudioFeatureSchema      string `json:"audio_feature_schema"`
	MinHighlightsPerEpisode int    `json:"min_highlights_per_episode,omitempty"`
	legacyHighlightConfigWire
}

func (c HighlightConfig) legacyWire() legacyHighlightConfigWire {
	return legacyHighlightConfigWire{
		MinHighlightScore: c.MinHighlightScore, MinCompletenessScore: c.MinCompletenessScore,
		CandidateMinSec: c.CandidateMinSec, CandidateTargetSec: c.CandidateTargetSec, CandidateMaxSec: c.CandidateMaxSec,
		LongShotStepSec: c.LongShotStepSec, MinCandidateStartGapSec: c.MinCandidateStartGapSec,
		StatementPauseSec: c.StatementPauseSec, MaxContextExpansionSec: c.MaxContextExpansionSec,
		MaxEventDurationSec: c.MaxEventDurationSec, MaxLeadSec: c.MaxLeadSec, MaxTrailSec: c.MaxTrailSec,
		MinMeanWordProbability: c.MinMeanWordProbability, MinBoundaryWordProbability: c.MinBoundaryWordProbability,
		DuplicateOverlapRatio: c.DuplicateOverlapRatio, MaxHighlightsPerEpisode: c.MaxHighlightsPerEpisode,
		CandidateWorkers: c.CandidateWorkers, Provider: c.Provider, BaseURL: c.BaseURL, Model: c.Model,
		TimeoutSec: c.TimeoutSec, VisionEnabled: c.VisionEnabled,
	}
}

// MarshalJSON includes every public metric only for audio_text_stream_v1.
// Legacy Contact Sheet and the original audio_text_v1 retain their exact wire
// schemas, so reading or defaulting them cannot rewrite historical hashes.
func (c HighlightConfig) MarshalJSON() ([]byte, error) {
	legacy := c.legacyWire()
	switch c.AnalysisChain {
	case "", HighlightAnalysisChainLegacyContactSheetV1:
		return json.Marshal(legacy)
	case HighlightAnalysisChainAudioTextStreamV1:
		type plainHighlightConfig HighlightConfig
		return json.Marshal(plainHighlightConfig(c))
	default:
		return json.Marshal(audioTextHighlightConfigWire{
			AnalysisChain: c.AnalysisChain, AudioFeatureSchema: c.AudioFeatureSchema,
			MinHighlightsPerEpisode:   c.MinHighlightsPerEpisode,
			legacyHighlightConfigWire: legacy,
		})
	}
}

var highlightStreamOnlyFieldNames = []string{
	"max_candidates_per_episode",
	"stream_window_sec", "stream_step_sec", "stream_stable_rounds",
	"stream_timestamp_tolerance_sec", "stream_finalize_delay_sec",
	"vad_noise_floor_percentile", "vad_enter_offset_db", "vad_exit_offset_db",
	"vad_absolute_enter_dbfs", "vad_absolute_exit_dbfs", "vad_enter_frames", "vad_exit_frames",
	"vad_min_speech_duration_sec", "vad_merge_speech_gap_sec", "vad_pause_threshold_sec",
	"pitch_min_hz", "pitch_max_hz", "pitch_min_rms", "pitch_min_confidence", "pitch_max_zero_crossing_rate",
	"overlap_min_consecutive_frames", "overlap_min_confidence",
}

var highlightStreamRequiredFieldNames = append([]string{
	"analysis_chain", "audio_feature_schema", "min_highlight_score", "min_completeness_score",
	"candidate_min_sec", "candidate_target_sec", "candidate_max_sec", "long_shot_step_sec",
	"min_candidate_start_gap_sec", "statement_pause_sec", "max_context_expansion_sec",
	"max_event_duration_sec", "max_lead_sec", "max_trail_sec", "min_mean_word_probability",
	"min_boundary_word_probability", "duplicate_overlap_ratio", "max_highlights_per_episode",
	"candidate_workers", "provider", "base_url", "model", "timeout_sec", "vision_enabled",
}, highlightStreamOnlyFieldNames...)

// DecodeHighlightConfig 是新配置写入的唯一解码入口，不允许缺字段时退化为 legacy。
// 默认值先完整构造，再由 JSON 字段存在性覆盖，因此合法的显式零值不会丢失。
func DecodeHighlightConfig(payload json.RawMessage) (HighlightConfig, error) {
	var fields map[string]json.RawMessage
	if err := decodeHighlightConfigObject(payload, &fields); err != nil {
		return HighlightConfig{}, err
	}
	var identity struct {
		AnalysisChain string `json:"analysis_chain"`
	}
	if err := json.Unmarshal(payload, &identity); err != nil {
		return HighlightConfig{}, fmt.Errorf("高光配置字段校验失败: %w", err)
	}
	if identity.AnalysisChain != HighlightAnalysisChainAudioTextV1 && identity.AnalysisChain != HighlightAnalysisChainAudioTextStreamV1 {
		return HighlightConfig{}, fmt.Errorf("analysis_chain 须为 audio_text_v1 或 audio_text_stream_v1")
	}
	if _, present := fields["audio_feature_schema"]; !present {
		return HighlightConfig{}, fmt.Errorf("audio_feature_schema 必填且须为 audio_features_v1")
	}
	cfg := DefaultHighlightConfig()
	if identity.AnalysisChain == HighlightAnalysisChainAudioTextStreamV1 {
		cfg = DefaultStreamHighlightConfig()
	}
	cfg.AnalysisChain = identity.AnalysisChain
	if identity.AnalysisChain == "" {
		cfg = HighlightConfig{}
	}
	if err := decodeHighlightConfigObject(payload, &cfg); err != nil {
		return HighlightConfig{}, err
	}
	if err := cfg.validateAudioText(); err != nil {
		return HighlightConfig{}, err
	}
	return cfg, nil
}

// DecodeLegacyHighlightConfig 只读解码功能实施前的完整旧线协议，不补充或迁移存储内容。
func DecodeLegacyHighlightConfig(payload json.RawMessage) (HighlightConfig, error) {
	var cfg HighlightConfig
	if err := decodeHighlightConfigObject(payload, &cfg); err != nil {
		return cfg, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return HighlightConfig{}, fmt.Errorf("高光配置须为 JSON 对象")
	}
	for _, field := range append([]string{"analysis_chain", "audio_feature_schema", "min_highlights_per_episode"}, highlightStreamOnlyFieldNames...) {
		if _, present := fields[field]; present {
			return HighlightConfig{}, fmt.Errorf("legacy 高光配置不得包含 %s", field)
		}
	}
	cfg.AnalysisChain = HighlightAnalysisChainLegacyContactSheetV1
	cfg.AudioFeatureSchema = ""
	if err := cfg.validateLegacy(); err != nil {
		return HighlightConfig{}, err
	}
	return cfg, nil
}

func decodeHighlightConfigObject(payload json.RawMessage, target any) error {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("高光配置须为 JSON 对象")
	}
	if err := rejectDuplicateHighlightFields(trimmed); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("高光配置字段校验失败: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("高光配置只能包含一个 JSON 对象")
	}
	return nil
}

func decodeStoredHighlightConfig(payload json.RawMessage, expectedSHA256 string) (HighlightConfig, error) {
	var fields map[string]json.RawMessage
	if err := decodeHighlightConfigObject(payload, &fields); err != nil {
		return HighlightConfig{}, err
	}
	var identity struct {
		AnalysisChain string `json:"analysis_chain"`
	}
	if err := json.Unmarshal(payload, &identity); err != nil {
		return HighlightConfig{}, fmt.Errorf("高光配置字段校验失败: %w", err)
	}
	var cfg HighlightConfig
	_, minimumPresent := fields["min_highlights_per_episode"]
	audioText := identity.AnalysisChain == HighlightAnalysisChainAudioTextV1 || identity.AnalysisChain == HighlightAnalysisChainAudioTextStreamV1
	if audioText && !minimumPresent {
		// min_highlights_per_episode 加入前的音频文本快照使用其历史默认值。
		cfg.MinHighlightsPerEpisode = 1
	}
	var err error
	switch identity.AnalysisChain {
	case HighlightAnalysisChainAudioTextStreamV1:
		for _, field := range highlightStreamRequiredFieldNames {
			if _, present := fields[field]; !present {
				return HighlightConfig{}, fmt.Errorf("流式高光快照缺少必需字段 %s", field)
			}
		}
		err = decodeHighlightConfigObject(payload, &cfg)
	case HighlightAnalysisChainAudioTextV1:
		// 旧音频文本快照不补写后续流式字段，也不重新解释其 canonical bytes。
		err = decodeHighlightConfigObject(payload, &cfg)
	default:
		cfg, err = DecodeLegacyHighlightConfig(payload)
	}
	if err == nil {
		err = cfg.Validate()
	}
	if err != nil {
		return HighlightConfig{}, err
	}
	if audioText && !minimumPresent {
		// 验证旧快照时按加入该字段前的 canonical bytes 计算哈希；返回值仍带默认值 1。
		historical := cfg
		historical.MinHighlightsPerEpisode = 0
		canonical, marshalErr := json.Marshal(historical)
		digest := sha256.Sum256(canonical)
		if marshalErr != nil || hex.EncodeToString(digest[:]) != expectedSHA256 {
			return HighlightConfig{}, fmt.Errorf("高光配置规范哈希不匹配")
		}
		return cfg, nil
	}
	_, hash, err := CanonicalHighlightConfig(cfg)
	if err != nil || hash != expectedSHA256 {
		return HighlightConfig{}, fmt.Errorf("高光配置规范哈希不匹配")
	}
	return cfg, nil
}

func rejectDuplicateHighlightFields(payload []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("高光配置须为 JSON 对象")
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '{' {
		return fmt.Errorf("高光配置须为 JSON 对象")
	}
	seen := map[string]struct{}{}
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return fmt.Errorf("高光配置须为 JSON 对象")
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("高光配置字段名非法")
		}
		if _, exists := seen[key]; exists {
			return fmt.Errorf("高光配置字段 %s 重复", key)
		}
		seen[key] = struct{}{}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("高光配置字段 %s 非法", key)
		}
	}
	return nil
}

func (c HighlightConfig) Validate() error {
	if c.AnalysisChain == HighlightAnalysisChainLegacyContactSheetV1 {
		return c.validateLegacy()
	}
	return c.validateAudioText()
}

func (c HighlightConfig) validateAudioText() error {
	if c.AnalysisChain != HighlightAnalysisChainAudioTextV1 && c.AnalysisChain != HighlightAnalysisChainAudioTextStreamV1 {
		return fmt.Errorf("analysis_chain 须为 audio_text_v1 或 audio_text_stream_v1")
	}
	if c.AudioFeatureSchema != HighlightAudioFeatureSchemaV1 {
		return fmt.Errorf("audio_feature_schema 须为 audio_features_v1")
	}
	if c.VisionEnabled {
		return fmt.Errorf("音频文本链不得开启 vision_enabled")
	}
	if c.MinHighlightsPerEpisode < 1 || c.MinHighlightsPerEpisode > 9999 {
		return fmt.Errorf("min_highlights_per_episode 须为 1..9999 的整数")
	}
	if err := c.validateCommon(); err != nil {
		return err
	}
	if c.MinHighlightsPerEpisode > c.MaxHighlightsPerEpisode {
		return fmt.Errorf("min_highlights_per_episode 不得大于 max_highlights_per_episode")
	}
	if c.AnalysisChain == HighlightAnalysisChainAudioTextStreamV1 {
		return c.validateStream()
	}
	return nil
}

func (c HighlightConfig) validateStream() error {
	if c.LongShotStepSec > c.CandidateTargetSec {
		return fmt.Errorf("long_shot_step_sec 不得大于 candidate_target_sec，长语音窗口必须连续或有重叠")
	}
	for path, value := range map[string]float64{
		"stream_window_sec": c.StreamWindowSec, "stream_step_sec": c.StreamStepSec,
		"stream_timestamp_tolerance_sec": c.StreamTimestampToleranceSec,
		"stream_finalize_delay_sec":      c.StreamFinalizeDelaySec,
		"vad_noise_floor_percentile":     c.VADNoiseFloorPercentile,
		"vad_enter_offset_db":            c.VADEnterOffsetDB, "vad_exit_offset_db": c.VADExitOffsetDB,
		"vad_absolute_enter_dbfs": c.VADAbsoluteEnterDBFS, "vad_absolute_exit_dbfs": c.VADAbsoluteExitDBFS,
		"vad_min_speech_duration_sec": c.VADMinSpeechDurationSec,
		"vad_merge_speech_gap_sec":    c.VADMergeSpeechGapSec, "vad_pause_threshold_sec": c.VADPauseThresholdSec,
		"pitch_min_hz": c.PitchMinHz, "pitch_max_hz": c.PitchMaxHz, "pitch_min_rms": c.PitchMinRMS,
		"pitch_min_confidence": c.PitchMinConfidence, "pitch_max_zero_crossing_rate": c.PitchMaxZeroCrossingRate,
		"overlap_min_confidence": c.OverlapMinConfidence,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("%s 须为有限数字", path)
		}
	}
	if err := highlightFiniteRange("stream_window_sec", c.StreamWindowSec, 5, 120); err != nil {
		return err
	}
	if err := highlightFiniteRange("stream_step_sec", c.StreamStepSec, 0.5, 10); err != nil {
		return err
	}
	if c.StreamStepSec > c.StreamWindowSec {
		return fmt.Errorf("stream_step_sec 不得大于 stream_window_sec")
	}
	if c.StreamStableRounds < 1 || c.StreamStableRounds > 5 {
		return fmt.Errorf("stream_stable_rounds 须为 1..5 的整数")
	}
	if err := highlightFiniteRange("stream_timestamp_tolerance_sec", c.StreamTimestampToleranceSec, 0, 2); err != nil {
		return err
	}
	if err := highlightFiniteRange("stream_finalize_delay_sec", c.StreamFinalizeDelaySec, 0, 10); err != nil {
		return err
	}
	if c.VADNoiseFloorPercentile <= 0 || c.VADNoiseFloorPercentile >= 100 {
		return fmt.Errorf("vad_noise_floor_percentile 须在 (0,100) 之间")
	}
	if err := highlightFiniteRange("vad_enter_offset_db", c.VADEnterOffsetDB, 0, 120); err != nil {
		return err
	}
	if c.VADExitOffsetDB < 0 || c.VADExitOffsetDB > c.VADEnterOffsetDB {
		return fmt.Errorf("vad_exit_offset_db 须在 0..vad_enter_offset_db 之间")
	}
	if err := highlightFiniteRange("vad_absolute_enter_dbfs", c.VADAbsoluteEnterDBFS, -120, 0); err != nil {
		return err
	}
	if c.VADAbsoluteExitDBFS < -120 || c.VADAbsoluteExitDBFS > c.VADAbsoluteEnterDBFS {
		return fmt.Errorf("vad_absolute_exit_dbfs 须在 -120..vad_absolute_enter_dbfs 之间")
	}
	if c.VADEnterFrames < 1 || c.VADEnterFrames > 1000 || c.VADExitFrames < 1 || c.VADExitFrames > 1000 {
		return fmt.Errorf("vad_enter_frames/vad_exit_frames 须为 1..1000 的整数")
	}
	for path, value := range map[string]float64{
		"vad_min_speech_duration_sec": c.VADMinSpeechDurationSec,
		"vad_merge_speech_gap_sec":    c.VADMergeSpeechGapSec,
		"vad_pause_threshold_sec":     c.VADPauseThresholdSec,
	} {
		if err := highlightFiniteRange(path, value, 0, 86400); err != nil {
			return err
		}
	}
	if c.PitchMinHz < 50 || c.PitchMinHz >= c.PitchMaxHz || c.PitchMaxHz > 500 {
		return fmt.Errorf("pitch_min_hz/pitch_max_hz 须满足 50 <= min < max <= 500")
	}
	for path, value := range map[string]float64{
		"pitch_min_rms": c.PitchMinRMS, "pitch_min_confidence": c.PitchMinConfidence,
		"pitch_max_zero_crossing_rate": c.PitchMaxZeroCrossingRate, "overlap_min_confidence": c.OverlapMinConfidence,
	} {
		if value <= 0 || value > 1 {
			return fmt.Errorf("%s 须在 (0,1] 之间", path)
		}
	}
	if c.OverlapMinConsecutiveFrames < 1 || c.OverlapMinConsecutiveFrames > 100 {
		return fmt.Errorf("overlap_min_consecutive_frames 须为 1..100 的整数")
	}
	return nil
}

func (c HighlightConfig) validateLegacy() error {
	if c.AnalysisChain != HighlightAnalysisChainLegacyContactSheetV1 || c.AudioFeatureSchema != "" {
		return fmt.Errorf("legacy 高光配置链或音频 schema 非法")
	}
	if err := c.validateCommon(); err != nil {
		return err
	}
	if c.Provider == HighlightProviderDeepSeek && c.VisionEnabled {
		return fmt.Errorf("deepseek 纯文本模型不得开启 vision_enabled")
	}
	return nil
}

func (c HighlightConfig) validateCommon() error {
	for path, value := range map[string]float64{
		"min_highlight_score": c.MinHighlightScore, "min_completeness_score": c.MinCompletenessScore,
		"min_mean_word_probability":     c.MinMeanWordProbability,
		"min_boundary_word_probability": c.MinBoundaryWordProbability,
		"duplicate_overlap_ratio":       c.DuplicateOverlapRatio,
	} {
		if err := highlightFiniteRange(path, value, 0, 1); err != nil {
			return err
		}
	}
	for path, value := range map[string]float64{
		"candidate_min_sec": c.CandidateMinSec, "candidate_target_sec": c.CandidateTargetSec,
		"candidate_max_sec": c.CandidateMaxSec, "long_shot_step_sec": c.LongShotStepSec,
		"min_candidate_start_gap_sec": c.MinCandidateStartGapSec, "statement_pause_sec": c.StatementPauseSec,
		"max_context_expansion_sec": c.MaxContextExpansionSec, "max_event_duration_sec": c.MaxEventDurationSec,
		"max_lead_sec": c.MaxLeadSec, "max_trail_sec": c.MaxTrailSec,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("%s 须为有限数字", path)
		}
	}
	if c.CandidateMinSec <= 0 || c.CandidateMinSec > c.CandidateTargetSec || c.CandidateTargetSec > c.CandidateMaxSec || c.CandidateMaxSec > 600 {
		return fmt.Errorf("candidate_min_sec/candidate_target_sec/candidate_max_sec 须满足 0 < min <= target <= max <= 600")
	}
	if err := highlightFiniteRange("long_shot_step_sec", c.LongShotStepSec, 1, c.CandidateMaxSec); err != nil {
		return err
	}
	if err := highlightFiniteRange("min_candidate_start_gap_sec", c.MinCandidateStartGapSec, 0, c.CandidateMaxSec); err != nil {
		return err
	}
	if err := highlightFiniteRange("statement_pause_sec", c.StatementPauseSec, 0, 10); err != nil {
		return err
	}
	if err := highlightFiniteRange("max_context_expansion_sec", c.MaxContextExpansionSec, 0, 60); err != nil {
		return err
	}
	if c.MaxEventDurationSec < c.CandidateMaxSec || c.MaxEventDurationSec > 600 {
		return fmt.Errorf("max_event_duration_sec 须在 candidate_max_sec..600 之间")
	}
	if err := highlightFiniteRange("max_lead_sec", c.MaxLeadSec, 0, 5); err != nil {
		return err
	}
	if err := highlightFiniteRange("max_trail_sec", c.MaxTrailSec, 0, 5); err != nil {
		return err
	}
	if c.MaxHighlightsPerEpisode < 1 || c.MaxHighlightsPerEpisode > 9999 {
		return fmt.Errorf("max_highlights_per_episode 须为 1..9999 的整数")
	}
	if c.MaxCandidatesPerEpisode < 0 || c.MaxCandidatesPerEpisode > 9999 {
		return fmt.Errorf("max_candidates_per_episode 须为 0..9999 的整数")
	}
	if c.CandidateWorkers < 1 || c.CandidateWorkers > 4 {
		return fmt.Errorf("candidate_workers 须为 1..4 的整数")
	}
	if c.Provider != HighlightProviderVolcano && c.Provider != HighlightProviderDeepSeek {
		return fmt.Errorf("provider 须为 volcano 或 deepseek")
	}
	if !highlightModelPattern.MatchString(c.Model) {
		return fmt.Errorf("model 须为 1..256 位合法模型标识")
	}
	if c.TimeoutSec < 1 || c.TimeoutSec > 600 {
		return fmt.Errorf("timeout_sec 须为 1..600 的整数")
	}
	if err := validateHighlightBaseURL(c.BaseURL); err != nil {
		return err
	}
	return nil
}

func highlightFiniteRange(path string, value, min, max float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < min || value > max {
		return fmt.Errorf("%s 须在 %s..%s 之间", path, strconv.FormatFloat(min, 'f', -1, 64), strconv.FormatFloat(max, 'f', -1, 64))
	}
	return nil
}

func validateHighlightBaseURL(raw string) error {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("base_url 须为合法 HTTPS 地址")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("base_url 须为合法 HTTPS 地址")
	}
	if parsed.Scheme == "http" && net.ParseIP(parsed.Hostname()).IsLoopback() {
		return nil
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("base_url 须为合法 HTTPS 地址")
	}
	return nil
}

func CanonicalHighlightConfig(cfg HighlightConfig) (json.RawMessage, string, error) {
	if err := cfg.Validate(); err != nil {
		return nil, "", err
	}
	payload, err := json.Marshal(cfg)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(payload)
	return payload, hex.EncodeToString(digest[:]), nil
}

type HighlightConfigVersion struct {
	Version int64           `json:"version"`
	SHA256  string          `json:"sha256"`
	Config  HighlightConfig `json:"config"`
	SavedAt int64           `json:"saved_at,omitempty"`
	Actor   string          `json:"actor,omitempty"`
}

type highlightConfigCurrent struct {
	Version int64  `json:"version"`
	SHA256  string `json:"sha256"`
}

func (s *Server) GetHighlightConfig(ctx context.Context, version int64) (HighlightConfigVersion, error) {
	if version < 0 {
		return HighlightConfigVersion{}, cerr(CodeBadRequest, "高光配置版本不得为负数")
	}
	if version == 0 {
		current, found, err := s.store.getHighlightCurrent(ctx)
		if err != nil {
			return HighlightConfigVersion{}, err
		}
		if !found {
			fallback := DefaultStreamHighlightConfig()
			_, hash, _ := CanonicalHighlightConfig(fallback)
			return HighlightConfigVersion{SHA256: hash, Config: fallback}, nil
		}
		version = current.Version
	}
	stored, found, err := s.store.getHighlightVersion(ctx, version)
	if err != nil {
		return HighlightConfigVersion{}, err
	}
	if !found {
		return HighlightConfigVersion{}, cerr(HighlightConfigNotFound, "高光配置版本不存在")
	}
	cfg, err := decodeStoredHighlightConfig(stored.Config, stored.SHA256)
	if err != nil {
		return HighlightConfigVersion{}, cerr(HighlightConfigChanged, "高光配置内容无效")
	}
	return HighlightConfigVersion{Version: stored.Version, SHA256: stored.SHA256, Config: cfg, SavedAt: stored.SavedAt, Actor: stored.Actor}, nil
}

// decodeHighlightAdminSave applies the current-release hidden endpoint policy
// only to administrative writes. Stored snapshots and their canonical wire stay unchanged.
func decodeHighlightAdminSave(payload json.RawMessage, previous *HighlightConfig) (HighlightConfig, error) {
	var fields map[string]json.RawMessage
	if err := decodeHighlightConfigObject(payload, &fields); err != nil {
		return HighlightConfig{}, err
	}
	provider := DefaultHighlightConfig().Provider
	if raw, present := fields["provider"]; present {
		if err := json.Unmarshal(raw, &provider); err != nil {
			return HighlightConfig{}, fmt.Errorf("provider 非法")
		}
	}
	endpoint := highlightProviderBaseURL(provider)
	if previous != nil {
		endpoint = previous.BaseURL
	}
	if raw, present := fields["base_url"]; present {
		var submitted string
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &submitted) != nil || submitted != endpoint {
			return HighlightConfig{}, fmt.Errorf("base_url 当前版本仅保留历史地址或新配置的 Provider 规范地址，不允许编辑")
		}
	}
	fields["base_url"], _ = json.Marshal(endpoint)
	merged, err := json.Marshal(fields)
	if err != nil {
		return HighlightConfig{}, err
	}
	return DecodeHighlightConfig(merged)
}

func highlightProviderBaseURL(provider HighlightProvider) string {
	if provider == HighlightProviderVolcano {
		return "https://ark.cn-beijing.volces.com/api/v3"
	}
	return "https://api.deepseek.com/v1"
}

func (s *Server) PutHighlightConfig(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64) (HighlightConfigVersion, error) {
	current, found, err := s.store.getHighlightCurrent(ctx)
	if err != nil {
		return HighlightConfigVersion{}, err
	}
	currentVersion := int64(0)
	if found {
		currentVersion = current.Version
	}
	if baseVersion != currentVersion {
		return HighlightConfigVersion{}, cerr(CodeConflict, "高光配置已被他人修改(当前版本 "+strconv.FormatInt(currentVersion, 10)+"),请刷新后重试")
	}
	var previous *HighlightConfig
	if found {
		version, err := s.GetHighlightConfig(ctx, currentVersion)
		if err != nil {
			return HighlightConfigVersion{}, err
		}
		previous = &version.Config
	}
	cfg, err := decodeHighlightAdminSave(payload, previous)
	if err != nil {
		return HighlightConfigVersion{}, cerr(CodeBadRequest, err.Error())
	}
	canonical, hash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		return HighlightConfigVersion{}, cerr(CodeBadRequest, err.Error())
	}
	next := highlightConfigStored{
		Version: currentVersion + 1, SHA256: hash, Config: canonical,
		SavedAt: s.Now().Unix(), Actor: actor,
	}
	if err := s.store.createHighlightVersion(ctx, next); err != nil {
		return HighlightConfigVersion{}, err
	}
	ok, err := s.store.casHighlightCurrent(ctx, current, highlightConfigCurrent{Version: next.Version, SHA256: hash}, !found)
	if err != nil {
		return HighlightConfigVersion{}, err
	}
	if !ok {
		return HighlightConfigVersion{}, cerr(CodeConflict, "高光配置被并发修改,请刷新后重试")
	}
	s.appendAuditLog(ctx, auditParamsHighlight, auditEntry{
		Actor: actor, Action: "highlight_config_update", CardKey: auditParamsHighlight,
		Detail: "track=traditional mode=highlight version=" + strconv.FormatInt(next.Version, 10) + " sha256=" + hash,
	})
	return HighlightConfigVersion{Version: next.Version, SHA256: hash, Config: cfg, SavedAt: next.SavedAt, Actor: actor}, nil
}

func (s *Server) HighlightConfigHistory(ctx context.Context) ([]ParamsHistoryEntry, error) {
	return s.store.highlightHistory(ctx)
}
