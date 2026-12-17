package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"sync"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
)

type audioTextEpisode struct {
	duration   float64
	transcript domain.Transcript
	audio      audio.AudioAnalysis
	candidates []analysis.AudioCandidate
}

func validateAnalysisRoute(options Options, dependencies Dependencies) error {
	if options.RequireLocalVision && !options.LocalVisionAvailable {
		return scoring.NewStableError(scoring.ErrorKindLocalVision, "required local vision is not enabled")
	}
	switch options.AnalysisChain {
	case domain.AnalysisChainAudioTextV1:
		if dependencies.VisionEnabled {
			return scoring.NewStableError(scoring.ErrorKindAmbiguousExecution, "audio-text analysis cannot enable the legacy visual route")
		}
		if dependencies.AudioPreparer == nil || dependencies.AudioAnalyzer == nil {
			return scoring.NewStableError(scoring.ErrorKindAudioAnalysis, "audio-text analysis requires audio preparation and analysis")
		}
		if options.LocalVisionAvailable && dependencies.LocalVision == nil {
			return scoring.NewStableError(scoring.ErrorKindLocalVision, "local vision is enabled without a reviewer")
		}
		return nil
	case "", domain.AnalysisChainLegacyContactSheetV1:
		if options.LocalVisionAvailable {
			return scoring.NewStableError(scoring.ErrorKindAmbiguousExecution, "local vision requires an explicit audio-text analysis chain")
		}
		return nil
	default:
		return scoring.NewStableError(scoring.ErrorKindAnalysisChain, "unknown highlight analysis chain")
	}
}

func prepareAudioTextEpisode(ctx context.Context, currentEpisode domain.Episode, episodeDir string, options Options, dependencies Dependencies, result *AnalysisResult, summary *domain.AnalysisSummary, progress *progressTracker, basePercent int) (audioTextEpisode, bool) {
	fail := func(err error) (audioTextEpisode, bool) {
		summary.EpisodeFailures++
		result.EpisodeErrors = append(result.EpisodeErrors, fmt.Sprintf("第 %d 集分析失败：%v", currentEpisode.EpisodeNumber, err))
		return audioTextEpisode{}, true
	}
	duration, err := dependencies.Media.Duration(ctx, currentEpisode.VideoPath)
	if err != nil || !domain.Finite(duration) || duration <= 0 {
		if err == nil {
			err = audio.ErrTimeline
		}
		return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.FailureProbe, err))
	}
	if dependencies.AudioPreparer == nil || dependencies.AudioAnalyzer == nil {
		return fail(scoring.NewStableError(scoring.ErrorKindAudioAnalysis, "audio-text analysis requires audio preparation and analysis"))
	}
	prepared, err := dependencies.AudioPreparer.Prepare(ctx, audio.AudioPrepareRequest{
		SourceVideoPath: currentEpisode.VideoPath, EpisodeNumber: currentEpisode.EpisodeNumber,
		TaskTempDir: filepath.Dir(episodeDir), MediaDurationSec: duration, Format: audio.AnalysisFormat(),
	})
	if err != nil {
		return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.ClassifyFailure(err), err))
	}
	if err := prepared.Validate(); err != nil {
		return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.ClassifyFailure(err), err))
	}
	episodeAudio, err := dependencies.AudioAnalyzer.Analyze(ctx, prepared)
	if err != nil {
		return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.FailureAnalysis, err))
	}
	if !domain.Finite(episodeAudio.DurationSec) || episodeAudio.DurationSec <= 0 ||
		math.Abs(episodeAudio.DurationSec-prepared.DurationSec) > audio.DefaultMaxTimelineDriftSec {
		return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.FailureTimeline, audio.ErrTimeline))
	}

	currentTranscriber := dependencies.Transcriber
	if dependencies.TranscriberFactory != nil {
		currentTranscriber = dependencies.TranscriberFactory(episodeDir)
	}
	if currentTranscriber == nil {
		return fail(scoring.NewStableError(scoring.ErrorKindTranscript, "audio-text transcriber is not configured"))
	}
	audioTranscriber, ok := currentTranscriber.(transcript.PreparedAudioTranscriber)
	if !ok {
		return fail(scoring.NewStableError(scoring.ErrorKindTranscript, "audio-text transcription requires the prepared audio interface"))
	}
	progress.report(StageTranscribe, fmt.Sprintf("第 %d 集转写中", currentEpisode.EpisodeNumber), basePercent)
	currentTranscript, err := audioTranscriber.TranscribeWithAudio(ctx, currentEpisode, prepared, nil)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fail(err)
		}
		return fail(scoring.NewStableError(scoring.ErrorKindTranscript, "audio-text transcription failed"))
	}
	if err := audio.ValidateTimeline(prepared, duration, currentTranscript); err != nil {
		return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.FailureTimeline, err))
	}

	progress.report(StageRecall, fmt.Sprintf("第 %d 集候选召回中", currentEpisode.EpisodeNumber), basePercent)
	candidates, err := analysis.BuildAudioCandidates(analysis.AudioCandidateInput{
		EpisodeNumber: currentEpisode.EpisodeNumber, Transcript: currentTranscript, Audio: episodeAudio,
		MediaDurationSec: duration,
		Pauses:           episodeAudio.Pauses, Overlaps: episodeAudio.Overlaps, SoundEvents: episodeAudio.SoundEvents,
		Diagnostics: func(diagnostic domain.Diagnostic) {
			result.Warnings = append(result.Warnings, fmt.Sprintf("第 %d 集：%s：%s", currentEpisode.EpisodeNumber, diagnostic.Code, diagnostic.Message))
		},
	}, analysis.AudioCandidateOptions{
		Analysis: options.Analysis, CandidateWorkers: options.CandidateWorkers,
		MaxCandidatesPerEpisode: options.MaxCandidatesPerEpisode,
		LocalVisionAvailable:    options.LocalVisionAvailable,
	})
	if err != nil {
		return fail(err)
	}
	return audioTextEpisode{
		duration: duration, transcript: currentTranscript, audio: episodeAudio, candidates: candidates,
	}, false
}

