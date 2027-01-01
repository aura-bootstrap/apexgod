package plan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
)

// ErrNotStreamingExecution reports that RunStreaming received an execution
// identity for a different analysis chain.
var ErrNotStreamingExecution = errors.New("HIGHLIGHT_NOT_STREAMING_EXECUTION")

// StreamOutputQueue abstracts the client-side dynamic export queue. Submit
// blocks while the queue is full (bounded backpressure) and must honor ctx
// cancellation. CloseAndWait joins the queue workers; the streaming task is
// only complete after it returns.
type StreamOutputQueue interface {
	Submit(ctx context.Context, selected catalog.Selected) error
	CloseAndWait(ctx context.Context) error
}

// StreamRequest contains the immutable streaming task identity, the pre-scanned
// episodes and the output queue factory. OutputFolder is the traditional
// highlight output directory; WorkDir holds the stream catalog, checkpoints
// and analysis temporaries.
type StreamRequest struct {
	TaskID         string
	WorkDir        string
	SourceFolder   string
	OutputFolder   string
	Target         int
	Execution      catalog.Execution
	Episodes       []domain.Episode
	Options        pipeline.Options
	Dependencies   pipeline.Dependencies
	NewOutputQueue func(manifest *finalize.StreamManifest) StreamOutputQueue
	HasOutputState HasOutputStateFunc
	// PendingSelectionSeqs returns seqs in 1..maxSeq that are neither done nor
	// skipped in the output dedup store. Called only on resume when provided.
	PendingSelectionSeqs func(maxSeq int) (map[int]bool, error)
}

// StreamResult reports the terminal or resumed stream catalog state. Resumed is
// true only when a terminal catalog was restored without running analysis.
type StreamResult struct {
	Resumed       bool
	Catalog       catalog.StreamCatalog
	Summary       domain.AnalysisSummary
	AnalysisState catalog.StreamAnalysisState
	SelectedCount int
	PlannedTotal  int
	Warnings      []string
	EpisodeErrors []string
}

