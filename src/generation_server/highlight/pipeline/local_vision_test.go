package pipeline

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

type localVisionScorer struct {
	mu         sync.Mutex
	requests   []scoring.CandidateInput
	eventsByID map[int][]*scoring.RawEvent
	failByID   map[int]error
	onCall     func(context.Context)
}

func (f *localVisionScorer) ScoreEvents(ctx context.Context, request scoring.CandidateInput) ([]*scoring.RawEvent, error) {
	if f.onCall != nil {
		f.onCall(ctx)
	}
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	if err := f.failByID[request.CandidateIndex]; err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if events, ok := f.eventsByID[request.CandidateIndex]; ok {
		return events, nil
	}
	return []*scoring.RawEvent{localVisionEvent(request, 0.5)}, nil
}

func (f *localVisionScorer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func localVisionEvent(request scoring.CandidateInput, visualScore float64) *scoring.RawEvent {
	event := &scoring.RawEvent{
		HighlightScore: 0.9, ConflictScore: 0.8, EmotionScore: 0.8, ReversalScore: 0.8,
		VisualScore: visualScore, HookScore: 0.8, CompletenessScore: 0.9,
		Title: "本地视觉高光", Reason: "本地视觉证据有效", Tags: []string{"视觉"}, IncludeInCompilation: true,
	}
	if len(request.EligibleUnits) == 0 {
		start, end := request.StartSec+1, request.EndSec-1
		event.RecommendedStartSec, event.RecommendedEndSec = &start, &end
		return event
	}
	startID := request.EligibleUnits[0].ID
	endID := request.EligibleUnits[len(request.EligibleUnits)-1].ID
	event.StartUnitID, event.EndUnitID = &startID, &endID
	return event
}

func TestAudioTextPipelineGatesLocalVisionContactSheets(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			transcript := audioTextTranscript(5)
			options := audioTextOptions(t, 1)
			options.LocalVisionAvailable = enabled
			textScorer := &audioTextScorer{}
			visionScorer := &localVisionScorer{}
			mediaClient := &audioTextMedia{duration: 30}
			result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
				Scorer: textScorer, LocalVision: visionScorer, Media: mediaClient, AudioPreparer: &fakePipelineAudioPreparer{},
				AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}},
				Transcriber:   &fakePreparedTranscriber{transcript: transcript},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Selected) != 1 {
				t.Fatalf("dialogue text result changed: %+v", result)
			}
			_, sheets := mediaClient.visualCalls()
			wantCalls := 0
			if enabled {
				wantCalls = 1
			}
			if sheets != wantCalls || visionScorer.callCount() != wantCalls {
				t.Fatalf("local vision gate mismatch: sheets=%d scores=%d want=%d", sheets, visionScorer.callCount(), wantCalls)
			}
			if len(textScorer.requests) != 1 || textScorer.requests[0].ContactSheetPath != "" || textScorer.requests[0].Image != nil || textScorer.requests[0].AudioFeatures == nil {
				t.Fatalf("text scorer acquired visual input: %+v", textScorer.requests)
			}
			if enabled {
				request := visionScorer.requests[0]
				if request.ContactSheetPath == "" || request.Image != nil || request.AudioFeatures != nil || request.AnalysisChain == domain.AnalysisChainAudioTextV1 {
					t.Fatalf("visual review did not use a separate local-only request: %+v", request)
				}
			}
		})
	}
}

