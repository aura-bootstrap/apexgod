package highlightapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
)

const (
	TrackTraditional = "traditional"
	MaxBodyBytes     = 2 << 20
	MaxImageBytes    = 512 << 10

	AnalysisChainAudioTextV1          = "audio_text_v1"
	AnalysisChainAudioTextStreamV1    = string(domain.AnalysisChainAudioTextStreamV1)
	AnalysisChainLegacyContactSheetV1 = "legacy_contact_sheet_v1"
	AudioFeatureSchemaV1              = domain.AudioFeatureSchemaV1
	MaxAudioFeatureBytes              = domain.MaxAudioFeatureJSONBytes
)

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)
	revisionPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	modelPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
)

type ConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

func (r ConfigRef) Validate() error {
	if r.Track != TrackTraditional || r.Version < 1 {
		return errors.New("highlight config reference is invalid")
	}
	decoded, err := hex.DecodeString(r.SHA256)
	if err != nil || len(decoded) != 32 || strings.ToLower(r.SHA256) != r.SHA256 {
		return errors.New("highlight config hash is invalid")
	}
	if !revisionPattern.MatchString(r.SecretRevision) {
		return errors.New("highlight secret revision is invalid")
	}
	return nil
}

// PublicConfig mirrors the billing traditional-highlight wire contract. Secret
// material and Secret Manager identifiers deliberately have no representation.
type PublicConfig struct {
	AnalysisChain               string  `json:"analysis_chain,omitempty"`
	AudioFeatureSchema          string  `json:"audio_feature_schema,omitempty"`
	MinHighlightScore           float64 `json:"min_highlight_score"`
	MinCompletenessScore        float64 `json:"min_completeness_score"`
	CandidateMinSec             float64 `json:"candidate_min_sec"`
	CandidateTargetSec          float64 `json:"candidate_target_sec"`
	CandidateMaxSec             float64 `json:"candidate_max_sec"`
	LongShotStepSec             float64 `json:"long_shot_step_sec"`
	MinCandidateStartGapSec     float64 `json:"min_candidate_start_gap_sec"`
	StatementPauseSec           float64 `json:"statement_pause_sec"`
	MaxContextExpansionSec      float64 `json:"max_context_expansion_sec"`
	MaxEventDurationSec         float64 `json:"max_event_duration_sec"`
	MaxLeadSec                  float64 `json:"max_lead_sec"`
	MaxTrailSec                 float64 `json:"max_trail_sec"`
	MinMeanWordProbability      float64 `json:"min_mean_word_probability"`
	MinBoundaryWordProbability  float64 `json:"min_boundary_word_probability"`
	DuplicateOverlapRatio       float64 `json:"duplicate_overlap_ratio"`
	MinHighlightsPerEpisode     int     `json:"min_highlights_per_episode,omitempty"`
	MaxHighlightsPerEpisode     int     `json:"max_highlights_per_episode"`
	MaxCandidatesPerEpisode     int     `json:"max_candidates_per_episode"`
	CandidateWorkers            int     `json:"candidate_workers"`
	StreamWindowSec             float64 `json:"stream_window_sec"`
	StreamStepSec               float64 `json:"stream_step_sec"`
	StreamStableRounds          int     `json:"stream_stable_rounds"`
	StreamTimestampToleranceSec float64 `json:"stream_timestamp_tolerance_sec"`
	StreamFinalizeDelaySec      float64 `json:"stream_finalize_delay_sec"`
	VADNoiseFloorPercentile     float64 `json:"vad_noise_floor_percentile"`
	VADEnterOffsetDB            float64 `json:"vad_enter_offset_db"`
	VADExitOffsetDB             float64 `json:"vad_exit_offset_db"`
	VADAbsoluteEnterDBFS        float64 `json:"vad_absolute_enter_dbfs"`
	VADAbsoluteExitDBFS         float64 `json:"vad_absolute_exit_dbfs"`
	VADEnterFrames              int     `json:"vad_enter_frames"`
	VADExitFrames               int     `json:"vad_exit_frames"`
	VADMinSpeechDurationSec     float64 `json:"vad_min_speech_duration_sec"`
	VADMergeSpeechGapSec        float64 `json:"vad_merge_speech_gap_sec"`
	VADPauseThresholdSec        float64 `json:"vad_pause_threshold_sec"`
	PitchMinHz                  float64 `json:"pitch_min_hz"`
	PitchMaxHz                  float64 `json:"pitch_max_hz"`
	PitchMinRMS                 float64 `json:"pitch_min_rms"`
	PitchMinConfidence          float64 `json:"pitch_min_confidence"`
	PitchMaxZeroCrossingRate    float64 `json:"pitch_max_zero_crossing_rate"`
	OverlapMinConsecutiveFrames int     `json:"overlap_min_consecutive_frames"`
	OverlapMinConfidence        float64 `json:"overlap_min_confidence"`
	Provider                    string  `json:"provider"`
	BaseURL                     string  `json:"base_url"`
	Model                       string  `json:"model"`
	TimeoutSec                  int     `json:"timeout_sec"`
	VisionEnabled               bool    `json:"vision_enabled"`
	// ScoringSelectionDisabled 由管理版下发：开启后跳过评分，把每个候选窗口直裁当
	// 高光；设置了导出时长上下限时，上下限接管候选窗口上下限（直裁成片即候选窗口）。
	// omitempty 保证关闭态不出现在 resolve wire 上，旧客户端的严格解码与历史
	// 快照哈希不受影响。
	ScoringSelectionDisabled bool `json:"scoring_selection_disabled,omitempty"`
}

