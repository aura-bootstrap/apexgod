package analysis

import (
	"fmt"
	"math"
	"sort"

	"fengshen-slicer/generation_server/highlight/domain"
)

const (
	DefaultCandidateWindowSec = 60.0
	MinCandidateDurationSec   = 20.0
	MaxCandidateDurationSec   = 120.0
	LongShotStrideSec         = 30.0
)

func BuildFallbackBoundaries(duration float64) ([]float64, error) {
	return BuildFallbackBoundariesWithOptions(duration, Options{})
}

// BuildFallbackBoundariesWithOptions builds target-sized fallback windows.
func BuildFallbackBoundariesWithOptions(duration float64, options Options) ([]float64, error) {
	options, err := validatedOptions(options)
	if err != nil {
		return nil, err
	}
	if !domain.Finite(duration) || duration <= 0 {
		return nil, fmt.Errorf("视频时长无效")
	}
	boundaries := []float64{0}
	for point := options.CandidateTargetSec; point < duration; point += options.CandidateTargetSec {
		boundaries = append(boundaries, point)
	}
	return append(boundaries, duration), nil
}

func BuildCandidates(episodeNumber int, duration float64, boundaries []float64) ([]domain.CandidateSegment, error) {
	return BuildCandidatesWithOptions(episodeNumber, duration, boundaries, Options{})
}

// BuildCandidatesWithOptions recalls candidates using the configured duration,
// long-shot stride, and minimum gap between accepted candidate starts.
func BuildCandidatesWithOptions(episodeNumber int, duration float64, boundaries []float64, options Options) ([]domain.CandidateSegment, error) {
	options, err := validatedOptions(options)
	if err != nil {
		return nil, err
	}
	if episodeNumber < 1 || !domain.Finite(duration) || duration <= 0 {
		return nil, fmt.Errorf("剧集编号或视频时长无效")
	}
	if duration < options.CandidateMinSec {
		return []domain.CandidateSegment{}, nil
	}

	pointSet := map[float64]struct{}{0: {}, duration: {}}
	for _, point := range boundaries {
		if domain.Finite(point) && point >= 0 && point <= duration {
			pointSet[point] = struct{}{}
		}
	}
	for index := 1; index < int(math.Ceil(duration/options.LongShotStepSec)); index++ {
		point := math.Min(duration, float64(index)*options.LongShotStepSec)
		pointSet[point] = struct{}{}
	}
	points := make([]float64, 0, len(pointSet))
	for point := range pointSet {
		points = append(points, point)
	}
	sort.Float64s(points)

	candidates := make([]domain.CandidateSegment, 0)
	previousStart := -options.MinCandidateStartGapSec
	for _, start := range points[:len(points)-1] {
		if start-previousStart < options.MinCandidateStartGapSec {
			continue
		}
		if duration-start < options.CandidateMinSec {
			continue
		}
		targetEnd := math.Min(duration, start+options.CandidateTargetSec)
		end := targetEnd
		for _, point := range points {
			if point >= targetEnd && point <= start+options.CandidateMaxSec {
				end = point
				break
			}
		}
		candidate := domain.CandidateSegment{
			EpisodeNumber: episodeNumber,
			StartSec:      start,
			EndSec:        end,
			SourceSignals: []string{"scene_boundary", "context_window"},
			LocalScore:    0.5,
		}
		if err := candidate.Validate(); err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
		previousStart = start
		if end == duration {
			break
		}
	}
	return candidates, nil
}
