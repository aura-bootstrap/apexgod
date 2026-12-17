package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
)

type audioTextMedia struct {
	duration      float64
	sheetErr      error
	mu            sync.Mutex
	probes        int
	scenes        int
	sheets        int
	sheetRequests []media.SheetRequest
}

func (f *audioTextMedia) Duration(context.Context, string) (float64, error) {
	f.mu.Lock()
	f.probes++
	f.mu.Unlock()
	return f.duration, nil
}

func (f *audioTextMedia) SceneBoundaries(context.Context, string, float64) ([]float64, error) {
	f.mu.Lock()
	f.scenes++
	f.mu.Unlock()
	return nil, errors.New("scene detection must not be called")
}

func (f *audioTextMedia) ContactSheet(_ context.Context, request media.SheetRequest) error {
	f.mu.Lock()
	f.sheets++
	f.sheetRequests = append(f.sheetRequests, request)
	err := f.sheetErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return os.WriteFile(request.OutputPath, []byte("local-vision-image"), 0o600)
}

func (f *audioTextMedia) ExportClip(context.Context, media.ExportRequest) error { return nil }

func (f *audioTextMedia) visualCalls() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scenes, f.sheets
}

type audioTextAnalyzer struct {
	mu       sync.Mutex
	calls    int
	errByEp  map[int]error
	analysis map[int]audio.AudioAnalysis
}

func (f *audioTextAnalyzer) Analyze(_ context.Context, prepared audio.PreparedAudio) (audio.AudioAnalysis, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if err := f.errByEp[prepared.EpisodeNumber]; err != nil {
		return audio.AudioAnalysis{}, err
	}
	return f.analysis[prepared.EpisodeNumber], nil
}

func (f *audioTextAnalyzer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type audioTextScorer struct {
	mu                  sync.Mutex
	requests            []scoring.CandidateInput
	serializationErrors []error
	failByID            map[int]error
	eventsByID          map[int][]*scoring.RawEvent
}

func (f *audioTextScorer) ScoreEvents(_ context.Context, request scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	if err := request.ValidateAnalysisInput(); err != nil {
		f.mu.Lock()
		f.serializationErrors = append(f.serializationErrors, err)
		f.mu.Unlock()
		return nil, err
	}
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	if err := f.failByID[request.CandidateIndex]; err != nil {
		return nil, err
	}
	if events, ok := f.eventsByID[request.CandidateIndex]; ok {
		return events, nil
	}
	if len(request.EligibleUnits) == 0 {
		return nil, errors.New("text scorer must not be called for visual-only candidates")
	}
	startID := request.EligibleUnits[0].ID
	endID := request.EligibleUnits[len(request.EligibleUnits)-1].ID
	return []*scoring.RawEvent{{
		HighlightScore: 0.95, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		HookScore: 0.9, CompletenessScore: 0.9, StartUnitID: &startID, EndUnitID: &endID,
		Title: "音频文本高光", Reason: "台词和音频证据完整", Tags: []string{"剧情"}, IncludeInCompilation: true,
	}}, nil
}

func (f *audioTextScorer) orderedRequests() []scoring.CandidateInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	requests := append([]scoring.CandidateInput(nil), f.requests...)
	sort.SliceStable(requests, func(i, j int) bool { return requests[i].CandidateIndex < requests[j].CandidateIndex })
	return requests
}

func audioTextProbability(value float64) *float64 { return &value }

func audioTextTranscript(starts ...float64) domain.Transcript {
	items := make([]domain.TranscriptItem, len(starts))
	for index, start := range starts {
		text := fmt.Sprintf("第%d句。", index+1)
		items[index] = domain.TranscriptItem{
			StartSec: start, EndSec: start + 10, Text: text,
			Words: []domain.TranscriptWord{{StartSec: start, EndSec: start + 10, Text: text, Probability: audioTextProbability(0.99)}},
		}
	}
	return domain.Transcript{Source: "whisper-cli:test", Items: items}
}

