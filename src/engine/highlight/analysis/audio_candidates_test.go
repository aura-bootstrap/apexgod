package analysis

import (
	"reflect"
	"strings"
	"testing"

	highlightaudio "fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
)

func audioProbability(value float64) *float64 { return &value }

func audioCandidateTestOptions() AudioCandidateOptions {
	analysis := DefaultOptions()
	analysis.CandidateMinSec = 5
	analysis.CandidateTargetSec = 20
	analysis.CandidateMaxSec = 25
	analysis.LongShotStepSec = 10
	analysis.MinCandidateStartGapSec = 0
	analysis.StatementPauseSec = 1
	analysis.MaxContextExpansionSec = 5
	analysis.MaxEventDurationSec = 25
	analysis.DuplicateOverlapRatio = 1
	return AudioCandidateOptions{Analysis: analysis, CandidateWorkers: 2}
}

func audioCandidateInput(transcript domain.Transcript, duration float64) AudioCandidateInput {
	return AudioCandidateInput{
		EpisodeNumber: 1, Transcript: transcript,
		Audio: highlightaudio.AudioAnalysis{DurationSec: duration},
	}
}

func continuousSubtitle(count int) domain.Transcript {
	rows := make([][3]interface{}, 0, count)
	for index := 0; index < count; index++ {
		start := float64(index * 5)
		rows = append(rows, [3]interface{}{start, start + 5, "完整语句。"})
	}
	return transcriptRows(rows...)
}

func candidateRanges(candidates []AudioCandidate) [][2]float64 {
	ranges := make([][2]float64, len(candidates))
	for index, candidate := range candidates {
		ranges[index] = [2]float64{candidate.Segment.StartSec, candidate.Segment.EndSec}
	}
	return ranges
}

func hasCandidateSignal(candidate AudioCandidate, signal string) bool {
	for _, current := range candidate.Segment.SourceSignals {
		if current == signal {
			return true
		}
	}
	return false
}

func TestAudioTextRejectsMissingWordsLowConfidenceAndUnsafeBoundaries(t *testing.T) {
	tests := []struct {
		name         string
		transcript   domain.Transcript
		wantEligible bool
	}{
		{
			name:         "valid word timing and confidence",
			wantEligible: true,
			transcript: domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
				StartSec: 0, EndSec: 10, Text: "完整台词。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 10, Text: "完整台词。", Probability: audioProbability(0.9)}},
			}}},
		},
		{
			name: "missing words",
			transcript: domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
				StartSec: 0, EndSec: 10, Text: "完整台词。",
			}}},
		},
		{
			name:         "optional probability preserves legacy semantics",
			wantEligible: true,
			transcript: domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
				StartSec: 0, EndSec: 10, Text: "完整台词。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 10, Text: "完整台词。"}},
			}}},
		},
		{
			name: "low confidence",
			transcript: domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
				StartSec: 0, EndSec: 10, Text: "完整台词。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 10, Text: "完整台词。", Probability: audioProbability(0.2)}},
			}}},
		},
		{
			name: "low boundary confidence",
			transcript: domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
				StartSec: 0, EndSec: 10, Text: "完整台词。", Words: []domain.TranscriptWord{
					{StartSec: 0, EndSec: 5, Text: "完整", Probability: audioProbability(0.2)},
					{StartSec: 5, EndSec: 10, Text: "台词。", Probability: audioProbability(0.9)},
				},
			}}},
		},
		{
			name: "unreliable word envelope",
			transcript: domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
				StartSec: 0, EndSec: 10, Text: "完整台词。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 11, Text: "完整台词。", Probability: audioProbability(0.9)}},
			}}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			diagnostics := []domain.Diagnostic{}
			input := audioCandidateInput(test.transcript, 10)
			input.Diagnostics = func(diagnostic domain.Diagnostic) { diagnostics = append(diagnostics, diagnostic) }
			options := audioCandidateTestOptions()
			options.Analysis.CandidateTargetSec = 10
			options.Analysis.CandidateMaxSec = 20
			options.Analysis.MaxEventDurationSec = 20
			options.Analysis.LongShotStepSec = 5
			candidates, err := BuildAudioCandidates(input, options)
			if err != nil {
				t.Fatal(err)
			}
			if test.wantEligible {
				if len(candidates) != 1 || len(candidates[0].EligibleUnits) != 1 || !candidates[0].EligibleUnits[0].AlignmentReliable {
					t.Fatalf("valid audio-text unit rejected: %+v", candidates)
				}
				return
			}
			if len(candidates) != 0 || len(diagnostics) == 0 {
				t.Fatalf("unsafe ASR unit became selectable: candidates=%+v diagnostics=%+v", candidates, diagnostics)
			}
		})
	}
}

