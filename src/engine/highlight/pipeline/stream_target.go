package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
)

type TargetCoordinatorOptions struct {
	Target                  int
	EpisodeCount            int
	EpisodeNumbers          []int
	TargetProgressOffset    int
	MinHighlightsPerEpisode int
	MaxHighlightsPerEpisode int
	Analysis                analysis.Options
	Summary                 domain.AnalysisSummary
	OnSelected              func(context.Context, catalog.Selected) error
	OnTargetReached         func()
}

type TargetCoordinator struct {
	mu                   sync.Mutex
	store                *catalog.StreamStore
	target               int
	episodeCount         int
	episodeNumbers       []int
	targetProgressOffset int
	minPerEpisode        int
	maxPerEpisode        int
	analysis             analysis.Options
	onSelected           func(context.Context, catalog.Selected) error
	onTarget             func()
	next                 uint64
	pending              map[uint64]ReviewResult
	selected             []domain.HighlightSegment
	perEpisode           map[int]int
	sourceFailures       map[int]string
	summary              domain.AnalysisSummary
	reached              bool
}

func NewTargetCoordinator(store *catalog.StreamStore, options TargetCoordinatorOptions) (*TargetCoordinator, error) {
	if store == nil || options.Target < 0 || options.EpisodeCount < 0 || options.MinHighlightsPerEpisode < 0 || options.MaxHighlightsPerEpisode < 0 ||
		options.MaxHighlightsPerEpisode > 0 && options.MinHighlightsPerEpisode > options.MaxHighlightsPerEpisode {
		return nil, fmt.Errorf("invalid streaming target coordinator")
	}
	var episodeNumbers []int
	if options.EpisodeNumbers != nil {
		episodeNumbers = append([]int{}, options.EpisodeNumbers...)
		sort.Ints(episodeNumbers)
		for i, number := range episodeNumbers {
			if number < 1 || i > 0 && episodeNumbers[i-1] == number {
				return nil, fmt.Errorf("invalid streaming episode numbers")
			}
		}
	} else {
		episodeNumbers = make([]int, options.EpisodeCount)
		for i := range episodeNumbers {
			episodeNumbers[i] = i + 1
		}
	}
	resolvedAnalysis := options.Analysis.WithDefaults()
	if err := resolvedAnalysis.Validate(); err != nil {
		return nil, err
	}
	current, err := store.Load()
	if err != nil {
		return nil, err
	}
	coordinator := &TargetCoordinator{
		store: store, target: options.Target, episodeCount: options.EpisodeCount, episodeNumbers: episodeNumbers,
		targetProgressOffset: options.TargetProgressOffset,
		minPerEpisode:        options.MinHighlightsPerEpisode, maxPerEpisode: options.MaxHighlightsPerEpisode,
		analysis: resolvedAnalysis, onSelected: options.OnSelected, onTarget: options.OnTargetReached,
		pending: map[uint64]ReviewResult{}, perEpisode: map[int]int{}, sourceFailures: map[int]string{}, summary: options.Summary,
	}
	if coordinator.summary.RejectedEvents == nil {
		coordinator.summary.RejectedEvents = map[string]int{}
	}
	if coordinator.summary.CandidateFailures == nil {
		coordinator.summary.CandidateFailures = map[string]int{}
	}
	if coordinator.summary.CandidateAudits == nil {
		coordinator.summary.CandidateAudits = []domain.CandidateAudit{}
	}
	for _, item := range current.Selected {
		highlight := domain.HighlightSegment{
			EpisodeNumber: item.EpisodeNumber, StartSec: item.StartSec, EndSec: item.EndSec,
			Title: item.Title, FinalScore: item.Score, Reason: item.Reason, Tags: append([]string{}, item.Tags...),
			CandidateFallback: item.CandidateFallback,
		}
		coordinator.selected = append(coordinator.selected, highlight)
		coordinator.perEpisode[item.EpisodeNumber]++
	}
	coordinator.reached = coordinator.targetMetLocked()
	return coordinator, nil
}

func (c *TargetCoordinator) targetProgressLocked() int {
	progress := len(c.selected) - c.targetProgressOffset
	if progress < 0 {
		return 0
	}
	return progress
}

func (c *TargetCoordinator) targetMetLocked() bool {
	return c.target > 0 && c.targetProgressLocked() >= c.target
}