func audioTextAnalysis(episode int, duration float64, transcript domain.Transcript) audio.AudioAnalysis {
	speech := make([]domain.AudioInterval, 0, len(transcript.Items))
	silence := make([]domain.AudioInterval, 0, len(transcript.Items)+1)
	pauses := make([]domain.AudioInterval, 0, len(transcript.Items))
	cursor := 0.0
	for _, item := range transcript.Items {
		speech = append(speech, domain.AudioInterval{StartSec: item.StartSec, EndSec: item.EndSec})
		if item.StartSec > cursor {
			interval := domain.AudioInterval{StartSec: cursor, EndSec: item.StartSec}
			silence = append(silence, interval)
			if cursor > 0 {
				pauses = append(pauses, interval)
			}
		}
		cursor = item.EndSec
	}
	if duration > cursor {
		silence = append(silence, domain.AudioInterval{StartSec: cursor, EndSec: duration})
	}
	frames := make([]audio.PCMFrame, 0, int(duration*2))
	for start := 0.0; start < duration; start += 0.5 {
		end := math.Min(duration, start+0.5)
		frames = append(frames, audio.PCMFrame{
			StartSec: start, EndSec: end, RMS: 0.1, DBFS: -20, PeakDBFS: -14,
			ZeroCrossingRate: 0.1, Speech: true, PitchValid: true, PitchHz: 180, PitchConfidence: 0.9,
		})
	}
	return audio.AudioAnalysis{
		EpisodeNumber: episode, DurationSec: duration, VAD: domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Coverage: audio.AnalysisCoverage{StartSec: 0, EndSec: duration, Complete: true},
		Speech:   speech, Silence: silence, Pauses: pauses, Overlaps: []domain.OverlapInterval{},
		SoundEvents: []domain.SoundEvent{}, Frames: frames,
	}
}

func audioTextOptions(t *testing.T, workers int) Options {
	t.Helper()
	analysisOptions := analysis.DefaultOptions()
	analysisOptions.CandidateMinSec = 10
	analysisOptions.CandidateTargetSec = 10
	analysisOptions.CandidateMaxSec = 10
	analysisOptions.LongShotStepSec = 10
	analysisOptions.MinCandidateStartGapSec = 10
	analysisOptions.MaxContextExpansionSec = 30
	analysisOptions.MaxLeadSec = 0
	analysisOptions.MaxTrailSec = 0
	return Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: workers,
		Analysis: analysisOptions, AnalysisChain: domain.AnalysisChainAudioTextV1,
	}
}