func TestAudioTextPipelineMergesLocalVisionScoreDeterministically(t *testing.T) {
	transcript := audioTextTranscript(5)
	run := func(textScore float64, visualScore float64, mismatchIDs bool) AnalysisResult {
		options := audioTextOptions(t, 1)
		options.LocalVisionAvailable = true
		textScorer := &audioTextScorer{}
		textScorer.eventsByID = map[int][]*scoring.RawEvent{0: {{
			HighlightScore: textScore, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
			HookScore: 0.9, CompletenessScore: 0.9, StartUnitID: audioTextStringPointer("U00001"), EndUnitID: audioTextStringPointer("U00001"),
			Title: "文本标题", Reason: "文本理由", Tags: []string{"文本"}, IncludeInCompilation: true,
		}}}
		visionScorer := &localVisionScorer{}
		visualEvent := localVisionEvent(scoring.CandidateInput{EligibleUnits: []domain.SpeechUnit{{ID: "U00001"}}}, visualScore)
		visualEvent.CompletenessScore = 0.1
		visualEvent.RecommendedStartSec, visualEvent.RecommendedEndSec = audioTextFloatPointer(0), audioTextFloatPointer(1)
		if mismatchIDs {
			visualEvent.StartUnitID = audioTextStringPointer("U99999")
		}
		visionScorer.eventsByID = map[int][]*scoring.RawEvent{0: {visualEvent}}
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: textScorer, LocalVision: visionScorer, Media: &audioTextMedia{duration: 30}, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	merged := run(0.95, 0.5, false)
	if len(merged.Selected) != 1 || math.Abs(merged.Selected[0].Highlight.FinalScore-0.86) > 1e-12 {
		t.Fatalf("0.8/0.2 merge mismatch: %+v", merged.Selected)
	}
	if merged.Selected[0].Highlight.StartSec != 5 || merged.Selected[0].Highlight.EndSec != 15 {
		t.Fatalf("visual input changed safe text boundaries: %+v", merged.Selected[0].Highlight)
	}
	if len(run(0.65, 1, false).Selected) != 0 {
		t.Fatal("visual score rescued an event below the independent text threshold")
	}
	if len(run(0.71, 0, false).Selected) != 0 {
		t.Fatal("merged score bypassed the highlight threshold")
	}
	mismatched := run(0.95, 0.5, true)
	if len(mismatched.Selected) != 1 || mismatched.Selected[0].Highlight.FinalScore != 0.95 {
		t.Fatalf("mismatched visual IDs changed the text event: %+v", mismatched.Selected)
	}

	for _, test := range []struct {
		text, visual, want float64
	}{{0.95, 0.5, 0.86}, {0.73, 0.37, 0.658}, {0.70, 1, 0.76}} {
		textEvent := &scoring.RawEvent{HighlightScore: test.text, StartUnitID: audioTextStringPointer("U00001"), EndUnitID: audioTextStringPointer("U00001")}
		visualEvent := localVisionEvent(scoring.CandidateInput{EligibleUnits: []domain.SpeechUnit{{ID: "U00001"}}}, test.visual)
		got, ok := mergeLocalVisionScore(textEvent, []*scoring.RawEvent{visualEvent}, 0)
		if !ok || math.Abs(got-test.want) > 1e-12 {
			t.Fatalf("merge precision: text=%g visual=%g got=%g ok=%v want=%g", test.text, test.visual, got, ok, test.want)
		}
	}
	firstText := &scoring.RawEvent{HighlightScore: 0.9, StartUnitID: audioTextStringPointer("U00001"), EndUnitID: audioTextStringPointer("U00001")}
	secondText := &scoring.RawEvent{HighlightScore: 0.8, StartUnitID: audioTextStringPointer("U00002"), EndUnitID: audioTextStringPointer("U00002")}
	visualEvents := []*scoring.RawEvent{
		localVisionEvent(scoring.CandidateInput{EligibleUnits: []domain.SpeechUnit{{ID: "U00001"}}}, 0.25),
		localVisionEvent(scoring.CandidateInput{EligibleUnits: []domain.SpeechUnit{{ID: "U00002"}}}, 0.75),
	}
	first, firstOK := mergeLocalVisionScore(firstText, visualEvents, 0)
	second, secondOK := mergeLocalVisionScore(secondText, visualEvents, 1)
	if !firstOK || !secondOK || math.Abs(first-0.77) > 1e-12 || math.Abs(second-0.79) > 1e-12 {
		t.Fatalf("visual event order mismatch: first=%g/%v second=%g/%v", first, firstOK, second, secondOK)
	}
	if _, ok := mergeLocalVisionScore(firstText, visualEvents, 1); ok {
		t.Fatal("visual event from another text event was merged")
	}
}

func TestAudioTextPipelineVisualScoreCannotRescueInvalidBoundaries(t *testing.T) {
	transcript := audioTextTranscript(5)
	options := audioTextOptions(t, 1)
	options.LocalVisionAvailable = true
	invalidID := "U99999"
	textScorer := &audioTextScorer{eventsByID: map[int][]*scoring.RawEvent{0: {{
		HighlightScore: 0.95, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		VisualScore: 0.9, HookScore: 0.9, CompletenessScore: 0.95,
		StartUnitID: &invalidID, EndUnitID: &invalidID, Title: "非法边界", Reason: "伪造语句",
		Tags: []string{"剧情"}, IncludeInCompilation: true,
	}}}}
	visionEvent := localVisionEvent(scoring.CandidateInput{EligibleUnits: []domain.SpeechUnit{{ID: invalidID}}}, 1)
	vision := &localVisionScorer{eventsByID: map[int][]*scoring.RawEvent{0: {visionEvent}}}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
		Scorer: textScorer, LocalVision: vision, Media: &audioTextMedia{duration: 30}, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}},
		Transcriber:   &fakePreparedTranscriber{transcript: transcript},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Selected) != 0 || result.Summary.RejectedEvents["boundary_error"] != 1 {
		t.Fatalf("high visual score rescued an invalid statement boundary: %+v summary=%+v", result.Selected, result.Summary)
	}
}

