package analysis

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"fengshen-slicer/generation_server/highlight/domain"
)

const (
	MaxExtensionSec = 8.0
	MaxClipSec      = 136.0
	SentenceGapSec  = 0.6
	ContextSec      = 15.0
)

type speechAtom struct {
	word     domain.TranscriptWord
	reliable bool
}

func BuildSpeechUnits(transcript domain.Transcript) []domain.SpeechUnit {
	return BuildSpeechUnitsWithOptions(transcript, Options{})
}

// BuildSpeechUnitsWithOptions groups complete statements using the configured
// pause threshold. Overlapping speech is still never split.
func BuildSpeechUnitsWithOptions(transcript domain.Transcript, options Options) []domain.SpeechUnit {
	return buildSpeechUnits(transcript, nil, options)
}

// BuildSpeechUnitsWithPauses additionally splits ASR units at measured pauses.
// Word timestamps may absorb a pause into one long token, so waiting for an
// inter-word gap leaves multi-sentence audio as one unselectable unit.
func BuildSpeechUnitsWithPauses(transcript domain.Transcript, pauses []domain.AudioInterval, options Options) []domain.SpeechUnit {
	return buildSpeechUnits(transcript, pauses, options)
}

func buildSpeechUnits(transcript domain.Transcript, pauses []domain.AudioInterval, options Options) []domain.SpeechUnit {
	options = options.WithDefaults()
	items := append([]domain.TranscriptItem(nil), transcript.Items...)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].StartSec == items[j].StartSec {
			return items[i].EndSec < items[j].EndSec
		}
		return items[i].StartSec < items[j].StartSec
	})

	atoms := make([]speechAtom, 0)
	for _, item := range items {
		if strings.TrimSpace(item.Text) == "" || !domain.ValidRange(item.StartSec, item.EndSec) {
			continue
		}
		if len(item.Words) > 0 && validWordAlignment(item) {
			for _, word := range item.Words {
				atoms = append(atoms, speechAtom{word: word, reliable: true})
			}
			continue
		}

		start, end := item.StartSec, item.EndSec
		for _, word := range item.Words {
			if domain.Finite(word.StartSec) {
				start = math.Min(start, word.StartSec)
			}
			if domain.Finite(word.EndSec) {
				end = math.Max(end, word.EndSec)
			}
		}
		atoms = append(atoms, speechAtom{
			word: domain.TranscriptWord{
				StartSec: start, EndSec: end, Text: item.Text, Probability: item.Probability,
			},
			reliable: len(item.Words) == 0 && IsTrustedSubtitleSource(transcript.Source),
		})
	}
	sort.SliceStable(atoms, func(i, j int) bool {
		if atoms[i].word.StartSec == atoms[j].word.StartSec {
			return atoms[i].word.EndSec < atoms[j].word.EndSec
		}
		return atoms[i].word.StartSec < atoms[j].word.StartSec
	})

	groups := make([][]speechAtom, 0)
	groupEnd := 0.0
	for _, atom := range atoms {
		if len(groups) == 0 {
			groups = append(groups, nil)
			groupEnd = atom.word.EndSec
		} else {
			previousAtom := groups[len(groups)-1][len(groups[len(groups)-1])-1]
			previous := previousAtom.word
			gap := atom.word.StartSec - groupEnd
			alignmentBoundary := !previousAtom.reliable || !atom.reliable
			if gap >= 0 && (alignmentBoundary || sentenceEnded(previous.Text) || gap >= options.StatementPauseSec) {
				groups = append(groups, nil)
				groupEnd = atom.word.EndSec
			} else {
				groupEnd = math.Max(groupEnd, atom.word.EndSec)
			}
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], atom)
	}
	groups = splitSpeechGroupsAtPauses(groups, pauses, options.StatementPauseSec)

	units := make([]domain.SpeechUnit, 0, len(groups))
	for index, group := range groups {
		unit := domain.SpeechUnit{
			ID: fmt.Sprintf("U%05d", index+1), StartSec: group[0].word.StartSec,
			EndSec: group[0].word.EndSec, AlignmentReliable: true,
			Words: make([]domain.TranscriptWord, 0, len(group)),
		}
		var text strings.Builder
		for _, atom := range group {
			unit.StartSec = math.Min(unit.StartSec, atom.word.StartSec)
			unit.EndSec = math.Max(unit.EndSec, atom.word.EndSec)
			unit.Words = append(unit.Words, atom.word)
			unit.AlignmentReliable = unit.AlignmentReliable && atom.reliable
			text.WriteString(atom.word.Text)
		}
		unit.Text = strings.TrimSpace(text.String())
		units = append(units, unit)
	}
	return units
}