func TestAudioTextPipelineUsesSharedAudioInputWithoutVisualCalls(t *testing.T) {
	transcript := audioTextTranscript(5, 35, 65, 95)
	preparer := &fakePipelineAudioPreparer{}
	analyzer := &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 150, transcript)}}
	transcriber := &fakePreparedTranscriber{transcript: transcript}
	scorer := &audioTextScorer{}
	mediaClient := &audioTextMedia{duration: 150}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, audioTextOptions(t, 3), Dependencies{
		Scorer: scorer, Media: mediaClient, AudioPreparer: preparer, AudioAnalyzer: analyzer, Transcriber: transcriber,
	})
	if err != nil {
		t.Fatal(err)
	}
	if preparer.callCount() != 1 || analyzer.callCount() != 1 || len(transcriber.preparedCalls) != 1 || transcriber.legacyCalls != 0 {
		t.Fatalf("per-episode audio order/count mismatch: prepare=%d analyze=%d prepared transcript=%d legacy=%d", preparer.callCount(), analyzer.callCount(), len(transcriber.preparedCalls), transcriber.legacyCalls)
	}
	if scenes, sheets := mediaClient.visualCalls(); scenes != 0 || sheets != 0 {
		t.Fatalf("audio-text pipeline invoked visual media: scenes=%d sheets=%d", scenes, sheets)
	}
	if len(result.Selected) != 4 || result.Summary.Candidates != 4 || result.Summary.EpisodeFailures != 0 {
		t.Fatalf("audio-text selection mismatch: %+v summary=%+v warnings=%v serialization=%v", result.Selected, result.Summary, result.Warnings, scorer.serializationErrors)
	}
	requests := scorer.orderedRequests()
	if len(requests) != 4 {
		t.Fatalf("scoring calls=%d, want 4", len(requests))
	}
	for index, request := range requests {
		wantUnitID := fmt.Sprintf("U%05d", index+1)
		if request.AnalysisChain != domain.AnalysisChainAudioTextV1 || request.AudioFeatures == nil || request.AudioFeatures.Schema != domain.AudioFeatureSchemaV1 {
			t.Fatalf("request chain/features missing: %+v", request)
		}
		if request.Image != nil || request.ContactSheetPath != "" || request.Transcript != "" || request.Context != "" || request.AudioSummary != "" || request.ShotSummary != "" {
			t.Fatalf("legacy visual fields entered audio-text request: %+v", request)
		}
		if len(request.EligibleUnits) != 1 || request.EligibleUnits[0].ID != wantUnitID {
			t.Fatalf("precomputed eligible units changed: candidate=%d units=%+v", index, request.EligibleUnits)
		}
		if request.AudioFeatures.Window.StartSec > request.StartSec || request.AudioFeatures.Window.EndSec < request.EndSec ||
			len(request.AudioFeatures.UnitMetrics) != 1 || request.AudioFeatures.UnitMetrics[0].UnitID != wantUnitID {
			t.Fatalf("candidate projection mismatch: candidate=%d features=%+v", index, request.AudioFeatures)
		}
		if index == 0 && (len(request.ContextUnits) != 1 || request.ContextUnits[0].ID != "U00002") {
			t.Fatalf("precomputed read-only context changed: %+v", request.ContextUnits)
		}
		encoded, marshalErr := json.Marshal(request)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if strings.Contains(string(encoded), transcriber.preparedCalls[0].WAVPath) || strings.Contains(string(encoded), transcriber.preparedCalls[0].ContentSHA256) {
			t.Fatalf("local audio identity entered scoring request: %s", encoded)
		}
	}
	for index, selected := range result.Selected {
		wantStart := float64(index*30 + 5)
		if selected.Highlight.StartSec != wantStart || selected.Highlight.EndSec != wantStart+10 {
			t.Fatalf("stable program-computed range changed: index=%d selected=%+v", index, selected)
		}
	}
}

func TestAudioTextScoringSelectionDisabledExportBoundsConstrainDirectCuts(t *testing.T) {
	fixture := audioTextTranscript(5, 35, 65, 95)
	options := audioTextOptions(t, 1)
	// 原候选窗口 50 秒：不接管时 10 秒语句全部低于最短候选被拒；接管后
	// 上下限改为导出策略 [5,20]，四条语句各自直裁成 10 秒成片。
	options.Analysis.CandidateMinSec = 50
	options.Analysis.CandidateTargetSec = 50
	options.Analysis.CandidateMaxSec = 50
	options.Analysis.LongShotStepSec = 50
	options.Analysis.MinCandidateStartGapSec = 50
	options.ScoringSelectionDisabled = true
	options.ExportMinDurationSec, options.ExportMaxDurationSec = 5, 20
	options.ExportFPS.Num, options.ExportFPS.Den = 30, 1
	scorer := &audioTextScorer{}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{
		Scorer: scorer, Media: &audioTextMedia{duration: 150}, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 150, fixture)}},
		Transcriber:   &fakePreparedTranscriber{transcript: fixture},
	})
	if err != nil {
		t.Fatal(err)
	}
	if requests := len(scorer.orderedRequests()); requests != 0 {
		t.Fatalf("直裁仍提交了评分: %d", requests)
	}
	if len(result.Selected) != 4 || result.Summary.Candidates != 4 {
		t.Fatalf("导出上下限接管后直裁候选数错误: %+v summary=%+v", result.Selected, result.Summary)
	}
	for _, selected := range result.Selected {
		duration := selected.Highlight.EndSec - selected.Highlight.StartSec
		if duration < 5 || duration > 20 || !selected.Highlight.CandidateFallback {
			t.Fatalf("直裁成片超出导出上下限 [5,20] 或标记错误: %+v", selected.Highlight)
		}
	}
}

