package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/duration"
	"fengshen-slicer/engine/highlight/scoring"
)

func hasExportDurationPlan(o Options) bool {
	return o.ExportDurationSec > 0 || o.ExportMinDurationSec > 0 || o.ExportMaxDurationSec > 0
}

func validateExportOptions(o Options) error {
	variable := o.ExportMinDurationSec != 0 || o.ExportMaxDurationSec != 0
	invalidFPS := o.ExportFPS.Num <= 0 || o.ExportFPS.Den <= 0
	if o.ExportDurationSec < 0 || o.ExportDurationSec > 600 || (o.ExportDurationSec > 0 && invalidFPS) {
		return fmt.Errorf("%w: fixed export requires 1..600 seconds and positive output fps", duration.ErrInvalidInput)
	}
	if variable && (o.ExportDurationSec != 0 || o.ExportMinDurationSec < 3 || o.ExportMinDurationSec > o.ExportMaxDurationSec || o.ExportMaxDurationSec > 900 || invalidFPS) {
		return fmt.Errorf("%w: variable export requires 3..900 second bounds and positive output fps", duration.ErrInvalidInput)
	}
	if (o.ExportDurationSec > 0 || variable) && !domain.IsAudioTextAnalysis(o.AnalysisChain) {
		return fmt.Errorf("%w: export planning requires audio-text evidence", duration.ErrInvalidInput)
	}
	return nil
}

// Coverage is additionally bounded by the committed transcript prefix on stream submissions.
func exportCoveredAudio(a audio.AudioAnalysis, through float64) audio.AudioAnalysis {
	a.Coverage.EndSec = math.Min(a.Coverage.EndSec, through)
	return a
}

func planExportDuration(h domain.HighlightSegment, scored domain.AudioInterval, tr domain.Transcript, a audio.AudioAnalysis, mediaDuration float64, o Options) ([]duration.Candidate, []domain.SpeechUnit, string, error) {
	fail := func(why string) ([]duration.Candidate, []domain.SpeechUnit, string, error) {
		return nil, nil, why, duration.ErrUnachievable
	}
	coverage := a.Coverage
	if err := validateExportOptions(o); err != nil {
		return fail("导出参数无效：" + err.Error())
	}
	if tr.Validate() != nil {
		return fail("转写证据无效")
	}
	if a.EpisodeNumber != h.EpisodeNumber {
		return fail("音频分析与事件集数不一致")
	}
	if !a.VAD.Reliable || a.VAD.Validate() != nil {
		return fail("VAD 证据不可靠")
	}
	if !coverage.Complete {
		return fail(fmt.Sprintf("音频分析覆盖不完整 [%.1f-%.1fs]", coverage.StartSec, coverage.EndSec))
	}
	if !domain.Finite(mediaDuration) || !domain.Finite(a.DurationSec) {
		return fail("媒体或音频时长无效")
	}
	if !domain.ValidRange(coverage.StartSec, coverage.EndSec) || coverage.EndSec > a.DurationSec {
		return fail(fmt.Sprintf("覆盖区间无效 [%.1f-%.1fs]（音频时长 %.1fs）", coverage.StartSec, coverage.EndSec, a.DurationSec))
	}
	if drift := math.Abs(a.DurationSec - mediaDuration); drift > audio.DefaultMaxTimelineDriftSec {
		return fail(fmt.Sprintf("音轨与容器时长漂移 %.3fs 超过上限 %.3fs", drift, audio.DefaultMaxTimelineDriftSec))
	}
	if h.StartSec < coverage.StartSec || h.EndSec > coverage.EndSec {
		return fail(fmt.Sprintf("事件 [%.1f-%.1fs] 超出已分析覆盖 [%.1f-%.1fs]", h.StartSec, h.EndSec, coverage.StartSec, coverage.EndSec))
	}
	id := fmt.Sprintf("E%d", h.EpisodeNumber)
	interval := func(start, end float64) duration.Interval {
		return duration.Interval{EpisodeID: id, Start: start, End: end}
	}
	episodeEnd := math.Min(mediaDuration, a.DurationSec)
	// 词/句时间戳按音频时长标注,尾巴常比视频时长多出毫秒级;不裁剪会让 Plan
	// 判整集证据越界,从而否掉本集每一个候选(与分数无关)。裁剪只削掉集外部分,
	// 集内的否决区间一寸不减,因此不放宽任何切点许可。
	evidence := func(start, end float64) (duration.Interval, bool) {
		lo, hi := math.Max(start, 0), math.Min(end, episodeEnd)
		return interval(lo, hi), hi > lo
	}
	request := duration.Request{Episode: interval(0, episodeEnd), ScoredWindow: interval(scored.StartSec, scored.EndSec),
		Events: []duration.Event{{Interval: interval(h.StartSec, h.EndSec), Verified: true}}, TargetSeconds: o.ExportDurationSec,
		MinSeconds: o.ExportMinDurationSec, MaxSeconds: o.ExportMaxDurationSec, FPS: o.ExportFPS}
	// Only measured silence/pauses confer cut permission. Never manufacture source edges.
	for _, group := range [][]domain.AudioInterval{a.Silence, a.Pauses} {
		for _, cut := range group {
			if cut.Validate() != nil || cut.EndSec > a.DurationSec {
				return fail("静音/停顿切点证据无效")
			}
			start, end := math.Max(cut.StartSec, coverage.StartSec), math.Min(math.Min(cut.EndSec, coverage.EndSec), episodeEnd)
			if start <= end {
				request.SafeCuts = append(request.SafeCuts, interval(start, end))
			}
		}
	}
	units := analysis.BuildSpeechUnitsWithPauses(tr, a.Pauses, o.Analysis)
	for _, u := range units {
		if v, ok := evidence(u.StartSec, u.EndSec); ok {
			request.Sentences = append(request.Sentences, v)
		}
	}
	// Keep raw word envelopes too: an unreliable/crossing word must not disappear during grouping.
	for _, item := range tr.Items {
		for _, w := range item.Words {
			if v, ok := evidence(w.StartSec, w.EndSec); ok {
				request.Words = append(request.Words, v)
			}
		}
	}
	for _, overlap := range a.Overlaps {
		if overlap.Validate() != nil {
			return fail("重叠说话证据无效")
		}
		if v, ok := evidence(overlap.StartSec, overlap.EndSec); ok {
			request.Words = append(request.Words, v)
		}
	}
	proposals, err := duration.Plan(request)
	if err != nil {
		return fail(exportPlanDetail(err, h, o, len(request.SafeCuts)))
	}
	return proposals, units, "", nil
}

