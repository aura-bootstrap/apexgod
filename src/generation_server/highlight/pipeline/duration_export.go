package pipeline

import (
	"context"
	"fmt"
	"math"

	"fengshen-slicer/generation_server/highlight/analysis"
	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/duration"
	"fengshen-slicer/generation_server/highlight/scoring"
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
	if variable && (o.ExportDurationSec != 0 || o.ExportMinDurationSec < 3 || o.ExportMinDurationSec > o.ExportMaxDurationSec || o.ExportMaxDurationSec > 60 || invalidFPS) {
		return fmt.Errorf("%w: variable export requires 3..60 second bounds and positive output fps", duration.ErrInvalidInput)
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

func planExportDuration(h domain.HighlightSegment, scored domain.AudioInterval, tr domain.Transcript, a audio.AudioAnalysis, mediaDuration float64, o Options) ([]duration.Candidate, []domain.SpeechUnit, error) {
	fail := func() ([]duration.Candidate, []domain.SpeechUnit, error) { return nil, nil, duration.ErrUnachievable }
	coverage := a.Coverage
	if validateExportOptions(o) != nil || tr.Validate() != nil || a.EpisodeNumber != h.EpisodeNumber || !a.VAD.Reliable || a.VAD.Validate() != nil ||
		!coverage.Complete || !domain.Finite(mediaDuration) || !domain.Finite(a.DurationSec) ||
		!domain.ValidRange(coverage.StartSec, coverage.EndSec) || coverage.EndSec > a.DurationSec || math.Abs(a.DurationSec-mediaDuration) > audio.DefaultMaxTimelineDriftSec ||
		h.StartSec < coverage.StartSec || h.EndSec > coverage.EndSec {
		return fail()
	}
	id := fmt.Sprintf("E%d", h.EpisodeNumber)
	interval := func(start, end float64) duration.Interval {
		return duration.Interval{EpisodeID: id, Start: start, End: end}
	}
	request := duration.Request{Episode: interval(0, math.Min(mediaDuration, a.DurationSec)), ScoredWindow: interval(scored.StartSec, scored.EndSec),
		Events: []duration.Event{{Interval: interval(h.StartSec, h.EndSec), Verified: true}}, TargetSeconds: o.ExportDurationSec,
		MinSeconds: o.ExportMinDurationSec, MaxSeconds: o.ExportMaxDurationSec, FPS: o.ExportFPS}
	// Only measured silence/pauses confer cut permission. Never manufacture source edges.
	for _, group := range [][]domain.AudioInterval{a.Silence, a.Pauses} {
		for _, cut := range group {
			if cut.Validate() != nil || cut.EndSec > a.DurationSec {
				return fail()
			}
			start, end := math.Max(cut.StartSec, coverage.StartSec), math.Min(cut.EndSec, coverage.EndSec)
			if start <= end {
				request.SafeCuts = append(request.SafeCuts, interval(start, end))
			}
		}
	}
	units := analysis.BuildSpeechUnitsWithPauses(tr, a.Pauses, o.Analysis)
	for _, u := range units {
		request.Sentences = append(request.Sentences, interval(u.StartSec, u.EndSec))
	}
	// Keep raw word envelopes too: an unreliable/crossing word must not disappear during grouping.
	for _, item := range tr.Items {
		for _, w := range item.Words {
			request.Words = append(request.Words, interval(w.StartSec, w.EndSec))
		}
	}
	for _, overlap := range a.Overlaps {
		if overlap.Validate() != nil {
			return fail()
		}
		request.Words = append(request.Words, interval(overlap.StartSec, overlap.EndSec))
	}
	proposals, err := duration.Plan(request)
	if err != nil {
		return fail()
	}
	return proposals, units, nil
}

func exportProposalInput(p duration.Candidate, units []domain.SpeechUnit, original analysis.AudioCandidate, tr domain.Transcript, a audio.AudioAnalysis, o Options, candidateIndex int, suffix string) (analysis.AudioCandidate, scoring.CandidateInput, error) {
	c := analysis.AudioCandidate{Segment: original.Segment, VisualOnly: original.VisualOnly}
	c.Segment.StartSec, c.Segment.EndSec = p.StartSeconds, p.EndSeconds
	window := domain.AudioInterval{StartSec: math.Max(a.Coverage.StartSec, p.StartSeconds-o.Analysis.MaxContextExpansionSec), EndSec: math.Min(a.Coverage.EndSec, p.EndSeconds+o.Analysis.MaxContextExpansionSec)}
	if p.StartSeconds < a.Coverage.StartSec || p.EndSeconds > a.Coverage.EndSec {
		return c, scoring.CandidateInput{}, duration.ErrUnachievable
	}
	for _, u := range units {
		if u.EndSec > p.StartSeconds && u.StartSec < p.EndSeconds {
			if u.StartSec < p.StartSeconds || u.EndSec > p.EndSeconds || analysis.ValidateAudioTextSpeechUnit(u, tr.Source, a.DurationSec, o.Analysis) != nil {
				return c, scoring.CandidateInput{}, duration.ErrUnachievable
			}
			c.EligibleUnits = append(c.EligibleUnits, u)
		} else if u.StartSec >= window.StartSec && u.EndSec <= window.EndSec {
			c.ContextUnits = append(c.ContextUnits, u)
		}
	}
	projection, err := analysis.ProjectCandidateAudioFeaturesWithRequest(analysis.AudioProjectionRequest{Episode: a, Candidate: c.Segment, Window: window, EligibleUnits: c.EligibleUnits, ContextUnits: c.ContextUnits, TextSource: tr.Source})
	if err != nil {
		return c, scoring.CandidateInput{}, err
	}
	minHighlight, minCompleteness := o.MinHighlightScore, o.MinCompletenessScore
	if o.AnalysisChain == domain.AnalysisChainAudioTextV1 {
		minHighlight = math.Max(minHighlight, scoring.DefaultMinHighlightScore)
		minCompleteness = math.Max(minCompleteness, scoring.DefaultMinCompletenessScore)
	}
	r := scoring.CandidateInput{TaskID: o.TaskID, RequestID: fmt.Sprintf("%s-E%03d-C%04d-%s", o.TaskID, c.Segment.EpisodeNumber, candidateIndex, suffix), AnalysisChain: o.AnalysisChain,
		EpisodeNumber: c.Segment.EpisodeNumber, CandidateIndex: candidateIndex, StartSec: p.StartSeconds, EndSec: p.EndSeconds, SourceSignals: append([]string(nil), c.Segment.SourceSignals...),
		EligibleUnits: c.EligibleUnits, ContextUnits: c.ContextUnits, AudioFeatures: &projection.Features, MinHighlightScore: minHighlight, MinCompletenessScore: minCompleteness}
	return c, r, nil
}

func exportEventPasses(e *scoring.RawEvent, minHighlight, minCompleteness float64) bool {
	return e != nil && scoring.ValidateEvent(e) == nil && e.IncludeInCompilation && e.HighlightScore >= minHighlight && e.CompletenessScore >= minCompleteness
}

func exportDialogueCovers(e, original *scoring.RawEvent, units, eligible []domain.SpeechUnit, features *domain.CandidateAudioFeatures, p duration.Candidate, a audio.AudioAnalysis, o Options) bool {
	if e.StartUnitID == nil || e.EndUnitID == nil || original.StartUnitID == nil || original.EndUnitID == nil {
		return false
	}
	positions := make(map[string]int, len(units))
	for i, u := range units {
		positions[u.ID] = i
	}
	first, ok1 := positions[*e.StartUnitID]
	last, ok2 := positions[*e.EndUnitID]
	originalFirst, ok3 := positions[*original.StartUnitID]
	originalLast, ok4 := positions[*original.EndUnitID]
	if !ok1 || !ok2 || !ok3 || !ok4 || first > originalFirst || last < originalLast {
		return false
	}
	start, end, err := analysis.ResolveAudioTextDialogueRange(units, eligible, *e.StartUnitID, *e.EndUnitID, features, a.DurationSec, o.Analysis)
	return err == nil && start >= p.StartSeconds && end <= p.EndSeconds
}

// Every proposal is a fresh review, including those inside the old scored window.
func confirmExportDuration(ctx context.Context, ep domain.Episode, dir string, tr domain.Transcript, c analysis.AudioCandidate, a audio.AudioAnalysis, mediaDuration float64, index, eventIndex int, o Options, d Dependencies, h domain.HighlightSegment, original *scoring.RawEvent, scored domain.AudioInterval) (domain.HighlightSegment, bool) {
	proposals, units, err := planExportDuration(h, scored, tr, a, mediaDuration, o)
	if err != nil {
		return h, false
	}
	for proposalIndex, p := range proposals {
		if ctx.Err() != nil {
			return h, false
		}
		p, evidence, aligned := alignExportSource(ctx, ep, p, h, units, tr, a, d)
		if !aligned {
			continue
		}
		suffix := fmt.Sprintf("X%03d-P%02d", eventIndex, proposalIndex)
		proposal, request, err := exportProposalInput(p, units, c, tr, a, o, index, suffix)
		if err != nil {
			continue
		}
		if c.VisualOnly {
			if len(tr.Items) != 0 || !tr.ConfirmedNoSpeech || !tr.NoSpeechEvidence.ConfirmsNoSpeech() || !a.NoSpeechEvidence.ConfirmsNoSpeech() {
				continue
			}
			events, valid := reviewLocalVisionCandidateNamed(ctx, ep, dir, proposal, index, o, d, true, suffix)
			if !valid {
				continue
			}
			for _, event := range events {
				if !exportEventPasses(event, math.Max(request.MinHighlightScore, scoring.DefaultMinHighlightScore), math.Max(request.MinCompletenessScore, scoring.DefaultMinCompletenessScore)) || event.StartUnitID != nil || event.EndUnitID != nil || event.RecommendedStartSec == nil || event.RecommendedEndSec == nil {
					continue
				}
				start, end := *event.RecommendedStartSec, *event.RecommendedEndSec
				if !domain.ValidRange(start, end) || start < p.StartSeconds || end > p.EndSeconds || start > h.StartSec || end < h.EndSec {
					continue
				}
				h.StartSec, h.EndSec, h.FinalScore = p.StartSeconds, p.EndSeconds, event.HighlightScore
				h.SourceCut = evidence
				return h, true
			}
			continue
		}
		if d.Scorer == nil || request.ValidateAnalysisInput() != nil {
			continue
		}
		events, err := d.Scorer.ScoreEvents(ctx, request)
		if err != nil {
			continue
		}
		var visualEvents []*scoring.RawEvent
		if o.LocalVisionAvailable {
			var valid bool
			visualEvents, valid = reviewLocalVisionCandidateNamed(ctx, ep, dir, proposal, index, o, d, false, suffix)
			if !valid {
				continue
			}
		}
		for _, event := range events {
			if !exportEventPasses(event, request.MinHighlightScore, request.MinCompletenessScore) || !exportDialogueCovers(event, original, units, proposal.EligibleUnits, request.AudioFeatures, p, a, o) {
				continue
			}
			score := event.HighlightScore
			if o.LocalVisionAvailable {
				confirmed := false
				for _, v := range visualEvents {
					if !exportEventPasses(v, math.Max(request.MinHighlightScore, scoring.DefaultMinHighlightScore), math.Max(request.MinCompletenessScore, scoring.DefaultMinCompletenessScore)) || !exportDialogueCovers(v, original, units, proposal.EligibleUnits, request.AudioFeatures, p, a, o) {
						continue
					}
					if merged, ok := mergeLocalVisionScore(event, []*scoring.RawEvent{v}, 0); ok && merged >= request.MinHighlightScore {
						score = merged
						confirmed = true
						break
					}
				}
				if !confirmed {
					continue
				}
			}
			if ctx.Err() != nil {
				return h, false
			}
			h.StartSec, h.EndSec, h.FinalScore = p.StartSeconds, p.EndSeconds, score
			h.SourceCut = evidence
			return h, true
		}
	}
	return h, false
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
	rejectExportDuration(&decision, diagnostics)
	evaluation.Decisions = append(evaluation.Decisions, decision)
}

func rejectExportDuration(decision *domain.EventDecision, diagnostics *[]string) {
	decision.Outcome = "highlight_export_unachievable"
	decision.Reason = "highlight_export_unachievable: no evidenced duration proposal passed reconfirmation"
	*diagnostics = append(*diagnostics, decision.Reason)
}
