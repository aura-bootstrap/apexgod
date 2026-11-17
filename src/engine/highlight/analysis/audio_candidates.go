package analysis

import (
	"fmt"
	"math"
	"sort"
	"strings"

	highlightaudio "fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
)

const maxAudioCandidateWindows = 100000

// SpeakerChange is a boundary hint, not a speaker identity. Unreliable changes
// are ignored; no speaker IDs are invented when diarization is unavailable.
type SpeakerChange struct {
	TimeSec  float64 `json:"time_sec"`
	Reliable bool    `json:"reliable"`
}

// AudioCandidateInput combines the transcript and safe per-episode analysis.
// Audio is the canonical analyzer evidence source; the explicit collections can
// supply additional adapter evidence, including speaker hints not represented
// by AudioAnalysis. Local WAV/PCM identity is deliberately absent.
// MediaDurationSec is the container timeline; when positive and shorter than
// the audio duration, recall is bounded to the shorter timeline because the
// audio-only tail beyond the video cannot be exported.
type AudioCandidateInput struct {
	EpisodeNumber    int
	Transcript       domain.Transcript
	Audio            highlightaudio.AudioAnalysis
	MediaDurationSec float64
	Pauses           []domain.AudioInterval
	Overlaps         []domain.OverlapInterval
	SpeakerChanges   []SpeakerChange
	SoundEvents      []domain.SoundEvent
	Diagnostics      func(domain.Diagnostic)
}

func (in AudioCandidateInput) timelineEndSec() float64 {
	if in.MediaDurationSec > 0 && in.MediaDurationSec < in.Audio.DurationSec {
		return in.MediaDurationSec
	}
	return in.Audio.DurationSec
}

// AudioCandidate keeps selectable statements disjoint from read-only context.
// Segment contains timing and auditable recall signals for the existing
// pipeline boundary; VisualOnly candidates always have empty unit lists.
type AudioCandidate struct {
	Segment       domain.CandidateSegment `json:"segment"`
	EligibleUnits []domain.SpeechUnit     `json:"eligible_units"`
	ContextUnits  []domain.SpeechUnit     `json:"context_units"`
	VisualOnly    bool                    `json:"visual_only"`
}

type audioCandidateEvidence struct {
	pauses         []domain.AudioInterval
	overlaps       []domain.OverlapInterval
	speakerChanges []SpeakerChange
	soundEvents    []domain.SoundEvent
}

type audioUnitBlock struct {
	startIndex      int
	endIndex        int
	speakerBefore   bool
	selectionBefore bool
}

type audioWindow struct {
	start float64
	end   float64
}

