package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
)

const (
	SchemaVersion       = 2
	StreamSchemaVersion = 3
)

var (
	ErrInvalid            = errors.New("HIGHLIGHT_CATALOG_INVALID")
	ErrAmbiguousExecution = errors.New("HIGHLIGHT_AMBIGUOUS_EXECUTION")
	ErrSourceUnavailable  = errors.New("HIGHLIGHT_SOURCE_UNAVAILABLE")
	ErrInputChanged       = errors.New("HIGHLIGHT_INPUT_CHANGED")
)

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

// Execution 只承载中心执行身份。模型推理一律经客户端模型中心,传统直连/云端直连
// 的公开配置引用、秘密修订与本地视觉身份都不再可表达。
type Execution struct {
	AnalysisChain      domain.AnalysisChain     `json:"analysis_chain,omitempty"`
	AudioFeatureSchema string                   `json:"audio_feature_schema,omitempty"`
	PromptVersion      string                   `json:"prompt_version,omitempty"`
	ModelExecution     domain.ModelExecution    `json:"model_execution,omitempty"`
	ScoreRoute         domain.ScoreRoute        `json:"score_route,omitempty"`
	Center             *CenterExecutionIdentity `json:"center,omitempty"`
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
	if err := execution.validate(); err != nil {
		return 0, err
	}
	if execution.AnalysisChain == domain.AnalysisChainAudioTextStreamV1 {
		return StreamSchemaVersion, nil
	}
	return SchemaVersion, nil
}

func (e Execution) validate() error {
	if !domain.IsAudioTextAnalysis(e.AnalysisChain) || e.ModelExecution == "" || e.ScoreRoute == "" {
		return fmt.Errorf("%w: incomplete audio-text execution identity", ErrAmbiguousExecution)
	}
	if err := domain.ValidateAnalysisVersions(e.AnalysisChain, e.AudioFeatureSchema, e.PromptVersion); err != nil {
		return fmt.Errorf("%w: %v", ErrAmbiguousExecution, err)
	}
	if _, err := domain.ParseModelExecution(string(e.ModelExecution)); err != nil {
		return fmt.Errorf("%w: %v", ErrAmbiguousExecution, err)
	}
	if _, err := domain.ParseScoreRoute(string(e.ScoreRoute)); err != nil {
		return fmt.Errorf("%w: %v", ErrAmbiguousExecution, err)
	}
	if e.Center == nil {
		return fmt.Errorf("%w: center execution requires frozen identity", ErrAmbiguousExecution)
	}
	return e.Center.Validate()
}

func (c Catalog) Validate() error {
	if c.SchemaVersion != SchemaVersion || strings.TrimSpace(c.TaskID) == "" || c.TaskMode != "highlight" || !ValidSHA256(c.InputFingerprint) {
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
	if err := value.Validate(); err != nil {
		return Catalog{}, err
	}
	return value, nil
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
