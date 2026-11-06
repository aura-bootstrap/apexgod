package analysis

import (
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func highlight(episode int, start, end, score float64) domain.HighlightSegment {
	return domain.HighlightSegment{
		EpisodeNumber: episode, StartSec: start, EndSec: end, FinalScore: score,
		Title: "测试", Reason: "测试", Tags: []string{},
	}
}

func TestSelectNonduplicateHighlightsKeepsHighestAndAdjacent(t *testing.T) {
	input := []domain.HighlightSegment{
		highlight(1, 0, 30, 0.9), highlight(1, 1, 29, 0.95), highlight(1, 30, 60, 0.9),
	}
	selected, duplicates, limited := SelectNonduplicateHighlights(input, 0)
	if duplicates != 1 || limited != 0 {
		t.Fatalf("统计错误: duplicates=%d limited=%d", duplicates, limited)
	}
	got := [][2]float64{{selected[0].StartSec, selected[0].EndSec}, {selected[1].StartSec, selected[1].EndSec}}
	if !reflect.DeepEqual(got, [][2]float64{{1, 29}, {30, 60}}) {
		t.Fatalf("去重结果错误: %v", got)
	}
}

func TestSelectNonduplicateHighlightsExactHalfAndEpisodes(t *testing.T) {
	input := []domain.HighlightSegment{
		highlight(1, 0, 20, 0.9), highlight(1, 10, 30, 0.8),
		highlight(2, 0, 20, 0.85), highlight(2, 0, 20, 0.85),
	}
	selected, duplicates, _ := SelectNonduplicateHighlights(input, 0)
	if len(selected) != 3 || duplicates != 1 {
		t.Fatalf("50%% 边界或跨集去重错误: %+v duplicates=%d", selected, duplicates)
	}
}

func TestLimitAppliesPerEpisodeAfterDeduplication(t *testing.T) {
	input := []domain.HighlightSegment{
		highlight(1, 0, 20, 0.8), highlight(1, 1, 19, 0.95), highlight(1, 30, 50, 0.9),
		highlight(2, 0, 20, 0.7), highlight(2, 30, 50, 0.8),
	}
	selected, duplicates, limited := SelectNonduplicateHighlights(input, 1)
	if duplicates != 1 || limited != 2 || len(selected) != 2 {
		t.Fatalf("审核后限额错误: selected=%+v duplicates=%d limited=%d", selected, duplicates, limited)
	}
	if selected[0].EpisodeNumber != 1 || selected[0].FinalScore != 0.95 || selected[1].EpisodeNumber != 2 || selected[1].FinalScore != 0.8 {
		t.Fatalf("限额保留顺序错误: %+v", selected)
	}
}
