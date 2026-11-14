package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
)

const (
	LegacySchemaVersion = 1
	SchemaVersion       = 2
	StreamSchemaVersion = 3
)

var (
	ErrInvalid            = errors.New("HIGHLIGHT_CATALOG_INVALID")
	ErrAmbiguousExecution = errors.New("HIGHLIGHT_AMBIGUOUS_EXECUTION")
)

// ConfigRef identifies immutable traditional-track scoring configuration. The
// secret revision is an opaque non-secret identifier, never key material.
type ConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

func (r ConfigRef) Validate() error {
	if r.Track != "traditional" || r.Version < 1 || !ValidSHA256(r.SHA256) {
		return fmt.Errorf("%w: invalid traditional config ref", ErrInvalid)
	}
	return nil
}

func PublicConfigSHA256(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("marshal public highlight config: %w", err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func ValidSHA256(value string) bool {
	if len(value) != sha256.Size*2 || value != strings.ToLower(value) {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

type Execution struct {
	ServerConfigRef          *ConfigRef               `json:"server_config_ref,omitempty"`
	DevelopmentConfigVersion int64                    `json:"development_config_version,omitempty"`
	SecretRevision           string                   `json:"secret_revision,omitempty"`
	AnalysisChain            domain.AnalysisChain     `json:"analysis_chain,omitempty"`
	AudioFeatureSchema       string                   `json:"audio_feature_schema,omitempty"`
	PromptVersion            string                   `json:"prompt_version,omitempty"`
	ModelExecution           domain.ModelExecution    `json:"model_execution,omitempty"`
	ScoreRoute               domain.ScoreRoute        `json:"score_route,omitempty"`
	LocalConfigVersion       int64                    `json:"local_config_version,omitempty"`
	LocalConfigSHA256        string                   `json:"local_config_sha256,omitempty"`
	LocalVision              *LocalVisionExecution    `json:"local_vision,omitempty"`
	Center                   *CenterExecutionIdentity `json:"center,omitempty"`
}

// CenterExecutionIdentity stores the caller's SHA256 of the validated complete
// schema2 snapshot's canonical json.Marshal bytes, including analysis, media, VAD,
// vision, bindings, component identities and export. Export supports source preparation and resume.
type CenterExecutionIdentity struct {
	SnapshotSHA256 string              `json:"snapshot_sha256"`
	Export         domain.FrozenExport `json:"export"`
}

func (c CenterExecutionIdentity) Validate() error {
	if !ValidSHA256(c.SnapshotSHA256) {
		return fmt.Errorf("%w: invalid center snapshot hash", ErrAmbiguousExecution)
	}
	if err := c.Export.Validate(); err != nil {
		return fmt.Errorf("%w: invalid center export: %v", ErrAmbiguousExecution, err)
	}
	return nil
}

// LocalVisionExecution is public immutable identity only. SecretRevision is an
// opaque reference, not key material; plaintext keys and Contact Sheet paths
// deliberately have no representation in this model.
type LocalVisionExecution struct {
	ConfigVersion  int64  `json:"config_version"`
	ConfigSHA256   string `json:"config_sha256"`
	Model          string `json:"model"`
	BaseURL        string `json:"base_url"`
	SecretRevision string `json:"secret_revision,omitempty"`
}

type Selected struct {
	Seq             int                       `json:"seq"`
	HighlightID     string                    `json:"highlight_id"`
	EpisodeNumber   int                       `json:"episode"`
	SourcePath      string                    `json:"source_path"`
	SourceSize      int64                     `json:"source_size"`
	SourceMTimeNS   int64                     `json:"source_mtime_ns"`
	StartSec        float64                   `json:"start_sec"`
	EndSec          float64                   `json:"end_sec"`
	Title           string                    `json:"title"`
	Score           float64                   `json:"score"`
	Reason          string                    `json:"reason"`
	Tags            []string                  `json:"tags"`
	RawRelativePath string                    `json:"raw_relative_path"`
	SourceCut       *domain.SourceCutEvidence `json:"source_cut,omitempty"`
	// CandidateFallback marks an unscored guarantee clip with no SourceCut evidence.
	CandidateFallback bool `json:"candidate_fallback,omitempty"`
}

type Catalog struct {
	SchemaVersion    int                    `json:"schema_version"`
	TaskID           string                 `json:"task_id"`
	TaskMode         string                 `json:"task_mode"`
	InputFingerprint string                 `json:"input_fingerprint"`
	Execution        Execution              `json:"execution"`
	Selected         []Selected             `json:"selected"`
	AnalysisSummary  domain.AnalysisSummary `json:"analysis_summary"`
}

func SchemaVersionForExecution(execution Execution) (int, error) {
	if !execution.hasAudioTextIdentity() {
		if err := execution.validateLegacy(); err != nil {
			return 0, err
		}
		return LegacySchemaVersion, nil
	}
	if err := execution.validateAudioText(); err != nil {
		return 0, err
	}
	if execution.AnalysisChain == domain.AnalysisChainAudioTextStreamV1 {
		return StreamSchemaVersion, nil
	}
	return SchemaVersion, nil
}

func (e Execution) hasAudioTextIdentity() bool {
	return e.AnalysisChain != "" || e.AudioFeatureSchema != "" || e.PromptVersion != "" || e.ModelExecution != "" || e.ScoreRoute != "" || e.LocalConfigVersion != 0 || e.LocalConfigSHA256 != "" || e.LocalVision != nil || e.Center != nil
}

func (e Execution) validateLegacy() error {
	if e.hasAudioTextIdentity() {
		return fmt.Errorf("%w: legacy catalog contains audio-text identity", ErrAmbiguousExecution)
	}
	if e.ServerConfigRef != nil {
		return e.ServerConfigRef.Validate()
	}
	if e.DevelopmentConfigVersion < 1 {
		return fmt.Errorf("%w: legacy execution has no immutable config identity", ErrInvalid)
	}
	return nil
}

func (e Execution) validateAudioText() error {
	if !domain.IsAudioTextAnalysis(e.AnalysisChain) || e.ModelExecution == "" || e.ScoreRoute == "" {
		return fmt.Errorf("%w: incomplete audio-text execution identity", ErrAmbiguousExecution)
	}
	if err := domain.ValidateAnalysisVersions(e.AnalysisChain, e.AudioFeatureSchema, e.PromptVersion); err != nil {
		return fmt.Errorf("%w: %v", ErrAmbiguousExecution, err)
	}
	execution, err := domain.ParseModelExecution(string(e.ModelExecution))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAmbiguousExecution, err)
	}
	route, err := domain.ParseScoreRoute(string(e.ScoreRoute))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAmbiguousExecution, err)
	}
	if e.ServerConfigRef != nil {
		if err := e.ServerConfigRef.Validate(); err != nil {
			return err
		}
	}
	switch execution {
	case domain.ModelExecutionLocal:
		if e.Center != nil {
			return fmt.Errorf("%w: local execution cannot carry center identity", ErrAmbiguousExecution)
		}
		if route != domain.ScoreRouteLoopback || e.LocalConfigVersion < 1 || !ValidSHA256(e.LocalConfigSHA256) || e.DevelopmentConfigVersion < 0 {
			return fmt.Errorf("%w: local execution requires loopback routing and public config identity", ErrAmbiguousExecution)
		}
		if e.DevelopmentConfigVersion != 0 && e.DevelopmentConfigVersion != e.LocalConfigVersion {
			return fmt.Errorf("%w: local public config versions disagree", ErrAmbiguousExecution)
		}
		if e.ServerConfigRef != nil && (e.ServerConfigRef.Version != e.LocalConfigVersion || e.ServerConfigRef.SHA256 != e.LocalConfigSHA256) {
			return fmt.Errorf("%w: local public config reference disagrees with its hash identity", ErrAmbiguousExecution)
		}
		if e.LocalVision != nil {
			if err := e.LocalVision.Validate(); err != nil {
				return err
			}
		}
	case domain.ModelExecutionCloud:
		if e.Center != nil {
			return fmt.Errorf("%w: cloud execution cannot carry center identity", ErrAmbiguousExecution)
		}
		if e.LocalVision != nil {
			return fmt.Errorf("%w: cloud execution cannot carry local vision identity", ErrAmbiguousExecution)
		}
		switch route {
		case domain.ScoreRouteHighlightAPI:
			if e.ServerConfigRef == nil || e.DevelopmentConfigVersion != 0 || e.LocalConfigVersion != 0 || e.LocalConfigSHA256 != "" {
				return fmt.Errorf("%w: Highlight API execution has an invalid config identity", ErrAmbiguousExecution)
			}
		case domain.ScoreRouteDirect:
			if e.ServerConfigRef != nil || e.DevelopmentConfigVersion < 1 || e.LocalConfigVersion != e.DevelopmentConfigVersion || !ValidSHA256(e.LocalConfigSHA256) {
				return fmt.Errorf("%w: development cloud execution has an invalid config identity", ErrAmbiguousExecution)
			}
		default:
			return fmt.Errorf("%w: cloud execution cannot use loopback routing", ErrAmbiguousExecution)
		}
	case domain.ModelExecutionCenter:
		if route != domain.ScoreRouteCenter || e.Center == nil {
			return fmt.Errorf("%w: center execution requires center routing and frozen identity", ErrAmbiguousExecution)
		}
		if e.ServerConfigRef != nil || e.DevelopmentConfigVersion != 0 || e.SecretRevision != "" || e.LocalConfigVersion != 0 || e.LocalConfigSHA256 != "" || e.LocalVision != nil {
			return fmt.Errorf("%w: center execution cannot carry legacy or local identity", ErrAmbiguousExecution)
		}
		if err := e.Center.Validate(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: unsupported model execution", ErrAmbiguousExecution)
	}
	return nil
}

func (v LocalVisionExecution) Validate() error {
	if v.ConfigVersion < 1 || !ValidSHA256(v.ConfigSHA256) || strings.TrimSpace(v.Model) == "" || !loopbackHTTPURL(v.BaseURL) {
		return fmt.Errorf("%w: invalid local vision public identity", ErrAmbiguousExecution)
	}
	return nil
}

func loopbackHTTPURL(raw string) bool {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.Host == "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c Catalog) Validate() error {
	if (c.SchemaVersion != LegacySchemaVersion && c.SchemaVersion != SchemaVersion) || strings.TrimSpace(c.TaskID) == "" || c.TaskMode != "highlight" || !ValidSHA256(c.InputFingerprint) {
		return fmt.Errorf("%w: schema, task or input identity mismatch", ErrInvalid)
	}
	schemaVersion, err := SchemaVersionForExecution(c.Execution)
	if err != nil {
		return err
	}
	if schemaVersion != c.SchemaVersion {
		return fmt.Errorf("%w: schema version and execution identity disagree", ErrAmbiguousExecution)
	}
	return validateSelected(c.Selected)
}

func validateRelative(path string) error {
	native := filepath.FromSlash(path)
	clean := filepath.Clean(native)
	if path == "" || filepath.IsAbs(native) || filepath.ToSlash(clean) != path || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: unsafe raw relative path", ErrInvalid)
	}
	return nil
}