func TestAudioTextPipelineIsolatesScoringFailureAndKeepsStableSelection(t *testing.T) {
	run := func(workers int) AnalysisResult {
		transcript := audioTextTranscript(5, 35, 65, 95)
		scorer := &audioTextScorer{failByID: map[int]error{1: scoring.NewStableError(scoring.ErrorKindUnauthorized, "sensitive provider detail")}}
		result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, audioTextOptions(t, workers), Dependencies{
			Scorer: scorer, Media: &audioTextMedia{duration: 150}, AudioPreparer: &fakePipelineAudioPreparer{},
			AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 150, transcript)}},
			Transcriber:   &fakePreparedTranscriber{transcript: transcript},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Selected) != 3 || result.Summary.CandidateFailures["ai_error"] != 1 || result.Summary.EpisodeFailures != 0 {
			t.Fatalf("candidate failure was not isolated: %+v summary=%+v", result.Selected, result.Summary)
		}
		if strings.Contains(strings.Join(result.Warnings, "\n"), "sensitive") {
			t.Fatalf("provider detail leaked into diagnostics: %v", result.Warnings)
		}
		diagnostic := result.Summary.CandidateAudits[1].FailureDiagnostic
		if diagnostic == nil || diagnostic.Stage != "scoring" || diagnostic.Code != scoring.CodeUnauthorized {
			t.Fatal("scoring failure classification was lost in summary")
		}
		return result
	}
	serial := run(1)
	parallel := run(3)
	if !reflect.DeepEqual(serial.Selected, parallel.Selected) || !reflect.DeepEqual(serial.Summary, parallel.Summary) || !reflect.DeepEqual(serial.Warnings, parallel.Warnings) {
		t.Fatalf("audio-text selection depends on workers:\nserial=%+v\nparallel=%+v", serial, parallel)
	}
}

type candidateFailureCodeError string

func (candidateFailureCodeError) Error() string         { return "private-error-secret" }
func (e candidateFailureCodeError) FailureCode() string { return string(e) }

func TestCandidateScoringFailureCodeAllowlist(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{candidateFailureCodeError("center_llama_load_failed"), "center_llama_load_failed"},
		{candidateFailureCodeError("center_job_timeout"), "center_job_timeout"},
		{candidateFailureCodeError("center_job_cancelled"), "center_job_cancelled"},
		{candidateFailureCodeError("center_spool_full"), "center_spool_full"},
		{candidateFailureCodeError("private-error-secret https://private.invalid/?token=secret"), scoring.CodeProviderUnavailable},
		{&scoring.Error{Code: "private-error-secret"}, scoring.CodeProviderUnavailable},
		{fmt.Errorf("private-error-secret: %w", context.Canceled), scoring.CodeCanceled},
		{fmt.Errorf("private-error-secret: %w", context.DeadlineExceeded), scoring.CodeProviderTimeout},
	} {
		if got := candidateScoringFailureCode(tc.err); got != tc.want {
			t.Fatalf("unexpected safe failure code: %s", got)
		}
	}
}

