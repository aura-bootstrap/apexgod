// Package plan creates and resumes immutable highlight selection catalogs.
// Raw media export and final compilation remain the task executor's job.
package plan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/pipeline"
)

// HasOutputStateFunc reports whether output from an earlier version or an
// incomplete execution already exists. Such output must not be silently
// combined with a newly scored catalog.
type HasOutputStateFunc func(context.Context) (bool, error)

// ErrPreparationFailed reports that analysis could not prepare any usable
// episode input. Unlike reviewed zero output, this must never commit a catalog.
var ErrPreparationFailed = errors.New("HIGHLIGHT_PREPARATION_FAILED")
var ErrAmbiguousStreamingExecution = errors.New("HIGHLIGHT_AMBIGUOUS_STREAMING_EXECUTION")

// Request contains the immutable task identity and pre-scanned episode input.
// TaskID, SourceFolder and Target override the corresponding pipeline options;
// WorkDir is used for temporary analysis state and highlight_catalog.json.
type Request struct {
	TaskID         string
	WorkDir        string
	SourceFolder   string
	Target         int
	Execution      catalog.Execution
	Episodes       []domain.Episode
	Options        pipeline.Options
	Dependencies   pipeline.Dependencies
	HasOutputState HasOutputStateFunc
}

// Result returns the committed or resumed selection. Resumed is true only when
// an existing catalog passed Store.Resume without running analysis again.
type Result struct {
	Catalog       catalog.Catalog
	Selected      []catalog.Selected
	Resumed       bool
	Warnings      []string
	EpisodeErrors []string
}

// Run resumes a valid catalog without scoring, transcription or media calls.
// Otherwise it rejects orphaned output, performs pure analysis and atomically
// creates the catalog before returning any selected source to the executor.
func Run(ctx context.Context, request Request) (Result, error) {
	if strings.TrimSpace(request.TaskID) == "" || strings.TrimSpace(request.WorkDir) == "" || strings.TrimSpace(request.SourceFolder) == "" {
		return Result{}, fmt.Errorf("task ID, work directory and source folder are required")
	}
	if request.Execution.AnalysisChain == domain.AnalysisChainAudioTextStreamV1 {
		return Result{}, fmt.Errorf("%w: streaming execution requires RunStreaming", ErrAmbiguousStreamingExecution)
	}

	// A non-nil empty slice is intentional: plan input is pre-scanned, including
	// the valid zero-episode case, and must not trigger another scan in Analyze.
	episodes := append([]domain.Episode{}, request.Episodes...)
	fingerprint, err := episode.Fingerprint(episodes)
	if err != nil {
		return Result{}, err
	}
	store := catalog.NewStore(request.WorkDir)
	if _, err := os.Lstat(store.Path); err == nil {
		value, resumeErr := store.Resume(request.TaskID, fingerprint, request.Execution)
		if resumeErr != nil {
			return Result{}, resumeErr
		}
		return resumedResult(value), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}

	if _, err := catalog.SchemaVersionForExecution(request.Execution); err != nil {
		return Result{}, err
	}
	if request.HasOutputState != nil {
		hasOutput, err := request.HasOutputState(ctx)
		if err != nil {
			return Result{}, fmt.Errorf("check existing output state: %w", err)
		}
		if hasOutput {
			return Result{}, fmt.Errorf("%w: output state exists without a selection catalog", catalog.ErrInvalid)
		}
	}

	options := request.Options
	options.TaskID = request.TaskID
	options.SourceFolder = request.SourceFolder
	options.OutputFolder = request.WorkDir
	options.Target = request.Target
	options.AnalysisChain = request.Execution.AnalysisChain
	analyzed, err := pipeline.Analyze(ctx, episodes, options, request.Dependencies)
	if err != nil {
		return Result{}, err
	}
	if request.Execution.AnalysisChain == domain.AnalysisChainAudioTextV1 {
		if err := writeAudioTextDiagnostics(request.WorkDir, analyzed); err != nil {
			return Result{}, err
		}
	}
	if failure := analyzed.Summary.PreparationFailure; failure != "" {
		return Result{}, fmt.Errorf("%w: %s", ErrPreparationFailed, failure)
	}
	value, err := buildCatalog(request.TaskID, fingerprint, request.Execution, analyzed)
	if err != nil {
		return Result{}, err
	}
	if err := store.Create(value); err != nil {
		return Result{}, err
	}
	return Result{
		Catalog: value, Selected: cloneSelected(value.Selected),
		Warnings: append([]string{}, analyzed.Warnings...), EpisodeErrors: append([]string{}, analyzed.EpisodeErrors...),
	}, nil
}

func writeAudioTextDiagnostics(workDir string, analyzed pipeline.AnalysisResult) error {
	return catalog.WriteJSONAtomic(filepath.Join(workDir, "highlight_analysis_diagnostics.json"), map[string]any{
		"analysis_chain":   domain.AnalysisChainAudioTextV1,
		"warnings":         append([]string{}, analyzed.Warnings...),
		"episode_errors":   append([]string{}, analyzed.EpisodeErrors...),
		"analysis_summary": analyzed.Summary,
	})
}

func resumedResult(value catalog.Catalog) Result {
	return Result{Catalog: value, Selected: cloneSelected(value.Selected), Resumed: true}
}

func buildCatalog(taskID, fingerprint string, execution catalog.Execution, analyzed pipeline.AnalysisResult) (catalog.Catalog, error) {
	schemaVersion, err := catalog.SchemaVersionForExecution(execution)
	if err != nil {
		return catalog.Catalog{}, err
	}
	selected := make([]catalog.Selected, 0, len(analyzed.Selected))
	for index, source := range analyzed.Selected {
		info, err := os.Stat(source.SourcePath)
		if err != nil {
			return catalog.Catalog{}, fmt.Errorf("stat selected source %q: %w", source.SourcePath, err)
		}
		if !info.Mode().IsRegular() {
			return catalog.Catalog{}, fmt.Errorf("selected source is not a regular file: %q", source.SourcePath)
		}
		seq := index + 1
		highlight := source.Highlight
		selected = append(selected, catalog.Selected{
			Seq:               seq,
			HighlightID:       fmt.Sprintf("E%03d-%04d", highlight.EpisodeNumber, seq),
			EpisodeNumber:     highlight.EpisodeNumber,
			SourcePath:        source.SourcePath,
			SourceSize:        info.Size(),
			SourceMTimeNS:     info.ModTime().UnixNano(),
			StartSec:          highlight.StartSec,
			EndSec:            highlight.EndSec,
			SourceCut:         highlight.SourceCut,
			CandidateFallback: highlight.CandidateFallback,
			Title:             highlight.Title,
			Score:             highlight.FinalScore,
			Reason:            highlight.Reason,
			Tags:              append([]string{}, highlight.Tags...),
			RawRelativePath:   fmt.Sprintf("highlight_sources/E%03d_%04d.mp4", highlight.EpisodeNumber, seq),
		})
	}
	return catalog.Catalog{
		SchemaVersion:    schemaVersion,
		TaskID:           taskID,
		TaskMode:         "highlight",
		InputFingerprint: fingerprint,
		Execution:        execution,
		Selected:         selected,
		AnalysisSummary:  analyzed.Summary,
	}, nil
}

func cloneSelected(selected []catalog.Selected) []catalog.Selected {
	return append([]catalog.Selected{}, selected...)
}