// Store persists one immutable highlight_catalog.json per task work directory.
type Store struct {
	Path string
}

func NewStore(taskWorkDir string) Store {
	return Store{Path: filepath.Join(taskWorkDir, "highlight_catalog.json")}
}

// Create refuses to replace an existing selection catalog.
func (s Store) Create(value Catalog) error {
	if err := value.Validate(); err != nil {
		return err
	}
	if _, err := os.Lstat(s.Path); err == nil {
		return fmt.Errorf("%w: catalog already exists", ErrInvalid)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeJSONAtomic(s.Path, value, true); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: catalog already exists", ErrInvalid)
		}
		return err
	}
	return nil
}

func (s Store) Load() (Catalog, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return Catalog{}, err
	}
	var value Catalog
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return Catalog{}, fmt.Errorf("%w: malformed catalog JSON", ErrInvalid)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Catalog{}, fmt.Errorf("%w: trailing catalog JSON", ErrInvalid)
	}
	if err := validateLegacyExecutionWire(data); err != nil {
		return Catalog{}, err
	}
	if err := value.Validate(); err != nil {
		return Catalog{}, err
	}
	return value, nil
}

func validateLegacyExecutionWire(data []byte) error {
	var envelope struct {
		SchemaVersion int             `json:"schema_version"`
		Execution     json.RawMessage `json:"execution"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.SchemaVersion != LegacySchemaVersion {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Execution, &fields); err != nil {
		return fmt.Errorf("%w: legacy execution is not an object", ErrInvalid)
	}
	for field := range fields {
		switch field {
		case "server_config_ref", "development_config_version", "secret_revision":
		default:
			return fmt.Errorf("%w: legacy execution contains new field %q", ErrAmbiguousExecution, field)
		}
	}
	return nil
}

// Resume verifies that the persisted selection still belongs to the exact
// task/input/execution. It never regenerates a selection through scoring.
func (s Store) Resume(taskID, inputFingerprint string, execution Execution) (Catalog, error) {
	value, err := s.Load()
	if err != nil {
		return Catalog{}, err
	}
	if value.TaskID != taskID || value.InputFingerprint != inputFingerprint || !sameExecution(value.Execution, execution) {
		return Catalog{}, fmt.Errorf("%w: resume identity mismatch", ErrInvalid)
	}
	return value, nil
}

func sameExecution(a, b Execution) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Equal(left, right)
}
