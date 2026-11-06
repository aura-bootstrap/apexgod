package highlight

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strings"
)

const (
	ProviderVolcano  = "volcano"
	ProviderDeepSeek = "deepseek"

	VolcanoBaseURL  = "https://ark.cn-beijing.volces.com/api/v3"
	DeepSeekBaseURL = "https://api.deepseek.com/v1"
	DeepSeekModel   = "deepseek-chat"
	DefaultTimeout  = 120
	ConfigTrack     = "traditional"
)

type LocalConfig struct {
	SubtitleEnabled    bool    `json:"subtitle_enabled"`
	TranscriptCacheDir string  `json:"transcript_cache_dir"`
	WhisperCLIPath     string  `json:"whisper_cli_path"`
	WhisperModelPath   string  `json:"whisper_model_path"`
	VADModelPath       string  `json:"vad_model_path"`
	WhisperThreads     int     `json:"whisper_threads"`
	SceneThreshold     float64 `json:"scene_threshold"`
}

type AnalysisConfig struct {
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
}

// ScoringConfig is the public execution configuration. API keys intentionally
// have no field in this type and therefore cannot enter task snapshots.
type ScoringConfig struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	TimeoutSec    int    `json:"timeout_sec"`
	VisionEnabled bool   `json:"vision_enabled"`
}

// Config is a versioned, non-secret local highlight execution snapshot.
type Config struct {
	Version        int64          `json:"version"`
	Local          LocalConfig    `json:"local"`
	Analysis       AnalysisConfig `json:"analysis"`
	Scoring        ScoringConfig  `json:"scoring"`
	SecretRevision string         `json:"secret_revision"`
}

type ConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

func DefaultConfig() Config {
	return Config{
		Local: LocalConfig{
			SubtitleEnabled:    true,
			TranscriptCacheDir: "highlight-cache",
			WhisperThreads:     4,
			SceneThreshold:     0.3,
		},
		Analysis: AnalysisConfig{
			MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
			CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
			LongShotStepSec: 30, MinCandidateStartGapSec: 20,
			StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
			MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
			MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
			DuplicateOverlapRatio: 0.5, MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
		},
		Scoring: ScoringConfig{
			Provider: ProviderVolcano, BaseURL: VolcanoBaseURL, Model: "doubao-vision-pro-32k",
			TimeoutSec: DefaultTimeout, VisionEnabled: true,
		},
	}
}

func (c Config) Ref() ConfigRef {
	copy := c
	revision := copy.SecretRevision
	copy.SecretRevision = ""
	encoded, _ := json.Marshal(copy)
	digest := sha256.Sum256(encoded)
	return ConfigRef{Track: ConfigTrack, Version: c.Version, SHA256: hex.EncodeToString(digest[:]), SecretRevision: revision}
}

var (
	configSHA256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	configRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	configModelPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
)

func (r ConfigRef) Validate() error {
	if r.Track != ConfigTrack || r.Version < 1 || !configSHA256Pattern.MatchString(r.SHA256) || !configRevisionPattern.MatchString(r.SecretRevision) {
		return fmt.Errorf("传统高光执行引用无效")
	}
	return nil
}

func (r ConfigRef) Matches(config Config) bool {
	other := config.Ref()
	return r.Track == other.Track && r.Version == other.Version && r.SHA256 == other.SHA256 && r.SecretRevision == other.SecretRevision
}

type FieldError struct {
	Field string
	Msg   string
}

func (e FieldError) Error() string { return e.Field + ": " + e.Msg }

func fieldError(field, msg string) error { return FieldError{Field: field, Msg: msg} }