func TestAudioCandidatesSplitLongASRUnitByMeasuredPauses(t *testing.T) {
	transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
		StartSec: 0, EndSec: 31, Text: "甲乙丙丁戊己",
		Words: []domain.TranscriptWord{
			{StartSec: 0, EndSec: 2, Text: "甲"},
			{StartSec: 2, EndSec: 6, Text: "乙"},
			{StartSec: 6, EndSec: 20, Text: "丙"},
			{StartSec: 20, EndSec: 21, Text: "丁"},
			{StartSec: 21, EndSec: 30, Text: "戊"},
			{StartSec: 30, EndSec: 31, Text: "己"},
		},
	}}}
	options := audioCandidateTestOptions()
	withoutPauses, err := BuildAudioCandidates(audioCandidateInput(transcript, 31), options)
	if err != nil {
		t.Fatal(err)
	}
	if len(withoutPauses) != 0 {
		t.Fatalf("超长单元不应绕过候选上限: %+v", withoutPauses)
	}
	input := audioCandidateInput(transcript, 31)
	input.Pauses = []domain.AudioInterval{{StartSec: 6.2, EndSec: 12}, {StartSec: 21, EndSec: 22}}
	candidates, err := BuildAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) == 0 {
		t.Fatal("实测停顿未产生可召回候选")
	}
	for _, candidate := range candidates {
		for _, unit := range candidate.EligibleUnits {
			if unit.EndSec-unit.StartSec >= 30 {
				t.Fatalf("超长单元仍进入候选: %+v", candidate)
			}
		}
	}
}

func TestAudioCandidatesIsolateUnsafeUnitsFromReliableBlocks(t *testing.T) {
	tests := []struct {
		name  string
		words []domain.TranscriptWord
	}{
		{name: "invalid alignment", words: []domain.TranscriptWord{{StartSec: 10, EndSec: 20}}},
		{name: "low confidence", words: []domain.TranscriptWord{{StartSec: 10, EndSec: 20, Text: "异常中句。", Probability: audioProbability(0.2)}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{
				{StartSec: 0, EndSec: 10, Text: "可靠前句。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 10, Text: "可靠前句。", Probability: audioProbability(0.9)}}},
				{StartSec: 10, EndSec: 20, Text: "异常中句。", Words: test.words},
				{StartSec: 20, EndSec: 30, Text: "可靠后句。", Words: []domain.TranscriptWord{{StartSec: 20, EndSec: 30, Text: "可靠后句。", Probability: audioProbability(0.9)}}},
			}}
			options := audioCandidateTestOptions()
			options.Analysis.CandidateTargetSec = 20
			options.Analysis.CandidateMaxSec = 20
			options.Analysis.MaxEventDurationSec = 20
			options.Analysis.LongShotStepSec = 5
			diagnostics := []domain.Diagnostic{}
			input := audioCandidateInput(transcript, 30)
			input.Diagnostics = func(diagnostic domain.Diagnostic) { diagnostics = append(diagnostics, diagnostic) }
			candidates, err := BuildAudioCandidates(input, options)
			if err != nil {
				t.Fatal(err)
			}
			want := [][2]float64{{0, 10}, {20, 30}}
			if got := candidateRanges(candidates); !reflect.DeepEqual(got, want) {
				t.Fatalf("异常语句污染可靠候选块: got=%v want=%v", got, want)
			}
			if len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, "U00002") {
				t.Fatalf("异常语句诊断错误: %+v", diagnostics)
			}
		})
	}
}

