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
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/workspace"
)

const (
	StreamStateRunning       = "running"
	StreamStateTargetReached = "target_reached"
	StreamStateExhausted     = "exhausted"
	StreamStateFailed        = "failed"
)

type StreamAnalysisState struct {
	State               string  `json:"state"`
	CurrentEpisode      int     `json:"current_episode"`
	CommittedThroughSec float64 `json:"committed_through_sec"`
	StopReason          string  `json:"stop_reason,omitempty"`
}

type StreamEpisodeInput struct {
	EpisodeNumber int    `json:"episode_number"`
	SourcePath    string `json:"source_path"`
	Size          int64  `json:"size"`
	MTimeNS       int64  `json:"mtime_ns"`
}

type StreamCatalog struct {
	SchemaVersion           int                    `json:"schema_version"`
	TaskID                  string                 `json:"task_id"`
	TaskMode                string                 `json:"task_mode"`
	InputFingerprint        string                 `json:"input_fingerprint"`
	Execution               Execution              `json:"execution"`
	Selected                []Selected             `json:"selected"`
	Analysis                StreamAnalysisState    `json:"analysis"`
	AnalysisSummary         domain.AnalysisSummary `json:"analysis_summary"`
	EpisodeInputs           []StreamEpisodeInput   `json:"episode_inputs"`
	ProcessedEpisodeNumbers []int                  `json:"processed_episode_numbers"`
}

type StreamCheckpoint struct {
	SourceIdentity      string                  `json:"source_identity"`
	ExecutionSHA256     string                  `json:"execution_sha256"`
	CommittedThroughSec float64                 `json:"committed_through_sec"`
	StableItems         []domain.TranscriptItem `json:"stable_items"`
	Complete            bool                    `json:"complete"`
	TerminalReason      string                  `json:"terminal_reason"`
}

type StreamStore struct {
	Path           string
	CheckpointPath string
	mu             sync.Mutex
}

func NewStreamStore(taskWorkDir string) *StreamStore {
	return &StreamStore{
		Path:           filepath.Join(taskWorkDir, "highlight_stream_catalog.json"),
		CheckpointPath: filepath.Join(taskWorkDir, "highlight_stream_checkpoint.json"),
	}
}

