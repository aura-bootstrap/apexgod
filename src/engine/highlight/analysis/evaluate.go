package analysis

import (
	"context"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
)

const (
	DefaultMinHighlightScore    = 0.70
	DefaultMinCompletenessScore = 0.80
)

type EvaluationOptions struct {
	TaskID               string
	RequestID            string
	CandidateIndex       int
	MinHighlightScore    float64
	MinCompletenessScore float64
	VideoDurationSec     float64
	VisionEnabled        bool
	ContactSheetPath     string
	AnalysisChain        domain.AnalysisChain
	AudioFeatures        *domain.CandidateAudioFeatures
	Diagnostics          *[]string
}

func EvaluateCandidate(ctx context.Context, candidate domain.CandidateSegment, transcript domain.Transcript, scorer scoring.Scorer, options EvaluationOptions) domain.CandidateEvaluation {
	return EvaluateCandidateWithOptions(ctx, candidate, transcript, scorer, options, Options{})
}

// EvaluateCandidateWithOptions applies analysis options throughout statement
// grouping, safe selection, boundary resolution, and final duration checks.
func EvaluateCandidateWithOptions(ctx context.Context, candidate domain.CandidateSegment, transcript domain.Transcript, scorer scoring.Scorer, options EvaluationOptions, analysisOptions Options) domain.CandidateEvaluation {
	evaluation := domain.CandidateEvaluation{Highlights: []domain.HighlightSegment{}, Decisions: []domain.EventDecision{}}
	warn := func(message string) {
		if options.Diagnostics != nil {
			*options.Diagnostics = append(*options.Diagnostics, message)
		}
	}
	resolvedOptions, err := validatedOptions(analysisOptions)
	if err != nil {
		warn("高光分析参数无效")
		evaluation.Failure = "invalid_options"
		return evaluation
	}
	analysisOptions = resolvedOptions
	if scorer == nil {
		warn("AI 未配置，未导出未经审核的候选")
		evaluation.Failure = "ai_unavailable"
		return evaluation
	}
	minHighlight := options.MinHighlightScore
	minCompleteness := options.MinCompletenessScore
	if options.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 && minHighlight == 0 && minCompleteness == 0 {
		minHighlight, minCompleteness = DefaultMinHighlightScore, DefaultMinCompletenessScore
	}
	audioText := domain.IsAudioTextAnalysis(options.AnalysisChain)
	if options.AnalysisChain == domain.AnalysisChainAudioTextV1 {
		minHighlight = math.Max(minHighlight, scoring.DefaultMinHighlightScore)
		minCompleteness = math.Max(minCompleteness, scoring.DefaultMinCompletenessScore)
	}
	units := BuildSpeechUnitsWithOptions(transcript, analysisOptions)
	duration := options.VideoDurationSec
	if duration == 0 {
		duration = candidate.EndSec
		for _, unit := range units {
			duration = math.Max(duration, unit.EndSec)
		}
	}
	allowed := EligibleUnitsWithOptions(units, candidate, duration, analysisOptions)
	sheet := ""
	if !audioText {
		sheet = validContactSheet(options.ContactSheetPath)
	}
	visualOnly := !audioText && len(transcript.Items) == 0 && transcript.ConfirmedNoSpeech &&
		transcript.NoSpeechEvidence != nil && transcript.NoSpeechEvidence.Reliable &&
		IsASRSource(transcript.Source) && sheet != "" && options.VisionEnabled
	if len(allowed) == 0 && !visualOnly {
		warn("缺少可安全裁剪的完整语句；转写失败或空字幕不能作为无对白依据")
		evaluation.Failure = "missing_transcript"
		return evaluation
	}
	contextUnits := ContextUnits(units, candidate)
	transcriptText := "VAD 确认整集无语音，按纯视觉模式评估。"
	if len(allowed) > 0 {
		transcriptText = "可选语句（ID、源视频秒数、原文）：\n" + unitLines(allowed)
	}
	request := scoring.CandidateInput{
		TaskID: options.TaskID, RequestID: options.RequestID, CandidateIndex: options.CandidateIndex,
		EpisodeNumber: candidate.EpisodeNumber, StartSec: candidate.StartSec, EndSec: candidate.EndSec,
		SourceSignals: append([]string(nil), candidate.SourceSignals...), EligibleUnits: allowed, ContextUnits: contextUnits,
		MinHighlightScore: minHighlight, MinCompletenessScore: minCompleteness,
	}
	if audioText {
		request.AnalysisChain = options.AnalysisChain
		request.AudioFeatures = options.AudioFeatures
		// Preserve a forbidden local path only so the scorer can reject it. This
		// branch deliberately never stats or reads it.
		request.ContactSheetPath = options.ContactSheetPath
	} else {
		request.Transcript = transcriptText
		request.Context = "带时间的前后文（仅供理解）：\n" + unitLines(contextUnits)
		request.AudioSummary = "语音来源：" + transcript.Source + "；未测量音量、情绪或说话人，不得推断已有这些特征。"
		request.ShotSummary = "候选由镜头/重叠窗口召回，拼版是等间隔采样而非连续视频。"
		request.ContactSheetPath = sheet
	}
	events, err := scorer.ScoreEvents(ctx, request)
	if err != nil {
		warn(fmt.Sprintf("AI 精评失败（%T），未导出该候选", err))
		evaluation.Failure = "ai_error"
		return evaluation
	}

	for index, event := range events {
		eventIndex := index + 1
		if event == nil {
			evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{
				EventIndex: eventIndex, Outcome: "invalid_event", Reason: "AI 事件结构无效",
			})
			warn("AI 返回的一个事件结构无效，已跳过该事件")
			continue
		}
		if err := scoring.ValidateEvent(event); err != nil {
			evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{
				EventIndex: eventIndex, Outcome: "invalid_event", Reason: "AI 事件字段无效",
			})
			warn("AI 返回的一个事件字段无效，已跳过该事件")
			continue
		}
		decision := domain.EventDecision{
			EventIndex: eventIndex, Outcome: "accepted", Reason: event.Reason,
			Title: stringPointer(event.Title), HighlightScore: floatPointer(event.HighlightScore),
			CompletenessScore: floatPointer(event.CompletenessScore),
			StartUnitID:       event.StartUnitID, EndUnitID: event.EndUnitID,
		}
		evaluation.Decisions = append(evaluation.Decisions, decision)
		current := &evaluation.Decisions[len(evaluation.Decisions)-1]
		if !event.IncludeInCompilation {
			current.Outcome = "ai_excluded"
			continue
		}
		fallbackOutcome := ""
		fallbackGap := 0.0
		switch {
		case event.HighlightScore < minHighlight:
			fallbackOutcome, fallbackGap = "low_score", minHighlight-event.HighlightScore
		case event.CompletenessScore < minCompleteness:
			fallbackOutcome, fallbackGap = "incomplete", minCompleteness-event.CompletenessScore
		}

		var start, end float64
		err = nil
		if len(allowed) > 0 {
			if event.StartUnitID == nil || event.EndUnitID == nil {
				current.Outcome, current.Reason = "boundary_error", "对白事件必须选择语句 ID"
				warn(current.Reason)
				continue
			}
			if audioText {
				start, end, err = ResolveAudioTextDialogueRange(units, allowed, *event.StartUnitID, *event.EndUnitID, options.AudioFeatures, duration, analysisOptions)
			} else {
				start, end, err = ResolveDialogueRangeWithOptions(units, allowed, *event.StartUnitID, *event.EndUnitID, duration, analysisOptions)
			}
			if err == nil {
				start = math.Max(0, math.Max(start, candidate.StartSec-analysisOptions.MaxContextExpansionSec))
				end = math.Min(duration, math.Min(end, candidate.EndSec+analysisOptions.MaxContextExpansionSec))
				if !domain.ValidRange(start, end) || end-start > analysisOptions.MaxEventDurationSec {
					err = fmt.Errorf("候选外扩后的切点无效")
				}
			}
		} else {
			if event.StartUnitID != nil || event.EndUnitID != nil {
				err = fmt.Errorf("纯视觉事件不得返回语句 ID")
			} else if event.RecommendedStartSec == nil || event.RecommendedEndSec == nil {
				err = fmt.Errorf("纯视觉事件缺少推荐起止秒数")
			} else {
				start, end = *event.RecommendedStartSec, *event.RecommendedEndSec
				upper := math.Min(candidate.EndSec, duration)
				if !domain.Finite(start) || !domain.Finite(end) || !(candidate.StartSec <= start && start < end && end <= upper) {
					err = fmt.Errorf("纯视觉候选的推荐时间无效或越界")
				}
			}
		}
		if err == nil && (!domain.ValidRange(start, end) || end-start > analysisOptions.MaxEventDurationSec) {
			err = fmt.Errorf("高光范围无效或超过 %g 秒", analysisOptions.MaxEventDurationSec)
		}
		if err != nil {
			current.Outcome, current.Reason = "boundary_error", err.Error()
			warn(err.Error())
			continue
		}
		highlight := domain.HighlightSegment{
			EpisodeNumber: candidate.EpisodeNumber, StartSec: start, EndSec: end,
			Title: event.Title, FinalScore: event.HighlightScore,
			Reason: event.Reason, Tags: append([]string(nil), event.Tags...),
		}
		if err := highlight.Validate(); err != nil {
			current.Outcome, current.Reason = "invalid_event", "AI 事件字段无效"
			warn(current.Reason)
			continue
		}
		if fallbackOutcome != "" {
			current.Outcome = fallbackOutcome
			current.ScoreGap = floatPointer(fallbackGap)
			evaluation.FallbackHighlights = append(evaluation.FallbackHighlights, highlight)
		} else {
			evaluation.Highlights = append(evaluation.Highlights, highlight)
		}
	}
	sort.SliceStable(evaluation.FallbackHighlights, func(i, j int) bool {
		return evaluation.FallbackHighlights[i].FinalScore > evaluation.FallbackHighlights[j].FinalScore
	})
	return evaluation
}

func validContactSheet(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return ""
	}
	return path
}

func unitLines(units []domain.SpeechUnit) string {
	lines := make([]string, 0, len(units))
	for _, unit := range units {
		lines = append(lines, unit.Line())
	}
	return strings.Join(lines, "\n")
}

func stringPointer(value string) *string  { return &value }
func floatPointer(value float64) *float64 { return &value }