func DefaultPublicConfig() PublicConfig {
	return PublicConfig{
		AnalysisChain: AnalysisChainAudioTextV1, AudioFeatureSchema: AudioFeatureSchemaV1,
		MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
		CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
		LongShotStepSec: 30, MinCandidateStartGapSec: 20, StatementPauseSec: 0.6,
		MaxContextExpansionSec: 8, MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35, DuplicateOverlapRatio: 0.5,
		MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3, MaxCandidatesPerEpisode: 0, CandidateWorkers: 2,
		StreamWindowSec: 30, StreamStepSec: 2, StreamStableRounds: 2,
		StreamTimestampToleranceSec: 0.20, StreamFinalizeDelaySec: 2,
		VADNoiseFloorPercentile: 20, VADEnterOffsetDB: 10, VADExitOffsetDB: 6,
		VADAbsoluteEnterDBFS: -50, VADAbsoluteExitDBFS: -55,
		VADEnterFrames: 2, VADExitFrames: 3,
		VADMinSpeechDurationSec: 0.06, VADMergeSpeechGapSec: 0.20, VADPauseThresholdSec: 0.35,
		PitchMinHz: 70, PitchMaxHz: 350, PitchMinRMS: 0.003,
		PitchMinConfidence: 0.55, PitchMaxZeroCrossingRate: 0.30,
		OverlapMinConsecutiveFrames: 3, OverlapMinConfidence: 0.60,
		Provider: scoring.ProviderDeepSeek, BaseURL: scoring.DeepSeekBaseURL,
		Model: "deepseek-chat", TimeoutSec: scoring.DefaultTimeoutSec, VisionEnabled: false,
	}
}

func DefaultStreamPublicConfig() PublicConfig {
	config := DefaultPublicConfig()
	config.AnalysisChain = AnalysisChainAudioTextStreamV1
	config.MinHighlightScore = 0.60
	config.MinCompletenessScore = 0.70
	config.MaxHighlightsPerEpisode = 5
	config.CandidateMinSec = 10
	config.CandidateTargetSec = 12
	config.CandidateMaxSec = 15
	config.LongShotStepSec = 10
	config.MinCandidateStartGapSec = 5
	return config
}