// BuildAudioCandidates recalls dialogue candidates from stable speech units,
// pauses and optional speaker/overlap evidence. Pure-visual windows are emitted
// only when reliable no-speech evidence and a usable local visual reviewer are
// both present. The default configuration therefore produces zero visual-only
// candidates rather than unreviewed export opportunities.
func BuildAudioCandidates(input AudioCandidateInput, options AudioCandidateOptions) ([]AudioCandidate, error) {
	resolved := options.WithDefaults()
	if err := resolved.Validate(); err != nil {
		return nil, err
	}
	if input.EpisodeNumber < 1 || !domain.Finite(input.Audio.DurationSec) || input.Audio.DurationSec <= 0 {
		return nil, fmt.Errorf("剧集编号或音频时长无效")
	}
	if strings.TrimSpace(input.Transcript.Source) == "" {
		return nil, fmt.Errorf("转写来源不能为空")
	}
	if err := input.Transcript.Validate(); err != nil {
		return nil, fmt.Errorf("转写时间轴无效: %w", err)
	}
	timelineEnd := input.timelineEndSec()
	if timelineEnd < input.Audio.DurationSec {
		input.Transcript = clampTranscriptToTimeline(input.Transcript, timelineEnd)
	}
	evidence, err := normalizeAudioCandidateEvidence(input, input.Audio.DurationSec)
	if err != nil {
		return nil, err
	}
	if len(input.Transcript.Items) == 0 {
		return buildVisualOnlyAudioCandidates(input, resolved, evidence)
	}

	units := BuildSpeechUnitsWithPauses(input.Transcript, evidence.pauses, resolved.Analysis)
	if len(units) == 0 {
		return []AudioCandidate{}, nil
	}
	safeUnits, err := safeAudioTextUnits(input, units, resolved.Analysis)
	if err != nil {
		return nil, err
	}
	blocks := partitionAudioUnitBlocks(units, safeUnits, evidence, resolved.Analysis)

	candidates := make([]AudioCandidate, 0)
	pendingStart, pendingEnd := -1, -1
	flushPending := func() {
		if pendingStart < 0 {
			return
		}
		if candidate, ok := makeDialogueAudioCandidate(input, units, safeUnits, evidence,
			units[pendingStart].StartSec, units[pendingEnd].EndSec, false, resolved.Analysis); ok {
			candidates = append(candidates, candidate)
		}
		pendingStart, pendingEnd = -1, -1
	}

	for _, block := range blocks {
		blockStart := units[block.startIndex].StartSec
		blockEnd := units[block.endIndex].EndSec
		if blockEnd-blockStart > resolved.Analysis.CandidateTargetSec {
			flushPending()
			windows, windowErr := fixedAudioWindows(blockStart, blockEnd, resolved.Analysis)
			if windowErr != nil {
				return nil, windowErr
			}
			for _, window := range windows {
				if candidate, ok := makeDialogueAudioCandidate(input, units, safeUnits, evidence,
					window.start, window.end, true, resolved.Analysis); ok {
					candidates = append(candidates, candidate)
				}
			}
			continue
		}

		if pendingStart >= 0 && (block.selectionBefore ||
			(block.speakerBefore && units[pendingEnd].EndSec-units[pendingStart].StartSec >= resolved.Analysis.CandidateMinSec)) {
			flushPending()
		}
		if pendingStart < 0 {
			pendingStart, pendingEnd = block.startIndex, block.endIndex
		} else {
			trialDuration := units[block.endIndex].EndSec - units[pendingStart].StartSec
			if trialDuration > resolved.Analysis.CandidateMaxSec {
				flushPending()
				pendingStart, pendingEnd = block.startIndex, block.endIndex
			} else {
				pendingEnd = block.endIndex
			}
		}
		if units[pendingEnd].EndSec-units[pendingStart].StartSec >= resolved.Analysis.CandidateTargetSec {
			flushPending()
		}
	}
	flushPending()
	return stabilizeAudioCandidates(candidates, resolved), nil
}

// clampTranscriptToTimeline trims the audio-only tail so recall never selects
// statements the video timeline cannot export. Word-level alignment and text
// stay consistent: dropped words also leave the item text when aligned.
func clampTranscriptToTimeline(tr domain.Transcript, end float64) domain.Transcript {
	items := make([]domain.TranscriptItem, 0, len(tr.Items))
	for _, item := range tr.Items {
		if item.EndSec <= end {
			items = append(items, item)
			continue
		}
		if item.StartSec >= end {
			continue
		}
		aligned := len(item.Words) > 0 && validWordAlignment(item)
		item.EndSec = end
		if len(item.Words) > 0 {
			words := make([]domain.TranscriptWord, 0, len(item.Words))
			for _, word := range item.Words {
				if word.StartSec >= end {
					continue
				}
				if word.EndSec > end {
					word.EndSec = end
				}
				words = append(words, word)
			}
			if len(words) == 0 {
				continue
			}
			if aligned && len(words) < len(item.Words) {
				var text strings.Builder
				for _, word := range words {
					text.WriteString(word.Text)
				}
				item.Text = text.String()
			}
			item.Words = words
		}
		items = append(items, item)
	}
	tr.Items = items
	return tr
}