// StreamIdentitySHA256 is the checkpoint execution identity. It hashes the
// exact JSON serialization used by sameExecution, so resume comparisons stay
// consistent with catalog identity checks.
func (e Execution) StreamIdentitySHA256() (string, error) {
	data, err := json.Marshal(e)
	if err != nil {
		return "", fmt.Errorf("%w: execution identity is not serializable", ErrInvalid)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (c StreamCatalog) Validate() error {
	if c.SchemaVersion != StreamSchemaVersion || strings.TrimSpace(c.TaskID) == "" || c.TaskMode != "highlight" || !ValidSHA256(c.InputFingerprint) {
		return fmt.Errorf("%w: invalid stream catalog identity", ErrInvalid)
	}
	if c.Execution.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 {
		return fmt.Errorf("%w: stream catalog requires audio_text_stream_v1", ErrAmbiguousExecution)
	}
	schemaVersion, err := SchemaVersionForExecution(c.Execution)
	if err != nil {
		return err
	}
	if schemaVersion != c.SchemaVersion {
		return fmt.Errorf("%w: stream schema and execution identity disagree", ErrAmbiguousExecution)
	}
	if err := validateStreamAnalysis(c.Analysis); err != nil {
		return err
	}
	if err := validateSelected(c.Selected); err != nil {
		return err
	}
	if c.EpisodeInputs != nil {
		byNumber := make(map[int]bool, len(c.EpisodeInputs))
		for _, input := range c.EpisodeInputs {
			if input.EpisodeNumber < 1 || strings.TrimSpace(input.SourcePath) == "" || input.Size < 0 || byNumber[input.EpisodeNumber] {
				return fmt.Errorf("%w: invalid stream episode input", ErrInvalid)
			}
			byNumber[input.EpisodeNumber] = true
		}
		if c.ProcessedEpisodeNumbers != nil {
			seen := make(map[int]bool, len(c.ProcessedEpisodeNumbers))
			for _, number := range c.ProcessedEpisodeNumbers {
				if number < 1 || !byNumber[number] || seen[number] {
					return fmt.Errorf("%w: invalid processed episode number", ErrInvalid)
				}
				seen[number] = true
			}
		}
	}
	return nil
}

func canonicalStreamPath(path string) string {
	clean := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

// StreamEpisodeInputsFromEpisodes snapshots path, size and mtime of regular files.
func StreamEpisodeInputsFromEpisodes(episodes []domain.Episode) ([]StreamEpisodeInput, error) {
	inputs := make([]StreamEpisodeInput, 0, len(episodes))
	for _, item := range episodes {
		info, err := os.Stat(item.VideoPath)
		if err != nil {
			return nil, fmt.Errorf("读取输入指纹 %q: %w", item.VideoPath, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("输入指纹不是普通文件: %q", item.VideoPath)
		}
		absolute, err := filepath.Abs(item.VideoPath)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, StreamEpisodeInput{
			EpisodeNumber: item.EpisodeNumber, SourcePath: filepath.Clean(absolute),
			Size: info.Size(), MTimeNS: info.ModTime().UnixNano(),
		})
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].EpisodeNumber < inputs[j].EpisodeNumber })
	return inputs, nil
}

func validateStreamAnalysis(state StreamAnalysisState) error {
	switch state.State {
	case StreamStateRunning, StreamStateTargetReached, StreamStateExhausted, StreamStateFailed:
	default:
		return fmt.Errorf("%w: invalid stream analysis state", ErrInvalid)
	}
	if state.CurrentEpisode < 0 || !domain.Finite(state.CommittedThroughSec) || state.CommittedThroughSec < 0 {
		return fmt.Errorf("%w: invalid stream analysis timeline", ErrInvalid)
	}
	if len(state.StopReason) > 256 || strings.ContainsAny(state.StopReason, "\r\n") {
		return fmt.Errorf("%w: invalid stream stop reason", ErrInvalid)
	}
	if state.State == StreamStateTargetReached && state.StopReason != "target_reached" {
		return fmt.Errorf("%w: target reached state requires its stable stop reason", ErrInvalid)
	}
	if state.State == StreamStateExhausted && state.StopReason != "exhausted" {
		return fmt.Errorf("%w: exhausted state requires its stable stop reason", ErrInvalid)
	}
	return nil
}

func validateSelected(selected []Selected) error {
	seenSeq, seenID := make(map[int]bool), make(map[string]bool)
	for index, item := range selected {
		if item.Seq != index+1 || seenSeq[item.Seq] || item.HighlightID == "" || seenID[item.HighlightID] || item.EpisodeNumber < 1 || !domain.ValidRange(item.StartSec, item.EndSec) || strings.TrimSpace(item.SourcePath) == "" || strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.Reason) == "" || domain.ValidateScore(item.Score) != nil {
			return fmt.Errorf("%w: invalid selected event %d", ErrInvalid, index)
		}
		if e := item.SourceCut; e != nil {
			if e.Schema != 1 || e.SourceVersion != fmt.Sprintf("%d:%d", item.SourceSize, item.SourceMTimeNS) || e.StartSeconds != item.StartSec || e.EndSeconds != item.EndSec || e.TimeBaseNum <= 0 || e.TimeBaseDen <= 0 || !ValidSHA256(e.FrameSHA256) {
				return fmt.Errorf("%w: source cut evidence disagrees with selection", ErrInvalid)
			}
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

func (s *StreamStore) Create(taskID, inputFingerprint string, execution Execution) (StreamCatalog, error) {
	return s.CreateWithInputs(taskID, inputFingerprint, execution, nil)
}

func (s *StreamStore) CreateWithInputs(taskID, inputFingerprint string, execution Execution, inputs []StreamEpisodeInput) (StreamCatalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copiedInputs := append([]StreamEpisodeInput{}, inputs...)
	sort.Slice(copiedInputs, func(i, j int) bool { return copiedInputs[i].EpisodeNumber < copiedInputs[j].EpisodeNumber })
	value := StreamCatalog{
		SchemaVersion: StreamSchemaVersion, TaskID: taskID, TaskMode: "highlight",
		InputFingerprint: inputFingerprint, Execution: execution, Selected: []Selected{},
		Analysis: StreamAnalysisState{State: StreamStateRunning}, AnalysisSummary: normalizeSummary(domain.AnalysisSummary{}),
		EpisodeInputs: copiedInputs, ProcessedEpisodeNumbers: []int{},
	}
	if err := value.Validate(); err != nil {
		return StreamCatalog{}, err
	}
	if err := s.validateProspectivePath(s.Path); err != nil {
		return StreamCatalog{}, err
	}
	if _, err := os.Lstat(s.Path); err == nil {
		return StreamCatalog{}, fmt.Errorf("%w: stream catalog already exists", ErrInvalid)
	} else if !errors.Is(err, os.ErrNotExist) {
		return StreamCatalog{}, err
	}
	if err := writeJSONAtomic(s.Path, value, true); err != nil {
		return StreamCatalog{}, err
	}
	return value, nil
}

func (s *StreamStore) Load() (StreamCatalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *StreamStore) loadLocked() (StreamCatalog, error) {
	if err := workspace.ValidateRegularFile(filepath.Dir(s.Path), s.Path); err != nil {
		return StreamCatalog{}, err
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return StreamCatalog{}, err
	}
	var value StreamCatalog
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return StreamCatalog{}, fmt.Errorf("%w: malformed stream catalog JSON", ErrInvalid)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return StreamCatalog{}, fmt.Errorf("%w: trailing stream catalog JSON", ErrInvalid)
	}
	if err := value.Validate(); err != nil {
		return StreamCatalog{}, err
	}
	return value, nil
}

func (s *StreamStore) Resume(taskID, inputFingerprint string, execution Execution) (StreamCatalog, error) {
	value, err := s.Load()
	if err != nil {
		return StreamCatalog{}, err
	}
	if value.TaskID != taskID || value.InputFingerprint != inputFingerprint || !sameExecution(value.Execution, execution) {
		return StreamCatalog{}, fmt.Errorf("%w: stream resume identity mismatch", ErrInvalid)
	}
	return value, nil
}

// ResumeStream tolerates deleted source episodes on streaming resume while
// rejecting changed surviving files, task ID changes and execution changes.
func (s *StreamStore) ResumeStream(taskID string, execution Execution, current []StreamEpisodeInput) (StreamCatalog, error) {
	value, err := s.Load()
	if err != nil {
		return StreamCatalog{}, err
	}
	if value.TaskID != taskID || !sameExecution(value.Execution, execution) {
		return StreamCatalog{}, fmt.Errorf("%w: stream resume identity mismatch", ErrInvalid)
	}
	currentByNum := make(map[int]StreamEpisodeInput, len(current))
	for _, input := range current {
		if input.EpisodeNumber < 1 || currentByNum[input.EpisodeNumber].SourcePath != "" {
			return StreamCatalog{}, fmt.Errorf("%w: duplicate or invalid current episode number %d", ErrInputChanged, input.EpisodeNumber)
		}
		currentByNum[input.EpisodeNumber] = input
	}
	if value.EpisodeInputs != nil {
		for _, recorded := range value.EpisodeInputs {
			now, ok := currentByNum[recorded.EpisodeNumber]
			if !ok {
				continue
			}
			if canonicalStreamPath(recorded.SourcePath) != canonicalStreamPath(now.SourcePath) || recorded.Size != now.Size || recorded.MTimeNS != now.MTimeNS {
				return StreamCatalog{}, fmt.Errorf("%w: episode %d source identity changed", ErrInputChanged, recorded.EpisodeNumber)
			}
		}
		return value, nil
	}
	// Legacy catalogs persisted no per-episode table and left CurrentEpisode at 0
	// on cancel: verify surviving Selected source identities, allow deleted ones,
	// and let the caller re-analyze surviving episodes once (overlap dedup applies).
	type sourceExpectation struct {
		size, mtime int64
	}
	expected := map[string]sourceExpectation{}
	for _, item := range value.Selected {
		expected[item.SourcePath] = sourceExpectation{size: item.SourceSize, mtime: item.SourceMTimeNS}
	}
	for path, want := range expected {
		info, statErr := os.Stat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil || !info.Mode().IsRegular() || info.Size() != want.size || info.ModTime().UnixNano() != want.mtime {
			return StreamCatalog{}, fmt.Errorf("%w: selected source identity changed for %s", ErrInputChanged, path)
		}
	}
	return value, nil
}

func (s *StreamStore) UpsertMissingEpisodeInputs(inputs []StreamEpisodeInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, err := s.loadLocked()
	if err != nil {
		return err
	}
	updated := value
	if updated.EpisodeInputs == nil {
		updated.EpisodeInputs = []StreamEpisodeInput{}
	}
	if updated.ProcessedEpisodeNumbers == nil {
		updated.ProcessedEpisodeNumbers = []int{}
	}
	existing := make(map[int]bool, len(updated.EpisodeInputs))
	for _, item := range updated.EpisodeInputs {
		existing[item.EpisodeNumber] = true
	}
	for _, input := range inputs {
		if !existing[input.EpisodeNumber] {
			updated.EpisodeInputs = append(updated.EpisodeInputs, input)
			existing[input.EpisodeNumber] = true
		}
	}
	sort.Slice(updated.EpisodeInputs, func(i, j int) bool {
		return updated.EpisodeInputs[i].EpisodeNumber < updated.EpisodeInputs[j].EpisodeNumber
	})
	if err := updated.Validate(); err != nil {
		return err
	}
	return writeJSONAtomic(s.Path, updated, false)
}

func (s *StreamStore) MarkEpisodeProcessed(input StreamEpisodeInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, err := s.loadLocked()
	if err != nil {
		return err
	}
	updated := value
	if updated.EpisodeInputs == nil {
		updated.EpisodeInputs = []StreamEpisodeInput{}
	}
	known := false
	for _, existing := range updated.EpisodeInputs {
		if existing.EpisodeNumber == input.EpisodeNumber {
			known = true
			break
		}
	}
	if !known {
		updated.EpisodeInputs = append(updated.EpisodeInputs, input)
		sort.Slice(updated.EpisodeInputs, func(i, j int) bool {
			return updated.EpisodeInputs[i].EpisodeNumber < updated.EpisodeInputs[j].EpisodeNumber
		})
	}
	if updated.ProcessedEpisodeNumbers == nil {
		updated.ProcessedEpisodeNumbers = []int{}
	}
	if !containsInt(updated.ProcessedEpisodeNumbers, input.EpisodeNumber) {
		updated.ProcessedEpisodeNumbers = append(updated.ProcessedEpisodeNumbers, input.EpisodeNumber)
		sort.Ints(updated.ProcessedEpisodeNumbers)
	}
	updated.Analysis.CurrentEpisode = input.EpisodeNumber
	if err := updated.Validate(); err != nil {
		return err
	}
	return writeJSONAtomic(s.Path, updated, false)
}

func containsInt(values []int, target int) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (s *StreamStore) AppendSelected(item Selected) (Selected, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, err := s.loadLocked()
	if err != nil {
		return Selected{}, err
	}
	if value.Analysis.State != StreamStateRunning {
		return Selected{}, fmt.Errorf("%w: terminal stream analysis cannot accept highlights", ErrInvalid)
	}
	info, err := os.Lstat(item.SourcePath)
	if err != nil {
		return Selected{}, fmt.Errorf("%w: %w", ErrSourceUnavailable, err)
	}
	if !info.Mode().IsRegular() {
		return Selected{}, fmt.Errorf("%w: selected source is not a regular file", ErrSourceUnavailable)
	}
	item.Seq = len(value.Selected) + 1
	item.HighlightID = fmt.Sprintf("E%03d-%04d", item.EpisodeNumber, item.Seq)
	item.SourceSize = info.Size()
	item.SourceMTimeNS = info.ModTime().UnixNano()
	item.RawRelativePath = fmt.Sprintf("highlight_sources/E%03d_%04d.mp4", item.EpisodeNumber, item.Seq)
	updated := value
	updated.Selected = append(append([]Selected{}, value.Selected...), item)
	if err := updated.Validate(); err != nil {
		return Selected{}, err
	}
	if err := writeJSONAtomic(s.Path, updated, false); err != nil {
		return Selected{}, err
	}
	return item, nil
}

func (s *StreamStore) UpdateAnalysis(state StreamAnalysisState, summary domain.AnalysisSummary) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, err := s.loadLocked()
	if err != nil {
		return err
	}
	updated := value
	updated.Analysis = state
	updated.AnalysisSummary = normalizeSummary(summary)
	if !reflect.DeepEqual(value.Selected, updated.Selected) || !sameExecution(value.Execution, updated.Execution) {
		return fmt.Errorf("%w: stream analysis update changed selection or execution", ErrInvalid)
	}
	if err := updated.Validate(); err != nil {
		return err
	}
	return writeJSONAtomic(s.Path, updated, false)
}

func (c StreamCatalog) CanResumeAnalysis() bool {
	return c.Analysis.State == StreamStateRunning ||
		c.Analysis.State == StreamStateFailed && c.Analysis.StopReason == "center_spool_full"
}

func (c StreamCheckpoint) Validate() error {
	if !ValidSHA256(c.SourceIdentity) || !ValidSHA256(c.ExecutionSHA256) || !domain.Finite(c.CommittedThroughSec) || c.CommittedThroughSec < 0 {
		return fmt.Errorf("%w: invalid stream checkpoint identity or timeline", ErrInvalid)
	}
	previousEnd := 0.0
	for index, item := range c.StableItems {
		if err := item.Validate(); err != nil || item.StartSec+1e-9 < previousEnd || item.EndSec > c.CommittedThroughSec+1e-9 {
			return fmt.Errorf("%w: invalid stable checkpoint item %d", ErrInvalid, index)
		}
		previousEnd = item.EndSec
	}
	if c.Complete {
		if c.TerminalReason != "eof" && c.TerminalReason != "no_speech" {
			return fmt.Errorf("%w: complete checkpoint requires EOF or no_speech", ErrInvalid)
		}
	} else {
		switch c.TerminalReason {
		case "target_reached", "canceled", "error":
		default:
			return fmt.Errorf("%w: invalid partial checkpoint reason", ErrInvalid)
		}
	}
	return nil
}

func (s *StreamStore) SaveCheckpoint(checkpoint StreamCheckpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkpoint.Validate(); err != nil {
		return err
	}
	if err := s.validateProspectivePath(s.CheckpointPath); err != nil {
		return err
	}
	checkpoint.StableItems = append([]domain.TranscriptItem{}, checkpoint.StableItems...)
	return writeJSONAtomic(s.CheckpointPath, checkpoint, false)
}

func (s *StreamStore) LoadCheckpoint(sourceIdentity, executionSHA256 string) (StreamCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := workspace.ValidateRegularFile(filepath.Dir(s.CheckpointPath), s.CheckpointPath); err != nil {
		return StreamCheckpoint{}, err
	}
	data, err := os.ReadFile(s.CheckpointPath)
	if err != nil {
		return StreamCheckpoint{}, err
	}
	var checkpoint StreamCheckpoint
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&checkpoint); err != nil {
		return StreamCheckpoint{}, fmt.Errorf("%w: malformed stream checkpoint", ErrInvalid)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return StreamCheckpoint{}, fmt.Errorf("%w: trailing stream checkpoint", ErrInvalid)
	}
	if err := checkpoint.Validate(); err != nil {
		return StreamCheckpoint{}, err
	}
	if checkpoint.SourceIdentity != sourceIdentity || checkpoint.ExecutionSHA256 != executionSHA256 {
		return StreamCheckpoint{}, fmt.Errorf("%w: stream checkpoint identity mismatch", ErrInvalid)
	}
	return checkpoint, nil
}

func (s *StreamStore) validateProspectivePath(path string) error {
	return workspace.ValidatePath(filepath.Dir(path), path)
}
