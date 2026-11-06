package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/highlight/domain"
)

const SchemaVersion = 1

var ErrInvalid = errors.New("HIGHLIGHT_CATALOG_INVALID")

// ConfigRef identifies immutable traditional-track scoring configuration. The
// secret revision is an opaque non-secret identifier, never key material.
type ConfigRef struct {
	Track          string `json:"track"`
	Version        int64  `json:"version"`
	SHA256         string `json:"sha256"`
	SecretRevision string `json:"secret_revision"`
}

func (r ConfigRef) Validate() error {
	if r.Track != "traditional" || r.Version < 1 || len(r.SHA256) != 64 {
		return fmt.Errorf("%w: invalid traditional config ref", ErrInvalid)
	}
	return nil
}

type Execution struct {
	ServerConfigRef          *ConfigRef `json:"server_config_ref,omitempty"`
	DevelopmentConfigVersion int64      `json:"development_config_version,omitempty"`
	SecretRevision           string     `json:"secret_revision,omitempty"`
}

type Selected struct {
	Seq             int      `json:"seq"`
	HighlightID     string   `json:"highlight_id"`
	EpisodeNumber   int      `json:"episode"`
	SourcePath      string   `json:"source_path"`
	SourceSize      int64    `json:"source_size"`
	SourceMTimeNS   int64    `json:"source_mtime_ns"`
	StartSec        float64  `json:"start_sec"`
	EndSec          float64  `json:"end_sec"`
	Title           string   `json:"title"`
	Score           float64  `json:"score"`
	Reason          string   `json:"reason"`
	Tags            []string `json:"tags"`
	RawRelativePath string   `json:"raw_relative_path"`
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

func (c Catalog) Validate() error {
	if c.SchemaVersion != SchemaVersion || strings.TrimSpace(c.TaskID) == "" || c.TaskMode != "highlight" || len(c.InputFingerprint) != 64 {
		return fmt.Errorf("%w: schema, task or input identity mismatch", ErrInvalid)
	}
	if c.Execution.ServerConfigRef != nil {
		if err := c.Execution.ServerConfigRef.Validate(); err != nil {
			return err
		}
	}
	seenSeq, seenID := make(map[int]bool), make(map[string]bool)
	for index, item := range c.Selected {
		if item.Seq != index+1 || seenSeq[item.Seq] || item.HighlightID == "" || seenID[item.HighlightID] || item.EpisodeNumber < 1 || !domain.ValidRange(item.StartSec, item.EndSec) || strings.TrimSpace(item.SourcePath) == "" || strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.Reason) == "" || domain.ValidateScore(item.Score) != nil {
			return fmt.Errorf("%w: invalid selected event %d", ErrInvalid, index)
		}
		if err := validateRelative(item.RawRelativePath); err != nil {
			return err
		}
		expectedRawPath := fmt.Sprintf("highlight_sources/E%03d_%04d.mp4", item.EpisodeNumber, item.Seq)
		if item.RawRelativePath != expectedRawPath {
			return fmt.Errorf("%w: raw relative path does not match episode and sequence", ErrInvalid)
		}
		seenSeq[item.Seq], seenID[item.HighlightID] = true, true
	}
	return nil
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
	return WriteJSONAtomic(s.Path, value)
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