func normalizeAudioCandidateEvidence(input AudioCandidateInput, duration float64) (audioCandidateEvidence, error) {
	evidence := audioCandidateEvidence{
		pauses:         append(append([]domain.AudioInterval(nil), input.Audio.Pauses...), input.Pauses...),
		overlaps:       append(append([]domain.OverlapInterval(nil), input.Audio.Overlaps...), input.Overlaps...),
		speakerChanges: append([]SpeakerChange(nil), input.SpeakerChanges...),
		soundEvents:    append(append([]domain.SoundEvent(nil), input.Audio.SoundEvents...), input.SoundEvents...),
	}
	for _, interval := range evidence.pauses {
		if err := interval.Validate(); err != nil || interval.EndSec > duration {
			return audioCandidateEvidence{}, fmt.Errorf("停顿证据超出音频时间轴或无效")
		}
	}
	for _, overlap := range evidence.overlaps {
		if err := overlap.Validate(); err != nil || overlap.EndSec > duration {
			return audioCandidateEvidence{}, fmt.Errorf("重叠说话证据超出音频时间轴或无效")
		}
	}
	for _, change := range evidence.speakerChanges {
		if change.Reliable && (!domain.Finite(change.TimeSec) || change.TimeSec < 0 || change.TimeSec > duration) {
			return audioCandidateEvidence{}, fmt.Errorf("说话人变化边界超出音频时间轴或无效")
		}
	}
	for _, event := range evidence.soundEvents {
		if err := event.Validate(); err != nil || event.EndSec > duration {
			return audioCandidateEvidence{}, fmt.Errorf("声音事件超出音频时间轴或无效")
		}
	}
	sort.SliceStable(evidence.pauses, func(i, j int) bool {
		if evidence.pauses[i].StartSec != evidence.pauses[j].StartSec {
			return evidence.pauses[i].StartSec < evidence.pauses[j].StartSec
		}
		return evidence.pauses[i].EndSec < evidence.pauses[j].EndSec
	})
	sort.SliceStable(evidence.overlaps, func(i, j int) bool {
		if evidence.overlaps[i].StartSec != evidence.overlaps[j].StartSec {
			return evidence.overlaps[i].StartSec < evidence.overlaps[j].StartSec
		}
		return evidence.overlaps[i].EndSec < evidence.overlaps[j].EndSec
	})
	sort.SliceStable(evidence.speakerChanges, func(i, j int) bool {
		return evidence.speakerChanges[i].TimeSec < evidence.speakerChanges[j].TimeSec
	})
	sort.SliceStable(evidence.soundEvents, func(i, j int) bool {
		if evidence.soundEvents[i].StartSec != evidence.soundEvents[j].StartSec {
			return evidence.soundEvents[i].StartSec < evidence.soundEvents[j].StartSec
		}
		if evidence.soundEvents[i].EndSec != evidence.soundEvents[j].EndSec {
			return evidence.soundEvents[i].EndSec < evidence.soundEvents[j].EndSec
		}
		return evidence.soundEvents[i].Type < evidence.soundEvents[j].Type
	})
	return evidence, nil
}

func safeAudioTextUnits(input AudioCandidateInput, units []domain.SpeechUnit, options Options) (map[string]bool, error) {
	safe := make(map[string]bool, len(units))
	for _, unit := range units {
		if _, duplicate := safe[unit.ID]; duplicate {
			return nil, fmt.Errorf("语句 ID 不唯一: %s", unit.ID)
		}
		err := validateAudioTextSpeechUnit(unit, input.Transcript.Source, input.timelineEndSec(), options)
		safe[unit.ID] = err == nil
		if err != nil {
			reportAudioCandidateDiagnostic(input, "audio_unit_alignment_rejected",
				fmt.Sprintf("语句 %s 的词级时间、对齐或置信度不足，已排除可选范围", unit.ID))
		}
	}
	return safe, nil
}

func partitionAudioUnitBlocks(units []domain.SpeechUnit, safeUnits map[string]bool, evidence audioCandidateEvidence, options Options) []audioUnitBlock {
	blocks := make([]audioUnitBlock, 0)
	for index := range units {
		if index == 0 {
			blocks = append(blocks, audioUnitBlock{startIndex: 0, endIndex: 0})
			continue
		}
		previous := units[index-1]
		current := units[index]
		selectionBoundary := safeUnits[previous.ID] != safeUnits[current.ID]
		speakerBoundary := reliableSpeakerChangeBetween(previous, current, evidence.speakerChanges)
		if selectionBoundary || speakerBoundary || audioPauseBetween(previous, current, evidence.pauses, options.StatementPauseSec) {
			blocks = append(blocks, audioUnitBlock{
				startIndex: index, endIndex: index,
				speakerBefore: speakerBoundary, selectionBefore: selectionBoundary,
			})
			continue
		}
		blocks[len(blocks)-1].endIndex = index
	}
	return blocks
}