func TestAudioTextPipelineRequiresPureVisualDoubleEvidence(t *testing.T) {
	newInput := func() (domain.Transcript, audio.AudioAnalysis) {
		evidence := &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: true}
		transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{}, ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
		episodeAudio := audioTextAnalysis(1, 10, domain.Transcript{})
		episodeAudio.Speech = []domain.AudioInterval{}
		episodeAudio.NoSpeechEvidence = evidence
		return transcript, episodeAudio
	}
	run := func(transcript domain.Transcript, episodeAudio audio.AudioAnalysis, vision *localVisionScorer) (AnalysisResult, *audioTextScorer, *audioTextMedia) {
		options := audioTextOptions(t, 1)
		options.LocalVisionAvailable = true
		textScorer := &audioTextScorer{}
		mediaClient := &audioTextMedia{duration: 10}
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: textScorer, LocalVision: vision, Media: mediaClient, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: episodeAudio}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result, textScorer, mediaClient
	}

	t.Run("valid", func(t *testing.T) {
		transcript, episodeAudio := newInput()
		vision := &localVisionScorer{}
		result, textScorer, mediaClient := run(transcript, episodeAudio, vision)
		if len(result.Selected) != 1 || result.Selected[0].Highlight.StartSec != 1 || result.Selected[0].Highlight.EndSec != 9 {
			t.Fatalf("valid pure visual event was not selected with program-checked bounds: %+v", result)
		}
		if len(textScorer.requests) != 0 || vision.callCount() != 1 {
			t.Fatalf("pure visual event used the text scorer or skipped local vision: text=%d vision=%d", len(textScorer.requests), vision.callCount())
		}
		if _, sheets := mediaClient.visualCalls(); sheets != 1 {
			t.Fatalf("pure visual contact sheets=%d, want 1", sheets)
		}
		if !strings.Contains(vision.requests[0].AudioSummary, "VAD 确认整集无语音") {
			t.Fatalf("pure visual request lacks explicit VAD evidence: %+v", vision.requests[0])
		}
	})

	for _, missing := range []string{"transcript", "audio"} {
		t.Run("missing_"+missing+"_evidence", func(t *testing.T) {
			transcript, episodeAudio := newInput()
			if missing == "transcript" {
				transcript.NoSpeechEvidence = nil
			} else {
				episodeAudio.NoSpeechEvidence = nil
			}
			vision := &localVisionScorer{}
			result, textScorer, mediaClient := run(transcript, episodeAudio, vision)
			if len(result.Selected) != 0 || len(textScorer.requests) != 0 || vision.callCount() != 0 {
				t.Fatalf("missing evidence produced review or export: %+v", result)
			}
			if _, sheets := mediaClient.visualCalls(); sheets != 0 {
				t.Fatalf("missing evidence generated contact sheets=%d", sheets)
			}
		})
	}

	t.Run("out_of_bounds", func(t *testing.T) {
		transcript, episodeAudio := newInput()
		vision := &localVisionScorer{}
		event := localVisionEvent(scoring.CandidateInput{StartSec: 0, EndSec: 10}, 0.9)
		event.RecommendedStartSec, event.RecommendedEndSec = audioTextFloatPointer(9), audioTextFloatPointer(11)
		vision.eventsByID = map[int][]*scoring.RawEvent{0: {event}}
		result, _, _ := run(transcript, episodeAudio, vision)
		if len(result.Selected) != 0 || result.Summary.RejectedEvents["boundary_error"] != 1 {
			t.Fatalf("out-of-bounds pure visual event was not rejected: %+v summary=%+v", result.Selected, result.Summary)
		}
	})
}

