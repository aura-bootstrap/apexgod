package config

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"strings"
)

// HighlightLocalCfg 仅包含用户设备上的媒体、字幕、转写与缓存设置。
// 模型 Provider 凭据永远不属于该结构，也不会进入用户版任务快照。
type HighlightLocalCfg struct {
	SubtitleEnabled    bool    `json:"subtitle_enabled"`
	TranscriptCacheDir string  `json:"transcript_cache_dir"`
	WhisperCLIPath     string  `json:"whisper_cli_path"`
	WhisperModelPath   string  `json:"whisper_model_path"`
	VADModelPath       string  `json:"vad_model_path"`
	WhisperThreads     int     `json:"whisper_threads"`
	SceneThreshold     float64 `json:"scene_threshold"`
}

type HighlightAnalysisCfg struct {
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

// HighlightScoringCfg 是服务器公开评分配置。密钥、SecretARN 和 SecretVersionID
// 有意不在用户版类型系统中出现。
type HighlightScoringCfg struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	TimeoutSec    int    `json:"timeout_sec"`
	VisionEnabled bool   `json:"vision_enabled"`
}

type HighlightCfg struct {
	Local    HighlightLocalCfg    `json:"local"`
	Analysis HighlightAnalysisCfg `json:"analysis"`
	Scoring  HighlightScoringCfg  `json:"scoring"`
}

// HighlightConfigRef 是传统高光轨道的不可变、非秘密执行引用。
type HighlightConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

var (
	highlightRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	highlightModelPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
)

func (r HighlightConfigRef) Validate() error {
	if r.Track != "traditional" {
		return fmt.Errorf("highlight_config_ref.track 必须为 traditional")
	}
	if r.Version < 1 {
		return fmt.Errorf("highlight_config_ref.version 必须大于 0")
	}
	hash, err := hex.DecodeString(r.SHA256)
	if err != nil || len(hash) != 32 || r.SHA256 != strings.ToLower(r.SHA256) {
		return fmt.Errorf("highlight_config_ref.sha256 必须为 64 位小写十六进制哈希")
	}
	if !highlightRevisionPattern.MatchString(r.SecretRevision) {
		return fmt.Errorf("highlight_config_ref.secret_revision 非法")
	}
	return nil
}

// HighlightExecutionSnapshot 是 resolve 后可公开持久化的完整执行快照。
// 它只能由已知非秘密字段构造；原子落库由 store.UpdateParamsJSON 负责。
type HighlightExecutionSnapshot struct {
	Local     HighlightLocalCfg    `json:"local"`
	Analysis  HighlightAnalysisCfg `json:"analysis"`
	Scoring   HighlightScoringCfg  `json:"scoring"`
	ConfigRef HighlightConfigRef   `json:"config_ref"`
}

func MarshalHighlightExecution(snapshot HighlightExecutionSnapshot) ([]byte, error) {
	if err := snapshot.ConfigRef.Validate(); err != nil {
		return nil, err
	}
	cfg := Config{Highlight: HighlightCfg{Local: snapshot.Local, Analysis: snapshot.Analysis, Scoring: snapshot.Scoring}}
	if errs := cfg.validateHighlight(); len(errs) > 0 {
		return nil, fmt.Errorf("高光公开配置校验失败: %v", errs)
	}
	return json.Marshal(snapshot)
}

func DecodeHighlightExecution(data []byte) (HighlightExecutionSnapshot, error) {
	var snapshot HighlightExecutionSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return snapshot, err
	}
	if err := snapshot.ConfigRef.Validate(); err != nil {
		return snapshot, err
	}
	cfg := Config{Highlight: HighlightCfg{Local: snapshot.Local, Analysis: snapshot.Analysis, Scoring: snapshot.Scoring}}
	if errs := cfg.validateHighlight(); len(errs) > 0 {
		return snapshot, fmt.Errorf("高光执行快照校验失败: %v", errs)
	}
	return snapshot, nil
}

func DefaultHighlightLocal() HighlightLocalCfg {
	return HighlightLocalCfg{
		SubtitleEnabled:    true,
		TranscriptCacheDir: "highlight-cache",
		WhisperThreads:     4,
		SceneThreshold:     0.3,
	}
}