func TestStableSpeechUnitIDsSurviveRepeatedRecallAndContextMapping(t *testing.T) {
	transcript := transcriptRows(
		[3]interface{}{30.0, 35.0, "后文。"},
		[3]interface{}{0.0, 5.0, "第一句。"},
		[3]interface{}{5.2, 10.0, "第二句。"},
	)
	options := audioCandidateTestOptions()
	options.Analysis.CandidateMaxSec = 30
	options.Analysis.MaxEventDurationSec = 30
	options.Analysis.MaxContextExpansionSec = 25
	first, err := BuildAudioCandidates(audioCandidateInput(transcript, 40), options)
	if err != nil {
		t.Fatal(err)
	}
	reversed := transcriptRows(
		[3]interface{}{5.2, 10.0, "第二句。"},
		[3]interface{}{30.0, 35.0, "后文。"},
		[3]interface{}{0.0, 5.0, "第一句。"},
	)
	second, err := BuildAudioCandidates(audioCandidateInput(reversed, 40), options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("stable IDs/candidates changed across repeated recall:\nfirst=%+v\nsecond=%+v", first, second)
	}
	if len(first) != 2 || len(first[0].EligibleUnits) != 2 || first[0].EligibleUnits[0].ID != "U00001" ||
		first[0].EligibleUnits[1].ID != "U00002" || first[1].EligibleUnits[0].ID != "U00003" {
		t.Fatalf("continuous stable unit IDs = %+v", first)
	}
	if len(first[0].ContextUnits) != 1 || first[0].ContextUnits[0].ID != "U00003" {
		t.Fatalf("context no longer maps to the same stable unit ID: %+v", first[0].ContextUnits)
	}
}

func TestAudioCandidatePublicOptionsValidateBoundariesAndWorkers(t *testing.T) {
	defaults := (AudioCandidateOptions{}).WithDefaults()
	if defaults.CandidateWorkers != 2 || defaults.MaxCandidatesPerEpisode != 0 || defaults.LocalVisionAvailable {
		t.Fatalf("audio candidate defaults = %+v", defaults)
	}
	if err := defaults.Validate(); err != nil {
		t.Fatal(err)
	}
	configured := audioCandidateTestOptions()
	configured.CandidateWorkers = 4
	configured.MaxCandidatesPerEpisode = 7
	if configured.WorkerCount() != 4 || configured.MaxCandidatesPerEpisode != 7 {
		t.Fatalf("public workers/limit were not retained: %+v", configured)
	}
	for _, test := range []struct {
		name   string
		mutate func(*AudioCandidateOptions)
	}{
		{name: "negative candidate limit", mutate: func(o *AudioCandidateOptions) { o.MaxCandidatesPerEpisode = -1 }},
		{name: "candidate limit too large", mutate: func(o *AudioCandidateOptions) { o.MaxCandidatesPerEpisode = 10000 }},
		{name: "workers too large", mutate: func(o *AudioCandidateOptions) { o.CandidateWorkers = 5 }},
		{name: "long speech step exceeds target", mutate: func(o *AudioCandidateOptions) { o.Analysis.LongShotStepSec = o.Analysis.CandidateTargetSec + 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := audioCandidateTestOptions()
			test.mutate(&options)
			if err := options.Validate(); err == nil {
				t.Fatalf("invalid public options accepted: %+v", options)
			}
		})
	}
}

func TestAudioCandidatesGroupStatementsAtPausesWithinDurationLimits(t *testing.T) {
	transcript := transcriptRows(
		[3]interface{}{0.0, 4.0, "第一句。"},
		[3]interface{}{5.0, 9.0, "第二句。"},
		[3]interface{}{20.0, 24.0, "第三句。"},
		[3]interface{}{25.0, 29.0, "第四句。"},
	)
	options := audioCandidateTestOptions()
	options.Analysis.CandidateTargetSec = 8
	options.Analysis.CandidateMaxSec = 15
	options.Analysis.MaxEventDurationSec = 15
	options.Analysis.LongShotStepSec = 4
	input := audioCandidateInput(transcript, 35)
	input.Pauses = []domain.AudioInterval{{StartSec: 4, EndSec: 5}, {StartSec: 24, EndSec: 25}}
	candidates, err := BuildAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]float64{{0, 9}, {20, 29}}
	if got := candidateRanges(candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("statement/pause groups = %v, want %v", got, want)
	}
	for _, candidate := range candidates {
		duration := candidate.Segment.EndSec - candidate.Segment.StartSec
		if duration < options.Analysis.CandidateMinSec || duration > options.Analysis.CandidateMaxSec ||
			duration > options.Analysis.MaxEventDurationSec || !hasCandidateSignal(candidate, "statement_boundary") ||
			!hasCandidateSignal(candidate, "speech_pause") {
			t.Fatalf("candidate duration/signals violate public options: %+v", candidate)
		}
	}
}