func audioCandidateSegments(candidates []analysis.AudioCandidate) []domain.CandidateSegment {
	segments := make([]domain.CandidateSegment, len(candidates))
	for index, candidate := range candidates {
		segments[index] = candidate.Segment
	}
	return segments
}

func evaluateAudioTextCandidates(ctx context.Context, currentEpisode domain.Episode, episodeDir string, currentTranscript domain.Transcript, candidates []analysis.AudioCandidate, episodeAudio audio.AudioAnalysis, duration float64, options Options, dependencies Dependencies, onCandidateComplete func()) []candidateResult {
	results := make([]candidateResult, len(candidates))
	jobs := make(chan int, len(candidates))
	for index := range candidates {
		jobs <- index
	}
	close(jobs)
	workers := options.CandidateWorkers
	if workers > len(candidates) {
		workers = len(candidates)
	}
	var wait sync.WaitGroup
	wait.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wait.Done()
			for index := range jobs {
				if ctx.Err() != nil {
					return
				}
				results[index] = evaluateAudioTextCandidate(ctx, currentEpisode, episodeDir, currentTranscript, candidates[index], episodeAudio, duration, index, options, dependencies)
				if onCandidateComplete != nil {
					onCandidateComplete()
				}
			}
		}()
	}
	wait.Wait()
	return results
}

func candidateScoringFailureCode(err error) string {
	code := ""
	var classified *scoring.Error
	if errors.As(err, &classified) && classified != nil {
		code = classified.Code
	}
	var center interface{ FailureCode() string }
	if errors.As(err, &center) {
		code = center.FailureCode()
	}
	switch code {
	case scoring.CodeConfigInvalid, scoring.CodeRequestInvalid, scoring.CodeUnauthorized,
		scoring.CodeQuotaExceeded, scoring.CodeProviderTimeout, scoring.CodeProviderUnavailable,
		scoring.CodeResponseInvalid, scoring.CodeCanceled, scoring.CodeAudioAnalysisFailed,
		scoring.CodeTranscriptFailed, scoring.CodeLocalModelConfigInvalid, scoring.CodeLocalEndpointRejected,
		scoring.CodeLocalSecretUnavailable, scoring.CodeLocalModelUnavailable, scoring.CodeAudioFeaturesInvalid,
		scoring.CodeAnalysisChainInvalid, scoring.CodeAmbiguousExecution, scoring.CodeLocalVisionFailed,
		"center_model_incompatible", "center_binding_stale", "center_component_missing",
		"center_protocol_unsupported", "center_whisper_failed", "center_llama_load_failed",
		"center_llama_inference_failed", "center_result_invalid", "center_request_invalid",
		"center_runtime_busy", "center_spool_full", "center_executor_failed", "center_job_cancelled",
		"center_session_expired", "center_closed", "center_job_timeout", "center_queue_timeout":
		return code
	}
	if errors.Is(err, context.Canceled) {
		return scoring.CodeCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return scoring.CodeProviderTimeout
	}
	return scoring.CodeProviderUnavailable
}