var publicStreamOnlyFieldNames = []string{
	"max_candidates_per_episode",
	"stream_window_sec", "stream_step_sec", "stream_stable_rounds",
	"stream_timestamp_tolerance_sec", "stream_finalize_delay_sec",
	"vad_noise_floor_percentile", "vad_enter_offset_db", "vad_exit_offset_db",
	"vad_absolute_enter_dbfs", "vad_absolute_exit_dbfs", "vad_enter_frames", "vad_exit_frames",
	"vad_min_speech_duration_sec", "vad_merge_speech_gap_sec", "vad_pause_threshold_sec",
	"pitch_min_hz", "pitch_max_hz", "pitch_min_rms", "pitch_min_confidence", "pitch_max_zero_crossing_rate",
	"overlap_min_consecutive_frames", "overlap_min_confidence",
}

type legacyPublicConfigWire struct {
	MinHighlightScore          float64 `json:"min_highlight_score"`
	MinCompletenessScore       float64 `json:"min_completeness_score"`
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
	MaxHighlightsPerEpisode    int     `json:"max_highlights_per_episode"`
	CandidateWorkers           int     `json:"candidate_workers"`
	Provider                   string  `json:"provider"`
	BaseURL                    string  `json:"base_url"`
	Model                      string  `json:"model"`
	TimeoutSec                 int     `json:"timeout_sec"`
	VisionEnabled              bool    `json:"vision_enabled"`
}

type audioTextPublicConfigWire struct {
	AnalysisChain           string `json:"analysis_chain"`
	AudioFeatureSchema      string `json:"audio_feature_schema"`
	MinHighlightsPerEpisode int    `json:"min_highlights_per_episode,omitempty"`
	legacyPublicConfigWire
}

func (c PublicConfig) legacyWire() legacyPublicConfigWire {
	return legacyPublicConfigWire{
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

// MarshalJSON keeps both historical wire contracts byte-compatible. Complete
// stream and audio-analysis parameters affect identity only on the stream chain.
func (c PublicConfig) MarshalJSON() ([]byte, error) {
	legacy := c.legacyWire()
	switch c.AnalysisChain {
	case "", AnalysisChainLegacyContactSheetV1:
		return json.Marshal(legacy)
	case AnalysisChainAudioTextStreamV1:
		type plainPublicConfig PublicConfig
		return json.Marshal(plainPublicConfig(c))
	default:
		return json.Marshal(audioTextPublicConfigWire{
			AnalysisChain: c.AnalysisChain, AudioFeatureSchema: c.AudioFeatureSchema,
			MinHighlightsPerEpisode: c.MinHighlightsPerEpisode,
			legacyPublicConfigWire:  legacy,
		})
	}
}

// UnmarshalJSON mirrors Billing's field-presence merge. A complete default value
// is overlaid with fields actually present in JSON, retaining explicit zeroes.
func (c *PublicConfig) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return errors.New("highlight public config must be a JSON object")
	}
	var identity struct {
		AnalysisChain string `json:"analysis_chain"`
	}
	if err := json.Unmarshal(data, &identity); err != nil {
		return err
	}
	if identity.AnalysisChain != "" && identity.AnalysisChain != AnalysisChainLegacyContactSheetV1 {
		if _, present := fields["audio_feature_schema"]; !present {
			return errors.New("highlight audio feature schema is required")
		}
	}
	if identity.AnalysisChain == "" || identity.AnalysisChain == AnalysisChainLegacyContactSheetV1 {
		if _, present := fields["min_highlights_per_episode"]; present {
			return errors.New("legacy highlight config cannot include min_highlights_per_episode")
		}
		for _, field := range publicStreamOnlyFieldNames {
			if _, present := fields[field]; present {
				return errors.New("legacy highlight config cannot include streaming fields")
			}
		}
	}
	merged := DefaultPublicConfig()
	if identity.AnalysisChain == AnalysisChainAudioTextStreamV1 {
		merged = DefaultStreamPublicConfig()
	}
	merged.AnalysisChain = identity.AnalysisChain
	if identity.AnalysisChain == "" || identity.AnalysisChain == AnalysisChainLegacyContactSheetV1 {
		merged.AudioFeatureSchema = ""
	}
	*c = merged
	type plainPublicConfig PublicConfig
	if err := decodeOne(bytes.NewReader(data), (*plainPublicConfig)(c)); err != nil {
		return err
	}
	// An absent chain remains legacy rather than inheriting the new-write default.
	c.AnalysisChain = identity.AnalysisChain
	return nil
}