func exportBoundsText(o Options) string {
	if o.ExportDurationSec > 0 {
		return fmt.Sprintf("固定 %ds", o.ExportDurationSec)
	}
	return fmt.Sprintf("%d-%ds", o.ExportMinDurationSec, o.ExportMaxDurationSec)
}

// exportPlanDetail 把规划器的拒绝翻译成带参数数值的说明,供文件日志调参。
func exportPlanDetail(err error, h domain.HighlightSegment, o Options, safeCuts int) string {
	span := h.EndSec - h.StartSec
	bounds := exportBoundsText(o)
	msg := err.Error()
	switch {
	case errors.Is(err, duration.ErrInvalidInput):
		return "规划输入无效：" + msg
	case strings.Contains(msg, "complete event span exceeds maximum duration"):
		return fmt.Sprintf("事件跨度 %.1fs 超过成片时长上限（%s）", span, bounds)
	case strings.Contains(msg, "no evidenced legal frame-aligned cuts"):
		return fmt.Sprintf("静音/停顿切点（%d 段）全部被语句/词区间否决，无合法切点", safeCuts)
	case strings.Contains(msg, "verified complete event evidence required"):
		return "缺少已验证的完整事件证据"
	default:
		return fmt.Sprintf("成片时长 %s 内找不到两端均为合法切点且完整保住事件 [%.1f-%.1fs]（跨度 %.1fs）的区间；可用切点 %d 段", bounds, h.StartSec, h.EndSec, span, safeCuts)
	}
}