func TestAudioTextProjectionRespectsAudioDurationWithinTimelineDrift(t *testing.T) {
	items := make([]domain.TranscriptItem, 20)
	for index := range items {
		start := float64(index * 5)
		items[index] = domain.TranscriptItem{
			StartSec: start, EndSec: start + 5, Text: "完整语句。",
			Words: []domain.TranscriptWord{{StartSec: start, EndSec: start + 5, Text: "完整语句。", Probability: audioTextProbability(0.99)}},
		}
	}
	currentTranscript := domain.Transcript{Source: "whisper-cli:stream-v1:test", Items: items}
	analyzed := audioTextAnalysis(1, 100, currentTranscript)
	options := audioTextOptions(t, 1)
	options.Analysis = analysis.DefaultOptions()
	for _, mediaDuration := range []float64{99.9, 100, 100.1, 100.2} {
		t.Run(fmt.Sprint(mediaDuration), func(t *testing.T) {
			if math.Abs(mediaDuration-analyzed.DurationSec) > audio.DefaultMaxTimelineDriftSec {
				t.Fatal("fixture is outside permitted timeline drift")
			}
			builder, err := analysis.NewIncrementalAudioCandidates(analysis.AudioCandidateInput{
				EpisodeNumber: 1, Transcript: domain.Transcript{Source: currentTranscript.Source}, Audio: analyzed,
				MediaDurationSec: mediaDuration,
			}, analysis.AudioCandidateOptions{Analysis: options.Analysis, CandidateWorkers: 1})
			if err != nil {
				t.Fatal(err)
			}
			candidates, err := builder.Push(transcript.StreamCommit{
				EpisodeNumber: 1, Revision: 1, CommittedThroughSec: 100, Items: items, Final: true,
			})
			if err != nil || len(candidates) < 2 {
				t.Fatalf("normal final commit did not recall candidates: count=%d err=%v", len(candidates), err)
			}
			scorer := &audioTextScorer{eventsByID: make(map[int][]*scoring.RawEvent)}
			for index, candidate := range candidates {
				if candidate.Segment.EndSec > math.Min(mediaDuration, analyzed.DurationSec) {
					t.Fatalf("candidate [%g,%g] exceeds the shorter timeline %g", candidate.Segment.StartSec, candidate.Segment.EndSec, math.Min(mediaDuration, analyzed.DurationSec))
				}
				scorer.eventsByID[index] = []*scoring.RawEvent{}
				result := evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1}, t.TempDir(), currentTranscript, candidate, analyzed, mediaDuration, index, options, Dependencies{Scorer: scorer})
				if result.evaluation.Failure != "" || result.evaluation.FailureDiagnostic != nil {
					t.Fatalf("valid recalled candidate [%g,%g] failed with audio=%g media=%g: %+v", candidate.Segment.StartSec, candidate.Segment.EndSec, analyzed.DurationSec, mediaDuration, result.evaluation)
				}
			}
			requests := scorer.orderedRequests()
			if len(requests) != len(candidates) {
				t.Fatalf("scoring calls=%d, want %d", len(requests), len(candidates))
			}
			for _, request := range requests {
				wantEnd := math.Min(math.Min(mediaDuration, analyzed.DurationSec), request.EndSec+options.Analysis.MaxContextExpansionSec)
				if request.AudioFeatures == nil || request.AudioFeatures.Window.EndSec != wantEnd {
					t.Fatalf("projection did not preserve both timeline bounds: %+v", request.AudioFeatures)
				}
			}
		})
	}
}

func TestAudioTextProjectionFailurePersistsSafeBoundaries(t *testing.T) {
	for _, end := range []float64{70, 71} {
		t.Run(fmt.Sprint(end), func(t *testing.T) {
			options := audioTextOptions(t, 1)
			options.ExportDurationSec = 60
			options.Analysis.MaxContextExpansionSec = 20
			transcript := audioTextTranscript(0)
			analyzed := audioTextAnalysis(1, 120, transcript)
			analyzed.Coverage = audio.AnalysisCoverage{StartSec: 0, EndSec: 70}
			candidate := analysis.AudioCandidate{
				Segment:       domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 60},
				EligibleUnits: []domain.SpeechUnit{{ID: "eligible", StartSec: 0, EndSec: 10, Text: "对白。"}},
				ContextUnits:  []domain.SpeechUnit{{ID: "context", StartSec: 69, EndSec: end, Text: "private-context-secret"}},
			}
			scorer := &audioTextScorer{eventsByID: map[int][]*scoring.RawEvent{0: {}}}
			result := evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1}, t.TempDir(), transcript, candidate, analyzed, 120, 0, options, Dependencies{Scorer: scorer})
			if end == 70 {
				if result.evaluation.Failure != "" || len(scorer.requests) != 1 || result.evaluation.FailureDiagnostic != nil {
					t.Fatal("in-window control did not reach scoring")
				}
				return
			}
			if result.evaluation.Failure != "audio_features_invalid" || len(scorer.requests) != 0 {
				t.Fatal("out-of-window context was accepted or reached scoring")
			}
			summary := domain.NewAnalysisSummary(1, .9, .9)
			summary.Record(1, 0, candidate.Segment, result.evaluation)
			d := summary.CandidateAudits[0].FailureDiagnostic
			if d == nil || d.Stage != "audio_projection" || d.Code != scoring.CodeAudioFeaturesInvalid || d.WindowEndSec != 70 || d.CoverageEndSec != 70 || d.ContextOutsideWindow != 1 || d.EligibleOutsideWindow != 0 {
				t.Fatal("safe projection boundaries were not persisted")
			}
			encoded, err := json.Marshal(summary)
			if err != nil || strings.Contains(string(encoded), "private-context-secret") {
				t.Fatal("diagnostic leaked context or could not serialize")
			}
		})
	}
}

