package pipeline

import (
	"context"
	"fmt"
	"math"
	"path/filepath"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring"
)

func reviewLocalVisionCandidate(ctx context.Context, currentEpisode domain.Episode, episodeDir string, candidate analysis.AudioCandidate, candidateIndex int, options Options, dependencies Dependencies, visualOnly bool) ([]*scoring.RawEvent, bool) {
	return reviewLocalVisionCandidateNamed(ctx, currentEpisode, episodeDir, candidate, candidateIndex, options, dependencies, visualOnly, "")
}

func reviewLocalVisionCandidateNamed(ctx context.Context, currentEpisode domain.Episode, episodeDir string, candidate analysis.AudioCandidate, candidateIndex int, options Options, dependencies Dependencies, visualOnly bool, suffix string) ([]*scoring.RawEvent, bool) {
	if !options.LocalVisionAvailable || dependencies.LocalVision == nil || ctx.Err() != nil {
		return nil, false
	}
	sheetPath := filepath.Join(episodeDir, fmt.Sprintf("candidate-%04d-local-vision.jpg", candidateIndex))
	requestID := fmt.Sprintf("%s-E%03d-C%04d-V", options.TaskID, candidate.Segment.EpisodeNumber, candidateIndex)
	if suffix != "" {
		sheetPath = filepath.Join(episodeDir, fmt.Sprintf("candidate-%04d-%s-local-vision.jpg", candidateIndex, suffix))
		requestID += "-" + suffix
	}
	if dependencies.Media == nil {
		return nil, false
	}
	if err := dependencies.Media.ContactSheet(ctx, media.SheetRequest{
		SourcePath: currentEpisode.VideoPath, OutputPath: sheetPath,
		StartSec: candidate.Segment.StartSec, EndSec: candidate.Segment.EndSec,
	}); err != nil || ctx.Err() != nil {
		return nil, false
	}
	minHighlight := math.Max(options.MinHighlightScore, scoring.DefaultMinHighlightScore)
	minCompleteness := math.Max(options.MinCompletenessScore, scoring.DefaultMinCompletenessScore)
	request := scoring.CandidateInput{
		TaskID: options.TaskID, RequestID: requestID,
		EpisodeNumber: candidate.Segment.EpisodeNumber, CandidateIndex: candidateIndex,
		StartSec: candidate.Segment.StartSec, EndSec: candidate.Segment.EndSec,
		SourceSignals:     append([]string(nil), candidate.Segment.SourceSignals...),
		EligibleUnits:     append([]domain.SpeechUnit(nil), candidate.EligibleUnits...),
		ContextUnits:      append([]domain.SpeechUnit(nil), candidate.ContextUnits...),
		ContactSheetPath:  sheetPath,
		MinHighlightScore: minHighlight, MinCompletenessScore: minCompleteness,
		AudioSummary: "仅补充视觉分数；不得改写对白完整性、语句 ID 或安全切点。",
		ShotSummary:  "本地视觉补充审核；拼版是等间隔采样而非连续视频。",
	}
	if visualOnly {
		request.Transcript = "VAD 确认整集无语音，按纯视觉模式评估。"
		request.AudioSummary = "VAD 确认整集无语音；不得编造对白、音量、情绪或说话人。"
	}
	events, err := dependencies.LocalVision.ScoreEvents(ctx, request)
	if err != nil || ctx.Err() != nil {
		return nil, false
	}
	if options.RequireLocalVision {
		for _, event := range events {
			if event == nil || scoring.ValidateEvent(event) != nil {
				return nil, false
			}
		}
	}
	return events, true
}

func mergeLocalVisionScore(textEvent *scoring.RawEvent, visualEvents []*scoring.RawEvent, eventIndex int) (float64, bool) {
	if textEvent == nil || eventIndex < 0 || eventIndex >= len(visualEvents) {
		return 0, false
	}
	visualEvent := visualEvents[eventIndex]
	if visualEvent == nil || scoring.ValidateEvent(visualEvent) != nil || !visualEvent.IncludeInCompilation ||
		textEvent.StartUnitID == nil || textEvent.EndUnitID == nil || visualEvent.StartUnitID == nil || visualEvent.EndUnitID == nil ||
		*textEvent.StartUnitID != *visualEvent.StartUnitID || *textEvent.EndUnitID != *visualEvent.EndUnitID {
		return 0, false
	}
	return 0.8*textEvent.HighlightScore + 0.2*visualEvent.VisualScore, true
}

