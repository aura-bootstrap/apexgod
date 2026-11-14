package analysis

import (
	"fmt"
	"math"
	"reflect"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/transcript"
)

// IncrementalAudioCandidates rebuilds only the uncommitted recall prefix with
// the deterministic batch builder, then publishes just the newly finalized
// suffix. Pending candidates remain private and can absorb later statements.
type IncrementalAudioCandidates struct {
	input   AudioCandidateInput
	options AudioCandidateOptions
	items   []domain.TranscriptItem

	lastRevision     uint64
	committedThrough float64
	finalized        []AudioCandidate
	final            bool
}

func NewIncrementalAudioCandidates(input AudioCandidateInput, options AudioCandidateOptions) (*IncrementalAudioCandidates, error) {
	options = options.WithDefaults()
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if input.EpisodeNumber < 1 || !domain.Finite(input.Audio.DurationSec) || input.Audio.DurationSec <= 0 {
		return nil, fmt.Errorf("剧集编号或音频时长无效")
	}
	if input.Transcript.Source == "" {
		return nil, fmt.Errorf("转写来源不能为空")
	}
	if len(input.Transcript.Items) != 0 {
		return nil, fmt.Errorf("增量候选构建器要求从空的稳定转写前缀开始")
	}
	input.Transcript.Items = nil
	return &IncrementalAudioCandidates{
		input: input, options: options, items: make([]domain.TranscriptItem, 0), finalized: make([]AudioCandidate, 0),
	}, nil
}

// Push appends only newly committed statements. Empty commits still advance the
// media prefix and can finalize candidates after silence. Final=true is the
// natural-EOF path and flushes every otherwise valid pending candidate.
func (b *IncrementalAudioCandidates) Push(commit transcript.StreamCommit) ([]AudioCandidate, error) {
	if b.final {
		return nil, fmt.Errorf("增量候选已自然结束")
	}
	if commit.EpisodeNumber != b.input.EpisodeNumber {
		return nil, fmt.Errorf("稳定提交集数不匹配")
	}
	if commit.Revision == 0 || commit.Revision <= b.lastRevision {
		return nil, fmt.Errorf("稳定提交 revision 乱序")
	}
	if !domain.Finite(commit.CommittedThroughSec) || commit.CommittedThroughSec < b.committedThrough ||
		commit.CommittedThroughSec > b.input.Audio.DurationSec+1e-9 {
		return nil, fmt.Errorf("稳定提交媒体前缀无效或倒退")
	}
	if commit.Final && math.Abs(commit.CommittedThroughSec-b.input.Audio.DurationSec) > 1e-6 {
		return nil, fmt.Errorf("自然 EOF 未覆盖完整媒体时间轴")
	}
	validated := make([]domain.TranscriptItem, len(commit.Items))
	previousStart := -1.0
	if len(b.items) > 0 {
		previousStart = b.items[len(b.items)-1].StartSec
	}
	for index, item := range commit.Items {
		if err := item.Validate(); err != nil || item.EndSec > commit.CommittedThroughSec+1e-9 {
			return nil, fmt.Errorf("稳定提交语句时间无效")
		}
		if item.StartSec < previousStart {
			return nil, fmt.Errorf("稳定提交语句排序无效")
		}
		previousStart = item.StartSec
		validated[index] = cloneIncrementalTranscriptItem(item)
	}
	b.items = append(b.items, validated...)
	b.lastRevision = commit.Revision
	b.committedThrough = commit.CommittedThroughSec
	b.final = commit.Final
	return b.finalizeReady()
}

// Flush is the explicit natural-EOF entry used when the final stable prefix was
// already pushed separately. It is idempotent after a Final commit.
func (b *IncrementalAudioCandidates) Flush() ([]AudioCandidate, error) {
	if b.final {
		return []AudioCandidate{}, nil
	}
	b.final = true
	b.committedThrough = b.input.Audio.DurationSec
	if b.lastRevision == ^uint64(0) {
		return nil, fmt.Errorf("稳定提交 revision 溢出")
	}
	b.lastRevision++
	return b.finalizeReady()
}

func (b *IncrementalAudioCandidates) finalizeReady() ([]AudioCandidate, error) {
	input := b.input
	input.Transcript.Items = cloneIncrementalTranscriptItems(b.items)
	all, err := BuildAudioCandidates(input, b.options)
	if err != nil {
		return nil, err
	}
	for index, previous := range b.finalized {
		if index >= len(all) || !reflect.DeepEqual(previous, all[index]) {
			return nil, fmt.Errorf("后续稳定输入试图修改已固化候选")
		}
	}

	newCandidates := make([]AudioCandidate, 0)
	for index := len(b.finalized); index < len(all); index++ {
		candidate := all[index]
		if !b.final {
			if b.committedThrough+1e-9 < candidate.Segment.EndSec+
				b.options.Analysis.MaxContextExpansionSec+b.options.Analysis.MaxTrailSec {
				break
			}
			// 已公布候选不得再变：只有达到目标长度的尾部窗口边界才确定（合并按目标
			// 封口，长块定窗满窗后不再延伸）。不足目标的尾窗仍可能被后续语句延长，
			// 只能留到最终 Flush 公布；非尾部候选由既有输入决定，保持原边界。
			if index == len(all)-1 && candidate.Segment.EndSec-candidate.Segment.StartSec+1e-9 < b.options.Analysis.CandidateTargetSec {
				break
			}
		}
		b.finalized = append(b.finalized, cloneIncrementalAudioCandidate(candidate))
		newCandidates = append(newCandidates, cloneIncrementalAudioCandidate(candidate))
	}
	return newCandidates, nil
}

func cloneIncrementalTranscriptItem(item domain.TranscriptItem) domain.TranscriptItem {
	cloned := item
	if item.Probability != nil {
		value := *item.Probability
		cloned.Probability = &value
	}
	cloned.Words = make([]domain.TranscriptWord, len(item.Words))
	for index, word := range item.Words {
		cloned.Words[index] = word
		if word.Probability != nil {
			value := *word.Probability
			cloned.Words[index].Probability = &value
		}
	}
	return cloned
}

func cloneIncrementalTranscriptItems(items []domain.TranscriptItem) []domain.TranscriptItem {
	cloned := make([]domain.TranscriptItem, len(items))
	for index, item := range items {
		cloned[index] = cloneIncrementalTranscriptItem(item)
	}
	return cloned
}

func cloneIncrementalAudioCandidate(candidate AudioCandidate) AudioCandidate {
	cloned := candidate
	cloned.Segment.SourceSignals = append([]string(nil), candidate.Segment.SourceSignals...)
	cloned.EligibleUnits = make([]domain.SpeechUnit, len(candidate.EligibleUnits))
	for index, unit := range candidate.EligibleUnits {
		cloned.EligibleUnits[index] = cloneAudioSpeechUnit(unit)
	}
	cloned.ContextUnits = make([]domain.SpeechUnit, len(candidate.ContextUnits))
	for index, unit := range candidate.ContextUnits {
		cloned.ContextUnits[index] = cloneAudioSpeechUnit(unit)
	}
	return cloned
}