func TestAudioTextPipelineClassifiesAndIsolatesAudioFailures(t *testing.T) {
	for _, kind := range []string{"prepare", "analyze"} {
		t.Run(kind, func(t *testing.T) {
			transcript := audioTextTranscript(5)
			preparer := &fakePipelineAudioPreparer{}
			analyzer := &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{
				1: audioTextAnalysis(1, 30, transcript), 2: audioTextAnalysis(2, 30, transcript),
			}}
			if kind == "prepare" {
				preparer.errByEp = map[int]error{1: fmt.Errorf("sensitive extraction detail: %w", audio.ErrExtraction)}
			} else {
				analyzer.errByEp = map[int]error{1: errors.New("sensitive VAD detail")}
			}
			transcriber := &fakePreparedTranscriber{transcript: transcript}
			mediaClient := &audioTextMedia{duration: 30}
			result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "bad.mp4"}, {EpisodeNumber: 2, VideoPath: "good.mp4"}}, audioTextOptions(t, 1), Dependencies{
				Scorer: &audioTextScorer{}, Media: mediaClient, AudioPreparer: preparer, AudioAnalyzer: analyzer, Transcriber: transcriber,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Summary.EpisodeFailures != 1 || result.Summary.ProcessedEpisodes != 1 || len(result.Selected) != 1 || len(result.EpisodeErrors) != 1 {
				t.Fatalf("audio failure was not isolated: %+v summary=%+v", result.Selected, result.Summary)
			}
			if !strings.Contains(result.EpisodeErrors[0], audio.DiagnosticCode) || strings.Contains(result.EpisodeErrors[0], "sensitive") {
				t.Fatalf("unstable or sensitive audio diagnostic: %v", result.EpisodeErrors)
			}
			if scenes, sheets := mediaClient.visualCalls(); scenes != 0 || sheets != 0 {
				t.Fatalf("failed audio episode fell back to visual path: scenes=%d sheets=%d", scenes, sheets)
			}
		})
	}
}

