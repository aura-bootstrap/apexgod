// Package highlight saves reviewed clips and their permanent JSON manifests.
package catalog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
)

const (
	highlightParentName  = "高光片段"
	diagnosticParentName = "分析诊断"
)

// ProbeFunc returns the actual media duration of a clip in seconds.
type ProbeFunc func(context.Context, string) (float64, error)

// Config configures a Saver. Now and Random default to time.Now and
// crypto/rand.Reader. Rename is optional and primarily useful for fault
// injection; a failed rename activates the safe copy fallback.
type Config struct {
	OutputFolder string
	Probe        ProbeFunc
	Now          func() time.Time
	Random       io.Reader
	Rename       func(oldPath, newPath string) error
}

// SaveRequest contains reviewed, already exported temporary clips. ClipPath in
// each HighlightSegment must name the corresponding temporary media file.
type SaveRequest struct {
	SourceFolder  string
	Highlights    []domain.HighlightSegment
	Warnings      []string
	EpisodeErrors []string
	Summary       domain.AnalysisSummary
}

// SaveResult describes files written by Save. Folder fields are absolute;
// manifest paths inside highlights.json remain relative to OutputFolder.
type SaveResult struct {
	Manifest           domain.HighlightManifest
	Summary            domain.AnalysisSummary
	Warnings           []string
	HighlightSetFolder string
	DiagnosticsFolder  string
	ManifestPath       string
	SummaryPath        string
}

// Saver atomically writes manifests and moves clips into unique permanent
// directories. A Saver should be used by one pipeline save operation at a time.
type Saver struct {
	outputFolder string
	probe        ProbeFunc
	now          func() time.Time
	random       io.Reader
	rename       func(oldPath, newPath string) error
}

