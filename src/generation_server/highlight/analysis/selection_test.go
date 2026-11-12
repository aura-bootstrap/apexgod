package analysis

import (
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func titledHighlight(episode int, start, end, score float64, title string) domain.HighlightSegment {
	item := highlight(episode, start, end, score)
	item.Title = title
	return item
}

func selectionTitles(items []domain.HighlightSegment) []string {
	titles := make([]string, len(items))
	for index, item := range items {
		titles[index] = item.Title
	}
	return titles
}

func TestSelectGlobalAppliesTargetWithStableTieBreaks(t *testing.T) {
	input := []domain.HighlightSegment{
		titledHighlight(2, 20, 40, 0.90, "E2 late"),
		titledHighlight(1, 40, 60, 0.90, "E1 late"),
		titledHighlight(1, 0, 20, 0.80, "E1 low"),
		titledHighlight(2, 0, 20, 0.95, "E2 high"),
		titledHighlight(1, 30, 50, 0.90, "E1 high"),
	}
	selected, duplicates, limited := SelectGlobal(input, 2, 3)
	if duplicates != 0 || limited != 2 {
		t.Fatalf("duplicates = %d, limited = %d, want 0 and 2", duplicates, limited)
	}
	want := []string{"E1 high", "E1 late", "E2 high"}
	if got := selectionTitles(selected); !reflect.DeepEqual(got, want) {
		t.Fatalf("selected titles = %v, want chronological %v", got, want)
	}

	reversed := append([]domain.HighlightSegment(nil), input...)
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	reordered, _, _ := SelectGlobal(reversed, 2, 3)
	if !reflect.DeepEqual(selectionTitles(reordered), want) {
		t.Fatalf("input completion order changed selection: %v", selectionTitles(reordered))
	}
}

func TestSelectGlobalReservesEpisodeMinimumBeforeGlobalScores(t *testing.T) {
	input := []domain.HighlightSegment{
		titledHighlight(1, 0, 10, 0.99, "E1 high"),
		titledHighlight(1, 20, 30, 0.98, "E1 second"),
		titledHighlight(2, 0, 10, 0.70, "E2 required"),
	}
	selected, _, limited := SelectGlobalWithEpisodeMinimum(input, 5, 1, 2, Options{})
	want := []string{"E1 high", "E2 required"}
	if !reflect.DeepEqual(selectionTitles(selected), want) || limited != 1 {
		t.Fatalf("selected=%v limited=%d", selectionTitles(selected), limited)
	}
	selected, _, limited = SelectGlobalWithEpisodeMinimum(input, 5, 1, 1, Options{})
	if want := []string{"E1 high"}; !reflect.DeepEqual(selectionTitles(selected), want) || limited != 2 {
		t.Fatalf("global target must not expand for episode minimum: selected=%v limited=%d", selectionTitles(selected), limited)
	}
}

func TestSelectGlobalZeroAndShortfallTargets(t *testing.T) {
	input := []domain.HighlightSegment{
		titledHighlight(2, 0, 20, 0.90, "E2"),
		titledHighlight(1, 0, 20, 0.80, "E1"),
	}
	for _, target := range []int{0, -1} {
		selected, _, limited := SelectGlobal(input, 0, target)
		if len(selected) != 0 || limited != len(input) {
			t.Fatalf("target %d selected %d, limited %d", target, len(selected), limited)
		}
	}
	selected, _, limited := SelectGlobal(input, 0, 5)
	if limited != 0 || !reflect.DeepEqual(selectionTitles(selected), []string{"E1", "E2"}) {
		t.Fatalf("shortfall selection = %v, limited = %d", selectionTitles(selected), limited)
	}
}