func TestAudioTextPipelineRejectsUnknownMixedOrMissingRoutes(t *testing.T) {
	for _, test := range []struct {
		name         string
		chain        domain.AnalysisChain
		localVision  bool
		legacyVision bool
		wantCode     string
	}{
		{name: "unknown", chain: "AUDIO_TEXT_V1", wantCode: scoring.CodeAnalysisChainInvalid},
		{name: "zero chain with new vision", localVision: true, wantCode: scoring.CodeAmbiguousExecution},
		{name: "legacy chain with new vision", chain: domain.AnalysisChainLegacyContactSheetV1, localVision: true, wantCode: scoring.CodeAmbiguousExecution},
		{name: "audio chain with legacy vision", chain: domain.AnalysisChainAudioTextV1, legacyVision: true, wantCode: scoring.CodeAmbiguousExecution},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := audioTextOptions(t, 1)
			options.AnalysisChain = test.chain
			options.LocalVisionAvailable = test.localVision
			_, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{VisionEnabled: test.legacyVision})
			var scoringError *scoring.Error
			if !errors.As(err, &scoringError) || scoringError.Code != test.wantCode {
				t.Fatalf("route error=%v, want code %s", err, test.wantCode)
			}
		})
	}

	options := audioTextOptions(t, 1)
	mediaClient := &audioTextMedia{duration: 30}
	_, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, Dependencies{Scorer: &audioTextScorer{}, Media: mediaClient})
	var scoringError *scoring.Error
	if !errors.As(err, &scoringError) || scoringError.Code != scoring.CodeAudioAnalysisFailed || mediaClient.probes != 0 {
		t.Fatalf("missing audio dependencies did not fail before analysis: err=%v probes=%d", err, mediaClient.probes)
	}
}

func TestAudioTextPipelineDoesNotFallbackToLegacyTranscriber(t *testing.T) {
	transcript := audioTextTranscript(5)
	legacy := &fakeTranscriber{result: transcript}
	scorer := &audioTextScorer{}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, audioTextOptions(t, 1), Dependencies{
		Scorer: scorer, Media: &audioTextMedia{duration: 30}, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 30, transcript)}}, Transcriber: legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.calls != 0 || len(scorer.requests) != 0 || result.Summary.EpisodeFailures != 1 {
		t.Fatalf("audio-text chain fell back to legacy transcription: calls=%d scores=%d result=%+v", legacy.calls, len(scorer.requests), result)
	}
}

func TestAudioTextPipelineWithoutLocalVisionProducesNoPureVisualCandidates(t *testing.T) {
	evidence := &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: true}
	transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{}, ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
	analysis := audioTextAnalysis(1, 30, domain.Transcript{})
	analysis.Speech = []domain.AudioInterval{}
	analysis.NoSpeechEvidence = evidence
	scorer := &audioTextScorer{}
	mediaClient := &audioTextMedia{duration: 30}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, audioTextOptions(t, 1), Dependencies{
		Scorer: scorer, Media: mediaClient, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: analysis}},
		Transcriber:   &fakePreparedTranscriber{transcript: transcript},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(scorer.requests) != 0 || len(result.Selected) != 0 || result.Summary.Candidates != 0 || !result.Summary.ZeroOutput {
		t.Fatalf("pure visual input was scored or selected without local vision: scores=%d result=%+v", len(scorer.requests), result)
	}
	if scenes, sheets := mediaClient.visualCalls(); scenes != 0 || sheets != 0 {
		t.Fatalf("pure visual gate invoked media frames: scenes=%d sheets=%d", scenes, sheets)
	}
}

func TestZeroAndLegacyAnalysisChainKeepLegacyScoringContract(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{"", domain.AnalysisChainLegacyContactSheetV1} {
		t.Run(fmt.Sprintf("chain_%q", chain), func(t *testing.T) {
			scorer := &recordingEmptyScorer{}
			mediaClient := &fakeMedia{duration: 30}
			_, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
				SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: 1, AnalysisChain: chain,
			}, Dependencies{
				Scorer: scorer, Media: mediaClient,
				Transcriber: &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{{StartSec: 5, EndSec: 15, Text: "旧链台词。"}}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if scorer.callCount() != 1 || len(mediaClient.sheets) != 1 {
				t.Fatalf("legacy path changed: scores=%d sheets=%d", scorer.callCount(), len(mediaClient.sheets))
			}
			var payload map[string]any
			if err := json.Unmarshal(scorer.payloads[0], &payload); err != nil {
				t.Fatal(err)
			}
			if _, exists := payload["analysis_chain"]; exists {
				t.Fatalf("legacy request acquired an analysis chain: %s", scorer.payloads[0])
			}
			if _, exists := payload["audio_features"]; exists {
				t.Fatalf("legacy request acquired audio features: %s", scorer.payloads[0])
			}
		})
	}
}