// NewSaver validates configuration without creating output files.
func NewSaver(config Config) (*Saver, error) {
	if strings.TrimSpace(config.OutputFolder) == "" {
		return nil, fmt.Errorf("output folder is required")
	}
	if config.Probe == nil {
		return nil, fmt.Errorf("media probe is required")
	}
	output, err := filepath.Abs(config.OutputFolder)
	if err != nil {
		return nil, fmt.Errorf("resolve output folder: %w", err)
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	random := config.Random
	if random == nil {
		random = rand.Reader
	}
	rename := config.Rename
	if rename == nil {
		rename = os.Rename
	}
	return &Saver{
		outputFolder: output,
		probe:        config.Probe,
		now:          now,
		random:       random,
		rename:       rename,
	}, nil
}

// Save probes, sorts, and permanently stores every usable clip. Individual
// failures are counted and do not stop later clips. With no saved clips it
// writes only 分析诊断/<unique>/analysis_summary.json and leaves no empty
// highlight-set directory.
func (s *Saver) Save(ctx context.Context, request SaveRequest) (SaveResult, error) {
	now := s.now().UTC().Truncate(time.Second)
	summary := normalizeSummary(request.Summary)
	warnings := cloneStrings(request.Warnings)
	episodeErrors := cloneStrings(request.EpisodeErrors)
	result := SaveResult{Summary: summary}

	if len(request.Highlights) == 0 {
		summary.SavedEvents = 0
		return s.writeDiagnostics(now, summary, warnings, episodeErrors)
	}

	setPath, setRelative, err := s.createUniqueDirectory(highlightParentName, now)
	if err != nil {
		return result, err
	}
	parentPath := filepath.Dir(setPath)
	removeEmptySet := func() {
		_ = os.Remove(setPath)
		_ = os.Remove(parentPath)
	}

	ordered := append([]domain.HighlightSegment(nil), request.Highlights...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].EpisodeNumber != ordered[j].EpisodeNumber {
			return ordered[i].EpisodeNumber < ordered[j].EpisodeNumber
		}
		if ordered[i].StartSec != ordered[j].StartSec {
			return ordered[i].StartSec < ordered[j].StartSec
		}
		return ordered[i].EndSec < ordered[j].EndSec
	})

	records := make([]domain.HighlightClipRecord, 0, len(ordered))
	episodeSequences := make(map[int]int)
	failed := 0
	fail := func(format string, args ...any) {
		failed++
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}

	for _, clip := range ordered {
		if err := ctx.Err(); err != nil {
			_ = os.RemoveAll(setPath)
			_ = os.Remove(parentPath)
			return result, err
		}
		if err := clip.Validate(); err != nil {
			fail("高光字段无效，未保存（第 %d 集）: %v", clip.EpisodeNumber, err)
			continue
		}
		if strings.TrimSpace(clip.ClipPath) == "" {
			fail("第 %d 集高光缺少临时片段路径", clip.EpisodeNumber)
			continue
		}
		info, err := os.Lstat(clip.ClipPath)
		if err != nil || !info.Mode().IsRegular() {
			fail("临时片段不可读，未保存（第 %d 集）", clip.EpisodeNumber)
			continue
		}
		duration, err := s.probe(ctx, clip.ClipPath)
		if err != nil || !validDuration(duration) {
			fail("临时片段实际时长无效，未保存（第 %d 集）", clip.EpisodeNumber)
			continue
		}

		episodeSequence := episodeSequences[clip.EpisodeNumber] + 1
		filename := fmt.Sprintf("E%03d_highlight_%03d.mp4", clip.EpisodeNumber, episodeSequence)
		destination := filepath.Join(setPath, filename)
		actualDuration, err := s.moveClip(ctx, clip.ClipPath, destination, info.Size(), duration)
		if err != nil {
			fail("保存片段失败（第 %d 集）: %v", clip.EpisodeNumber, err)
			continue
		}
		episodeSequences[clip.EpisodeNumber] = episodeSequence
		records = append(records, domain.HighlightClipRecord{
			GlobalSequence:  len(records) + 1,
			EpisodeNumber:   clip.EpisodeNumber,
			EpisodeSequence: episodeSequence,
			Filename:        filename,
			RelativePath:    filepath.ToSlash(filepath.Join(setRelative, filename)),
			StartSec:        clip.StartSec,
			EndSec:          clip.EndSec,
			DurationSec:     actualDuration,
			Title:           clip.Title,
			FinalScore:      clip.FinalScore,
			Reason:          clip.Reason,
			Tags:            cloneStrings(clip.Tags),
		})
	}

	summary.SaveFailedEvents += failed
	summary.SavedEvents = len(records)
	result.Warnings = cloneStrings(warnings)
	if len(records) == 0 {
		removeEmptySet()
		return s.writeDiagnostics(now, summary, warnings, episodeErrors)
	}

	manifest := domain.HighlightManifest{
		CreatedAt:          now.Format(time.RFC3339),
		SourceFolder:       request.SourceFolder,
		HighlightSetFolder: filepath.ToSlash(setRelative),
		Clips:              records,
		Warnings:           cloneStrings(warnings),
		EpisodeErrors:      episodeErrors,
		AnalysisSummary:    summary,
	}
	summaryPath := filepath.Join(setPath, "analysis_summary.json")
	manifestPath := filepath.Join(setPath, "highlights.json")
	// Write the summary first so highlights.json is the final visible commit.
	if err := WriteJSONAtomic(summaryPath, summary); err != nil {
		_ = os.RemoveAll(setPath)
		_ = os.Remove(parentPath)
		return result, fmt.Errorf("write analysis summary: %w", err)
	}
	if err := WriteJSONAtomic(manifestPath, manifest); err != nil {
		_ = os.RemoveAll(setPath)
		_ = os.Remove(parentPath)
		return result, fmt.Errorf("write highlights manifest: %w", err)
	}

	result.Manifest = manifest
	result.Summary = summary
	result.HighlightSetFolder = setPath
	result.ManifestPath = manifestPath
	result.SummaryPath = summaryPath
	return result, nil
}

func (s *Saver) writeDiagnostics(now time.Time, summary domain.AnalysisSummary, warnings, episodeErrors []string) (SaveResult, error) {
	diagnosticPath, _, err := s.createUniqueDirectory(diagnosticParentName, now)
	if err != nil {
		return SaveResult{}, err
	}
	summaryPath := filepath.Join(diagnosticPath, "analysis_summary.json")
	if err := WriteJSONAtomic(summaryPath, summary); err != nil {
		_ = os.RemoveAll(diagnosticPath)
		_ = os.Remove(filepath.Dir(diagnosticPath))
		return SaveResult{}, fmt.Errorf("write empty analysis summary: %w", err)
	}
	return SaveResult{
		Summary:           summary,
		Warnings:          cloneStrings(warnings),
		DiagnosticsFolder: diagnosticPath,
		SummaryPath:       summaryPath,
		Manifest: domain.HighlightManifest{
			CreatedAt:       now.Format(time.RFC3339),
			Clips:           []domain.HighlightClipRecord{},
			Warnings:        cloneStrings(warnings),
			EpisodeErrors:   cloneStrings(episodeErrors),
			AnalysisSummary: summary,
		},
	}, nil
}