func evaluateAudioTextCandidate(ctx context.Context, currentEpisode domain.Episode, episodeDir string, currentTranscript domain.Transcript, candidate analysis.AudioCandidate, episodeAudio audio.AudioAnalysis, duration float64, candidateIndex int, options Options, dependencies Dependencies) candidateResult {
	diagnostics := []string{}
	evaluation := domain.CandidateEvaluation{Highlights: []domain.HighlightSegment{}, Decisions: []domain.EventDecision{}}
	warn := func(message string) { diagnostics = append(diagnostics, message) }
	finish := func() candidateResult {
		if hasExportDurationPlan(options) {
			ensureExportRejection(&evaluation, &diagnostics)
		}
		return candidateResult{evaluation: evaluation, diagnostics: diagnostics}
	}

	if hasExportDurationPlan(options) && (candidate.Segment.StartSec < episodeAudio.Coverage.StartSec || candidate.Segment.EndSec > episodeAudio.Coverage.EndSec) {
		decision := domain.EventDecision{}
		rejectExportDuration(&decision, &diagnostics, fmt.Sprintf("候选窗口 [%.1f-%.1fs] 超出已分析覆盖 [%.1f-%.1fs]", candidate.Segment.StartSec, candidate.Segment.EndSec, episodeAudio.Coverage.StartSec, episodeAudio.Coverage.EndSec))
		evaluation.Decisions = append(evaluation.Decisions, decision)
		return finish()
	}
	if candidate.VisualOnly {
		return evaluateLocalVisionOnlyCandidate(ctx, currentEpisode, episodeDir, currentTranscript, candidate, episodeAudio, candidateIndex, options, dependencies)
	}
	if len(candidate.EligibleUnits) == 0 {
		warn(scoring.CodeLocalVisionFailed + "：候选没有可靠对白语句，未导出该候选")
		evaluation.Failure = "local_vision_unavailable"
		return finish()
	}
	projectionWindow := domain.AudioInterval{
		StartSec: math.Max(0, candidate.Segment.StartSec-options.Analysis.MaxContextExpansionSec),
		EndSec:   math.Min(math.Min(duration, episodeAudio.DurationSec), candidate.Segment.EndSec+options.Analysis.MaxContextExpansionSec),
	}
	if hasExportDurationPlan(options) {
		projectionWindow.StartSec = math.Max(projectionWindow.StartSec, episodeAudio.Coverage.StartSec)
		projectionWindow.EndSec = math.Min(projectionWindow.EndSec, episodeAudio.Coverage.EndSec)
	}
	failureDiagnostic := func(stage, code string) *domain.CandidateFailureDiagnostic {
		diagnostic := &domain.CandidateFailureDiagnostic{
			Stage: stage, Code: code, WindowStartSec: projectionWindow.StartSec, WindowEndSec: projectionWindow.EndSec,
			CoverageStartSec: episodeAudio.Coverage.StartSec, CoverageEndSec: episodeAudio.Coverage.EndSec,
			EligibleUnits: len(candidate.EligibleUnits), ContextUnits: len(candidate.ContextUnits),
		}
		for _, unit := range candidate.EligibleUnits {
			if unit.StartSec < projectionWindow.StartSec || unit.EndSec > projectionWindow.EndSec {
				diagnostic.EligibleOutsideWindow++
			}
		}
		for _, unit := range candidate.ContextUnits {
			if unit.StartSec < projectionWindow.StartSec || unit.EndSec > projectionWindow.EndSec {
				diagnostic.ContextOutsideWindow++
			}
		}
		return diagnostic
	}
	projection, err := analysis.ProjectCandidateAudioFeaturesWithRequest(analysis.AudioProjectionRequest{
		Episode: episodeAudio, Candidate: candidate.Segment, Window: projectionWindow,
		EligibleUnits: candidate.EligibleUnits, ContextUnits: candidate.ContextUnits, TextSource: currentTranscript.Source,
	})
	if err != nil {
		warn(scoring.CodeAudioFeaturesInvalid + "：候选音频特征无效，未调用模型")
		evaluation.Failure = "audio_features_invalid"
		evaluation.FailureDiagnostic = failureDiagnostic("audio_projection", scoring.CodeAudioFeaturesInvalid)
		return finish()
	}
	for _, diagnostic := range projection.Diagnostics {
		warn(diagnostic.Code + "：" + diagnostic.Message)
	}
	features := projection.Features
	minHighlight := options.MinHighlightScore
	minCompleteness := options.MinCompletenessScore
	if options.AnalysisChain == domain.AnalysisChainAudioTextV1 {
		minHighlight = math.Max(minHighlight, scoring.DefaultMinHighlightScore)
		minCompleteness = math.Max(minCompleteness, scoring.DefaultMinCompletenessScore)
	}
	request := scoring.CandidateInput{
		TaskID: options.TaskID, RequestID: fmt.Sprintf("%s-E%03d-C%04d", options.TaskID, candidate.Segment.EpisodeNumber, candidateIndex),
		AnalysisChain: options.AnalysisChain, AudioFeatures: &features,
		EpisodeNumber: candidate.Segment.EpisodeNumber, CandidateIndex: candidateIndex,
		StartSec: candidate.Segment.StartSec, EndSec: candidate.Segment.EndSec,
		SourceSignals:     append([]string(nil), candidate.Segment.SourceSignals...),
		EligibleUnits:     append([]domain.SpeechUnit(nil), candidate.EligibleUnits...),
		ContextUnits:      append([]domain.SpeechUnit(nil), candidate.ContextUnits...),
		MinHighlightScore: minHighlight, MinCompletenessScore: minCompleteness,
	}
	if err := request.ValidateAnalysisInput(); err != nil {
		warn(scoring.CodeRequestInvalid + "：候选评分请求无效，未调用模型")
		evaluation.Failure = "invalid_scoring_request"
		evaluation.FailureDiagnostic = failureDiagnostic("scoring_request", scoring.CodeRequestInvalid)
		return finish()
	}
	events, err := dependencies.Scorer.ScoreEvents(ctx, request)
	if err != nil {
		code := candidateScoringFailureCode(err)
		warn(fmt.Sprintf("AI 精评失败（%s），未导出该候选", code))
		evaluation.Failure = "ai_error"
		evaluation.FailureDiagnostic = failureDiagnostic("scoring", code)
		return finish()
	}
	var visualEvents []*scoring.RawEvent
	visualReviewValid := false
	if options.LocalVisionAvailable {
		visualEvents, visualReviewValid = reviewLocalVisionCandidate(ctx, currentEpisode, episodeDir, candidate, candidateIndex, options, dependencies, false)
		if !visualReviewValid {
			if options.RequireLocalVision {
				warn(scoring.CodeLocalVisionFailed + "：本地视觉审核失败，未导出该候选")
				evaluation.Failure = "local_vision_failed"
				return finish()
			}
			warn(scoring.CodeLocalVisionFailed + "：本地视觉补充失败，保留已独立通过文本审核的事件")
		}
	}

	units := audioTextUnitTimeline(candidate.EligibleUnits, candidate.ContextUnits)
	for index, event := range events {
		eventIndex := index + 1
		if event == nil {
			evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{EventIndex: eventIndex, Outcome: "invalid_event", Reason: "AI 事件结构无效"})
			warn("AI 返回的一个事件结构无效，已跳过该事件")
			continue
		}
		if err := scoring.ValidateEvent(event); err != nil {
			evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{EventIndex: eventIndex, Outcome: "invalid_event", Reason: "AI 事件字段无效"})
			warn("AI 返回的一个事件字段无效，已跳过该事件")
			continue
		}
		evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{
			EventIndex: eventIndex, Outcome: "accepted", Reason: event.Reason,
			Title: audioTextStringPointer(event.Title), HighlightScore: audioTextFloatPointer(event.HighlightScore),
			CompletenessScore: audioTextFloatPointer(event.CompletenessScore), StartUnitID: event.StartUnitID, EndUnitID: event.EndUnitID,
		})
		current := &evaluation.Decisions[len(evaluation.Decisions)-1]
		if !event.IncludeInCompilation {
			current.Outcome = "ai_excluded"
			continue
		}
		// Threshold-rejected events still resolve to safe ranges below and are
		// kept as per-episode guarantee fallbacks instead of being discarded.
		fallbackOutcome := ""
		fallbackGap := 0.0
		switch {
		case event.HighlightScore < minHighlight:
			fallbackOutcome, fallbackGap = "low_score", minHighlight-event.HighlightScore
		case event.CompletenessScore < minCompleteness:
			fallbackOutcome, fallbackGap = "incomplete", minCompleteness-event.CompletenessScore
		}
		if event.StartUnitID == nil || event.EndUnitID == nil {
			current.Outcome, current.Reason = "boundary_error", "对白事件必须选择语句 ID"
			warn(current.Reason)
			continue
		}
		start, end, err := analysis.ResolveAudioTextDialogueRange(units, candidate.EligibleUnits, *event.StartUnitID, *event.EndUnitID, &features, duration, options.Analysis)
		if err == nil {
			if !hasExportDurationPlan(options) {
				start = math.Max(0, math.Max(start, candidate.Segment.StartSec-options.Analysis.MaxContextExpansionSec))
				end = math.Min(duration, math.Min(end, candidate.Segment.EndSec+options.Analysis.MaxContextExpansionSec))
			}
			if !domain.ValidRange(start, end) || end-start > options.Analysis.MaxEventDurationSec {
				err = fmt.Errorf("候选外扩后的切点无效")
			}
		}
		if err != nil {
			if hasExportDurationPlan(options) {
				rejectExportDuration(current, &diagnostics, err.Error())
			} else {
				current.Outcome, current.Reason = "boundary_error", err.Error()
				warn(err.Error())
			}
			continue
		}
		finalScore := event.HighlightScore
		if visualReviewValid {
			if mergedScore, ok := mergeLocalVisionScore(event, visualEvents, index); ok {
				finalScore = mergedScore
				current.HighlightScore = audioTextFloatPointer(finalScore)
			}
		}
		if finalScore < minHighlight {
			fallbackOutcome, fallbackGap = "low_score", minHighlight-finalScore
		}
		highlight := domain.HighlightSegment{
			EpisodeNumber: candidate.Segment.EpisodeNumber, StartSec: start, EndSec: end,
			Title: event.Title, FinalScore: finalScore, Reason: event.Reason, Tags: append([]string(nil), event.Tags...),
		}
		if err := highlight.Validate(); err != nil {
			current.Outcome, current.Reason = "invalid_event", "AI 事件字段无效"
			warn(current.Reason)
			continue
		}
		if hasExportDurationPlan(options) {
			var confirmed bool
			var detail string
			highlight, confirmed, detail = acceptExportDuration(ctx, currentEpisode, currentTranscript, candidate, episodeAudio, duration, candidateIndex, eventIndex, options, dependencies, highlight, features.Window)
			if !confirmed {
				rejectExportDuration(current, &diagnostics, detail)
				continue
			}
			current.HighlightScore = audioTextFloatPointer(highlight.FinalScore)
		}
		if fallbackOutcome != "" {
			current.Outcome = fallbackOutcome
			current.ScoreGap = audioTextFloatPointer(fallbackGap)
			evaluation.FallbackHighlights = append(evaluation.FallbackHighlights, highlight)
		} else {
			evaluation.Highlights = append(evaluation.Highlights, highlight)
		}
	}
	sort.SliceStable(evaluation.FallbackHighlights, func(i, j int) bool {
		return evaluation.FallbackHighlights[i].FinalScore > evaluation.FallbackHighlights[j].FinalScore
	})
	return finish()
}

func audioTextUnitTimeline(eligible, contextUnits []domain.SpeechUnit) []domain.SpeechUnit {
	units := make([]domain.SpeechUnit, 0, len(eligible)+len(contextUnits))
	units = append(units, eligible...)
	units = append(units, contextUnits...)
	sort.SliceStable(units, func(i, j int) bool {
		if units[i].StartSec != units[j].StartSec {
			return units[i].StartSec < units[j].StartSec
		}
		if units[i].EndSec != units[j].EndSec {
			return units[i].EndSec < units[j].EndSec
		}
		return units[i].ID < units[j].ID
	})
	return units
}

func audioTextStringPointer(value string) *string  { return &value }
func audioTextFloatPointer(value float64) *float64 { return &value }