func audioPauseBetween(previous, current domain.SpeechUnit, pauses []domain.AudioInterval, threshold float64) bool {
	gapStart, gapEnd := previous.EndSec, current.StartSec
	if gapEnd >= gapStart && gapEnd-gapStart >= threshold {
		return true
	}
	for _, pause := range pauses {
		if pause.StartSec < gapEnd && pause.EndSec > gapStart {
			return true
		}
	}
	return false
}

func reliableSpeakerChangeBetween(previous, current domain.SpeechUnit, changes []SpeakerChange) bool {
	for _, change := range changes {
		if change.Reliable && change.TimeSec >= previous.EndSec && change.TimeSec <= current.StartSec {
			return true
		}
	}
	return false
}

func fixedAudioWindows(start, end float64, options Options) ([]audioWindow, error) {
	if !domain.ValidRange(start, end) || end-start < options.CandidateMinSec {
		return []audioWindow{}, nil
	}
	windows := make([]audioWindow, 0)
	lastEnd := start
	for index := 0; ; index++ {
		if index > maxAudioCandidateWindows {
			return nil, fmt.Errorf("音频候选窗口数量超过安全上限")
		}
		windowStart := start + float64(index)*options.LongShotStepSec
		if windowStart >= end || end-windowStart < options.CandidateMinSec {
			break
		}
		windowEnd := math.Min(end, windowStart+options.CandidateTargetSec)
		if end-windowEnd > 0 && end-windowEnd < options.CandidateMinSec && end-windowStart <= options.CandidateMaxSec {
			windowEnd = end
		}
		if windowEnd-windowStart >= options.CandidateMinSec && windowEnd-windowStart <= options.CandidateMaxSec {
			windows = append(windows, audioWindow{start: windowStart, end: windowEnd})
			lastEnd = windowEnd
		}
		if windowEnd >= end {
			break
		}
	}
	if lastEnd < end {
		tailStart := math.Max(start, end-options.CandidateTargetSec)
		if end-tailStart >= options.CandidateMinSec && end-tailStart <= options.CandidateMaxSec {
			windows = append(windows, audioWindow{start: tailStart, end: end})
		}
	}
	return windows, nil
}

