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

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
)

// 历史成片清单的 schema 号:旧执行档已不可续跑,但既有清单字节必须继续可读、
// 不被迁移或改写。
const legacyManifestSchemaVersion = 1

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

// StreamManifest adds dynamic registration to the existing atomic manifest
// store. Registered selections are plans; Record remains the only success fact.
type StreamManifest struct {
	store *Store

	mu           sync.Mutex
	highlightIDs map[string]int
	sourcePaths  map[string]int
	plannedTotal int
}

func NewStreamManifest(taskID, workDir, outDir string) (*StreamManifest, error) {
	store, err := NewStore(taskID, workDir, outDir, nil)
	if err != nil {
		return nil, err
	}
	return &StreamManifest{
		store: store, highlightIDs: make(map[string]int), sourcePaths: make(map[string]int),
	}, nil
}

// Register reserves one selected version before it enters the dynamic queue.
// RawRelativePath is the stable per-version media identity; final output paths
// are additionally checked for uniqueness by Record before every atomic write.
func (m *StreamManifest) Register(selected catalog.Selected) error {
	if selected.Seq < 1 {
		return fmt.Errorf("highlight sequence must be positive: %d", selected.Seq)
	}
	if strings.TrimSpace(selected.HighlightID) == "" {
		return fmt.Errorf("highlight sequence %d has no highlight ID", selected.Seq)
	}
	native := filepath.FromSlash(selected.RawRelativePath)
	clean := filepath.Clean(native)
	if selected.RawRelativePath == "" || filepath.IsAbs(native) || filepath.ToSlash(clean) != selected.RawRelativePath || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("highlight sequence %d has an unsafe source relative path", selected.Seq)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.store.mu.Lock()
	defer m.store.mu.Unlock()
	if _, exists := m.store.selected[selected.Seq]; exists {
		return fmt.Errorf("duplicate highlight sequence %d", selected.Seq)
	}
	if seq, exists := m.highlightIDs[selected.HighlightID]; exists {
		return fmt.Errorf("duplicate highlight ID %q for sequences %d and %d", selected.HighlightID, seq, selected.Seq)
	}
	if seq, exists := m.sourcePaths[selected.RawRelativePath]; exists {
		return fmt.Errorf("duplicate highlight source path for sequences %d and %d", seq, selected.Seq)
	}
	m.store.selected[selected.Seq] = selected
	m.highlightIDs[selected.HighlightID] = selected.Seq
	m.sourcePaths[selected.RawRelativePath] = selected.Seq
	m.plannedTotal = len(m.store.selected)
	return nil
}

// Record is called only after traditional output media validation succeeds.
func (m *StreamManifest) Record(ctx context.Context, seq int, outputPath string) error {
	return m.store.Record(ctx, seq, outputPath)
}

func (m *StreamManifest) WriteSummary(summary domain.AnalysisSummary) error {
	return m.store.WriteSummary(summary)
}

func (m *StreamManifest) PlannedTotal() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.plannedTotal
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
	if manifest.SchemaVersion != legacyManifestSchemaVersion && manifest.SchemaVersion != catalog.SchemaVersion {
		return Manifest{}, fmt.Errorf("highlight manifest identity is invalid")
	}
	// A reused output directory may still hold another task's manifest. Archive
	// it under a task-scoped name and start a fresh current-task manifest.
	if manifest.TaskID != s.taskID {
		if err := s.archiveForeignManifest(path, manifest.TaskID); err != nil {
			return Manifest{}, err
		}
		return Manifest{SchemaVersion: catalog.SchemaVersion, TaskID: s.taskID, Highlights: []Highlight{}}, nil
	}
	return manifest, nil
}

func (s *Store) archiveForeignManifest(path, taskID string) error {
	base := filepath.Join(s.outDir, "highlights-"+safeManifestTaskID(taskID))
	for attempt := 1; attempt <= 1000; attempt++ {
		name := base + ".json"
		if attempt > 1 {
			name = fmt.Sprintf("%s-%d.json", base, attempt)
		}
		if _, err := os.Lstat(name); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		return os.Rename(path, name)
	}
	return fmt.Errorf("highlight manifest archive name is exhausted")
}

func safeManifestTaskID(taskID string) string {
	var b strings.Builder
	for _, r := range taskID {
		if b.Len() >= 48 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "previous"
	}
	return b.String()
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