func (c PublicConfig) analysisChain() domain.AnalysisChain {
	if c.AnalysisChain == "" || c.AnalysisChain == AnalysisChainLegacyContactSheetV1 {
		return domain.AnalysisChainLegacyContactSheetV1
	}
	return domain.AnalysisChain(c.AnalysisChain)
}

func (c PublicConfig) Validate() error {
	switch c.analysisChain() {
	case domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1:
		if c.AnalysisChain != AnalysisChainAudioTextV1 && c.AnalysisChain != AnalysisChainAudioTextStreamV1 || c.AudioFeatureSchema != AudioFeatureSchemaV1 {
			return errors.New("highlight audio-text chain or feature schema is invalid")
		}
		if c.VisionEnabled {
			return errors.New("audio-text chains cannot enable cloud vision")
		}
	case domain.AnalysisChainLegacyContactSheetV1:
		if c.AudioFeatureSchema != "" {
			return errors.New("legacy highlight config cannot include an audio feature schema")
		}
	default:
		return errors.New("highlight analysis chain is invalid")
	}
	for name, value := range map[string]float64{
		"min_highlight_score": c.MinHighlightScore, "min_completeness_score": c.MinCompletenessScore,
		"min_mean_word_probability": c.MinMeanWordProbability, "min_boundary_word_probability": c.MinBoundaryWordProbability,
		"duplicate_overlap_ratio": c.DuplicateOverlapRatio,
	} {
		if !inRange(value, 0, 1) {
			return fmt.Errorf("highlight %s is invalid", name)
		}
	}
	if !finite(c.CandidateMinSec) || !finite(c.CandidateTargetSec) || !finite(c.CandidateMaxSec) ||
		c.CandidateMinSec <= 0 || c.CandidateMinSec > c.CandidateTargetSec || c.CandidateTargetSec > c.CandidateMaxSec || c.CandidateMaxSec > 600 {
		return errors.New("highlight candidate duration limits are invalid")
	}
	for name, limits := range map[string][3]float64{
		"long_shot_step_sec":          {c.LongShotStepSec, 1, c.CandidateMaxSec},
		"min_candidate_start_gap_sec": {c.MinCandidateStartGapSec, 0, c.CandidateMaxSec},
		"statement_pause_sec":         {c.StatementPauseSec, 0, 10},
		"max_context_expansion_sec":   {c.MaxContextExpansionSec, 0, 60},
		"max_event_duration_sec":      {c.MaxEventDurationSec, c.CandidateMaxSec, 600},
		"max_lead_sec":                {c.MaxLeadSec, 0, 5}, "max_trail_sec": {c.MaxTrailSec, 0, 5},
	} {
		if !inRange(limits[0], limits[1], limits[2]) {
			return fmt.Errorf("highlight %s is invalid", name)
		}
	}
	if c.MaxHighlightsPerEpisode < 1 || c.MaxHighlightsPerEpisode > 9999 || c.CandidateWorkers < 1 || c.CandidateWorkers > 4 {
		return errors.New("highlight analysis worker or output limits are invalid")
	}
	if c.analysisChain() == domain.AnalysisChainAudioTextV1 || c.analysisChain() == domain.AnalysisChainAudioTextStreamV1 {
		if c.MinHighlightsPerEpisode < 1 || c.MinHighlightsPerEpisode > 9999 {
			return errors.New("highlight min_highlights_per_episode is invalid")
		}
		if c.MinHighlightsPerEpisode > c.MaxHighlightsPerEpisode {
			return errors.New("highlight min_highlights_per_episode must not exceed max_highlights_per_episode")
		}
	}
	if c.MaxCandidatesPerEpisode < 0 || c.MaxCandidatesPerEpisode > 9999 {
		return errors.New("highlight max_candidates_per_episode is invalid")
	}
	if c.analysisChain() == domain.AnalysisChainAudioTextStreamV1 {
		if err := c.validateStream(); err != nil {
			return err
		}
	}
	if c.Provider != scoring.ProviderVolcano && c.Provider != scoring.ProviderDeepSeek {
		return errors.New("highlight provider is invalid")
	}
	if !modelPattern.MatchString(c.Model) || c.TimeoutSec < 1 || c.TimeoutSec > 600 {
		return errors.New("highlight model or timeout is invalid")
	}
	if err := validateProviderURL(c.BaseURL); err != nil {
		return err
	}
	if c.Provider == scoring.ProviderDeepSeek && c.VisionEnabled {
		return errors.New("DeepSeek text models cannot enable vision")
	}
	return nil
}

