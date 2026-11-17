package pipeline

import (
	"context"
	"testing"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
)

// 复现任务61现象：某集候选1全部事件导出拒绝、候选2音频特征无效时，
// 每集保底应当从原始候选窗口直接截取一条成片。
func TestAnalyzeStreamingFloorSurvivesExportRejectionAndAudioFeaturesInvalid(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 3, target: 40, workers: 2})
	h.options.ExportMinDurationSec, h.options.ExportMaxDurationSec = 3, 40
	h.options.ExportFPS.Num, h.options.ExportFPS.Den = 30, 1
	h.options.MinHighlightsPerEpisode = 1
	h.options.MaxHighlightsPerEpisode = 3

	seed := domain.NewAnalysisSummary(len(h.episodes), h.options.MinHighlightScore, h.options.MinCompletenessScore)
	seed.Target = h.options.Target
	coordinator, err := NewTargetCoordinator(h.store, TargetCoordinatorOptions{
		Target:                  h.options.Target,
		EpisodeCount:            len(h.episodes),
		MinHighlightsPerEpisode: 1,
		MaxHighlightsPerEpisode: 3,
		Analysis:                h.options.Analysis,
		Summary:                 seed,
		OnSelected: func(ctx context.Context, item catalog.Selected) error {
			h.mu.Lock()
			h.selected = append(h.selected, item)
			h.mu.Unlock()
			return nil
		},
		OnTargetReached: func() {
			h.targetFlag.Store(true)
			h.analysisCancel()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.coordinator = coordinator

	review := func(ctx context.Context, request ReviewRequest) (domain.CandidateEvaluation, []string) {
		evaluation := domain.CandidateEvaluation{Highlights: []domain.HighlightSegment{}, Decisions: []domain.EventDecision{}}
		switch request.Order.EpisodeNumber {
		case 2:
			if request.Order.CandidateIndex == 0 {
				evaluation.Failure = "highlight_export_unachievable"
				evaluation.Decisions = append(evaluation.Decisions, domain.EventDecision{Reason: "无可行导出区间"})
			} else {
				evaluation.Failure = "audio_features_invalid"
			}
		default:
			evaluation.Highlights = append(evaluation.Highlights, domain.HighlightSegment{
				EpisodeNumber: request.Order.EpisodeNumber,
				StartSec:      request.Candidate.Segment.StartSec,
				EndSec:        request.Candidate.Segment.StartSec + 10,
				Title:         "合格", FinalScore: 0.9, Reason: "达标",
			})
		}
		return evaluation, nil
	}
	sequencer, err := NewReviewSequencer(h.analysisCtx, 2, 4, review)
	if err != nil {
		t.Fatal(err)
	}
	h.sequencer.CloseAndWait()
	h.sequencer = sequencer
	t.Cleanup(sequencer.CloseAndWait)

	outcome, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if outcome.EpisodeFailures != 0 || outcome.ProcessedEpisodes != 3 {
		t.Fatalf("集状态异常: processed=%d failures=%d errors=%v", outcome.ProcessedEpisodes, outcome.EpisodeFailures, outcome.EpisodeErrors)
	}
	items := h.selectedItems()
	perEpisode := map[int]int{}
	fallback := map[int]bool{}
	for _, item := range items {
		perEpisode[item.EpisodeNumber]++
		if item.CandidateFallback {
			fallback[item.EpisodeNumber] = true
		}
	}
	for episode := 1; episode <= 3; episode++ {
		if perEpisode[episode] < 1 {
			t.Fatalf("第 %d 集缺保底成片: perEpisode=%v items=%+v", episode, perEpisode, items)
		}
	}
	if !fallback[2] {
		t.Fatalf("第 2 集保底不是候选直裁: items=%+v", items)
	}
	_ = scoring.CodeAudioFeaturesInvalid
}