package highlightapi

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"fengshen-slicer/engine/highlight/domain"
)

const (
	TrackTraditional = "traditional"
	MaxBodyBytes     = 2 << 20

	AnalysisChainAudioTextV1          = "audio_text_v1"
	AnalysisChainAudioTextStreamV1    = string(domain.AnalysisChainAudioTextStreamV1)
	AnalysisChainLegacyContactSheetV1 = "legacy_contact_sheet_v1"
	AudioFeatureSchemaV1              = domain.AudioFeatureSchemaV1
	MaxAudioFeatureBytes              = domain.MaxAudioFeatureJSONBytes
)

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)
	revisionPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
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
// 嵌套分组与服务端存储、客户端本地 JSON 同构:media/quality/window/stream/local_audio
// 顶级内联,不做任何扁平化投影。流式与本地音频分组字段带 omitempty,批处理链
// 的零值分组不产生多余字节。
type PublicConfig struct {
	AnalysisChain      string                   `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                   `json:"audio_feature_schema,omitempty"`
	Media              domain.CenterMediaConfig `json:"media"`
	Quality            QualityConfig            `json:"quality"`
	Window             WindowConfig             `json:"window"`
	Stream             StreamConfig             `json:"stream"`
	LocalAudio         LocalAudioConfig         `json:"local_audio"`
}

type QualityConfig struct {
	MinHighlightScore       float64 `json:"min_highlight_score"`
	MinCompletenessScore    float64 `json:"min_completeness_score"`
	MinHighlightsPerEpisode int     `json:"min_highlights_per_episode"`
	MaxHighlightsPerEpisode int     `json:"max_highlights_per_episode"`
	MaxCandidatesPerEpisode int     `json:"max_candidates_per_episode"`
	CandidateWorkers        int     `json:"candidate_workers"`
	// ScoringSelectionDisabled 由管理版下发：开启后跳过评分，把每个候选窗口直裁当
	// 高光。候选窗口上下限统一由导出时长区间推算，与是否直裁无关。
	ScoringSelectionDisabled bool `json:"scoring_selection_disabled,omitempty"`
}

type WindowConfig struct {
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

type StreamConfig struct {
	StreamWindowSec             float64 `json:"stream_window_sec,omitempty"`
	StreamStepSec               float64 `json:"stream_step_sec,omitempty"`
	StreamStableRounds          int     `json:"stream_stable_rounds,omitempty"`
	StreamTimestampToleranceSec float64 `json:"stream_timestamp_tolerance_sec,omitempty"`
	StreamFinalizeDelaySec      float64 `json:"stream_finalize_delay_sec,omitempty"`
}

type LocalAudioConfig struct {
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

func DefaultPublicConfig() PublicConfig {
	return PublicConfig{
		AnalysisChain: AnalysisChainAudioTextV1, AudioFeatureSchema: AudioFeatureSchemaV1,
		Media: domain.CenterMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3},
		Quality: QualityConfig{
			MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
			MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
		},
		Window: WindowConfig{
			CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
			LongShotStepSec: 30, MinCandidateStartGapSec: 20, StatementPauseSec: 0.6,
			MaxContextExpansionSec: 8, MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
			MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35, DuplicateOverlapRatio: 0.5,
		},
		Stream: StreamConfig{
			StreamWindowSec: 30, StreamStepSec: 2, StreamStableRounds: 2,
			StreamTimestampToleranceSec: 0.20, StreamFinalizeDelaySec: 2,
		},
		LocalAudio: LocalAudioConfig{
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

func DefaultStreamPublicConfig() PublicConfig {
	config := DefaultPublicConfig()
	config.AnalysisChain = AnalysisChainAudioTextStreamV1
	config.Quality.MinHighlightScore = 0.60
	config.Quality.MinCompletenessScore = 0.70
	config.Quality.MaxHighlightsPerEpisode = 5
	config.Window.CandidateMinSec = 10
	config.Window.CandidateTargetSec = 12
	config.Window.CandidateMaxSec = 15
	config.Window.LongShotStepSec = 10
	config.Window.MinCandidateStartGapSec = 5
	return config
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
	if identity.AnalysisChain != "" {
		if _, present := fields["audio_feature_schema"]; !present {
			return errors.New("highlight audio feature schema is required")
		}
	}
	merged := DefaultPublicConfig()
	if identity.AnalysisChain == AnalysisChainAudioTextStreamV1 {
		merged = DefaultStreamPublicConfig()
	}
	*c = merged
	type plainPublicConfig PublicConfig
	if err := decodeOne(bytes.NewReader(data), (*plainPublicConfig)(c)); err != nil {
		return err
	}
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
	case domain.AnalysisChainLegacyContactSheetV1:
		if c.AudioFeatureSchema != "" {
			return errors.New("legacy highlight config cannot include an audio feature schema")
		}
	default:
		return errors.New("highlight analysis chain is invalid")
	}
	if !inRange(c.Media.SceneThreshold, 0.05, 0.95) {
		return errors.New("highlight media scene threshold is invalid")
	}
	for name, value := range map[string]float64{
		"min_highlight_score": c.Quality.MinHighlightScore, "min_completeness_score": c.Quality.MinCompletenessScore,
		"min_mean_word_probability": c.Window.MinMeanWordProbability, "min_boundary_word_probability": c.Window.MinBoundaryWordProbability,
		"duplicate_overlap_ratio": c.Window.DuplicateOverlapRatio,
	} {
		if !inRange(value, 0, 1) {
			return fmt.Errorf("highlight %s is invalid", name)
		}
	}
	if !finite(c.Window.CandidateMinSec) || !finite(c.Window.CandidateTargetSec) || !finite(c.Window.CandidateMaxSec) ||
		c.Window.CandidateMinSec <= 0 || c.Window.CandidateMinSec > c.Window.CandidateTargetSec || c.Window.CandidateTargetSec > c.Window.CandidateMaxSec || c.Window.CandidateMaxSec > 900 {
		return errors.New("highlight candidate duration limits are invalid")
	}
	for name, limits := range map[string][3]float64{
		"long_shot_step_sec":          {c.Window.LongShotStepSec, 1, c.Window.CandidateMaxSec},
		"min_candidate_start_gap_sec": {c.Window.MinCandidateStartGapSec, 0, c.Window.CandidateMaxSec},
		"statement_pause_sec":         {c.Window.StatementPauseSec, 0, 10},
		"max_context_expansion_sec":   {c.Window.MaxContextExpansionSec, 0, 60},
		"max_event_duration_sec":      {c.Window.MaxEventDurationSec, c.Window.CandidateMaxSec, 900},
		"max_lead_sec":                {c.Window.MaxLeadSec, 0, 5}, "max_trail_sec": {c.Window.MaxTrailSec, 0, 5},
	} {
		if !inRange(limits[0], limits[1], limits[2]) {
			return fmt.Errorf("highlight %s is invalid", name)
		}
	}
	if c.Quality.MaxHighlightsPerEpisode < 1 || c.Quality.MaxHighlightsPerEpisode > 9999 || c.Quality.CandidateWorkers < 1 || c.Quality.CandidateWorkers > 4 {
		return errors.New("highlight analysis worker or output limits are invalid")
	}
	if c.analysisChain() == domain.AnalysisChainAudioTextV1 || c.analysisChain() == domain.AnalysisChainAudioTextStreamV1 {
		if c.Quality.MinHighlightsPerEpisode < 0 || c.Quality.MinHighlightsPerEpisode > 9999 {
			return errors.New("highlight min_highlights_per_episode is invalid")
		}
		if c.Quality.MinHighlightsPerEpisode > c.Quality.MaxHighlightsPerEpisode {
			return errors.New("highlight min_highlights_per_episode must not exceed max_highlights_per_episode")
		}
	}
	if c.Quality.MaxCandidatesPerEpisode < 0 || c.Quality.MaxCandidatesPerEpisode > 9999 {
		return errors.New("highlight max_candidates_per_episode is invalid")
	}
	if c.analysisChain() == domain.AnalysisChainAudioTextStreamV1 {
		if err := c.validateStream(); err != nil {
			return err
		}
	}
	return nil
}

func (c PublicConfig) validateStream() error {
	if c.Window.LongShotStepSec > c.Window.CandidateTargetSec {
		return errors.New("highlight long_shot_step_sec must not exceed candidate_target_sec")
	}
	for name, value := range map[string]float64{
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
		if !finite(value) {
			return fmt.Errorf("highlight %s must be finite", name)
		}
	}
	if !inRange(c.Stream.StreamWindowSec, 5, 120) || !inRange(c.Stream.StreamStepSec, 0.5, 10) || c.Stream.StreamStepSec > c.Stream.StreamWindowSec {
		return errors.New("highlight stream window or step is invalid")
	}
	if c.Stream.StreamStableRounds < 1 || c.Stream.StreamStableRounds > 5 ||
		!inRange(c.Stream.StreamTimestampToleranceSec, 0, 2) || !inRange(c.Stream.StreamFinalizeDelaySec, 0, 10) {
		return errors.New("highlight stream stabilization settings are invalid")
	}
	if c.LocalAudio.VADNoiseFloorPercentile <= 0 || c.LocalAudio.VADNoiseFloorPercentile >= 100 ||
		!inRange(c.LocalAudio.VADEnterOffsetDB, 0, 120) || c.LocalAudio.VADExitOffsetDB < 0 || c.LocalAudio.VADExitOffsetDB > c.LocalAudio.VADEnterOffsetDB ||
		!inRange(c.LocalAudio.VADAbsoluteEnterDBFS, -120, 0) || c.LocalAudio.VADAbsoluteExitDBFS < -120 || c.LocalAudio.VADAbsoluteExitDBFS > c.LocalAudio.VADAbsoluteEnterDBFS {
		return errors.New("highlight VAD thresholds are invalid")
	}
	if c.LocalAudio.VADEnterFrames < 1 || c.LocalAudio.VADEnterFrames > 1000 || c.LocalAudio.VADExitFrames < 1 || c.LocalAudio.VADExitFrames > 1000 ||
		!inRange(c.LocalAudio.VADMinSpeechDurationSec, 0, 86400) || !inRange(c.LocalAudio.VADMergeSpeechGapSec, 0, 86400) ||
		!inRange(c.LocalAudio.VADPauseThresholdSec, 0, 86400) {
		return errors.New("highlight VAD hysteresis or durations are invalid")
	}
	if c.LocalAudio.PitchMinHz < 50 || c.LocalAudio.PitchMinHz >= c.LocalAudio.PitchMaxHz || c.LocalAudio.PitchMaxHz > 500 {
		return errors.New("highlight pitch frequency bounds are invalid")
	}
	for _, value := range []float64{c.LocalAudio.PitchMinRMS, c.LocalAudio.PitchMinConfidence, c.LocalAudio.PitchMaxZeroCrossingRate, c.LocalAudio.OverlapMinConfidence} {
		if value <= 0 || value > 1 {
			return errors.New("highlight pitch or overlap confidence is invalid")
		}
	}
	if c.LocalAudio.OverlapMinConsecutiveFrames < 1 || c.LocalAudio.OverlapMinConsecutiveFrames > 100 {
		return errors.New("highlight overlap frame count is invalid")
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