func TestAudioTextPipelineKeepsTargetShortfallWithoutUnreviewedFill(t *testing.T) {
	t.Run("qualified_dialogue_below_target", func(t *testing.T) {
		transcript := audioTextTranscript(5)
		options := audioTextOptions(t, 1)
		options.Target = 2
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: &audioTextScorer{}, Media: &audioTextMedia{duration: 30}, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Selected) != 1 || result.Summary.TargetShortfall != 1 || result.Summary.AcceptedEvents != 1 {
			t.Fatalf("target shortfall was filled with unqualified events: %+v summary=%+v", result.Selected, result.Summary)
		}
	})

	t.Run("unreviewed_pure_visual_zero_output", func(t *testing.T) {
		evidence := &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: true}
		transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{}, ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
		episodeAudio := audioTextAnalysis(1, 10, domain.Transcript{})
		episodeAudio.Speech = []domain.AudioInterval{}
		episodeAudio.NoSpeechEvidence = evidence
		options := audioTextOptions(t, 1)
		options.LocalVisionAvailable = false
		options.Target = 1
		textScorer := &audioTextScorer{}
		vision := &localVisionScorer{}
		mediaClient := &audioTextMedia{duration: 10}
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: textScorer, LocalVision: vision, Media: mediaClient, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: episodeAudio}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Selected) != 0 || !result.Summary.ZeroOutput || result.Summary.TargetShortfall != 1 || len(textScorer.requests) != 0 || vision.callCount() != 0 {
			t.Fatalf("unreviewed visual candidate filled the target: %+v summary=%+v", result.Selected, result.Summary)
		}
		if _, sheets := mediaClient.visualCalls(); sheets != 0 {
			t.Fatalf("unreviewed visual candidate generated sheets=%d", sheets)
		}
	})
}

func TestAudioTextPipelineIsolatesLocalVisionFailures(t *testing.T) {
	t.Run("pure_visual_rejected_without_cloud_fallback", func(t *testing.T) {
		evidence := &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: true}
		transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{}, ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
		episodeAudio := audioTextAnalysis(1, 10, domain.Transcript{})
		episodeAudio.Speech = []domain.AudioInterval{}
		episodeAudio.NoSpeechEvidence = evidence
		options := audioTextOptions(t, 1)
		options.LocalVisionAvailable = true
		textScorer := &audioTextScorer{}
		vision := &localVisionScorer{failByID: map[int]error{0: errors.New("sensitive visual provider detail")}}
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: textScorer, LocalVision: vision, Media: &audioTextMedia{duration: 10}, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: episodeAudio}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Selected) != 0 || len(textScorer.requests) != 0 || result.Summary.CandidateFailures["local_vision_failed"] != 1 {
			t.Fatalf("pure visual failure fell back or exported: %+v summary=%+v", result.Selected, result.Summary)
		}
		warnings := strings.Join(result.Warnings, "\n")
		if !strings.Contains(warnings, scoring.CodeLocalVisionFailed) || strings.Contains(warnings, "sensitive") {
			t.Fatalf("visual failure diagnostics are unstable or sensitive: %v", result.Warnings)
		}
	})

	t.Run("dialogue_text_result_degrades", func(t *testing.T) {
		transcript := audioTextTranscript(5)
		options := audioTextOptions(t, 1)
		options.LocalVisionAvailable = true
		vision := &localVisionScorer{failByID: map[int]error{0: errors.New("sensitive visual provider detail")}}
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: &audioTextScorer{}, LocalVision: vision, Media: &audioTextMedia{duration: 30}, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Selected) != 1 || result.Selected[0].Highlight.FinalScore != 0.95 {
			t.Fatalf("valid text event did not survive visual degradation: %+v", result.Selected)
		}
		warnings := strings.Join(result.Warnings, "\n")
		if !strings.Contains(warnings, scoring.CodeLocalVisionFailed) || strings.Contains(warnings, "sensitive") {
			t.Fatalf("visual degradation diagnostics are unstable or sensitive: %v", result.Warnings)
		}
	})

	t.Run("cancellation_propagates", func(t *testing.T) {
		transcript := audioTextTranscript(5)
		options := audioTextOptions(t, 1)
		options.LocalVisionAvailable = true
		ctx, cancel := context.WithCancel(context.Background())
		vision := &localVisionScorer{onCall: func(context.Context) { cancel() }}
		_, err := Analyze(ctx, []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
			Scorer: &audioTextScorer{}, LocalVision: vision, Media: &audioTextMedia{duration: 30}, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("local vision cancellation error=%v", err)
		}
	})
}