func TestLongContinuousSpeechUsesFixedStepWindowsAndTail(t *testing.T) {
	options := audioCandidateTestOptions()
	candidates, err := BuildAudioCandidates(audioCandidateInput(continuousSubtitle(11), 55), options)
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]float64{{0, 20}, {10, 30}, {20, 40}, {30, 50}, {40, 55}}
	if got := candidateRanges(candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("fixed-step long speech windows = %v, want %v", got, want)
	}
	for _, candidate := range candidates {
		if !hasCandidateSignal(candidate, "long_speech_window") || len(candidate.EligibleUnits) == 0 {
			t.Fatalf("long speech window lost its audit signal or units: %+v", candidate)
		}
	}
}

func TestAudioCandidateContextExpansionIsReadOnlyAndIneligible(t *testing.T) {
	options := audioCandidateTestOptions()
	options.Analysis.CandidateTargetSec = 10
	options.Analysis.CandidateMaxSec = 20
	options.Analysis.MaxEventDurationSec = 20
	options.Analysis.MaxContextExpansionSec = 5
	candidates, err := BuildAudioCandidates(audioCandidateInput(continuousSubtitle(6), 30), options)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 3 {
		t.Fatalf("context test candidates = %+v", candidateRanges(candidates))
	}
	middle := candidates[1]
	if len(middle.EligibleUnits) != 2 || middle.EligibleUnits[0].ID != "U00003" || middle.EligibleUnits[1].ID != "U00004" {
		t.Fatalf("middle eligible units = %+v", middle.EligibleUnits)
	}
	if len(middle.ContextUnits) != 2 || middle.ContextUnits[0].ID != "U00002" || middle.ContextUnits[1].ID != "U00005" {
		t.Fatalf("read-only context units = %+v", middle.ContextUnits)
	}
	for _, context := range middle.ContextUnits {
		for _, eligible := range middle.EligibleUnits {
			if context.ID == eligible.ID {
				t.Fatalf("context unit %s is also selectable", context.ID)
			}
		}
	}
	original := candidates[0].EligibleUnits[1].Text
	middle.ContextUnits[0].Text = "被调用方修改"
	middle.ContextUnits[0].Words[0].Text = "被调用方修改"
	if candidates[0].EligibleUnits[1].Text != original || candidates[0].EligibleUnits[1].Words[0].Text != original {
		t.Fatal("context mutation changed an eligible unit; context is not read-only")
	}
}

