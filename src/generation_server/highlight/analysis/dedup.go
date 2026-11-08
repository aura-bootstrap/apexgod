package analysis

import (
	"math"
	"sort"

	"fengshen-slicer/generation_server/highlight/domain"
)

func SelectNonduplicateHighlights(highlights []domain.HighlightSegment, maxPerEpisode int) ([]domain.HighlightSegment, int, int) {
	return SelectNonduplicateHighlightsWithOptions(highlights, maxPerEpisode, Options{})
}

// SelectNonduplicateHighlightsWithOptions applies the configured same-episode
// overlap threshold before per-episode limits.
func SelectNonduplicateHighlightsWithOptions(highlights []domain.HighlightSegment, maxPerEpisode int, options Options) ([]domain.HighlightSegment, int, int) {
	options = options.WithDefaults()
	ordered := append([]domain.HighlightSegment(nil), highlights...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].FinalScore != ordered[j].FinalScore {
			return ordered[i].FinalScore > ordered[j].FinalScore
		}
		if ordered[i].StartSec != ordered[j].StartSec {
			return ordered[i].StartSec < ordered[j].StartSec
		}
		return ordered[i].EndSec < ordered[j].EndSec
	})

	unique := make([]domain.HighlightSegment, 0, len(ordered))
	duplicates := 0
	for _, item := range ordered {
		duplicate := false
		for _, previous := range unique {
			if sameEpisodeDuplicateWithRatio(item, previous, options.DuplicateOverlapRatio) {
				duplicate = true
				break
			}
		}
		if duplicate {
			duplicates++
			continue
		}
		unique = append(unique, item)
	}

	selected := make([]domain.HighlightSegment, 0, len(unique))
	perEpisode := make(map[int]int)
	limited := 0
	for _, item := range unique {
		if maxPerEpisode > 0 && perEpisode[item.EpisodeNumber] >= maxPerEpisode {
			limited++
			continue
		}
		selected = append(selected, item)
		perEpisode[item.EpisodeNumber]++
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].EpisodeNumber != selected[j].EpisodeNumber {
			return selected[i].EpisodeNumber < selected[j].EpisodeNumber
		}
		if selected[i].StartSec != selected[j].StartSec {
			return selected[i].StartSec < selected[j].StartSec
		}
		return selected[i].EndSec < selected[j].EndSec
	})
	return selected, duplicates, limited
}

func sameEpisodeDuplicate(a, b domain.HighlightSegment) bool {
	return sameEpisodeDuplicateWithRatio(a, b, DefaultOptions().DuplicateOverlapRatio)
}

func sameEpisodeDuplicateWithRatio(a, b domain.HighlightSegment, overlapRatio float64) bool {
	if a.EpisodeNumber != b.EpisodeNumber {
		return false
	}
	intersection := math.Max(0, math.Min(a.EndSec, b.EndSec)-math.Max(a.StartSec, b.StartSec))
	shorter := math.Min(a.EndSec-a.StartSec, b.EndSec-b.StartSec)
	return shorter > 0 && intersection/shorter > overlapRatio
}

func SameEpisodeDuplicateWithRatio(a, b domain.HighlightSegment, overlapRatio float64) bool {
	return sameEpisodeDuplicateWithRatio(a, b, overlapRatio)
}