func splitSpeechGroupsAtPauses(groups [][]speechAtom, pauses []domain.AudioInterval, threshold float64) [][]speechAtom {
	if len(groups) == 0 || len(pauses) == 0 {
		return groups
	}
	valid := make([]domain.AudioInterval, 0, len(pauses))
	for _, pause := range pauses {
		if pause.Validate() == nil && pause.EndSec-pause.StartSec >= threshold {
			valid = append(valid, pause)
		}
	}
	if len(valid) == 0 {
		return groups
	}
	sort.SliceStable(valid, func(i, j int) bool {
		if valid[i].StartSec != valid[j].StartSec {
			return valid[i].StartSec < valid[j].StartSec
		}
		return valid[i].EndSec < valid[j].EndSec
	})
	split := make([][]speechAtom, 0, len(groups))
	pauseIndex := 0
	for _, group := range groups {
		groupStart, groupEnd := group[0].word.StartSec, group[len(group)-1].word.EndSec
		for pauseIndex < len(valid) && valid[pauseIndex].EndSec <= groupStart {
			pauseIndex++
		}
		cuts := make(map[int]struct{})
		for index := pauseIndex; index < len(valid) && valid[index].StartSec < groupEnd; index++ {
			cut := sort.Search(len(group), func(atom int) bool {
				return group[atom].word.StartSec >= valid[index].StartSec
			})
			if cut > 0 && cut < len(group) {
				cuts[cut] = struct{}{}
			}
		}
		if len(cuts) == 0 {
			split = append(split, group)
			continue
		}
		start := 0
		for index := 1; index < len(group); index++ {
			if _, ok := cuts[index]; !ok {
				continue
			}
			split = append(split, group[start:index])
			start = index
		}
		split = append(split, group[start:])
	}
	return split
}

func EligibleUnits(units []domain.SpeechUnit, candidate domain.CandidateSegment, duration float64) []domain.SpeechUnit {
	return EligibleUnitsWithOptions(units, candidate, duration, Options{})
}

// EligibleUnitsWithOptions limits safe dialogue selections to the configured
// candidate context expansion.
func EligibleUnitsWithOptions(units []domain.SpeechUnit, candidate domain.CandidateSegment, duration float64, options Options) []domain.SpeechUnit {
	options = options.WithDefaults()
	lower := math.Max(0, candidate.StartSec-options.MaxContextExpansionSec)
	upper := math.Min(duration, candidate.EndSec+options.MaxContextExpansionSec)
	eligible := make([]domain.SpeechUnit, 0)
	for _, unit := range units {
		if unit.EndSec > candidate.StartSec && unit.StartSec < candidate.EndSec &&
			unit.StartSec >= lower && unit.EndSec <= upper {
			eligible = append(eligible, unit)
		}
	}
	return eligible
}

func ContextUnits(units []domain.SpeechUnit, candidate domain.CandidateSegment) []domain.SpeechUnit {
	context := make([]domain.SpeechUnit, 0)
	for _, unit := range units {
		if unit.EndSec > candidate.StartSec-ContextSec && unit.StartSec < candidate.EndSec+ContextSec {
			context = append(context, unit)
		}
	}
	return context
}