func TestSpeakerHintsAndOverlapGuardProtectCandidateBoundaries(t *testing.T) {
	t.Run("speaker evidence is optional and reliable changes hint boundaries", func(t *testing.T) {
		transcript := continuousSubtitle(6)
		options := audioCandidateTestOptions()
		options.Analysis.CandidateMinSec = 5
		options.Analysis.CandidateTargetSec = 15
		options.Analysis.CandidateMaxSec = 25
		options.Analysis.MaxEventDurationSec = 25
		input := audioCandidateInput(transcript, 30)
		input.SpeakerChanges = []SpeakerChange{{TimeSec: 10, Reliable: true}}
		candidates, err := BuildAudioCandidates(input, options)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) < 2 || candidates[0].Segment.EndSec != 10 || candidates[1].Segment.StartSec != 10 {
			t.Fatalf("reliable speaker change did not hint a boundary: %+v", candidateRanges(candidates))
		}
		if !hasCandidateSignal(candidates[1], "speaker_change") {
			t.Fatalf("speaker boundary hint is not auditable: %+v", candidates[1].Segment.SourceSignals)
		}
		input.SpeakerChanges = nil
		withoutSpeakers, err := BuildAudioCandidates(input, options)
		if err != nil || len(withoutSpeakers) == 0 {
			t.Fatalf("missing diarization blocked audio-text recall: candidates=%+v err=%v", withoutSpeakers, err)
		}
	})

	t.Run("overlap is expanded rather than split", func(t *testing.T) {
		transcript := transcriptRows(
			[3]interface{}{0.0, 10.0, "第一人。"},
			[3]interface{}{10.0, 20.0, "第二人。"},
		)
		options := audioCandidateTestOptions()
		options.Analysis.CandidateTargetSec = 20
		options.Analysis.CandidateMaxSec = 30
		options.Analysis.MaxEventDurationSec = 30
		input := audioCandidateInput(transcript, 30)
		input.Audio.Overlaps = []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 18, EndSec: 22}, Confidence: 0.8}}
		candidates, err := BuildAudioCandidates(input, options)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 1 || candidates[0].Segment.EndSec != 22 {
			t.Fatalf("candidate cut through protected overlap: %+v", candidateRanges(candidates))
		}
		if !hasCandidateSignal(candidates[0], "overlap_guard") {
			t.Fatalf("overlap guard signal missing: %+v", candidates[0].Segment.SourceSignals)
		}
	})
}

func TestDialogueAudioCandidateWholeStatementDurationGuards(t *testing.T) {
	input, items := wholeStatementProjectionInput()
	input.Transcript.Items = items
	options := DefaultOptions()
	units := BuildSpeechUnitsWithOptions(input.Transcript, options)
	safe, err := safeAudioTextUnits(input, units, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"candidate maximum", "event maximum", "minimum", "unsafe start", "unsafe end"} {
		t.Run(name, func(t *testing.T) {
			current := options
			start, end := 30.0, 90.0
			currentSafe := make(map[string]bool, len(safe))
			for id, valid := range safe {
				currentSafe[id] = valid
			}
			switch name {
			case "candidate maximum":
				current.CandidateMaxSec = 60
			case "event maximum":
				// Exercise the independent guard even though public options also
				// require the event maximum to cover the candidate maximum.
				current.MaxEventDurationSec = 60
			case "minimum":
				end = 35
			case "unsafe start":
				currentSafe[units[4].ID] = false // [28,35] crosses start=30.
			case "unsafe end":
				currentSafe[units[12].ID] = false // [84,91] crosses end=90.
			}
			if candidate, ok := makeDialogueAudioCandidate(input, units, currentSafe, audioCandidateEvidence{}, start, end, true, current); ok {
				t.Fatalf("whole-statement expansion bypassed %s: %+v", name, candidate.Segment)
			}
		})
	}
}

func TestAudioCandidateStableGapDeduplicationAndLimit(t *testing.T) {
	options := audioCandidateTestOptions()
	options.Analysis.DuplicateOverlapRatio = 0.5
	options.Analysis.MinCandidateStartGapSec = 15
	options.MaxCandidatesPerEpisode = 2
	input := audioCandidateInput(continuousSubtitle(12), 60)
	first, err := BuildAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("candidate ordering changed between identical runs")
	}
	want := [][2]float64{{0, 20}, {20, 40}}
	if got := candidateRanges(first); !reflect.DeepEqual(got, want) {
		t.Fatalf("gap/dedup/per-episode limit = %v, want %v", got, want)
	}
	duplicate := append([]AudioCandidate(nil), first...)
	duplicate = append(duplicate, first[0])
	stabilized := stabilizeAudioCandidates(duplicate, options)
	if len(stabilized) != 2 {
		t.Fatalf("exact duplicate candidate was retained: %+v", candidateRanges(stabilized))
	}
}

