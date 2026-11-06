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
			previous := groups[len(groups)-1][len(groups[len(groups)-1])-1].word
			gap := atom.word.StartSec - groupEnd
			if gap >= 0 && (sentenceEnded(previous.Text) || gap >= options.StatementPauseSec) {
				groups = append(groups, nil)
				groupEnd = atom.word.EndSec
			} else {
				groupEnd = math.Max(groupEnd, atom.word.EndSec)
			}
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], atom)
	}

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

func validWordAlignment(item domain.TranscriptItem) bool {
	var joined strings.Builder
	previousStart := 0.0
	for index, word := range item.Words {
		if !domain.ValidRange(word.StartSec, word.EndSec) ||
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
