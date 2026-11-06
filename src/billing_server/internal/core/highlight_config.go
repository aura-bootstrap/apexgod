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

func DefaultHighlightConfig() HighlightConfig {
	return HighlightConfig{
		MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
		CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
		LongShotStepSec: 30, MinCandidateStartGapSec: 20,
		StatementPauseSec: 0.6, MaxContextExpansionSec: 8, MaxEventDurationSec: 136,
		MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
		DuplicateOverlapRatio: 0.5, MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
		Provider: HighlightProviderVolcano,
		BaseURL:  "https://ark.cn-beijing.volces.com/api/v3", Model: "doubao-vision-pro-32k",
		TimeoutSec: 120, VisionEnabled: true,
	}
}

func DecodeHighlightConfig(payload json.RawMessage) (HighlightConfig, error) {
	var cfg HighlightConfig
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return cfg, fmt.Errorf("高光配置须为 JSON 对象")
	}
	if err := rejectDuplicateHighlightFields(trimmed); err != nil {
		return cfg, err
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("高光配置字段校验失败: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return cfg, fmt.Errorf("高光配置只能包含一个 JSON 对象")
	}
	if err := cfg.Validate(); err != nil {
		return HighlightConfig{}, err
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
	if c.Provider == HighlightProviderDeepSeek && c.VisionEnabled {
		return fmt.Errorf("deepseek 纯文本模型不得开启 vision_enabled")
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
			_, hash, _ := CanonicalHighlightConfig(DefaultHighlightConfig())
			return HighlightConfigVersion{SHA256: hash, Config: DefaultHighlightConfig()}, nil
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
	cfg, err := DecodeHighlightConfig(stored.Config)
	if err != nil {
		return HighlightConfigVersion{}, cerr(HighlightConfigChanged, "高光配置内容无效")
	}
	return HighlightConfigVersion{Version: stored.Version, SHA256: stored.SHA256, Config: cfg, SavedAt: stored.SavedAt, Actor: stored.Actor}, nil
}

func (s *Server) PutHighlightConfig(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64) (HighlightConfigVersion, error) {
	cfg, err := DecodeHighlightConfig(payload)
	if err != nil {
		return HighlightConfigVersion{}, cerr(CodeBadRequest, err.Error())
	}
	canonical, hash, err := CanonicalHighlightConfig(cfg)
	if err != nil {
		return HighlightConfigVersion{}, cerr(CodeBadRequest, err.Error())
	}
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