func makeDialogueAudioCandidate(input AudioCandidateInput, units []domain.SpeechUnit, safeUnits map[string]bool,
	evidence audioCandidateEvidence, start, end float64, longWindow bool, options Options) (AudioCandidate, bool) {
	guarded := false
	// Either outward expansion can expose another crossing boundary in these finite endpoint lists.
	for remaining := 2*(len(units)+len(evidence.overlaps)) + 1; ; remaining-- {
		if remaining == 0 {
			return AudioCandidate{}, false
		}
		previousStart, previousEnd := start, end
		guardedStart, guardedEnd := guardAudioWindowAgainstOverlaps(start, end, evidence.overlaps)
		guarded = guarded || guardedStart != start || guardedEnd != end
		start, end = guardedStart, guardedEnd
		for _, unit := range units {
			if unit.StartSec < start && start < unit.EndSec {
				start = unit.StartSec
			}
			if unit.StartSec < end && end < unit.EndSec {
				end = unit.EndSec
			}
		}
		if start == previousStart && end == previousEnd {
			break
		}
	}
	if !domain.ValidRange(start, end) || end > input.timelineEndSec() ||
		end-start < options.CandidateMinSec || end-start > options.CandidateMaxSec || end-start > options.MaxEventDurationSec {
		return AudioCandidate{}, false
	}

	eligible := make([]domain.SpeechUnit, 0)
	eligibleIDs := make(map[string]struct{})
	for _, unit := range units {
		if unit.StartSec < start || unit.EndSec > end {
			continue
		}
		if !safeUnits[unit.ID] {
			// Never invite the model to bridge over an unsafe unit hidden inside
			// the same candidate. Other windows remain independently usable.
			return AudioCandidate{}, false
		}
		eligible = append(eligible, cloneAudioSpeechUnit(unit))
		eligibleIDs[unit.ID] = struct{}{}
	}
	if len(eligible) == 0 {
		return AudioCandidate{}, false
	}

	signals := []string{"statement_boundary"}
	if longWindow {
		signals = append(signals, "long_speech_window")
	}
	if audioCandidateHasPause(start, end, evidence.pauses) {
		signals = append(signals, "speech_pause")
	}
	if audioCandidateHasSpeakerChange(start, end, evidence.speakerChanges) {
		signals = append(signals, "speaker_change")
	}
	if guarded || audioCandidateHasOverlap(start, end, evidence.overlaps) {
		signals = append(signals, "overlap_guard")
	}
	segment := domain.CandidateSegment{
		EpisodeNumber: input.EpisodeNumber, StartSec: start, EndSec: end,
		SourceSignals: signals, LocalScore: 0.5,
	}
	if err := segment.Validate(); err != nil {
		return AudioCandidate{}, false
	}
	context := readOnlyAudioContextUnits(units, eligibleIDs, segment, input.timelineEndSec(), options.MaxContextExpansionSec)
	return AudioCandidate{Segment: segment, EligibleUnits: eligible, ContextUnits: context}, true
}

func guardAudioWindowAgainstOverlaps(start, end float64, overlaps []domain.OverlapInterval) (float64, float64) {
	// Expand outward to whole protected intervals. If this violates duration
	// limits the caller rejects the candidate rather than cutting overlap speech.
	for changed := true; changed; {
		changed = false
		for _, overlap := range overlaps {
			if overlap.StartSec < start && start < overlap.EndSec {
				start = overlap.StartSec
				changed = true
			}
			if overlap.StartSec < end && end < overlap.EndSec {
				end = overlap.EndSec
				changed = true
			}
		}
	}
	return start, end
}

func audioCandidateHasPause(start, end float64, pauses []domain.AudioInterval) bool {
	for _, pause := range pauses {
		if pause.StartSec < end && pause.EndSec > start {
			return true
		}
	}
	return false
}

func audioCandidateHasSpeakerChange(start, end float64, changes []SpeakerChange) bool {
	for _, change := range changes {
		if change.Reliable && change.TimeSec >= start && change.TimeSec <= end {
			return true
		}
	}
	return false
}

func audioCandidateHasOverlap(start, end float64, overlaps []domain.OverlapInterval) bool {
	for _, overlap := range overlaps {
		if overlap.StartSec < end && overlap.EndSec > start {
			return true
		}
	}
	return false
}

func readOnlyAudioContextUnits(units []domain.SpeechUnit, eligibleIDs map[string]struct{}, candidate domain.CandidateSegment,
	duration, expansion float64) []domain.SpeechUnit {
	lower := math.Max(0, candidate.StartSec-expansion)
	upper := math.Min(duration, candidate.EndSec+expansion)
	context := make([]domain.SpeechUnit, 0)
	for _, unit := range units {
		if unit.StartSec < lower || unit.EndSec > upper {
			continue
		}
		if _, eligible := eligibleIDs[unit.ID]; eligible {
			continue
		}
		context = append(context, cloneAudioSpeechUnit(unit))
	}
	return context
}

func cloneAudioSpeechUnit(unit domain.SpeechUnit) domain.SpeechUnit {
	cloned := unit
	cloned.Words = make([]domain.TranscriptWord, len(unit.Words))
	for index, word := range unit.Words {
		cloned.Words[index] = word
		if word.Probability != nil {
			probability := *word.Probability
			cloned.Words[index].Probability = &probability
		}
	}
	return cloned
}