func (c PublicConfig) validateStream() error {
	if c.LongShotStepSec > c.CandidateTargetSec {
		return errors.New("highlight long_shot_step_sec must not exceed candidate_target_sec")
	}
	for name, value := range map[string]float64{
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
		if !finite(value) {
			return fmt.Errorf("highlight %s must be finite", name)
		}
	}
	if !inRange(c.StreamWindowSec, 5, 120) || !inRange(c.StreamStepSec, 0.5, 10) || c.StreamStepSec > c.StreamWindowSec {
		return errors.New("highlight stream window or step is invalid")
	}
	if c.StreamStableRounds < 1 || c.StreamStableRounds > 5 ||
		!inRange(c.StreamTimestampToleranceSec, 0, 2) || !inRange(c.StreamFinalizeDelaySec, 0, 10) {
		return errors.New("highlight stream stabilization settings are invalid")
	}
	if c.VADNoiseFloorPercentile <= 0 || c.VADNoiseFloorPercentile >= 100 ||
		!inRange(c.VADEnterOffsetDB, 0, 120) || c.VADExitOffsetDB < 0 || c.VADExitOffsetDB > c.VADEnterOffsetDB ||
		!inRange(c.VADAbsoluteEnterDBFS, -120, 0) || c.VADAbsoluteExitDBFS < -120 || c.VADAbsoluteExitDBFS > c.VADAbsoluteEnterDBFS {
		return errors.New("highlight VAD thresholds are invalid")
	}
	if c.VADEnterFrames < 1 || c.VADEnterFrames > 1000 || c.VADExitFrames < 1 || c.VADExitFrames > 1000 ||
		!inRange(c.VADMinSpeechDurationSec, 0, 86400) || !inRange(c.VADMergeSpeechGapSec, 0, 86400) ||
		!inRange(c.VADPauseThresholdSec, 0, 86400) {
		return errors.New("highlight VAD hysteresis or durations are invalid")
	}
	if c.PitchMinHz < 50 || c.PitchMinHz >= c.PitchMaxHz || c.PitchMaxHz > 500 {
		return errors.New("highlight pitch frequency bounds are invalid")
	}
	for _, value := range []float64{c.PitchMinRMS, c.PitchMinConfidence, c.PitchMaxZeroCrossingRate, c.OverlapMinConfidence} {
		if value <= 0 || value > 1 {
			return errors.New("highlight pitch or overlap confidence is invalid")
		}
	}
	if c.OverlapMinConsecutiveFrames < 1 || c.OverlapMinConsecutiveFrames > 100 {
		return errors.New("highlight overlap frame count is invalid")
	}
	return nil
}

func validateProviderURL(raw string) error {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return errors.New("highlight provider URL is invalid")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("highlight provider URL is invalid")
	}
	if parsed.Scheme == "http" && (strings.EqualFold(parsed.Hostname(), "localhost") || net.ParseIP(parsed.Hostname()).IsLoopback()) {
		return nil
	}
	if parsed.Scheme != "https" {
		return errors.New("highlight provider URL is invalid")
	}
	return nil
}