func (c *TargetCoordinator) targetSlotUnavailableLocked(episode int) bool {
	if c.target <= 0 {
		return false
	}
	if c.targetProgressLocked() >= c.target {
		return true
	}
	if c.perEpisode[episode] < c.minPerEpisode {
		return false
	}
	reserved := 0
	for _, other := range c.episodeNumbers {
		if _, failed := c.sourceFailures[other]; failed {
			continue
		}
		if other != episode && c.perEpisode[other] < c.minPerEpisode {
			reserved += c.minPerEpisode - c.perEpisode[other]
		}
	}
	return c.targetProgressLocked()+reserved >= c.target
}

func (c *TargetCoordinator) Commit(ctx context.Context, result ReviewResult) ([]catalog.Selected, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reached {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if result.Sequence < c.next {
		return nil, fmt.Errorf("duplicate resolved streaming review %d", result.Sequence)
	}
	if _, exists := c.pending[result.Sequence]; exists {
		return nil, fmt.Errorf("duplicate pending streaming review %d", result.Sequence)
	}
	c.pending[result.Sequence] = result
	committed := []catalog.Selected{}
	for {
		current, exists := c.pending[c.next]
		if !exists {
			return committed, nil
		}
		delete(c.pending, c.next)
		c.next++
		c.summary.Record(current.Order.EpisodeNumber, current.Order.CandidateIndex, current.Candidate, current.Evaluation)
		for _, highlight := range current.Evaluation.Highlights {
			if c.reached {
				break
			}
			if err := ctx.Err(); err != nil {
				return committed, err
			}
			item, appended, err := c.considerLocked(ctx, highlight, current.SourcePath, current.Order.EpisodeNumber)
			if appended {
				committed = append(committed, item)
			}
			if err != nil {
				return committed, err
			}
		}
		// Per-episode hard guarantee: top up from threshold-rejected but safely
		// resolved events until the episode reaches its minimum. Accepted
		// highlights above always take priority; fallbacks never exceed the floor.
		for _, highlight := range current.Evaluation.FallbackHighlights {
			if c.reached || c.perEpisode[current.Order.EpisodeNumber] >= c.minPerEpisode {
				break
			}
			if err := ctx.Err(); err != nil {
				return committed, err
			}
			item, appended, err := c.considerLocked(ctx, highlight, current.SourcePath, current.Order.EpisodeNumber)
			if appended {
				committed = append(committed, item)
			}
			if err != nil {
				return committed, err
			}
		}
	}
}

// considerLocked applies validation, dedup and the per-episode/global caps to a
// single highlight and, when admitted, appends it to the catalog and notifies
// the output queue. The caller holds c.mu.
func (c *TargetCoordinator) considerLocked(ctx context.Context, highlight domain.HighlightSegment, sourcePath string, episode int) (catalog.Selected, bool, error) {
	if _, failed := c.sourceFailures[episode]; failed {
		return catalog.Selected{}, false, nil
	}
	if err := highlight.Validate(); err != nil || highlight.EpisodeNumber != episode {
		c.summary.RejectedEvents["invalid_event"]++
		return catalog.Selected{}, false, nil
	}
	for _, previous := range c.selected {
		if analysis.SameEpisodeDuplicateWithRatio(highlight, previous, c.analysis.DuplicateOverlapRatio) {
			c.summary.DuplicateEvents++
			return catalog.Selected{}, false, nil
		}
	}
	if c.maxPerEpisode > 0 && c.perEpisode[episode] >= c.maxPerEpisode {
		c.summary.LimitedEvents++
		return catalog.Selected{}, false, nil
	}
	if c.targetSlotUnavailableLocked(episode) {
		c.summary.LimitedEvents++
		return catalog.Selected{}, false, nil
	}
	item, err := c.store.AppendSelected(catalog.Selected{
		EpisodeNumber: highlight.EpisodeNumber, SourcePath: sourcePath,
		SourceCut: highlight.SourceCut, CandidateFallback: highlight.CandidateFallback,
		StartSec: highlight.StartSec, EndSec: highlight.EndSec, Title: highlight.Title,
		Score: highlight.FinalScore, Reason: highlight.Reason, Tags: append([]string{}, highlight.Tags...),
	})
	if err != nil {
		if errors.Is(err, catalog.ErrSourceUnavailable) {
			c.sourceFailures[episode] = fmt.Sprintf("第 %d 集分析失败：来源文件不可用，已跳过该集", episode)
			return catalog.Selected{}, false, nil
		}
		return catalog.Selected{}, false, err
	}
	c.selected = append(c.selected, highlight)
	c.perEpisode[episode]++
	if c.targetMetLocked() {
		c.reached = true
		if c.onTarget != nil {
			c.onTarget()
		}
	}
	if c.onSelected != nil {
		if err := c.onSelected(ctx, item); err != nil {
			return item, true, err
		}
	}
	return item, true, nil
}

// candidateFallbackHighlight turns a raw candidate window into a guarantee clip.
// SourceCut stays nil so the executor cuts the window directly without scoring
// or safe-cut planning; this relaxation applies only to the per-episode floor.
func candidateFallbackHighlight(candidate domain.CandidateSegment) domain.HighlightSegment {
	return domain.HighlightSegment{
		EpisodeNumber:     candidate.EpisodeNumber,
		StartSec:          candidate.StartSec,
		EndSec:            candidate.EndSec,
		Title:             "保底候选",
		FinalScore:        0,
		Reason:            "每集保底：直接截取候选窗口（未评分）",
		Tags:              []string{"保底"},
		CandidateFallback: true,
	}
}

// TopUpEpisodeFromCandidates fills an episode's minimum guarantee from raw
// candidate windows after scoring has finished for that episode. Accepted and
// threshold-rejected highlights keep priority; these unscored windows are the
// last resort and never displace them or exceed the floor. The caller holds no
// lock; considerLocked applies validation, dedup and the per-episode/global caps.
func (c *TargetCoordinator) TopUpEpisodeFromCandidates(ctx context.Context, episode int, sourcePath string, candidates []domain.CandidateSegment) ([]catalog.Selected, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	committed := []catalog.Selected{}
	if c.reached || c.minPerEpisode <= 0 {
		return committed, nil
	}
	for _, candidate := range candidates {
		if c.reached || c.perEpisode[episode] >= c.minPerEpisode {
			break
		}
		if err := ctx.Err(); err != nil {
			return committed, err
		}
		if candidate.EpisodeNumber != episode {
			continue
		}
		item, appended, err := c.considerLocked(ctx, candidateFallbackHighlight(candidate), sourcePath, episode)
		if appended {
			committed = append(committed, item)
			c.summary.CandidateFallbackEvents++
		}
		if err != nil {
			return committed, err
		}
	}
	return committed, nil
}

// AdmitAllCandidates admits candidate windows as unscored direct-cut highlights
// when scoring selection is disabled. Only scoring and the quality thresholds
// are skipped: dedup, the per-episode cap and the global target hard stop apply
// exactly as on the scoring path, so reaching the target trips the stop.
// Validation and catalog/output persistence still apply. The caller holds no lock.
func (c *TargetCoordinator) AdmitAllCandidates(ctx context.Context, episode int, sourcePath string, candidates []domain.CandidateSegment) ([]catalog.Selected, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	committed := []catalog.Selected{}
	for _, candidate := range candidates {
		if c.reached {
			break
		}
		if err := ctx.Err(); err != nil {
			return committed, err
		}
		if candidate.EpisodeNumber != episode {
			continue
		}
		c.summary.Candidates++
		item, appended, err := c.considerLocked(ctx, candidateFallbackHighlight(candidate), sourcePath, episode)
		if appended {
			committed = append(committed, item)
			c.summary.CandidateFallbackEvents++
		}
		if err != nil {
			return committed, err
		}
	}
	return committed, nil
}

func (c *TargetCoordinator) TargetReached() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reached
}

func (c *TargetCoordinator) SelectedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.selected)
}

func (c *TargetCoordinator) SourceFailure(episode int) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	diagnostic, ok := c.sourceFailures[episode]
	return diagnostic, ok
}

func (c *TargetCoordinator) EpisodeMinimumShortfalls() map[int]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	shortfalls := map[int]int{}
	for _, episode := range c.episodeNumbers {
		if _, failed := c.sourceFailures[episode]; failed {
			continue
		}
		if missing := c.minPerEpisode - c.perEpisode[episode]; missing > 0 {
			shortfalls[episode] = missing
		}
	}
	return shortfalls
}

func (c *TargetCoordinator) Summary(exhausted bool) domain.AnalysisSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	summary := c.summary
	summary.SelectedEvents = len(c.selected)
	summary.ZeroOutput = len(c.selected) == 0
	summary.Target = c.target
	if exhausted && c.target > c.targetProgressLocked() {
		summary.TargetShortfall = c.target - c.targetProgressLocked()
	}
	return summary
}
