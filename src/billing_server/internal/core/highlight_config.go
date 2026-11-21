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
	"regexp"
	"strconv"
)

const (
	HighlightConfigNotFound = "HIGHLIGHT_CONFIG_NOT_FOUND"
	HighlightConfigChanged  = "HIGHLIGHT_CONFIG_CHANGED"

	HighlightAnalysisChainAudioTextV1       = "audio_text_v1"
	HighlightAnalysisChainAudioTextStreamV1 = "audio_text_stream_v1"
	HighlightAudioFeatureSchemaV1           = "audio_features_v1"
)

var highlightSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// HighlightConfig 只含可公开下发的执行参数。秘密材料与 SecretARN 永远不属于该结构。
// 嵌套分组与存储域、下发 wire、客户端本地 JSON 同构:media/quality/window/stream/local_audio
// 顶级命名子域,不做任何扁平化投影。min_highlights_per_episode 不带 omitempty
// (0=不保底是合法显式值);stream/local_audio 字段带 omitempty,批处理链零值分组
// 不产生多余字节。
type HighlightConfig struct {
	AnalysisChain      string                    `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                    `json:"audio_feature_schema,omitempty"`
	Media              HighlightMediaConfig      `json:"media"`
	Quality            HighlightQualityConfig    `json:"quality"`
	Window             HighlightWindowConfig     `json:"window"`
	Stream             HighlightStreamConfig     `json:"stream"`
	LocalAudio         HighlightLocalAudioConfig `json:"local_audio"`
}

type HighlightMediaConfig struct {
	SubtitleEnabled bool    `json:"subtitle_enabled"`
	SceneThreshold  float64 `json:"scene_threshold"`
}

type HighlightQualityConfig struct {
	MinHighlightScore       float64 `json:"min_highlight_score"`
	MinCompletenessScore    float64 `json:"min_completeness_score"`
	MinHighlightsPerEpisode int     `json:"min_highlights_per_episode"`
	MaxHighlightsPerEpisode int     `json:"max_highlights_per_episode"`
	MaxCandidatesPerEpisode int     `json:"max_candidates_per_episode"`
	CandidateWorkers        int     `json:"candidate_workers"`
	// ScoringSelectionDisabled 开启后跳过评分，把每个候选窗口直裁当高光，忽略总目标
	// 与每集上限。候选窗口上下限由引擎按导出时长区间统一推算。
	ScoringSelectionDisabled bool `json:"scoring_selection_disabled,omitempty"`
}

type HighlightWindowConfig struct {
	CandidateMinSec            float64 `json:"candidate_min_sec"`
	CandidateTargetSec         float64 `json:"candidate_target_sec"`
	CandidateMaxSec            float64 `json:"candidate_max_sec"`
	LongShotStepSec            float64 `json:"long_shot_step_sec"`
	MinCandidateStartGapSec    float64 `json:"min_candidate_start_gap_sec"`
	StatementPauseSec          float64 `json:"statement_pause_sec"`
	MaxContextExpansionSec     float64 `json:"max_context_expansion_sec"`
	MaxEventDurationSec        float64 `json:"max_event_duration_sec"`
	MaxLeadSec                 float64 `json:"max_lead_sec"`
	MaxTrailSec                float64 `json:"max_trail_sec"`
	MinMeanWordProbability     float64 `json:"min_mean_word_probability"`
	MinBoundaryWordProbability float64 `json:"min_boundary_word_probability"`
	DuplicateOverlapRatio      float64 `json:"duplicate_overlap_ratio"`
}

type HighlightStreamConfig struct {
	StreamWindowSec             float64 `json:"stream_window_sec,omitempty"`
	StreamStepSec               float64 `json:"stream_step_sec,omitempty"`
	StreamStableRounds          int     `json:"stream_stable_rounds,omitempty"`
	StreamTimestampToleranceSec float64 `json:"stream_timestamp_tolerance_sec,omitempty"`
	StreamFinalizeDelaySec      float64 `json:"stream_finalize_delay_sec,omitempty"`
}

type HighlightLocalAudioConfig struct {
	VADNoiseFloorPercentile     float64 `json:"vad_noise_floor_percentile,omitempty"`
	VADEnterOffsetDB            float64 `json:"vad_enter_offset_db,omitempty"`
	VADExitOffsetDB             float64 `json:"vad_exit_offset_db,omitempty"`
	VADAbsoluteEnterDBFS        float64 `json:"vad_absolute_enter_dbfs,omitempty"`
	VADAbsoluteExitDBFS         float64 `json:"vad_absolute_exit_dbfs,omitempty"`
	VADEnterFrames              int     `json:"vad_enter_frames,omitempty"`
	VADExitFrames               int     `json:"vad_exit_frames,omitempty"`
	VADMinSpeechDurationSec     float64 `json:"vad_min_speech_duration_sec,omitempty"`
	VADMergeSpeechGapSec        float64 `json:"vad_merge_speech_gap_sec,omitempty"`
	VADPauseThresholdSec        float64 `json:"vad_pause_threshold_sec,omitempty"`
	PitchMinHz                  float64 `json:"pitch_min_hz,omitempty"`
	PitchMaxHz                  float64 `json:"pitch_max_hz,omitempty"`
	PitchMinRMS                 float64 `json:"pitch_min_rms,omitempty"`
	PitchMinConfidence          float64 `json:"pitch_min_confidence,omitempty"`
	PitchMaxZeroCrossingRate    float64 `json:"pitch_max_zero_crossing_rate,omitempty"`
	OverlapMinConsecutiveFrames int     `json:"overlap_min_consecutive_frames,omitempty"`
	OverlapMinConfidence        float64 `json:"overlap_min_confidence,omitempty"`
}

func DefaultHighlightConfig() HighlightConfig {
	return HighlightConfig{
		AnalysisChain: HighlightAnalysisChainAudioTextV1, AudioFeatureSchema: HighlightAudioFeatureSchemaV1,
		Media: HighlightMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		Quality: HighlightQualityConfig{
			MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
			MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
		},
		Window: HighlightWindowConfig{
			CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
			LongShotStepSec: 30, MinCandidateStartGapSec: 20,
			StatementPauseSec: 0.6, MaxContextExpansionSec: 8, MaxEventDurationSec: 136,
			MaxLeadSec: 0.12, MaxTrailSec: 0.20,
			MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35, DuplicateOverlapRatio: 0.5,
		},
		Stream: HighlightStreamConfig{
			StreamWindowSec: 30, StreamStepSec: 2, StreamStableRounds: 2,
			StreamTimestampToleranceSec: 0.20, StreamFinalizeDelaySec: 2,
		},
		LocalAudio: HighlightLocalAudioConfig{
			VADNoiseFloorPercentile: 20, VADEnterOffsetDB: 10, VADExitOffsetDB: 6,
			VADAbsoluteEnterDBFS: -50, VADAbsoluteExitDBFS: -55,
			VADEnterFrames: 2, VADExitFrames: 3,
			VADMinSpeechDurationSec: 0.06, VADMergeSpeechGapSec: 0.20, VADPauseThresholdSec: 0.35,
			PitchMinHz: 70, PitchMaxHz: 350, PitchMinRMS: 0.003,
			PitchMinConfidence: 0.55, PitchMaxZeroCrossingRate: 0.30,
			OverlapMinConsecutiveFrames: 3, OverlapMinConfidence: 0.60,
		},
	}
}

// DefaultStreamHighlightConfig returns the relaxed management defaults for a
// newly selected streaming chain. Stored audio_text_v1 versions keep their own
// immutable thresholds; only new or unstored management configurations use it.
func DefaultStreamHighlightConfig() HighlightConfig {
	cfg := DefaultHighlightConfig()
	cfg.AnalysisChain = HighlightAnalysisChainAudioTextStreamV1
	cfg.Quality.MinHighlightScore = 0.60
	cfg.Quality.MinCompletenessScore = 0.70
	cfg.Quality.MaxHighlightsPerEpisode = 5
	cfg.Window.CandidateMinSec = 10
	cfg.Window.CandidateTargetSec = 12
	cfg.Window.CandidateMaxSec = 15
	cfg.Window.LongShotStepSec = 10
	cfg.Window.MinCandidateStartGapSec = 5
	return cfg
}

// DecodeHighlightConfig 是配置写入与读取的唯一解码入口。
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
	if media, present := fields["media"]; present && bytes.Equal(bytes.TrimSpace(media), []byte("null")) {
		return HighlightConfig{}, fmt.Errorf("media 须为 JSON 对象")
	}
	cfg := DefaultHighlightConfig()
	if identity.AnalysisChain == HighlightAnalysisChainAudioTextStreamV1 {
		cfg = DefaultStreamHighlightConfig()
	}
	cfg.AnalysisChain = identity.AnalysisChain
	if err := decodeHighlightConfigObject(payload, &cfg); err != nil {
		return HighlightConfig{}, err
	}
	if err := cfg.validateAudioText(); err != nil {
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
	return c.validateAudioText()
}

func (c HighlightConfig) validateAudioText() error {
	if c.AnalysisChain != HighlightAnalysisChainAudioTextV1 && c.AnalysisChain != HighlightAnalysisChainAudioTextStreamV1 {
		return fmt.Errorf("analysis_chain 须为 audio_text_v1 或 audio_text_stream_v1")
	}
	if c.AudioFeatureSchema != HighlightAudioFeatureSchemaV1 {
		return fmt.Errorf("audio_feature_schema 须为 audio_features_v1")
	}
	if math.IsNaN(c.Media.SceneThreshold) || math.IsInf(c.Media.SceneThreshold, 0) || c.Media.SceneThreshold < 0.05 || c.Media.SceneThreshold > 0.95 {
		return fmt.Errorf("media.scene_threshold 须为 0.05..0.95 的有限数")
	}
	if c.Quality.MinHighlightsPerEpisode < 0 || c.Quality.MinHighlightsPerEpisode > 9999 {
		return fmt.Errorf("min_highlights_per_episode 须为 0..9999 的整数(0=不保底)")
	}
	if err := c.validateCommon(); err != nil {
		return err
	}
	if c.Quality.MinHighlightsPerEpisode > c.Quality.MaxHighlightsPerEpisode {
		return fmt.Errorf("min_highlights_per_episode 不得大于 max_highlights_per_episode")
	}
	if c.AnalysisChain == HighlightAnalysisChainAudioTextStreamV1 {
		return c.validateStream()
	}
	return nil
}

func (c HighlightConfig) validateStream() error {
	if c.Window.LongShotStepSec > c.Window.CandidateTargetSec {
		return fmt.Errorf("long_shot_step_sec 不得大于 candidate_target_sec，长语音窗口必须连续或有重叠")
	}
	for path, value := range map[string]float64{
		"stream_window_sec": c.Stream.StreamWindowSec, "stream_step_sec": c.Stream.StreamStepSec,
		"stream_timestamp_tolerance_sec": c.Stream.StreamTimestampToleranceSec,
		"stream_finalize_delay_sec":      c.Stream.StreamFinalizeDelaySec,
		"vad_noise_floor_percentile":     c.LocalAudio.VADNoiseFloorPercentile,
		"vad_enter_offset_db":            c.LocalAudio.VADEnterOffsetDB, "vad_exit_offset_db": c.LocalAudio.VADExitOffsetDB,
		"vad_absolute_enter_dbfs": c.LocalAudio.VADAbsoluteEnterDBFS, "vad_absolute_exit_dbfs": c.LocalAudio.VADAbsoluteExitDBFS,
		"vad_min_speech_duration_sec": c.LocalAudio.VADMinSpeechDurationSec,
		"vad_merge_speech_gap_sec":    c.LocalAudio.VADMergeSpeechGapSec, "vad_pause_threshold_sec": c.LocalAudio.VADPauseThresholdSec,
		"pitch_min_hz": c.LocalAudio.PitchMinHz, "pitch_max_hz": c.LocalAudio.PitchMaxHz, "pitch_min_rms": c.LocalAudio.PitchMinRMS,
		"pitch_min_confidence": c.LocalAudio.PitchMinConfidence, "pitch_max_zero_crossing_rate": c.LocalAudio.PitchMaxZeroCrossingRate,
		"overlap_min_confidence": c.LocalAudio.OverlapMinConfidence,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("%s 须为有限数字", path)
		}
	}
	if err := highlightFiniteRange("stream_window_sec", c.Stream.StreamWindowSec, 5, 120); err != nil {
		return err
	}
	if err := highlightFiniteRange("stream_step_sec", c.Stream.StreamStepSec, 0.5, 10); err != nil {
		return err
	}
	if c.Stream.StreamStepSec > c.Stream.StreamWindowSec {
		return fmt.Errorf("stream_step_sec 不得大于 stream_window_sec")
	}
	if c.Stream.StreamStableRounds < 1 || c.Stream.StreamStableRounds > 5 {
		return fmt.Errorf("stream_stable_rounds 须为 1..5 的整数")
	}
	if err := highlightFiniteRange("stream_timestamp_tolerance_sec", c.Stream.StreamTimestampToleranceSec, 0, 2); err != nil {
		return err
	}
	if err := highlightFiniteRange("stream_finalize_delay_sec", c.Stream.StreamFinalizeDelaySec, 0, 10); err != nil {
		return err
	}
	if c.LocalAudio.VADNoiseFloorPercentile <= 0 || c.LocalAudio.VADNoiseFloorPercentile >= 100 {
		return fmt.Errorf("vad_noise_floor_percentile 须在 (0,100) 之间")
	}
	if err := highlightFiniteRange("vad_enter_offset_db", c.LocalAudio.VADEnterOffsetDB, 0, 120); err != nil {
		return err
	}
	if c.LocalAudio.VADExitOffsetDB < 0 || c.LocalAudio.VADExitOffsetDB > c.LocalAudio.VADEnterOffsetDB {
		return fmt.Errorf("vad_exit_offset_db 须在 0..vad_enter_offset_db 之间")
	}
	if err := highlightFiniteRange("vad_absolute_enter_dbfs", c.LocalAudio.VADAbsoluteEnterDBFS, -120, 0); err != nil {
		return err
	}
	if c.LocalAudio.VADAbsoluteExitDBFS < -120 || c.LocalAudio.VADAbsoluteExitDBFS > c.LocalAudio.VADAbsoluteEnterDBFS {
		return fmt.Errorf("vad_absolute_exit_dbfs 须在 -120..vad_absolute_enter_dbfs 之间")
	}
	if c.LocalAudio.VADEnterFrames < 1 || c.LocalAudio.VADEnterFrames > 1000 || c.LocalAudio.VADExitFrames < 1 || c.LocalAudio.VADExitFrames > 1000 {
		return fmt.Errorf("vad_enter_frames/vad_exit_frames 须为 1..1000 的整数")
	}
	for path, value := range map[string]float64{
		"vad_min_speech_duration_sec": c.LocalAudio.VADMinSpeechDurationSec,
		"vad_merge_speech_gap_sec":    c.LocalAudio.VADMergeSpeechGapSec,
		"vad_pause_threshold_sec":     c.LocalAudio.VADPauseThresholdSec,
	} {
		if err := highlightFiniteRange(path, value, 0, 86400); err != nil {
			return err
		}
	}
	if c.LocalAudio.PitchMinHz < 50 || c.LocalAudio.PitchMinHz >= c.LocalAudio.PitchMaxHz || c.LocalAudio.PitchMaxHz > 500 {
		return fmt.Errorf("pitch_min_hz/pitch_max_hz 须满足 50 <= min < max <= 500")
	}
	for path, value := range map[string]float64{
		"pitch_min_rms": c.LocalAudio.PitchMinRMS, "pitch_min_confidence": c.LocalAudio.PitchMinConfidence,
		"pitch_max_zero_crossing_rate": c.LocalAudio.PitchMaxZeroCrossingRate, "overlap_min_confidence": c.LocalAudio.OverlapMinConfidence,
	} {
		if value <= 0 || value > 1 {
			return fmt.Errorf("%s 须在 (0,1] 之间", path)
		}
	}
	if c.LocalAudio.OverlapMinConsecutiveFrames < 1 || c.LocalAudio.OverlapMinConsecutiveFrames > 100 {
		return fmt.Errorf("overlap_min_consecutive_frames 须为 1..100 的整数")
	}
	return nil
}

func (c HighlightConfig) validateCommon() error {
	for path, value := range map[string]float64{
		"min_highlight_score": c.Quality.MinHighlightScore, "min_completeness_score": c.Quality.MinCompletenessScore,
		"min_mean_word_probability":     c.Window.MinMeanWordProbability,
		"min_boundary_word_probability": c.Window.MinBoundaryWordProbability,
		"duplicate_overlap_ratio":       c.Window.DuplicateOverlapRatio,
	} {
		if err := highlightFiniteRange(path, value, 0, 1); err != nil {
			return err
		}
	}
	for path, value := range map[string]float64{
		"candidate_min_sec": c.Window.CandidateMinSec, "candidate_target_sec": c.Window.CandidateTargetSec,
		"candidate_max_sec": c.Window.CandidateMaxSec, "long_shot_step_sec": c.Window.LongShotStepSec,
		"min_candidate_start_gap_sec": c.Window.MinCandidateStartGapSec, "statement_pause_sec": c.Window.StatementPauseSec,
		"max_context_expansion_sec": c.Window.MaxContextExpansionSec, "max_event_duration_sec": c.Window.MaxEventDurationSec,
		"max_lead_sec": c.Window.MaxLeadSec, "max_trail_sec": c.Window.MaxTrailSec,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("%s 须为有限数字", path)
		}
	}
	if c.Window.CandidateMinSec <= 0 || c.Window.CandidateMinSec > c.Window.CandidateTargetSec || c.Window.CandidateTargetSec > c.Window.CandidateMaxSec || c.Window.CandidateMaxSec > 900 {
		return fmt.Errorf("candidate_min_sec/candidate_target_sec/candidate_max_sec 须满足 0 < min <= target <= max <= 900")
	}
	if err := highlightFiniteRange("long_shot_step_sec", c.Window.LongShotStepSec, 1, c.Window.CandidateMaxSec); err != nil {
		return err
	}
	if err := highlightFiniteRange("min_candidate_start_gap_sec", c.Window.MinCandidateStartGapSec, 0, c.Window.CandidateMaxSec); err != nil {
		return err
	}
	if err := highlightFiniteRange("statement_pause_sec", c.Window.StatementPauseSec, 0, 10); err != nil {
		return err
	}
	if err := highlightFiniteRange("max_context_expansion_sec", c.Window.MaxContextExpansionSec, 0, 60); err != nil {
		return err
	}
	if c.Window.MaxEventDurationSec < c.Window.CandidateMaxSec || c.Window.MaxEventDurationSec > 900 {
		return fmt.Errorf("max_event_duration_sec 须在 candidate_max_sec..900 之间")
	}
	if err := highlightFiniteRange("max_lead_sec", c.Window.MaxLeadSec, 0, 5); err != nil {
		return err
	}
	if err := highlightFiniteRange("max_trail_sec", c.Window.MaxTrailSec, 0, 5); err != nil {
		return err
	}
	if c.Quality.MaxHighlightsPerEpisode < 1 || c.Quality.MaxHighlightsPerEpisode > 9999 {
		return fmt.Errorf("max_highlights_per_episode 须为 1..9999 的整数")
	}
	if c.Quality.MaxCandidatesPerEpisode < 0 || c.Quality.MaxCandidatesPerEpisode > 9999 {
		return fmt.Errorf("max_candidates_per_episode 须为 0..9999 的整数")
	}
	if c.Quality.CandidateWorkers < 1 || c.Quality.CandidateWorkers > 4 {
		return fmt.Errorf("candidate_workers 须为 1..4 的整数")
	}
	return nil
}

func highlightFiniteRange(path string, value, min, max float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < min || value > max {
		return fmt.Errorf("%s 须在 %s..%s 之间", path, strconv.FormatFloat(min, 'f', -1, 64), strconv.FormatFloat(max, 'f', -1, 64))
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

// GetHighlightConfig 读传统轨道 params payload 的 highlight 域；version 即 params 版本号。
// 尚无该域的快照失败关闭,不回退其他来源。
func (s *Server) GetHighlightConfig(ctx context.Context, version int64) (HighlightConfigVersion, error) {
	if version < 0 {
		return HighlightConfigVersion{}, cerr(CodeBadRequest, "高光配置版本不得为负数")
	}
	snapshot, err := s.highlightParamsSnapshot(ctx, version)
	if err != nil {
		return HighlightConfigVersion{}, err
	}
	if snapshot != nil {
		cfg, err := highlightConfigFromDomain(snapshot.domain)
		if err != nil {
			return HighlightConfigVersion{}, cerr(HighlightConfigChanged, "高光配置内容无效: "+err.Error())
		}
		_, hash, err := CanonicalHighlightConfig(cfg)
		if err != nil {
			return HighlightConfigVersion{}, cerr(HighlightConfigChanged, "高光配置内容无效: "+err.Error())
		}
		return HighlightConfigVersion{Version: snapshot.version, SHA256: hash, Config: cfg, SavedAt: snapshot.savedAt, Actor: snapshot.actor}, nil
	}
	if version == 0 {
		return HighlightConfigVersion{}, cerr(HighlightConfigNotFound, "高光当前配置尚未设置")
	}
	return HighlightConfigVersion{}, cerr(HighlightConfigNotFound, "高光配置版本不存在")
}