func evaluateLocalVisionOnlyCandidate(ctx context.Context, currentEpisode domain.Episode, episodeDir string, currentTranscript domain.Transcript, candidate analysis.AudioCandidate, episodeAudio audio.AudioAnalysis, candidateIndex int, options Options, dependencies Dependencies) candidateResult {
	diagnostics := []string{}
	evaluation := domain.CandidateEvaluation{Highlights: []domain.HighlightSegment{}, Decisions: []domain.EventDecision{}}
	finish := func() candidateResult {
		if hasExportDurationPlan(options) {
			ensureExportRejection(&evaluation, &diagnostics)
		}
		return candidateResult{evaluation: evaluation, diagnostics: diagnostics}
	}
	fail := func(failure, message string) candidateResult {
		evaluation.Failure = failure
		diagnostics = append(diagnostics, message)
		return finish()
	}
	if !options.LocalVisionAvailable || dependencies.LocalVision == nil {
		return fail("local_vision_unavailable", scoring.CodeLocalVisionFailed+"：未启用本地视觉，纯视觉候选不导出")
	}
	if len(currentTranscript.Items) != 0 || !currentTranscript.ConfirmedNoSpeech || !analysis.IsASRSource(currentTranscript.Source) ||
		!currentTranscript.NoSpeechEvidence.ConfirmsNoSpeech() || !episodeAudio.NoSpeechEvidence.ConfirmsNoSpeech() {
		return fail("local_vision_evidence_missing", scoring.CodeLocalVisionFailed+"：缺少可靠无语音证据，纯视觉候选不导出")
	}
	events, valid := reviewLocalVisionCandidate(ctx, currentEpisode, episodeDir, candidate, candidateIndex, options, dependencies, true)
	if !valid {
		return fail("local_vision_failed", scoring.CodeLocalVisionFailed+"：本地视觉审核失败，纯视觉候选不导出")
	}
	minHighlight := math.Max(options.MinHighlightScore, scoring.DefaultMinHighlightScore)
	minCompleteness := math.Max(options.MinCompletenessScore, scoring.DefaultMinCompletenessScore)
	for index, event := range events {
		eventIndex := index + 1
		if event == nil || scoring.ValidateEvent(event) != nil {
			evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{EventIndex: eventIndex, Outcome: "invalid_event", Reason: "本地视觉事件字段无效"})
			diagnostics = append(diagnostics, scoring.CodeLocalVisionFailed+"：本地视觉返回的一个事件无效，已跳过")
			continue
		}
		evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{
			EventIndex: eventIndex, Outcome: "accepted", Reason: event.Reason,
			Title: audioTextStringPointer(event.Title), HighlightScore: audioTextFloatPointer(event.HighlightScore),
			CompletenessScore: audioTextFloatPointer(event.CompletenessScore),
		})
		current := &evaluation.Decisions[len(evaluation.Decisions)-1]
		switch {
		case !event.IncludeInCompilation:
			current.Outcome = "ai_excluded"
			continue
		case event.HighlightScore < minHighlight:
			current.Outcome, current.ScoreGap = "low_score", audioTextFloatPointer(minHighlight-event.HighlightScore)
			continue
		case event.CompletenessScore < minCompleteness:
			current.Outcome, current.ScoreGap = "incomplete", audioTextFloatPointer(minCompleteness-event.CompletenessScore)
			continue
		}
		if event.StartUnitID != nil || event.EndUnitID != nil || event.RecommendedStartSec == nil || event.RecommendedEndSec == nil {
			current.Outcome, current.Reason = "boundary_error", "纯视觉事件必须只提供推荐起止秒数"
			diagnostics = append(diagnostics, current.Reason)
			continue
		}
		start, end := *event.RecommendedStartSec, *event.RecommendedEndSec
		upper := math.Min(candidate.Segment.EndSec, episodeAudio.DurationSec)
		if !domain.ValidRange(start, end) || candidate.Segment.StartSec > start || end > upper || end-start > options.Analysis.MaxEventDurationSec {
			current.Outcome, current.Reason = "boundary_error", "纯视觉候选的推荐时间无效或越界"
			diagnostics = append(diagnostics, current.Reason)
			continue
		}
		overlap := false
		for _, interval := range episodeAudio.Overlaps {
			if interval.StartSec < end && interval.EndSec > start {
				overlap = true
				break
			}
		}
		if overlap {
			current.Outcome, current.Reason = "boundary_error", "纯视觉推荐范围落入重叠说话保护区"
			diagnostics = append(diagnostics, current.Reason)
			continue
		}
		highlight := domain.HighlightSegment{
			EpisodeNumber: candidate.Segment.EpisodeNumber, StartSec: start, EndSec: end,
			Title: event.Title, FinalScore: event.HighlightScore, Reason: event.Reason, Tags: append([]string(nil), event.Tags...),
		}
		if err := highlight.Validate(); err != nil {
			current.Outcome, current.Reason = "invalid_event", "本地视觉事件字段无效"
			diagnostics = append(diagnostics, current.Reason)
			continue
		}
		if hasExportDurationPlan(options) {
			var confirmed bool
			var detail string
			highlight, confirmed, detail = acceptExportDuration(ctx, currentEpisode, currentTranscript, candidate, episodeAudio, episodeAudio.DurationSec, candidateIndex, eventIndex, options, dependencies, highlight, domain.AudioInterval{StartSec: candidate.Segment.StartSec, EndSec: candidate.Segment.EndSec})
			if !confirmed {
				rejectExportDuration(current, &diagnostics, detail)
				continue
			}
			current.HighlightScore = audioTextFloatPointer(highlight.FinalScore)
		}
		evaluation.Highlights = append(evaluation.Highlights, highlight)
	}
	return finish()
}
