package analysis

import (
	"sort"

	"fengshen-slicer/generation_server/highlight/domain"
)

// SelectGlobal applies score-ordered deduplication and per-episode limits,
// then the global target. The returned order is stable episode/start/end order,
// suitable for assigning seq=1..N independently of scoring completion order.
func SelectGlobal(highlights []domain.HighlightSegment, maxPerEpisode, target int) (selected []domain.HighlightSegment, duplicates, limited int) {
	return SelectGlobalWithOptions(highlights, maxPerEpisode, target, Options{})
}

// SelectGlobalWithOptions is SelectGlobal with configurable same-episode
// deduplication. Ordering and limit semantics are unchanged.
func SelectGlobalWithOptions(highlights []domain.HighlightSegment, maxPerEpisode, target int, options Options) (selected []domain.HighlightSegment, duplicates, limited int) {
	return SelectGlobalWithEpisodeMinimum(highlights, maxPerEpisode, 0, target, options)
}

func EffectiveTarget(target, episodeCount, minPerEpisode int) int {
	if target < 0 {
		target = 0
	}
	if target == 0 || episodeCount <= 0 || minPerEpisode <= 0 {
		return target
	}
	required := episodeCount * minPerEpisode
	if required > target {
		return required
	}
	return target
}

func SelectGlobalWithEpisodeMinimum(highlights []domain.HighlightSegment, maxPerEpisode, minPerEpisode, target int, options Options) (selected []domain.HighlightSegment, duplicates, limited int) {
	if target < 0 {
		target = 0
	}
	unique, duplicates, limited := SelectNonduplicateHighlightsWithOptions(highlights, maxPerEpisode, options)
	if len(unique) <= target {
		return unique, duplicates, limited
	}
	byScore := append([]domain.HighlightSegment(nil), unique...)
	sort.SliceStable(byScore, func(i, j int) bool {
		if byScore[i].FinalScore != byScore[j].FinalScore {
			return byScore[i].FinalScore > byScore[j].FinalScore
		}
		if byScore[i].EpisodeNumber != byScore[j].EpisodeNumber {
			return byScore[i].EpisodeNumber < byScore[j].EpisodeNumber
		}
		if byScore[i].StartSec != byScore[j].StartSec {
			return byScore[i].StartSec < byScore[j].StartSec
		}
		return byScore[i].EndSec < byScore[j].EndSec
	})
	chosen := make([]bool, len(byScore))
	perEpisode := map[int]int{}
	for index, item := range byScore {
		if len(selected) >= target {
			break
		}
		if perEpisode[item.EpisodeNumber] < minPerEpisode {
			chosen[index] = true
			perEpisode[item.EpisodeNumber]++
			selected = append(selected, item)
		}
	}
	for index, item := range byScore {
		if len(selected) >= target {
			break
		}
		if !chosen[index] {
			selected = append(selected, item)
		}
	}
	limited += len(unique) - len(selected)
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