func inRange(value, min, max float64) bool { return finite(value) && value >= min && value <= max }

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

type ResolveRequest struct {
	SignedEnvelope json.RawMessage `json:"signed_envelope"`
	TaskID         string          `json:"task_id"`
	ClientVersion  string          `json:"client_version"`
	ConfigRef      *ConfigRef      `json:"config_ref,omitempty"`
}

type ResolveResponse struct {
	ConfigRef ConfigRef    `json:"config_ref"`
	Config    PublicConfig `json:"config"`
}

type ScoreRequest struct {
	SignedEnvelope json.RawMessage        `json:"signed_envelope"`
	TaskID         string                 `json:"task_id"`
	RequestID      string                 `json:"request_id"`
	ClientVersion  string                 `json:"client_version"`
	ConfigRef      ConfigRef              `json:"config_ref"`
	Candidate      scoring.CandidateInput `json:"candidate"`
}

type Usage struct {
	AnalysisChain      string `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string `json:"audio_feature_schema,omitempty"`
	Provider           string `json:"provider,omitempty"`
	Model              string `json:"model,omitempty"`
	Episode            int    `json:"episode,omitempty"`
	CandidateIndex     int    `json:"candidate_index"`
	CandidateID        string `json:"candidate_id,omitempty"`
	Result             string `json:"result,omitempty"`
	Attempts           int    `json:"attempts,omitempty"`
	Retries            int    `json:"retries,omitempty"`
	ImageBytes         int    `json:"image_bytes,omitempty"`
	LatencyMS          int64  `json:"latency_ms,omitempty"`
	DurationMS         int64  `json:"duration_ms,omitempty"`
	InputTokens        int    `json:"input_tokens,omitempty"`
	OutputTokens       int    `json:"output_tokens,omitempty"`
}

type ScoreResponse struct {
	RequestID string              `json:"request_id"`
	Events    []*scoring.RawEvent `json:"events"`
	Usage     Usage               `json:"usage"`
}

type AuthorizationPurpose string

const (
	PurposePolicyResolve AuthorizationPurpose = "policy-resolve"
	PurposeResolve       AuthorizationPurpose = "resolve"
	PurposeScore         AuthorizationPurpose = "score"
)

type AuthorizationRequest struct {
	Purpose        AuthorizationPurpose `json:"purpose"`
	SignedEnvelope json.RawMessage      `json:"signed_envelope"`
	SourceIP       string               `json:"source_ip"`
	TaskID         string               `json:"task_id"`
	RequestID      string               `json:"request_id,omitempty"`
	ConfigRef      *ConfigRef           `json:"config_ref,omitempty"`
	Usage          *Usage               `json:"usage,omitempty"`
}

type Authorization struct {
	PolicyRef       *domain.ExportPolicyRef
	Policy          *domain.ExportPolicy
	Principal       string
	ConfigRef       ConfigRef
	Config          PublicConfig
	SecretARN       string `json:"-"`
	SecretVersionID string `json:"-"`
	ExpiresAt       time.Time
}

type Authorizer interface {
	AuthorizeHighlight(context.Context, AuthorizationRequest) (Authorization, error)
	RecordHighlightUsage(context.Context, AuthorizationRequest, Usage) error
}

type SecretResolver interface {
	ResolveSecret(context.Context, string, string) (string, error)
}

type ScoreService interface {
	Score(context.Context, scoring.CandidateInput) (scoring.Result, error)
}

type ScorerFactory func(PublicConfig, string) (ScoreService, error)

type ErrorCode string

const (
	CodeInvalidRequest         ErrorCode = "HIGHLIGHT_INVALID_REQUEST"
	CodeUnauthorized           ErrorCode = "HIGHLIGHT_UNAUTHORIZED"
	CodeForbidden              ErrorCode = "HIGHLIGHT_FORBIDDEN"
	CodeQuotaExceeded          ErrorCode = "HIGHLIGHT_QUOTA_EXCEEDED"
	CodeConfigInvalid          ErrorCode = "HIGHLIGHT_CONFIG_INVALID"
	CodeConfigNotFound         ErrorCode = "HIGHLIGHT_CONFIG_NOT_FOUND"
	CodeConfigChanged          ErrorCode = "HIGHLIGHT_CONFIG_CHANGED"
	CodeAudioFeaturesInvalid   ErrorCode = "HIGHLIGHT_AUDIO_FEATURES_INVALID"
	CodeAnalysisChainInvalid   ErrorCode = "HIGHLIGHT_ANALYSIS_CHAIN_INVALID"
	CodeProviderTimeout        ErrorCode = "HIGHLIGHT_PROVIDER_TIMEOUT"
	CodeProviderUnavailable    ErrorCode = "HIGHLIGHT_PROVIDER_UNAVAILABLE"
	CodeProviderResponse       ErrorCode = "HIGHLIGHT_PROVIDER_RESPONSE_INVALID"
	CodeProviderFailure        ErrorCode = "HIGHLIGHT_PROVIDER_FAILURE"
	CodeRateLimited            ErrorCode = "HIGHLIGHT_RATE_LIMITED"
	CodeTemporarilyUnavailable ErrorCode = "HIGHLIGHT_TEMPORARILY_UNAVAILABLE"
	CodeInternal               ErrorCode = "HIGHLIGHT_INTERNAL"
)

type Error struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	Retryable bool      `json:"-"`
	Status    int       `json:"-"`
	Unknown   bool      `json:"-"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Message
}