func TestVisualOnlyWindowsRequireReliableEvidenceAndUsableLocalVision(t *testing.T) {
	evidence := &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: true}
	transcript := domain.Transcript{Source: "whisper-cli:test", ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
	input := audioCandidateInput(transcript, 45)
	input.Audio.NoSpeechEvidence = evidence
	input.Audio.SoundEvents = []domain.SoundEvent{{Type: domain.SoundEventTypeLaughter, StartSec: 12, EndSec: 13, Confidence: 0.9}}

	candidates, err := BuildAudioCandidates(input, audioCandidateTestOptions())
	if err != nil || len(candidates) != 0 {
		t.Fatalf("default visual-disabled gate produced candidates: %+v err=%v", candidates, err)
	}

	localOptions := audioCandidateTestOptions()
	localOptions.LocalVisionAvailable = true
	for _, test := range []struct {
		name   string
		mutate func(*AudioCandidateInput)
	}{
		{name: "unconfirmed transcript", mutate: func(i *AudioCandidateInput) {
			i.Transcript.ConfirmedNoSpeech = false
			i.Transcript.NoSpeechEvidence = nil
		}},
		{name: "unreliable audio VAD", mutate: func(i *AudioCandidateInput) {
			i.Audio.NoSpeechEvidence = &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: false}
		}},
		{name: "non-ASR source", mutate: func(i *AudioCandidateInput) { i.Transcript.Source = "sidecar:empty" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := input
			test.mutate(&current)
			candidates, err := BuildAudioCandidates(current, localOptions)
			if err != nil || len(candidates) != 0 {
				t.Fatalf("visual gate bypass = %+v err=%v", candidates, err)
			}
		})
	}

	candidates, err = BuildAudioCandidates(input, localOptions)
	if err != nil || len(candidates) == 0 {
		t.Fatalf("valid local visual windows were not recalled: %+v err=%v", candidates, err)
	}
	foundSoundEvent := false
	for _, candidate := range candidates {
		if !candidate.VisualOnly || len(candidate.EligibleUnits) != 0 || len(candidate.ContextUnits) != 0 ||
			!hasCandidateSignal(candidate, "local_visual_only") || !hasCandidateSignal(candidate, "no_speech_vad") {
			t.Fatalf("invalid visual-only candidate: %+v", candidate)
		}
		if hasCandidateSignal(candidate, "sound_event_laughter") {
			foundSoundEvent = true
		}
		for _, signal := range candidate.Segment.SourceSignals {
			if strings.Contains(signal, "cloud") || strings.Contains(signal, "contact") {
				t.Fatalf("visual window implies forbidden cloud/contact-sheet path: %s", signal)
			}
		}
	}
	if !foundSoundEvent {
		t.Fatal("sound event did not contribute to visual window recall signals")
	}
}

func TestAudioCandidatesClampToShorterMediaTimeline(t *testing.T) {
	const wavDuration = 65.1784375
	const mediaDuration = 65.166667
	item := func(start, end float64, text string) domain.TranscriptItem {
		return domain.TranscriptItem{StartSec: start, EndSec: end, Text: text,
			Words: []domain.TranscriptWord{{StartSec: start, EndSec: end, Text: text, Probability: audioProbability(0.9)}}}
	}
	tr := domain.Transcript{Source: "whisper-cli:stream-v1:test", Items: []domain.TranscriptItem{
		item(0, 20, "第一句。"), item(20, 40, "第二句。"), item(40, 60, "第三句。"), item(60, wavDuration, "收尾句。"),
	}}
	options := audioCandidateTestOptions()
	options.Analysis.CandidateMaxSec = 30
	options.Analysis.MaxEventDurationSec = 30

	input := audioCandidateInput(tr, wavDuration)
	input.MediaDurationSec = mediaDuration
	candidates, err := BuildAudioCandidates(input, options)
	if err != nil || len(candidates) == 0 {
		t.Fatalf("clamped recall failed: count=%d err=%v", len(candidates), err)
	}
	tailFound := false
	for _, candidate := range candidates {
		if candidate.Segment.EndSec > mediaDuration {
			t.Fatalf("candidate [%g,%g] exceeds media timeline %g", candidate.Segment.StartSec, candidate.Segment.EndSec, mediaDuration)
		}
		if candidate.Segment.EndSec == mediaDuration {
			tailFound = true
		}
		units := append(append([]domain.SpeechUnit{}, candidate.EligibleUnits...), candidate.ContextUnits...)
		for _, unit := range units {
			if unit.EndSec > mediaDuration {
				t.Fatalf("unit %s ends at %g beyond media %g", unit.ID, unit.EndSec, mediaDuration)
			}
			if err := ValidateAudioTextSpeechUnit(unit, tr.Source, mediaDuration, options.Analysis); err != nil {
				t.Fatalf("clamped unit %s lost valid alignment: %v", unit.ID, err)
			}
		}
	}
	if !tailFound {
		t.Fatal("tail candidate was lost instead of clamped to the media timeline")
	}
	if tr.Items[3].EndSec != wavDuration || tr.Items[3].Words[0].EndSec != wavDuration {
		t.Fatal("clamp mutated the caller's transcript evidence")
	}

	input.MediaDurationSec = 0
	unclamped, err := BuildAudioCandidates(input, options)
	if err != nil {
		t.Fatal(err)
	}
	wavTail := false
	for _, candidate := range unclamped {
		if candidate.Segment.EndSec == wavDuration {
			wavTail = true
		}
	}
	if !wavTail {
		t.Fatal("without a media bound recall no longer reaches the audio timeline end")
	}
}