func stabilizeAudioCandidates(candidates []AudioCandidate, options AudioCandidateOptions) []AudioCandidate {
	ordered := append([]AudioCandidate(nil), candidates...)
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		if left.Segment.StartSec != right.Segment.StartSec {
			return left.Segment.StartSec < right.Segment.StartSec
		}
		if left.Segment.EndSec != right.Segment.EndSec {
			return left.Segment.EndSec < right.Segment.EndSec
		}
		if left.VisualOnly != right.VisualOnly {
			return !left.VisualOnly
		}
		leftFirst, leftLast := audioCandidateUnitRange(left)
		rightFirst, rightLast := audioCandidateUnitRange(right)
		if leftFirst != rightFirst {
			return leftFirst < rightFirst
		}
		return leftLast < rightLast
	})

	unique := make([]AudioCandidate, 0, len(ordered))
	for _, candidate := range ordered {
		duplicate := false
		for _, previous := range unique {
			if duplicateAudioCandidate(candidate, previous, options.Analysis.DuplicateOverlapRatio) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			unique = append(unique, candidate)
		}
	}

	accepted := make([]AudioCandidate, 0, len(unique))
	previousStart := math.Inf(-1)
	for _, candidate := range unique {
		if candidate.Segment.StartSec-previousStart < options.Analysis.MinCandidateStartGapSec {
			continue
		}
		if options.MaxCandidatesPerEpisode > 0 && len(accepted) >= options.MaxCandidatesPerEpisode {
			break
		}
		accepted = append(accepted, candidate)
		previousStart = candidate.Segment.StartSec
	}
	return accepted
}

func duplicateAudioCandidate(left, right AudioCandidate, ratio float64) bool {
	a, b := left.Segment, right.Segment
	if a.EpisodeNumber != b.EpisodeNumber {
		return false
	}
	if a.StartSec == b.StartSec && a.EndSec == b.EndSec {
		return true
	}
	intersection := math.Max(0, math.Min(a.EndSec, b.EndSec)-math.Max(a.StartSec, b.StartSec))
	shorter := math.Min(a.EndSec-a.StartSec, b.EndSec-b.StartSec)
	return shorter > 0 && intersection/shorter > ratio
}

func audioCandidateUnitRange(candidate AudioCandidate) (string, string) {
	if len(candidate.EligibleUnits) == 0 {
		return "", ""
	}
	return candidate.EligibleUnits[0].ID, candidate.EligibleUnits[len(candidate.EligibleUnits)-1].ID
}

func buildVisualOnlyAudioCandidates(input AudioCandidateInput, options AudioCandidateOptions,
	evidence audioCandidateEvidence) ([]AudioCandidate, error) {
	transcript := input.Transcript
	if !options.LocalVisionAvailable || !IsASRSource(transcript.Source) || !transcript.ConfirmedNoSpeech ||
		!transcript.NoSpeechEvidence.ConfirmsNoSpeech() || !input.Audio.NoSpeechEvidence.ConfirmsNoSpeech() {
		return []AudioCandidate{}, nil
	}
	windows, err := fixedAudioWindows(0, input.timelineEndSec(), options.Analysis)
	if err != nil {
		return nil, err
	}
	candidates := make([]AudioCandidate, 0, len(windows))
	for _, window := range windows {
		signals := []string{"local_visual_only", "no_speech_vad"}
		for _, event := range evidence.soundEvents {
			if event.StartSec < window.end && event.EndSec > window.start {
				signals = append(signals, "sound_event", "sound_event_"+string(event.Type))
			}
		}
		candidates = append(candidates, AudioCandidate{
			Segment: domain.CandidateSegment{
				EpisodeNumber: input.EpisodeNumber, StartSec: window.start, EndSec: window.end,
				SourceSignals: signals, LocalScore: 0.5,
			},
			EligibleUnits: []domain.SpeechUnit{}, ContextUnits: []domain.SpeechUnit{}, VisualOnly: true,
		})
	}
	return stabilizeAudioCandidates(candidates, options), nil
}

func reportAudioCandidateDiagnostic(input AudioCandidateInput, code, message string) {
	if input.Diagnostics != nil {
		input.Diagnostics(domain.Diagnostic{Code: code, Message: message, EpisodeNumber: input.EpisodeNumber})
	}
}
