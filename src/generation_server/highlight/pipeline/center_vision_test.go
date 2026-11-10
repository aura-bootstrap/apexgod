package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/analysis"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

func TestCenterVisionReviewFailurePolicy(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		for _, strict := range []bool{false, true} {
			policy := "legacy"
			if strict {
				policy = "required"
			}
			for _, scenario := range []string{"transport", "contact_sheet", "nil_event", "invalid_event", "mixed_invalid", "empty", "nil_slice", "excluded", "disabled", "valid"} {
				t.Run(string(chain)+"/"+policy+"/"+scenario, func(t *testing.T) {
					options := audioTextOptions(t, 1)
					options.AnalysisChain = chain
					options.LocalVisionAvailable = scenario != "disabled"
					options.RequireLocalVision = strict && scenario != "disabled"
					options.MinHighlightScore = scoring.DefaultMinHighlightScore
					options.MinCompletenessScore = scoring.DefaultMinCompletenessScore
					currentTranscript := audioTextTranscript(5)
					episodeAudio := audioTextAnalysis(1, 30, currentTranscript)
					candidates, err := analysis.BuildAudioCandidates(analysis.AudioCandidateInput{
						EpisodeNumber: 1, Transcript: currentTranscript, Audio: episodeAudio,
						Pauses: episodeAudio.Pauses, Overlaps: episodeAudio.Overlaps, SoundEvents: episodeAudio.SoundEvents,
					}, analysis.AudioCandidateOptions{Analysis: options.Analysis, CandidateWorkers: 1, LocalVisionAvailable: options.LocalVisionAvailable})
					if err != nil || len(candidates) != 1 {
						t.Fatalf("candidate fixture: count=%d err=%v", len(candidates), err)
					}
					vision := &localVisionScorer{}
					mediaClient := &audioTextMedia{duration: 30}
					valid := localVisionEvent(scoring.CandidateInput{EligibleUnits: candidates[0].EligibleUnits}, 0.5)
					invalid := *valid
					invalid.VisualScore = 2
					failed := false
					switch scenario {
					case "transport":
						vision.failByID = map[int]error{0: errors.New("sensitive provider detail")}
						failed = true
					case "contact_sheet":
						mediaClient.sheetErr = errors.New("sensitive media detail")
						failed = true
					case "nil_event":
						vision.eventsByID = map[int][]*scoring.RawEvent{0: {nil}}
						failed = true
					case "invalid_event":
						vision.eventsByID = map[int][]*scoring.RawEvent{0: {&invalid}}
						failed = true
					case "mixed_invalid":
						vision.eventsByID = map[int][]*scoring.RawEvent{0: {valid, &invalid}}
						failed = true
					case "empty":
						vision.eventsByID = map[int][]*scoring.RawEvent{0: {}}
					case "nil_slice":
						vision.eventsByID = map[int][]*scoring.RawEvent{0: nil}
					case "excluded":
						valid.IncludeInCompilation = false
						vision.eventsByID = map[int][]*scoring.RawEvent{0: {valid}}
					}
					textScorer := &audioTextScorer{}
					dependencies := Dependencies{Scorer: textScorer, LocalVision: vision, Media: mediaClient}
					episode := domain.Episode{EpisodeNumber: 1, VideoPath: "E01.mp4"}
					var result candidateResult
					if chain == domain.AnalysisChainAudioTextStreamV1 {
						evaluation, diagnostics := AudioTextReviewFunc(options, dependencies)(context.Background(), ReviewRequest{
							Order: CandidateOrder{EpisodeNumber: 1, CandidateIndex: 0}, Episode: episode,
							EpisodeDir: t.TempDir(), Transcript: currentTranscript, Candidate: candidates[0], Audio: episodeAudio, DurationSec: 30,
						})
						result = candidateResult{evaluation: evaluation, diagnostics: diagnostics}
					} else {
						result = evaluateAudioTextCandidates(context.Background(), episode, t.TempDir(), currentTranscript, candidates, episodeAudio, 30, options, dependencies, nil)[0]
					}
					wantHighlights, wantFailure := 1, ""
					if strict && failed {
						wantHighlights, wantFailure = 0, "local_vision_failed"
					}
					if len(result.evaluation.Highlights) != wantHighlights || result.evaluation.Failure != wantFailure || len(textScorer.orderedRequests()) != 1 {
						t.Fatalf("review policy: evaluation=%+v diagnostics=%v", result.evaluation, result.diagnostics)
					}
					warnings := strings.Join(result.diagnostics, "\n")
					if strings.Contains(warnings, "sensitive") || (wantFailure != "" && (!strings.Contains(warnings, scoring.CodeLocalVisionFailed) || !strings.Contains(warnings, "未导出"))) {
						t.Fatalf("unsafe or missing failure diagnostic: %s", warnings)
					}
					wantSheets, wantCalls := 1, 1
					if scenario == "disabled" {
						wantSheets, wantCalls = 0, 0
					} else if scenario == "contact_sheet" {
						wantCalls = 0
					}
					if _, sheets := mediaClient.visualCalls(); sheets != wantSheets || vision.callCount() != wantCalls {
						t.Fatalf("visual calls: sheets=%d scores=%d", sheets, vision.callCount())
					}
					if wantHighlights == 1 && ((failed && scenario != "mixed_invalid") || scenario == "empty" || scenario == "nil_slice" || scenario == "excluded" || scenario == "disabled") && result.evaluation.Highlights[0].FinalScore != 0.95 {
						t.Fatalf("text score changed without valid visual merge: %+v", result.evaluation.Highlights)
					}
				})
			}
		}
	}
}

func TestCenterVisionRequiredRoute(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		t.Run(string(chain), func(t *testing.T) {
			options := Options{AnalysisChain: chain, RequireLocalVision: true}
			validate := validateAnalysisRoute
			if chain == domain.AnalysisChainAudioTextStreamV1 {
				validate = validateStreamingRoute
			}
			// The required-vision check must precede unrelated dependency errors.
			err := validate(options, Dependencies{})
			var stable *scoring.Error
			if !errors.As(err, &stable) || stable.Code != scoring.CodeLocalVisionFailed {
				t.Fatalf("missing enabled vision: %v", err)
			}
			options.LocalVisionAvailable = true
			dependencies := Dependencies{AudioPreparer: &fakePipelineAudioPreparer{}, AudioAnalyzer: &audioTextAnalyzer{}}
			err = validate(options, dependencies)
			if !errors.As(err, &stable) || stable.Code != scoring.CodeLocalVisionFailed {
				t.Fatalf("missing reviewer: %v", err)
			}
			dependencies.LocalVision = &localVisionScorer{}
			if err := validate(options, dependencies); err != nil {
				t.Fatalf("valid required vision route: %v", err)
			}
			options.RequireLocalVision, options.LocalVisionAvailable = false, false
			dependencies.LocalVision = nil
			if err := validate(options, dependencies); err != nil {
				t.Fatalf("legacy disabled vision route: %v", err)
			}
		})
	}
}