func (s *Saver) createUniqueDirectory(parentName string, now time.Time) (absolute, relative string, err error) {
	parent := filepath.Join(s.outputFolder, parentName)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", "", fmt.Errorf("create %s parent: %w", parentName, err)
	}
	for attempt := 0; attempt < 100; attempt++ {
		var suffix [2]byte
		if _, err := io.ReadFull(s.random, suffix[:]); err != nil {
			return "", "", fmt.Errorf("generate directory suffix: %w", err)
		}
		name := now.Format("20060102_150405") + "_" + hex.EncodeToString(suffix[:])
		path := filepath.Join(parent, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", "", fmt.Errorf("create unique output directory: %w", err)
		}
		return path, filepath.Join(parentName, name), nil
	}
	return "", "", fmt.Errorf("could not allocate a unique %s directory", parentName)
}

func (s *Saver) moveClip(ctx context.Context, source, destination string, sourceSize int64, duration float64) (float64, error) {
	if _, err := os.Lstat(destination); err == nil {
		return 0, fmt.Errorf("destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}

	renameErr := s.rename(source, destination)
	if renameErr == nil {
		return duration, nil
	}
	// A failed direct rename must not leave a formal-looking partial target.
	if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, errors.Join(renameErr, err)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	stage, err := os.CreateTemp(filepath.Dir(destination), ".clip-*.partial")
	if err != nil {
		return 0, errors.Join(renameErr, err)
	}
	stagePath := stage.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(stagePath)
		}
	}()

	input, err := os.Open(source)
	if err != nil {
		_ = stage.Close()
		return 0, errors.Join(renameErr, err)
	}
	_, copyErr := io.Copy(stage, input)
	inputCloseErr := input.Close()
	if copyErr == nil {
		copyErr = inputCloseErr
	}
	if copyErr == nil {
		copyErr = stage.Sync()
	}
	if copyErr == nil {
		var info os.FileInfo
		info, copyErr = stage.Stat()
		if copyErr == nil && info.Size() != sourceSize {
			copyErr = fmt.Errorf("copied size differs from source")
		}
	}
	closeErr := stage.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return 0, errors.Join(renameErr, copyErr)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	actualDuration, err := s.probe(ctx, stagePath)
	if err != nil || !validDuration(actualDuration) {
		return 0, fmt.Errorf("copied clip duration is invalid")
	}
	if err := os.Rename(stagePath, destination); err != nil {
		return 0, errors.Join(renameErr, err)
	}
	committed = true
	if err := os.Remove(source); err != nil {
		_ = os.Remove(destination)
		return 0, fmt.Errorf("remove copied temporary clip: %w", err)
	}
	return actualDuration, nil
}

func validDuration(duration float64) bool {
	return !math.IsNaN(duration) && !math.IsInf(duration, 0) && duration > 0
}

// WriteJSONAtomic writes indented UTF-8 JSON without HTML escaping. The
// temporary file is synced and closed in the destination directory before rename.
func WriteJSONAtomic(path string, value any) error {
	return writeJSONAtomic(path, value, false)
}

func writeJSONAtomic(path string, value any, noReplace bool) (returnErr error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".json-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() {
		_ = file.Close()
		if returnErr != nil || noReplace {
			_ = os.Remove(temporary)
		}
	}()

	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if noReplace {
		if err := os.Link(temporary, path); err != nil {
			return err
		}
		return nil
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	return nil
}

func normalizeSummary(summary domain.AnalysisSummary) domain.AnalysisSummary {
	if summary.RejectedEvents == nil {
		summary.RejectedEvents = map[string]int{}
	}
	if summary.CandidateFailures == nil {
		summary.CandidateFailures = map[string]int{}
	}
	if summary.CandidateAudits == nil {
		summary.CandidateAudits = []domain.CandidateAudit{}
	}
	return summary
}

func cloneStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string{}, values...)
}