type errorEnvelope struct {
	Error *Error `json:"error"`
}

func validIdentifier(value string) bool { return identifierPattern.MatchString(value) }

func validClientVersion(value string) bool {
	return value != "" && len(value) <= 64 && utf8.ValidString(value) && !strings.ContainsAny(value, "\r\n\x00")
}

func validEnvelope(value json.RawMessage) bool {
	return len(value) > 0 && len(value) <= 256<<10 && json.Valid(value) && len(strings.TrimSpace(string(value))) > 0 && strings.TrimSpace(string(value))[0] == '{'
}

func (r ResolveRequest) Validate() error {
	if !validIdentifier(r.TaskID) || !validClientVersion(r.ClientVersion) || !validEnvelope(r.SignedEnvelope) {
		return errors.New("invalid highlight resolve authorization")
	}
	if r.ConfigRef != nil {
		if err := r.ConfigRef.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (r ScoreRequest) Validate() error {
	if !validIdentifier(r.TaskID) || !validIdentifier(r.RequestID) || !validClientVersion(r.ClientVersion) || !validEnvelope(r.SignedEnvelope) {
		return errors.New("invalid highlight score authorization")
	}
	if err := r.ConfigRef.Validate(); err != nil {
		return err
	}
	candidate := r.Candidate
	if candidate.TaskID != "" && candidate.TaskID != r.TaskID || candidate.RequestID != "" && candidate.RequestID != r.RequestID {
		return errors.New("highlight candidate identity is inconsistent")
	}
	if candidate.EpisodeNumber < 1 || candidate.CandidateIndex < 0 || !finite(candidate.StartSec) || !finite(candidate.EndSec) || candidate.StartSec < 0 || candidate.EndSec <= candidate.StartSec {
		return errors.New("highlight candidate range is invalid")
	}
	if !utf8.ValidString(candidate.Transcript) || !utf8.ValidString(candidate.Context) || len(candidate.Transcript) > 256<<10 || len(candidate.Context) > 256<<10 ||
		len(candidate.AudioSummary) > 16<<10 || len(candidate.ShotSummary) > 16<<10 {
		return errors.New("highlight candidate text is invalid")
	}
	if !inRange(candidate.MinHighlightScore, 0, 1) || !inRange(candidate.MinCompletenessScore, 0, 1) {
		return errors.New("highlight candidate thresholds are invalid")
	}
	return validateCandidateAnalysis(candidate)
}