func (c Config) Validate() error {
	if c.Version < 0 {
		return fieldError("version", "不能为负数")
	}
	if c.Local.WhisperThreads < 0 || c.Local.WhisperThreads > 64 {
		return fieldError("local.whisper_threads", "须为 0..64 的整数(0=自动)")
	}
	if !finite(c.Local.SceneThreshold) || c.Local.SceneThreshold < 0.05 || c.Local.SceneThreshold > 0.95 {
		return fieldError("local.scene_threshold", "须为 0.05..0.95 的有限数")
	}
	a := c.Analysis
	for field, value := range map[string]float64{
		"analysis.min_highlight_score":           a.MinHighlightScore,
		"analysis.min_completeness_score":        a.MinCompletenessScore,
		"analysis.statement_pause_sec":           a.StatementPauseSec,
		"analysis.max_lead_sec":                  a.MaxLeadSec,
		"analysis.max_trail_sec":                 a.MaxTrailSec,
		"analysis.min_mean_word_probability":     a.MinMeanWordProbability,
		"analysis.min_boundary_word_probability": a.MinBoundaryWordProbability,
		"analysis.duplicate_overlap_ratio":       a.DuplicateOverlapRatio,
	} {
		if !finite(value) || value < 0 {
			return fieldError(field, "须为有限非负数")
		}
	}
	for field, value := range map[string]float64{
		"analysis.min_highlight_score":           a.MinHighlightScore,
		"analysis.min_completeness_score":        a.MinCompletenessScore,
		"analysis.min_mean_word_probability":     a.MinMeanWordProbability,
		"analysis.min_boundary_word_probability": a.MinBoundaryWordProbability,
		"analysis.duplicate_overlap_ratio":       a.DuplicateOverlapRatio,
	} {
		if value > 1 {
			return fieldError(field, "不能大于 1")
		}
	}
	if !finite(a.CandidateMinSec) || !finite(a.CandidateTargetSec) || !finite(a.CandidateMaxSec) || a.CandidateMinSec <= 0 || a.CandidateMinSec > a.CandidateTargetSec || a.CandidateTargetSec > a.CandidateMaxSec || a.CandidateMaxSec > 600 {
		return fieldError("analysis.candidate_target_sec", "候选窗口须满足 0 < min <= target <= max <= 600")
	}
	if !finite(a.LongShotStepSec) || a.LongShotStepSec < 1 || a.LongShotStepSec > a.CandidateMaxSec {
		return fieldError("analysis.long_shot_step_sec", "须为 1..candidate_max_sec")
	}
	if !finite(a.MinCandidateStartGapSec) || a.MinCandidateStartGapSec < 0 || a.MinCandidateStartGapSec > a.CandidateMaxSec {
		return fieldError("analysis.min_candidate_start_gap_sec", "须为 0..candidate_max_sec")
	}
	if !finite(a.StatementPauseSec) || a.StatementPauseSec > 10 {
		return fieldError("analysis.statement_pause_sec", "须为 0..10")
	}
	if !finite(a.MaxContextExpansionSec) || a.MaxContextExpansionSec > 60 {
		return fieldError("analysis.max_context_expansion_sec", "须为 0..60")
	}
	if !finite(a.MaxEventDurationSec) || a.MaxEventDurationSec < a.CandidateMaxSec || a.MaxEventDurationSec > 600 {
		return fieldError("analysis.max_event_duration_sec", "须为 candidate_max_sec..600")
	}
	if !finite(a.MaxLeadSec) || a.MaxLeadSec > 5 || !finite(a.MaxTrailSec) || a.MaxTrailSec > 5 {
		return fieldError("analysis.max_lead_sec", "前后余量须为 0..5")
	}
	if a.MaxHighlightsPerEpisode < 1 || a.MaxHighlightsPerEpisode > 9999 || a.CandidateWorkers < 1 || a.CandidateWorkers > 4 {
		return fieldError("analysis.candidate_workers", "每集限额须为 1..9999，candidate_workers 须为 1..4")
	}
	return c.Scoring.Validate()
}

func (c ScoringConfig) Validate() error {
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	if provider != ProviderVolcano && provider != ProviderDeepSeek {
		return fieldError("scoring.provider", "须为 volcano 或 deepseek")
	}
	if !configModelPattern.MatchString(c.Model) {
		return fieldError("scoring.model", "模型或火山 endpoint ID 须为 1..256 位合法标识")
	}
	if c.TimeoutSec < 1 || c.TimeoutSec > 600 {
		return fieldError("scoring.timeout_sec", "须为 1..600 秒")
	}
	parsed, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fieldError("scoring.base_url", "须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL")
	}
	if parsed.Scheme == "http" {
		host := parsed.Hostname()
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			if !strings.EqualFold(host, "localhost") {
				return fieldError("scoring.base_url", "开发版仅允许 loopback HTTP，其他地址须使用 HTTPS")
			}
		}
	}
	if provider == ProviderDeepSeek && c.VisionEnabled {
		return fieldError("scoring.vision_enabled", "DeepSeek 纯文本模型不支持视觉输入，请关闭视觉开关")
	}
	return nil
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func (c Config) String() string {
	return fmt.Sprintf("{Version:%d Provider:%s Model:%s SecretRevision:%s}", c.Version, c.Scoring.Provider, c.Scoring.Model, c.SecretRevision)
}