func TestAudioCandidatesDropAudioOnlyTailStatementsAndWords(t *testing.T) {
	options := audioCandidateTestOptions()
	options.Analysis.CandidateMaxSec = 30
	options.Analysis.MaxEventDurationSec = 30
	tr := domain.Transcript{Source: "whisper-cli:stream-v1:test", Items: []domain.TranscriptItem{
		{StartSec: 0, EndSec: 20, Text: "第一句。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 20, Text: "第一句。", Probability: audioProbability(0.9)}}},
		{StartSec: 20, EndSec: 40, Text: "第二句。", Words: []domain.TranscriptWord{{StartSec: 20, EndSec: 40, Text: "第二句。", Probability: audioProbability(0.9)}}},
		{StartSec: 40, EndSec: 55, Text: "第三句。", Words: []domain.TranscriptWord{{StartSec: 40, EndSec: 55, Text: "第三句。", Probability: audioProbability(0.9)}}},
		{StartSec: 55, EndSec: 60.2, Text: "前半。后半。", Words: []domain.TranscriptWord{
			{StartSec: 55, EndSec: 60, Text: "前半。", Probability: audioProbability(0.9)},
			{StartSec: 60.05, EndSec: 60.2, Text: "后半。", Probability: audioProbability(0.9)},
		}},
		{StartSec: 60.05, EndSec: 60.2, Text: "尾巴。", Words: []domain.TranscriptWord{{StartSec: 60.05, EndSec: 60.2, Text: "尾巴。", Probability: audioProbability(0.9)}}},
	}}
	input := audioCandidateInput(tr, 60.2)
	input.MediaDurationSec = 60
	candidates, err := BuildAudioCandidates(input, options)
	if err != nil || len(candidates) == 0 {
		t.Fatalf("clamped recall failed: count=%d err=%v", len(candidates), err)
	}
	trimmedFound := false
	for _, candidate := range candidates {
		if candidate.Segment.EndSec > 60 {
			t.Fatalf("candidate [%g,%g] exceeds media timeline", candidate.Segment.StartSec, candidate.Segment.EndSec)
		}
		units := append(append([]domain.SpeechUnit{}, candidate.EligibleUnits...), candidate.ContextUnits...)
		for _, unit := range units {
			if unit.EndSec > 60 || strings.Contains(unit.Text, "后半") || strings.Contains(unit.Text, "尾巴") {
				t.Fatalf("audio-only tail leaked into unit %s [%g,%g] %q", unit.ID, unit.StartSec, unit.EndSec, unit.Text)
			}
			if unit.StartSec == 55 {
				trimmedFound = true
				if unit.Text != "前半。" || unit.EndSec != 60 {
					t.Fatalf("trimmed tail unit lost text or boundary: %+v", unit)
				}
				if err := ValidateAudioTextSpeechUnit(unit, tr.Source, 60, options.Analysis); err != nil {
					t.Fatalf("trimmed tail unit lost valid alignment: %v", err)
				}
			}
		}
	}
	if !trimmedFound {
		t.Fatal("trimmed tail statement never reached recall")
	}
}