func DefaultHighlightCore() HighlightCfg {
	return HighlightCfg{
		Analysis: HighlightAnalysisCfg{
			MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
			CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
			LongShotStepSec: 30, MinCandidateStartGapSec: 20,
			StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
			MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
			MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
			DuplicateOverlapRatio: 0.5, MaxHighlightsPerEpisode: 3,
			CandidateWorkers: 2,
		},
		Scoring: HighlightScoringCfg{
			Provider: "volcano", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			Model: "doubao-vision-pro-32k", TimeoutSec: 120, VisionEnabled: true,
		},
	}
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func (c *Config) validateHighlight() []FieldError {
	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{Field: field, Msg: msg}) }
	local := c.Highlight.Local
	if local != (HighlightLocalCfg{}) {
		if local.WhisperThreads < 0 || local.WhisperThreads > 64 {
			add("highlight.local.whisper_threads", "须为 0..64 的整数(0=自动)")
		}
		if !finite(local.SceneThreshold) || local.SceneThreshold < 0.05 || local.SceneThreshold > 0.95 {
			add("highlight.local.scene_threshold", "镜头阈值须为 0.05..0.95 的有限数")
		}
	}

	a := c.Highlight.Analysis
	if !a.IsZero() {
		probability := []struct {
			field string
			value float64
		}{
			{"highlight.analysis.min_highlight_score", a.MinHighlightScore},
			{"highlight.analysis.min_completeness_score", a.MinCompletenessScore},
			{"highlight.analysis.min_mean_word_probability", a.MinMeanWordProbability},
			{"highlight.analysis.min_boundary_word_probability", a.MinBoundaryWordProbability},
			{"highlight.analysis.duplicate_overlap_ratio", a.DuplicateOverlapRatio},
		}
		for _, item := range probability {
			if !finite(item.value) || item.value < 0 || item.value > 1 {
				add(item.field, "须为 0..1 的有限数")
			}
		}
		if !finite(a.CandidateMinSec) || !finite(a.CandidateTargetSec) || !finite(a.CandidateMaxSec) || a.CandidateMinSec <= 0 || a.CandidateMinSec > a.CandidateTargetSec || a.CandidateTargetSec > a.CandidateMaxSec || a.CandidateMaxSec > 600 {
			add("highlight.analysis.candidate_target_sec", "候选时长须满足 0<min<=target<=max<=600")
		}
		if !finite(a.LongShotStepSec) || a.LongShotStepSec < 1 || a.LongShotStepSec > a.CandidateMaxSec {
			add("highlight.analysis.long_shot_step_sec", "须为 1..candidate_max_sec 的有限秒数")
		}
		if !finite(a.MinCandidateStartGapSec) || a.MinCandidateStartGapSec < 0 || a.MinCandidateStartGapSec > a.CandidateMaxSec {
			add("highlight.analysis.min_candidate_start_gap_sec", "须为 0..candidate_max_sec 的有限秒数")
		}
		if !finite(a.StatementPauseSec) || a.StatementPauseSec < 0 || a.StatementPauseSec > 10 {
			add("highlight.analysis.statement_pause_sec", "须为 0..10 的有限秒数")
		}
		if !finite(a.MaxContextExpansionSec) || a.MaxContextExpansionSec < 0 || a.MaxContextExpansionSec > 60 {
			add("highlight.analysis.max_context_expansion_sec", "须为 0..60 的有限秒数")
		}
		if !finite(a.MaxEventDurationSec) || a.MaxEventDurationSec < a.CandidateMaxSec || a.MaxEventDurationSec > 600 {
			add("highlight.analysis.max_event_duration_sec", "须为 candidate_max_sec..600 的有限秒数")
		}
		if !finite(a.MaxLeadSec) || a.MaxLeadSec < 0 || a.MaxLeadSec > 5 {
			add("highlight.analysis.max_lead_sec", "须为 0..5 的有限秒数")
		}
		if !finite(a.MaxTrailSec) || a.MaxTrailSec < 0 || a.MaxTrailSec > 5 {
			add("highlight.analysis.max_trail_sec", "须为 0..5 的有限秒数")
		}
		if a.MaxHighlightsPerEpisode < 1 || a.MaxHighlightsPerEpisode > 9999 {
			add("highlight.analysis.max_highlights_per_episode", "须为 1..9999 的整数")
		}
		if a.CandidateWorkers < 1 || a.CandidateWorkers > 4 {
			add("highlight.analysis.candidate_workers", "须为 1..4 的整数")
		}
	}

	s := c.Highlight.Scoring
	if s != (HighlightScoringCfg{}) {
		if s.Provider != "volcano" && s.Provider != "deepseek" {
			add("highlight.scoring.provider", "只能是 volcano 或 deepseek")
		}
		if err := validateHighlightBaseURL(s.BaseURL); err != nil {
			add("highlight.scoring.base_url", err.Error())
		}
		if !highlightModelPattern.MatchString(s.Model) {
			add("highlight.scoring.model", "须为 1..256 位合法模型标识")
		}
		if s.TimeoutSec < 1 || s.TimeoutSec > 600 {
			add("highlight.scoring.timeout_sec", "须为 1..600 的整数")
		}
		if s.Provider == "deepseek" && s.VisionEnabled {
			add("highlight.scoring.vision_enabled", "DeepSeek 文本模型不能启用视觉输入")
		}
	}
	return errs
}

func validateHighlightBaseURL(raw string) error {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("须为合法 HTTPS 地址")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("须为合法 HTTPS 地址")
	}
	if parsed.Scheme == "http" && (net.ParseIP(parsed.Hostname()).IsLoopback() || strings.EqualFold(parsed.Hostname(), "localhost")) {
		return nil
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("须为合法 HTTPS 地址")
	}
	return nil
}

func (a HighlightAnalysisCfg) IsZero() bool { return a == (HighlightAnalysisCfg{}) }