func exportProposalInput(p duration.Candidate, units []domain.SpeechUnit, original analysis.AudioCandidate, tr domain.Transcript, a audio.AudioAnalysis, o Options, candidateIndex int, suffix string) (analysis.AudioCandidate, scoring.CandidateInput, string, error) {
	c := analysis.AudioCandidate{Segment: original.Segment, VisualOnly: original.VisualOnly}
	c.Segment.StartSec, c.Segment.EndSec = p.StartSeconds, p.EndSeconds
	window := domain.AudioInterval{StartSec: math.Max(a.Coverage.StartSec, p.StartSeconds-o.Analysis.MaxContextExpansionSec), EndSec: math.Min(a.Coverage.EndSec, p.EndSeconds+o.Analysis.MaxContextExpansionSec)}
	if p.StartSeconds < a.Coverage.StartSec || p.EndSeconds > a.Coverage.EndSec {
		return c, scoring.CandidateInput{}, fmt.Sprintf("提案 [%.1f-%.1fs] 超出已分析覆盖 [%.1f-%.1fs]", p.StartSeconds, p.EndSeconds, a.Coverage.StartSec, a.Coverage.EndSec), duration.ErrUnachievable
	}
	for _, u := range units {
		if u.EndSec > p.StartSeconds && u.StartSec < p.EndSeconds {
			if u.StartSec < p.StartSeconds || u.EndSec > p.EndSeconds || analysis.ValidateAudioTextSpeechUnit(u, tr.Source, a.DurationSec, o.Analysis) != nil {
				return c, scoring.CandidateInput{}, fmt.Sprintf("提案 [%.1f-%.1fs] 切断语句或语句证据无效", p.StartSeconds, p.EndSeconds), duration.ErrUnachievable
			}
			c.EligibleUnits = append(c.EligibleUnits, u)
		} else if u.StartSec >= window.StartSec && u.EndSec <= window.EndSec {
			c.ContextUnits = append(c.ContextUnits, u)
		}
	}
	projection, err := analysis.ProjectCandidateAudioFeaturesWithRequest(analysis.AudioProjectionRequest{Episode: a, Candidate: c.Segment, Window: window, EligibleUnits: c.EligibleUnits, ContextUnits: c.ContextUnits, TextSource: tr.Source})
	if err != nil {
		return c, scoring.CandidateInput{}, "提案音频特征投影失败：" + err.Error(), err
	}
	minHighlight, minCompleteness := o.MinHighlightScore, o.MinCompletenessScore
	if o.AnalysisChain == domain.AnalysisChainAudioTextV1 {
		minHighlight = math.Max(minHighlight, scoring.DefaultMinHighlightScore)
		minCompleteness = math.Max(minCompleteness, scoring.DefaultMinCompletenessScore)
	}
	r := scoring.CandidateInput{TaskID: o.TaskID, RequestID: fmt.Sprintf("%s-E%03d-C%04d-%s", o.TaskID, c.Segment.EpisodeNumber, candidateIndex, suffix), AnalysisChain: o.AnalysisChain,
		EpisodeNumber: c.Segment.EpisodeNumber, CandidateIndex: candidateIndex, StartSec: p.StartSeconds, EndSec: p.EndSeconds, SourceSignals: append([]string(nil), c.Segment.SourceSignals...),
		EligibleUnits: c.EligibleUnits, ContextUnits: c.ContextUnits, AudioFeatures: &projection.Features, MinHighlightScore: minHighlight, MinCompletenessScore: minCompleteness}
	return c, r, "", nil
}

func acceptExportDuration(ctx context.Context, ep domain.Episode, tr domain.Transcript, c analysis.AudioCandidate, a audio.AudioAnalysis, mediaDuration float64, index, eventIndex int, o Options, d Dependencies, h domain.HighlightSegment, scored domain.AudioInterval) (domain.HighlightSegment, bool, string) {
	proposals, units, planDetail, err := planExportDuration(h, scored, tr, a, mediaDuration, o)
	if err != nil {
		return h, false, planDetail
	}
	reasons := make([]string, 0, len(proposals))
	for proposalIndex, p := range proposals {
		if ctx.Err() != nil {
			return h, false, "任务已取消"
		}
		p, evidence, aligned := alignExportSource(ctx, ep, p, h, units, tr, a, d)
		if !aligned {
			reasons = append(reasons, fmt.Sprintf("提案%d [%.1f-%.1fs] 源帧上找不到合法切点对", proposalIndex+1, p.StartSeconds, p.EndSeconds))
			continue
		}
		suffix := fmt.Sprintf("X%03d-P%02d", eventIndex, proposalIndex)
		_, request, why, err := exportProposalInput(p, units, c, tr, a, o, index, suffix)
		if err != nil || request.ValidateAnalysisInput() != nil {
			if err == nil {
				why = "提案评分请求校验失败"
			}
			reasons = append(reasons, fmt.Sprintf("提案%d %s", proposalIndex+1, why))
			continue
		}
		if c.VisualOnly && (len(tr.Items) != 0 || !tr.ConfirmedNoSpeech || !tr.NoSpeechEvidence.ConfirmsNoSpeech() || !a.NoSpeechEvidence.ConfirmsNoSpeech()) {
			reasons = append(reasons, fmt.Sprintf("提案%d 纯视觉候选存在语音证据", proposalIndex+1))
			continue
		}
		h.StartSec, h.EndSec = p.StartSeconds, p.EndSeconds
		h.SourceCut = evidence
		return h, true, ""
	}
	return h, false, strings.Join(reasons, "；")
}

func ensureExportRejection(evaluation *domain.CandidateEvaluation, diagnostics *[]string) {
	if len(evaluation.Highlights) != 0 {
		return
	}
	for _, decision := range evaluation.Decisions {
		if decision.Outcome == "highlight_export_unachievable" {
			return
		}
	}
	decision := domain.EventDecision{}
	rejectExportDuration(&decision, diagnostics, "")
	evaluation.Decisions = append(evaluation.Decisions, decision)
}

func rejectExportDuration(decision *domain.EventDecision, diagnostics *[]string, detail string) {
	decision.Outcome = "highlight_export_unachievable"
	decision.Reason = "highlight_export_unachievable: no safe duration proposal with complete evidence"
	*diagnostics = append(*diagnostics, decision.Reason)
	if detail != "" {
		decision.ExportDetail = &detail
		*diagnostics = append(*diagnostics, detail)
	}
}
