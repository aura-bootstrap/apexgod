package finalize

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
)

type Highlight struct {
	Seq           int      `json:"seq"`
	HighlightID   string   `json:"highlight_id"`
	EpisodeNumber int      `json:"episode"`
	SourceStart   float64  `json:"source_start_sec"`
	SourceEnd     float64  `json:"source_end_sec"`
	Title         string   `json:"title"`
	Score         float64  `json:"score"`
	Reason        string   `json:"reason"`
	Tags          []string `json:"tags"`
	Path          string   `json:"path"`
}

type Manifest struct {
	SchemaVersion int         `json:"schema_version"`
	TaskID        string      `json:"task_id"`
	Highlights    []Highlight `json:"highlights"`
}

type Store struct {
	taskID   string
	workDir  string
	outDir   string
	selected map[int]catalog.Selected
	mu       sync.Mutex
}

func NewStore(taskID, workDir, outDir string, selected []catalog.Selected) (*Store, error) {
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(workDir) == "" || strings.TrimSpace(outDir) == "" {
		return nil, fmt.Errorf("highlight task and output directories are required")
	}
	bySeq := make(map[int]catalog.Selected, len(selected))
	for _, item := range selected {
		if _, exists := bySeq[item.Seq]; exists {
			return nil, fmt.Errorf("duplicate highlight sequence %d", item.Seq)
		}
		bySeq[item.Seq] = item
	}
	return &Store{taskID: taskID, workDir: workDir, outDir: outDir, selected: bySeq}, nil
}

func (s *Store) Record(ctx context.Context, seq int, outputPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selected, ok := s.selected[seq]
	if !ok {
		return fmt.Errorf("highlight sequence %d is not in the catalog", seq)
	}
	relative, err := outputRelativePath(s.outDir, outputPath)
	if err != nil {
		return err
	}
	manifest, err := s.load()
	if err != nil {
		return err
	}
	for _, current := range manifest.Highlights {
		if current.Seq == seq && current.HighlightID == selected.HighlightID && current.Path == relative {
			return nil
		}
		if current.Seq == seq || current.HighlightID == selected.HighlightID || current.Path == relative {
			return fmt.Errorf("highlight output %d conflicts with the existing manifest", seq)
		}
	}
	manifest.Highlights = append(manifest.Highlights, Highlight{
		Seq: seq, HighlightID: selected.HighlightID, EpisodeNumber: selected.EpisodeNumber,
		SourceStart: selected.StartSec, SourceEnd: selected.EndSec, Title: selected.Title,
		Score: selected.Score, Reason: selected.Reason, Tags: append([]string{}, selected.Tags...), Path: relative,
	})
	sort.Slice(manifest.Highlights, func(i, j int) bool { return manifest.Highlights[i].Seq < manifest.Highlights[j].Seq })
	if err := os.MkdirAll(s.outDir, 0o700); err != nil {
		return err
	}
	return catalog.WriteJSONAtomic(filepath.Join(s.outDir, "highlights.json"), manifest)
}

func (s *Store) WriteSummary(summary domain.AnalysisSummary) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	directory := s.workDir
	if len(s.selected) > 0 {
		directory = s.outDir
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return err
		}
	}
	return catalog.WriteJSONAtomic(filepath.Join(directory, "analysis_summary.json"), summary)
}

func (s *Store) load() (Manifest, error) {
	path := filepath.Join(s.outDir, "highlights.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Manifest{SchemaVersion: catalog.SchemaVersion, TaskID: s.taskID, Highlights: []Highlight{}}, nil
	}
	if err != nil {
		return Manifest{}, err
	}
	var manifest Manifest
	if err := decodeStrict(data, &manifest); err != nil {
		return Manifest{}, err
	}
	if manifest.SchemaVersion != catalog.SchemaVersion || manifest.TaskID != s.taskID {
		return Manifest{}, fmt.Errorf("highlight manifest identity is invalid")
	}
	return manifest, nil
}

func decodeStrict(data []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("highlight manifest is invalid: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("highlight manifest contains trailing JSON")
	}
	return nil
}

func outputRelativePath(outDir, outputPath string) (string, error) {
	outAbs, err := filepath.Abs(outDir)
	if err != nil {
		return "", err
	}
	outputAbs, err := filepath.Abs(outputPath)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(outAbs, outputAbs)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("highlight output is outside the task output directory")
	}
	info, err := os.Stat(outputAbs)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", fmt.Errorf("highlight output is not a complete regular file")
	}
	return filepath.ToSlash(relative), nil
}
