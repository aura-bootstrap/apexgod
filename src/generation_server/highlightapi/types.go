package highlightapi

import (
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

	"fengshen-slicer/generation_server/highlight/scoring"
)

const (
	TrackTraditional = "traditional"
	MaxBodyBytes     = 2 << 20
	MaxImageBytes    = 512 << 10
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

func DefaultPublicConfig() PublicConfig {
	return PublicConfig{
		MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
		CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
		LongShotStepSec: 30, MinCandidateStartGapSec: 20, StatementPauseSec: 0.6,
		MaxContextExpansionSec: 8, MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35, DuplicateOverlapRatio: 0.5,
		MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
		Provider: scoring.ProviderVolcano, BaseURL: scoring.VolcanoBaseURL,
		Model: "doubao-vision-pro-32k", TimeoutSec: scoring.DefaultTimeoutSec, VisionEnabled: true,
	}
}

func (c PublicConfig) Validate() error {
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
	Provider       string `json:"provider,omitempty"`
	Model          string `json:"model,omitempty"`
	Episode        int    `json:"episode,omitempty"`
	CandidateIndex int    `json:"candidate_index"`
	CandidateID    string `json:"candidate_id,omitempty"`
	Result         string `json:"result,omitempty"`
	Attempts       int    `json:"attempts,omitempty"`
	Retries        int    `json:"retries,omitempty"`
	ImageBytes     int    `json:"image_bytes,omitempty"`
	LatencyMS      int64  `json:"latency_ms,omitempty"`
	DurationMS     int64  `json:"duration_ms,omitempty"`
	InputTokens    int    `json:"input_tokens,omitempty"`
	OutputTokens   int    `json:"output_tokens,omitempty"`
}

type ScoreResponse struct {
	RequestID string              `json:"request_id"`
	Events    []*scoring.RawEvent `json:"events"`
	Usage     Usage               `json:"usage"`
}

type AuthorizationPurpose string

const (
	PurposeResolve AuthorizationPurpose = "resolve"
	PurposeScore   AuthorizationPurpose = "score"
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
	return nil
}