// RunStreaming creates or resumes the schema-3 stream catalog and drives the
// streaming analysis loop. Every selected version is appended to the catalog,
// registered in the stream manifest and only then submitted to the output
// queue. The function returns only after queue.CloseAndWait has joined the
// client-side workers.
func RunStreaming(ctx context.Context, request StreamRequest) (result StreamResult, returnErr error) {
	if strings.TrimSpace(request.TaskID) == "" || strings.TrimSpace(request.WorkDir) == "" ||
		strings.TrimSpace(request.SourceFolder) == "" || strings.TrimSpace(request.OutputFolder) == "" {
		return StreamResult{}, fmt.Errorf("task ID, work directory, source folder and output folder are required")
	}
	if request.NewOutputQueue == nil {
		return StreamResult{}, fmt.Errorf("streaming execution requires an output queue factory")
	}
	if request.Execution.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 {
		return StreamResult{}, fmt.Errorf("%w: streaming execution requires audio_text_stream_v1", ErrNotStreamingExecution)
	}
	schemaVersion, err := catalog.SchemaVersionForExecution(request.Execution)
	if err != nil {
		return StreamResult{}, err
	}
	if schemaVersion != catalog.StreamSchemaVersion {
		return StreamResult{}, fmt.Errorf("%w: streaming execution requires the stream catalog schema", catalog.ErrAmbiguousExecution)
	}

	// A non-nil empty slice is intentional: plan input is pre-scanned, including
	// the valid zero-episode case, and must not trigger another scan.
	episodes := append([]domain.Episode{}, request.Episodes...)

	options := request.Options
	options.TaskID = request.TaskID
	options.SourceFolder = request.SourceFolder
	options.OutputFolder = request.WorkDir
	options.Target = request.Target
	options.AnalysisChain = request.Execution.AnalysisChain
	options, err = pipeline.NormalizeOptions(options)
	if err != nil {
		return StreamResult{}, err
	}

	store := catalog.NewStreamStore(request.WorkDir)
	executionSHA256, err := request.Execution.StreamIdentitySHA256()
	if err != nil {
		return StreamResult{}, err
	}

	resumedRunning := false
	resumedExisting := false
	var terminalCatalog *catalog.StreamCatalog
	if _, err := os.Lstat(store.Path); err == nil {
		episodes, err = survivingStreamEpisodes(episodes)
		if err != nil {
			return StreamResult{}, err
		}
		currentInputs, err := catalog.StreamEpisodeInputsFromEpisodes(episodes)
		if err != nil {
			return StreamResult{}, err
		}
		existing, resumeErr := store.ResumeStream(request.TaskID, request.Execution, currentInputs)
		if resumeErr != nil {
			return StreamResult{}, resumeErr
		}
		resumedExisting = true
		switch existing.Analysis.State {
		case catalog.StreamStateFailed:
			if !existing.CanResumeAnalysis() {
				return StreamResult{}, fmt.Errorf("%w: 上次流式分析失败（%s），请检查后重新开始", catalog.ErrInvalid, sanitizeStopReason(existing.Analysis.StopReason))
			}
			reopened := existing.Analysis
			reopened.State = catalog.StreamStateRunning
			reopened.StopReason = ""
			if err := store.UpdateAnalysis(reopened, existing.AnalysisSummary); err != nil {
				return StreamResult{}, err
			}
			resumedRunning = true
		case catalog.StreamStateTargetReached, catalog.StreamStateExhausted:
			terminalCatalog = &existing
		default:
			resumedRunning = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return StreamResult{}, err
	}
	if !resumedRunning && terminalCatalog == nil {
		fingerprint, err := episode.Fingerprint(episodes)
		if err != nil {
			return StreamResult{}, err
		}
		currentInputs, err := catalog.StreamEpisodeInputsFromEpisodes(episodes)
		if err != nil {
			return StreamResult{}, err
		}
		if request.HasOutputState != nil {
			hasOutput, err := request.HasOutputState(ctx)
			if err != nil {
				return StreamResult{}, fmt.Errorf("check existing output state: %w", err)
			}
			if hasOutput {
				return StreamResult{}, fmt.Errorf("%w: output state exists without a selection catalog", catalog.ErrInvalid)
			}
		}
		// The catalog is created before any media, transcription or model call.
		if _, err := store.CreateWithInputs(request.TaskID, fingerprint, request.Execution, currentInputs); err != nil {
			return StreamResult{}, err
		}
	}

	manifest, err := finalize.NewStreamManifest(request.TaskID, request.WorkDir, request.OutputFolder)
	if err != nil {
		return StreamResult{}, err
	}
	queue := request.NewOutputQueue(manifest)
	if queue == nil {
		return StreamResult{}, fmt.Errorf("streaming output queue factory returned nil")
	}
	defer func() {
		returnErr = errors.Join(returnErr, queue.CloseAndWait(ctx))
	}()
	if terminalCatalog != nil {
		pendingSet, pendingErr := resolvePendingSeqs(*terminalCatalog, request.PendingSelectionSeqs)
		if pendingErr != nil {
			return StreamResult{}, pendingErr
		}
		return restoreStreamOutputs(ctx, queue, manifest, *terminalCatalog, pendingSet)
	}

	priorProcessed := map[int]bool{}
	unexportableCount := 0
	if resumedExisting {
		existing, err := store.Load()
		if err != nil {
			return StreamResult{}, err
		}
		for _, number := range existing.ProcessedEpisodeNumbers {
			priorProcessed[number] = true
		}
		// Legacy catalogs lack ProcessedEpisodeNumbers (nil): priorProcessed stays
		// empty so surviving episodes are analyzed once, then recorded going forward.
		currentInputs, err := catalog.StreamEpisodeInputsFromEpisodes(episodes)
		if err != nil {
			return StreamResult{}, err
		}
		if err := store.UpsertMissingEpisodeInputs(currentInputs); err != nil {
			return StreamResult{}, err
		}
		pendingSet, pendingErr := resolvePendingSeqs(existing, request.PendingSelectionSeqs)
		if pendingErr != nil {
			return StreamResult{}, pendingErr
		}
		unexportableCount, err = replayStreamSelections(ctx, queue, manifest, existing.Selected, pendingSet)
		if err != nil {
			return StreamResult{}, err
		}
		remaining := make([]domain.Episode, 0, len(episodes))
		for _, item := range episodes {
			if !priorProcessed[item.EpisodeNumber] {
				remaining = append(remaining, item)
			}
		}
		episodes = remaining
	}

	analysisCtx, analysisCancel := context.WithCancel(ctx)
	defer analysisCancel()
	var targetFlag atomic.Bool

	workers := options.CandidateWorkers
	sequencer, err := pipeline.NewReviewSequencer(analysisCtx, workers, workers*2, pipeline.AudioTextReviewFunc(options, request.Dependencies))
	if err != nil {
		return StreamResult{}, err
	}
	defer sequencer.CloseAndWait()

	activeNumbers := make([]int, 0, len(episodes))
	for _, item := range episodes {
		activeNumbers = append(activeNumbers, item.EpisodeNumber)
	}
	summarySeed := domain.NewAnalysisSummary(len(priorProcessed)+len(episodes), options.MinHighlightScore, options.MinCompletenessScore)
	summarySeed.Target = options.Target
	coordinator, err := pipeline.NewTargetCoordinator(store, pipeline.TargetCoordinatorOptions{
		Target:                  options.Target,
		EpisodeCount:            len(episodes),
		EpisodeNumbers:          activeNumbers,
		TargetProgressOffset:    unexportableCount,
		MinHighlightsPerEpisode: options.MinHighlightsPerEpisode,
		MaxHighlightsPerEpisode: options.MaxHighlightsPerEpisode,
		Analysis:                options.Analysis,
		Summary:                 summarySeed,
		OnSelected: func(submitCtx context.Context, selected catalog.Selected) error {
			if err := manifest.Register(selected); err != nil {
				return err
			}
			return queue.Submit(submitCtx, selected)
		},
		OnTargetReached: func() {
			targetFlag.Store(true)
			analysisCancel()
		},
	})
	if err != nil {
		return StreamResult{}, err
	}

	// Crash between catalog append and terminal persistence: the target was
	// already reached, so restore outputs only instead of analyzing again.
	if coordinator.TargetReached() {
		summary := coordinator.Summary(false)
		summary.AnalysisStopReason = "target_reached"
		state := catalog.StreamAnalysisState{
			State: catalog.StreamStateTargetReached, CurrentEpisode: 0,
			CommittedThroughSec: 0, StopReason: "target_reached",
		}
		if persisted, loadErr := store.Load(); loadErr == nil {
			state.CurrentEpisode = persisted.Analysis.CurrentEpisode
			state.CommittedThroughSec = persisted.Analysis.CommittedThroughSec
		}
		if err := store.UpdateAnalysis(state, summary); err != nil {
			return StreamResult{}, err
		}
		reloaded, err := store.Load()
		if err != nil {
			return StreamResult{}, err
		}
		// Historical replayable selections were already registered and submitted
		// above; do not run restoreStreamOutputs a second time.
		return StreamResult{
			Resumed:       true,
			Catalog:       reloaded,
			Summary:       summary,
			AnalysisState: reloaded.Analysis,
			SelectedCount: coordinator.SelectedCount(),
			PlannedTotal:  manifest.PlannedTotal(),
		}, nil
	}

	outcome, analysisErr := pipeline.AnalyzeStreaming(
		ctx, analysisCtx, analysisCancel, &targetFlag, episodes, options, request.Dependencies,
		store, executionSHA256, sequencer, coordinator,
	)

	warnings := append([]string{}, outcome.Warnings...)
	episodeErrors := append([]string{}, outcome.EpisodeErrors...)
	userCanceled := ctx.Err() != nil ||
		errors.Is(analysisErr, context.Canceled) || errors.Is(analysisErr, context.DeadlineExceeded)
	if userCanceled {
		// User cancellation leaves the catalog in the running state so a later
		// resume can continue; nothing is persisted as terminal here.
		return StreamResult{}, errors.Join(analysisErr, ctx.Err())
	}

	summary := coordinator.Summary(outcome.Exhausted)
	summary.ProcessedEpisodes = len(priorProcessed) + outcome.ProcessedEpisodes
	summary.EpisodeFailures = outcome.EpisodeFailures
	summary.UnprocessedEpisodes = summary.RequestedEpisodes - summary.ProcessedEpisodes - summary.EpisodeFailures
	if summary.UnprocessedEpisodes < 0 {
		summary.UnprocessedEpisodes = 0
	}
	if outcome.PreparationFailure != "" {
		summary.PreparationFailure = outcome.PreparationFailure
	}
	if summary.PreparationFailure == "all_episodes_failed" {
		summary.ZeroOutput = false
	}
	if summary.TargetShortfall > 0 {
		warnings = append(warnings, fmt.Sprintf("合格高光不足目标，缺少 %d 个；不会重复或未审核补足", summary.TargetShortfall))
	}
	if outcome.Exhausted {
		shortfalls := coordinator.EpisodeMinimumShortfalls()
		missingEpisodes := make([]int, 0, len(shortfalls))
		for episode, missing := range shortfalls {
			if missing > 0 {
				missingEpisodes = append(missingEpisodes, episode)
			}
		}
		sort.Ints(missingEpisodes)
		for _, episode := range missingEpisodes {
			warnings = append(warnings, fmt.Sprintf("第 %d 集合格高光不足每集保底，缺少 %d 个", episode, shortfalls[episode]))
		}
	}

	state := catalog.StreamAnalysisState{
		CurrentEpisode:      outcome.LastEpisode,
		CommittedThroughSec: outcome.CommittedThroughSec,
	}
	var prepErr error
	switch {
	case analysisErr != nil:
		state.State = catalog.StreamStateFailed
		state.StopReason = sanitizeStopReason(streamStopClassification(analysisErr))
	case outcome.TargetReached:
		state.State = catalog.StreamStateTargetReached
		state.StopReason = "target_reached"
	case outcome.Exhausted:
		state.State = catalog.StreamStateExhausted
		state.StopReason = "exhausted"
		if outcome.PreparationFailure != "" {
			prepErr = fmt.Errorf("%w: %s", ErrPreparationFailed, outcome.PreparationFailure)
		}
	default:
		// Analysis never ran (for example ai_unavailable) and no episode was
		// processed: fail closed instead of committing a fake success.
		state.State = catalog.StreamStateFailed
		state.StopReason = sanitizeStopReason(outcome.PreparationFailure)
		if state.StopReason == "" {
			state.StopReason = "analysis_error"
		}
		if outcome.PreparationFailure != "" {
			prepErr = fmt.Errorf("%w: %s", ErrPreparationFailed, outcome.PreparationFailure)
		}
	}
	summary.AnalysisStopReason = state.StopReason

	var persistErr error
	if err := store.UpdateAnalysis(state, summary); err != nil {
		persistErr = err
	} else {
		if err := writeStreamDiagnostics(request.WorkDir, state.StopReason, summary, warnings, episodeErrors); err != nil {
			persistErr = errors.Join(persistErr, err)
		}
		if err := manifest.WriteSummary(summary); err != nil {
			persistErr = errors.Join(persistErr, err)
		}
	}

	finalCatalog, loadErr := store.Load()
	finalErr := errors.Join(analysisErr, prepErr, persistErr, loadErr)
	if loadErr != nil {
		return StreamResult{}, finalErr
	}
	result = StreamResult{
		Catalog:       finalCatalog,
		Summary:       summary,
		AnalysisState: finalCatalog.Analysis,
		SelectedCount: coordinator.SelectedCount(),
		PlannedTotal:  manifest.PlannedTotal(),
		Warnings:      warnings,
		EpisodeErrors: episodeErrors,
	}
	return result, finalErr
}

// restoreStreamOutputs replays persisted selections with surviving source files
// on the terminal resume path. No analysis runs again; queue-side deduplication
// keeps repeated restores idempotent. The caller's deferred CloseAndWait joins
// the queue workers.
func restoreStreamOutputs(ctx context.Context, queue StreamOutputQueue, manifest *finalize.StreamManifest, existing catalog.StreamCatalog, pendingSet map[int]bool) (StreamResult, error) {
	if _, err := replayStreamSelections(ctx, queue, manifest, existing.Selected, pendingSet); err != nil {
		return StreamResult{}, err
	}
	return StreamResult{
		Resumed:       true,
		Catalog:       existing,
		Summary:       existing.AnalysisSummary,
		AnalysisState: existing.Analysis,
		SelectedCount: len(existing.Selected),
		PlannedTotal:  manifest.PlannedTotal(),
	}, nil
}

func survivingStreamEpisodes(episodes []domain.Episode) ([]domain.Episode, error) {
	surviving := make([]domain.Episode, 0, len(episodes))
	for _, item := range episodes {
		_, err := os.Stat(item.VideoPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取剧集文件 %q: %w", item.VideoPath, err)
		}
		surviving = append(surviving, item)
	}
	return surviving, nil
}

func selectedSourceUsable(selected catalog.Selected) bool {
	info, err := os.Stat(selected.SourcePath)
	return err == nil && info.Mode().IsRegular() &&
		info.Size() == selected.SourceSize && info.ModTime().UnixNano() == selected.SourceMTimeNS
}

func resolvePendingSeqs(existing catalog.StreamCatalog, lookup func(int) (map[int]bool, error)) (map[int]bool, error) {
	if lookup == nil || len(existing.Selected) == 0 {
		return nil, nil
	}
	return lookup(len(existing.Selected))
}

// replayStreamSelections registers and submits selections whose source episode
// still matches its frozen identity. Selections whose source was deleted cannot
// be re-cut (raw cuts are cleaned on exit); returns how many of those are still
// pending (not done/skipped) so target progress can discount them.
func replayStreamSelections(ctx context.Context, queue StreamOutputQueue, manifest *finalize.StreamManifest, selected []catalog.Selected, pendingSet map[int]bool) (int, error) {
	unexportable := 0
	for _, item := range selected {
		if !selectedSourceUsable(item) {
			if pendingSet[item.Seq] {
				unexportable++
			}
			continue
		}
		if err := manifest.Register(item); err != nil {
			return 0, err
		}
		if err := queue.Submit(ctx, item); err != nil {
			return 0, err
		}
	}
	return unexportable, nil
}

func writeStreamDiagnostics(workDir, stopReason string, summary domain.AnalysisSummary, warnings, episodeErrors []string) error {
	perEpisode := map[string]int{}
	for _, audit := range summary.CandidateAudits {
		perEpisode[fmt.Sprintf("E%03d", audit.EpisodeNumber)]++
	}
	return catalog.WriteJSONAtomic(filepath.Join(workDir, "highlight_stream_diagnostics.json"), map[string]any{
		"analysis_chain":                   domain.AnalysisChainAudioTextStreamV1,
		"stop_reason":                      stopReason,
		"finalized_candidates_per_episode": perEpisode,
		"warnings":                         append([]string{}, warnings...),
		"episode_errors":                   append([]string{}, episodeErrors...),
		"analysis_summary":                 summary,
	})
}

// streamStopClassification maps a fatal analysis error onto a stable,
// sanitized stop reason without provider output or media contents.
func streamStopClassification(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, catalog.ErrInvalid):
		return "catalog_invalid"
	case errors.Is(err, catalog.ErrAmbiguousExecution):
		return "ambiguous_execution"
	case transcript.StreamFailureCode(err) == "center_spool_full":
		return "center_spool_full"
	case errors.Is(err, transcript.ErrStreamingBackendUnavailable):
		return "streaming_backend_unavailable"
	case errors.Is(err, transcript.ErrStreamProtocol):
		return "stream_protocol"
	case errors.Is(err, pipeline.ErrStreamingRouteInvalid):
		return "streaming_route_invalid"
	case errors.Is(err, workspace.ErrUnsafePath):
		return "unsafe_path"
	}
	var preparation *audio.PreparationError
	if errors.As(err, &preparation) {
		return "audio_preparation_" + string(preparation.Kind)
	}
	var scoringErr *scoring.Error
	if errors.As(err, &scoringErr) && scoringErr.Code != "" {
		return "scoring_" + strings.ToLower(scoringErr.Code)
	}
	return "analysis_error"
}

func sanitizeStopReason(reason string) string {
	reason = strings.ReplaceAll(reason, "\r", " ")
	reason = strings.ReplaceAll(reason, "\n", " ")
	const limit = 256
	if len(reason) <= limit {
		return reason
	}
	sanitized := make([]rune, 0, len(reason))
	used := 0
	for _, current := range reason {
		size := len(string(current))
		if used+size > limit {
			break
		}
		sanitized = append(sanitized, current)
		used += size
	}
	return string(sanitized)
}