func IsASRSource(source string) bool {
	return strings.HasPrefix(source, "whisper-cli:") || strings.HasPrefix(source, "faster-whisper:")
}

func IsTrustedSubtitleSource(source string) bool {
	return strings.HasPrefix(source, "sidecar:") || strings.HasPrefix(source, "subtitle:")
}

// ValidateAudioTextSpeechUnit verifies that a unit may be exposed as an
// eligible audio_text_v1 selection. Trusted subtitles retain their segment
// envelope semantics; ASR selections additionally require word timestamps.
// Optional word probabilities retain their legacy semantics: when present, the
// same confidence thresholds are enforced at recall so unsafe units remain
// read-only context instead of reaching the model as choices.
func ValidateAudioTextSpeechUnit(unit domain.SpeechUnit, source string, duration float64, options Options) error {
	resolved, err := validatedOptions(options)
	if err != nil {
		return err
	}
	return validateAudioTextSpeechUnit(unit, source, duration, resolved)
}

func validateAudioTextSpeechUnit(unit domain.SpeechUnit, source string, duration float64, options Options) error {
	if strings.TrimSpace(unit.ID) == "" || strings.TrimSpace(unit.Text) == "" ||
		!domain.ValidRange(unit.StartSec, unit.EndSec) || unit.EndSec > duration {
		return fmt.Errorf("语句身份、文本或时间范围无效")
	}
	if !unit.AlignmentReliable {
		return fmt.Errorf("语音词对齐缺失或异常")
	}
	asr := IsASRSource(source)
	if asr && len(unit.Words) == 0 {
		return fmt.Errorf("ASR 语句缺少词级时间")
	}
	probabilities := make([]float64, 0, len(unit.Words))
	previousEnd := -1.0
	for _, word := range unit.Words {
		if err := word.Validate(); err != nil || word.StartSec < unit.StartSec || word.EndSec > unit.EndSec || word.StartSec < previousEnd {
			return fmt.Errorf("语音词级时间或置信度无效")
		}
		if word.Probability != nil {
			probabilities = append(probabilities, *word.Probability)
		}
		previousEnd = word.EndSec
	}
	if len(unit.Words) > 0 &&
		(unit.Words[0].StartSec != unit.StartSec || unit.Words[len(unit.Words)-1].EndSec != unit.EndSec) {
		return fmt.Errorf("语句首尾词级对齐不完整")
	}
	if len(probabilities) > 0 {
		total := 0.0
		for _, probability := range probabilities {
			total += probability
		}
		if total/float64(len(probabilities)) < options.MinMeanWordProbability {
			return fmt.Errorf("语音平均对齐置信度不足")
		}
	}
	if len(unit.Words) > 0 {
		for _, word := range []domain.TranscriptWord{unit.Words[0], unit.Words[len(unit.Words)-1]} {
			if word.Probability != nil && *word.Probability < options.MinBoundaryWordProbability {
				return fmt.Errorf("语音首尾对齐置信度不足")
			}
		}
	}
	return nil
}

func validWordAlignment(item domain.TranscriptItem) bool {
	var joined strings.Builder
	previousStart := 0.0
	for index, word := range item.Words {
		if word.Validate() != nil ||
			word.StartSec < item.StartSec || word.EndSec > item.EndSec ||
			(index > 0 && word.StartSec < previousStart) {
			return false
		}
		joined.WriteString(word.Text)
		previousStart = word.StartSec
	}
	return normalizeText(joined.String()) == normalizeText(item.Text)
}

func normalizeText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
}

func sentenceEnded(text string) bool {
	text = strings.TrimRight(text, "”\"'」』 \t\r\n")
	if text == "" {
		return false
	}
	last, size := utf8.DecodeLastRuneInString(text)
	if strings.ContainsRune("。！？!?…", last) {
		return true
	}
	if last != '.' {
		return false
	}
	if len(text) == size {
		return true
	}
	previous, _ := utf8.DecodeLastRuneInString(text[:len(text)-size])
	return !unicode.IsDigit(previous)
}
