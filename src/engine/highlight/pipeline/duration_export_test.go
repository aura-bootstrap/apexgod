package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/duration"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring"
)

type exportScorerFunc func(context.Context, scoring.CandidateInput) ([]*scoring.RawEvent, error)

func (f exportScorerFunc) ScoreEvents(ctx context.Context, r scoring.CandidateInput) ([]*scoring.RawEvent, error) {
	return f(ctx, r)
}

func exportFixture(t *testing.T) (Options, domain.Transcript, audio.AudioAnalysis, analysis.AudioCandidate) {
	t.Helper()
	o := audioTextOptions(t, 1)
	o.MinHighlightScore, o.MinCompletenessScore = .7, .8
	o.ExportDurationSec, o.ExportFPS = 20, duration.FrameRate{Num: 25, Den: 1}
	tr := audioTextTranscript(35)
	a := audioTextAnalysis(1, 120, tr)
	units := analysis.BuildSpeechUnitsWithOptions(tr, o.Analysis)
	c := analysis.AudioCandidate{Segment: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 35, EndSec: 45}, EligibleUnits: units}
	return o, tr, a, c
}

func TestFixedExportMissingSourceFramesFailsClosed(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	r := evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "E01.mp4"}, t.TempDir(), tr, c, a, 120, 0, o, Dependencies{Media: &audioTextMedia{duration: 120}, Scorer: &audioTextScorer{}})
	exportUnachievable(t, r)
}

func TestFixedExportNarrowSilenceCannotBorrowNearbyFrame(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	a.Silence = []domain.AudioInterval{{StartSec: 24.999, EndSec: 25.001}, {StartSec: 44.999, EndSec: 45.001}}
	a.Pauses = nil
	d := Dependencies{Media: exportFrameMedia{Client: &audioTextMedia{duration: 120}, fps: duration.FrameRate{Num: 24000, Den: 1001}}, Scorer: &audioTextScorer{}}
	r := evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1}, t.TempDir(), tr, c, a, 120, 0, o, d)
	exportUnachievable(t, r)
}

type exportFrameMedia struct {
	media.Client
	fps duration.FrameRate
}

func (m exportFrameMedia) SourceFrames(_ context.Context, _ string, lo, hi float64) (media.SourceFrameWindow, error) {
	w := media.SourceFrameWindow{TimeBaseNum: m.fps.Den, TimeBaseDen: m.fps.Num, SourceVersion: "fixture"}
	for i := int64(math.Ceil(lo * float64(m.fps.Num) / float64(m.fps.Den))); float64(i)*float64(m.fps.Den)/float64(m.fps.Num) <= hi; i++ {
		w.Frames = append(w.Frames, media.SourceFrame{PTS: i, Seconds: float64(i) * float64(m.fps.Den) / float64(m.fps.Num)})
	}
	return w, nil
}

func exportRun(t *testing.T, o Options, tr domain.Transcript, a audio.AudioAnalysis, c analysis.AudioCandidate, d Dependencies) candidateResult {
	t.Helper()
	if d.Scorer == nil {
		d.Scorer = &audioTextScorer{}
	}
	if d.Media == nil {
		d.Media = &audioTextMedia{duration: a.DurationSec}
	}
	if o.ExportDurationSec > 0 || o.ExportMinDurationSec > 0 || o.ExportMaxDurationSec > 0 {
		d.Media = exportFrameMedia{Client: d.Media, fps: o.ExportFPS}
	}
	return evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "E01.mp4"}, t.TempDir(), tr, c, a, a.DurationSec, 0, o, d)
}
func exportUnachievable(t *testing.T, r candidateResult) {
	t.Helper()
	if len(r.evaluation.Highlights) != 0 || !strings.Contains(strings.Join(r.diagnostics, "\n"), "highlight_export_unachievable") {
		t.Fatalf("expected stable rejection: %+v diagnostics=%v", r.evaluation, r.diagnostics)
	}
}

func TestExportDurationZeroPreservesExactReview(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	o.ExportDurationSec = 0
	s := &audioTextScorer{}
	got := exportRun(t, o, tr, a, c, Dependencies{Scorer: s})
	o.ExportFPS = duration.FrameRate{}
	baseline := exportRun(t, o, tr, a, c, Dependencies{Scorer: &audioTextScorer{}})
	if !reflect.DeepEqual(got, baseline) || len(s.requests) != 1 || len(got.evaluation.Highlights) != 1 || got.evaluation.Highlights[0].StartSec != 35 || got.evaluation.Highlights[0].EndSec != 45 {
		t.Fatalf("zero changed legacy result: %+v", got)
	}
}

func TestExportDurationAcceptsFirstSafeProposalAfterInitialThreshold(t *testing.T) {
	for _, target := range []int{20, 37, 60} {
		t.Run(fmt.Sprint(target), func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			o.ExportDurationSec = target
			s := &audioTextScorer{}
			r := exportRun(t, o, tr, a, c, Dependencies{Scorer: s})
			if len(r.evaluation.Highlights) != 1 || len(s.requests) != 1 {
				t.Fatalf("initial threshold did not directly select: %+v requests=%d diagnostics=%v", r.evaluation, len(s.requests), r.diagnostics)
			}
			h := r.evaluation.Highlights[0]
			req := s.requests[0]
			if math.Abs(h.EndSec-h.StartSec-float64(target)) > 1e-9 || h.StartSec > 35 || h.EndSec < 45 || req.MinHighlightScore != o.MinHighlightScore || req.MinCompletenessScore != o.MinCompletenessScore || math.Abs(h.StartSec*25-math.Round(h.StartSec*25)) > 1e-9 {
				t.Fatalf("invalid directly accepted proposal: h=%+v request=%+v", h, req)
			}
		})
	}
}

func TestVariableExportDurationUsesShortestCompleteSingleInterval(t *testing.T) {
	for _, tc := range []struct {
		eventSeconds float64
		wantSeconds  int
	}{{2, 3}, {10, 10}, {37, 37}, {60, 60}} {
		t.Run(fmt.Sprint(tc.eventSeconds), func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			o.ExportDurationSec = 0
			o.ExportMinDurationSec, o.ExportMaxDurationSec = 3, 60
			c.Segment.EndSec = c.Segment.StartSec + tc.eventSeconds
			tr.Items[0].EndSec = c.Segment.EndSec
			tr.Items[0].Words[0].EndSec = c.Segment.EndSec
			a = audioTextAnalysis(1, 120, tr)
			c.EligibleUnits = analysis.BuildSpeechUnitsWithOptions(tr, o.Analysis)
			s := &audioTextScorer{}
			r := exportRun(t, o, tr, a, c, Dependencies{Scorer: s})
			if len(r.evaluation.Highlights) != 1 || len(s.requests) != 1 {
				t.Fatalf("dynamic proposal failed: %+v requests=%d diagnostics=%v", r.evaluation, len(s.requests), r.diagnostics)
			}
			h := r.evaluation.Highlights[0]
			if math.Abs(h.EndSec-h.StartSec-float64(tc.wantSeconds)) > 1e-9 || h.StartSec > c.Segment.StartSec || h.EndSec < c.Segment.EndSec || h.EpisodeNumber != c.Segment.EpisodeNumber {
				t.Fatalf("not a shortest same-episode interval: %+v", h)
			}
		})
	}
}

func TestExportDurationToleratesValidatedPCMTimelineDrift(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drift float64
		valid bool
	}{
		{name: "pcm_slightly_longer_than_container", drift: 0.002687, valid: true},
		{name: "pcm_slightly_shorter_than_container", drift: -0.002687, valid: true},
		{name: "pcm_excessively_longer_than_container", drift: audio.DefaultMaxTimelineDriftSec + 0.001},
		{name: "pcm_excessively_shorter_than_container", drift: -audio.DefaultMaxTimelineDriftSec - 0.001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			if tc.drift < 0 {
				a = audioTextAnalysis(1, 120+tc.drift, tr)
			} else {
				a.DurationSec = 120 + tc.drift
			}
			scorer := &audioTextScorer{}
			dependencies := Dependencies{
				Scorer: scorer,
				Media:  exportFrameMedia{Client: &audioTextMedia{duration: 120}, fps: o.ExportFPS},
			}
			result := evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "E01.mp4"}, t.TempDir(), tr, c, a, 120, 0, o, dependencies)
			if !tc.valid {
				exportUnachievable(t, result)
				return
			}
			if len(result.evaluation.Highlights) != 1 || len(scorer.requests) != 1 {
				t.Fatalf("validated PCM drift rejected export: %+v requests=%d diagnostics=%v", result.evaluation, len(scorer.requests), result.diagnostics)
			}
		})
	}
}

// 转写尾词/尾句按音频时长标注,常比视频时长多出毫秒级。越界证据会让 Plan 判整集
// malformed,于是本集每一个候选都被否掉(与分数无关)。裁剪后必须恢复出片。
func TestExportDurationClampsTranscriptTailBeyondEpisodeEnd(t *testing.T) {
	for _, scenario := range []string{"word_tail", "item_tail"} {
		t.Run(scenario, func(t *testing.T) {
			o, tr, _, c := exportFixture(t)
			tail := domain.TranscriptItem{StartSec: 119.95, EndSec: 120, Text: "尾句。",
				Words: []domain.TranscriptWord{{StartSec: 119.95, EndSec: 120, Text: "尾句。", Probability: audioTextProbability(0.99)}}}
			if scenario == "word_tail" {
				tail.Words[0].EndSec = 120.001
			} else {
				tail.EndSec = 120.001
			}
			tr.Items = append(tr.Items, tail)
			a := audioTextAnalysis(1, 120.001, tr)
			scorer := &audioTextScorer{}
			dependencies := Dependencies{Scorer: scorer,
				Media: exportFrameMedia{Client: &audioTextMedia{duration: 120}, fps: o.ExportFPS}}
			result := evaluateAudioTextCandidate(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "E01.mp4"}, t.TempDir(), tr, c, a, 120, 0, o, dependencies)
			if len(result.evaluation.Highlights) != 1 || len(scorer.requests) != 1 {
				t.Fatalf("毫秒级转写尾巴否掉了整集导出: %+v requests=%d diagnostics=%v", result.evaluation, len(scorer.requests), result.diagnostics)
			}
		})
	}
}

func TestExportDurationRejectsMissingOrUnsafeEvidence(t *testing.T) {
	for _, scenario := range []string{"source_short", "event_long", "no_silence", "outside_coverage", "crossing_sentence", "crossing_word", "overlap", "stream_future"} {
		t.Run(scenario, func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			switch scenario {
			case "source_short":
				o.ExportDurationSec = 121
			case "event_long":
				o.ExportDurationSec = 5
			case "no_silence":
				a.Silence = nil
				a.Pauses = nil
			case "outside_coverage":
				a.Coverage = audio.AnalysisCoverage{StartSec: 35, EndSec: 45}
			case "crossing_sentence":
				tr.Items = append(tr.Items, domain.TranscriptItem{StartSec: 0, EndSec: 120, Text: "未结束的完整长句。"})
			case "crossing_word":
				tr.Items = append(tr.Items, domain.TranscriptItem{StartSec: 0, EndSec: 120, Text: "长词。", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 120, Text: "长词。"}}})
			case "overlap":
				a.Overlaps = []domain.OverlapInterval{{AudioInterval: domain.AudioInterval{StartSec: 0, EndSec: 120}, Confidence: .9}}
			case "stream_future":
				o.AnalysisChain = domain.AnalysisChainAudioTextStreamV1
				o.ExportDurationSec = 60
				a.Coverage.EndSec = 45
				a.Coverage.Complete = false
			}
			exportUnachievable(t, exportRun(t, o, tr, a, c, Dependencies{}))
		})
	}
}

func TestExportDurationInitialThresholdControlsDirectSelection(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		highlight, completeness float64
		wantOutcome             string
	}{
		{name: "equal_threshold", highlight: .7, completeness: .8},
		{name: "above_threshold", highlight: .71, completeness: .81},
		{name: "low_highlight", highlight: .69, completeness: .8, wantOutcome: "low_score"},
		{name: "low_completeness", highlight: .7, completeness: .79, wantOutcome: "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			calls := 0
			scorer := exportScorerFunc(func(ctx context.Context, r scoring.CandidateInput) ([]*scoring.RawEvent, error) {
				calls++
				if calls > 1 {
					t.Fatal("duration confirmation triggered a second scoring request")
				}
				events, err := (&audioTextScorer{}).ScoreEvents(ctx, r)
				if len(events) == 1 {
					events[0].HighlightScore = tc.highlight
					events[0].CompletenessScore = tc.completeness
				}
				return events, err
			})
			r := exportRun(t, o, tr, a, c, Dependencies{Scorer: scorer})
			if calls != 1 {
				t.Fatalf("scoring calls=%d, want 1", calls)
			}
			if tc.wantOutcome == "" {
				if len(r.evaluation.Highlights) != 1 || r.evaluation.Highlights[0].FinalScore != tc.highlight {
					t.Fatalf("threshold-passing event was not directly selected: %+v", r.evaluation)
				}
				return
			}
			if len(r.evaluation.Highlights) != 0 || len(r.evaluation.Decisions) == 0 || r.evaluation.Decisions[0].Outcome != tc.wantOutcome {
				t.Fatalf("threshold rejection mismatch: %+v", r.evaluation)
			}
		})
	}
}

func TestExportDurationVisionReviewsOnlyInitialCandidate(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	o.LocalVisionAvailable = true
	o.RequireLocalVision = true
	text := &audioTextScorer{}
	mediaClient := &audioTextMedia{duration: 120}
	calls := 0
	vision := exportScorerFunc(func(_ context.Context, r scoring.CandidateInput) ([]*scoring.RawEvent, error) {
		calls++
		if calls > 1 {
			t.Fatal("duration confirmation triggered a second visual review")
		}
		return []*scoring.RawEvent{localVisionEvent(r, .9)}, nil
	})
	r := exportRun(t, o, tr, a, c, Dependencies{Scorer: text, LocalVision: vision, Media: mediaClient})
	if len(r.evaluation.Highlights) != 1 || calls != 1 || len(text.requests) != 1 || len(mediaClient.sheetRequests) != 1 {
		t.Fatalf("unexpected initial-only reviews: %+v vision=%d text=%d sheets=%d", r.evaluation, calls, len(text.requests), len(mediaClient.sheetRequests))
	}
	h := r.evaluation.Highlights[0]
	sheet := mediaClient.sheetRequests[0]
	if sheet.StartSec != c.Segment.StartSec || sheet.EndSec != c.Segment.EndSec || math.Abs(h.EndSec-h.StartSec-20) > 1e-9 {
		t.Fatalf("visual proposal review was not removed: h=%+v sheets=%+v", h, mediaClient.sheetRequests)
	}
}

func TestExportDurationVisualOnlyNeverBypassesFixedTarget(t *testing.T) {
	for _, scenario := range []string{"valid", "long_event", "missing_cuts", "coverage", "no_evidence"} {
		t.Run(scenario, func(t *testing.T) {
			o, _, a, c := exportFixture(t)
			o.LocalVisionAvailable = true
			o.RequireLocalVision = true
			evidence := &domain.NoSpeechEvidence{Backend: "energy_v1", Reliable: true}
			tr := domain.Transcript{Source: "whisper-cli:test", ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
			a = audioTextAnalysis(1, 120, tr)
			a.NoSpeechEvidence = evidence
			c.VisualOnly = true
			c.EligibleUnits = nil
			c.Segment.StartSec = 30
			c.Segment.EndSec = 50
			if scenario == "long_event" {
				o.ExportDurationSec = 10
			}
			if scenario == "missing_cuts" {
				a.Silence = nil
				a.Pauses = nil
			}
			if scenario == "coverage" {
				a.Coverage.EndSec = 40
			}
			if scenario == "no_evidence" {
				a.NoSpeechEvidence = nil
			}
			calls := 0
			vision := exportScorerFunc(func(_ context.Context, r scoring.CandidateInput) ([]*scoring.RawEvent, error) {
				calls++
				if calls > 1 {
					t.Fatal("visual-only duration confirmation triggered a second review")
				}
				return []*scoring.RawEvent{localVisionEvent(r, .9)}, nil
			})
			r := exportRun(t, o, tr, a, c, Dependencies{LocalVision: vision})
			if scenario != "valid" {
				exportUnachievable(t, r)
				return
			}
			if len(r.evaluation.Highlights) != 1 || calls != 1 {
				t.Fatalf("visual-only initial review did not directly select: %+v calls=%d diagnostics=%v", r.evaluation, calls, r.diagnostics)
			}
			h := r.evaluation.Highlights[0]
			if math.Abs(h.EndSec-h.StartSec-20) > 1e-9 || h.StartSec > 31 || h.EndSec < 49 || h.FinalScore != .9 {
				t.Fatalf("visual fixed duration bypass: %+v", h)
			}
		})
	}
}

func TestExportDurationRebuildsExpandedUnitsWithoutRescoring(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	o.ExportDurationSec = 60
	tr = audioTextTranscript(5, 35, 65)
	a = audioTextAnalysis(1, 120, tr)
	units := analysis.BuildSpeechUnitsWithOptions(tr, o.Analysis)
	c.EligibleUnits = []domain.SpeechUnit{units[1]}
	c.ContextUnits = []domain.SpeechUnit{units[0], units[2]}
	proposal, request, _, err := exportProposalInput(duration.Candidate{StartSeconds: 5, EndSeconds: 75}, units, c, tr, a, o, 0, "X000-P00")
	if err != nil {
		t.Fatal(err)
	}
	if len(proposal.EligibleUnits) != 3 || request.AudioFeatures.Window.StartSec > request.StartSec || request.AudioFeatures.Window.EndSec < request.EndSec || len(request.AudioFeatures.UnitMetrics) != len(request.EligibleUnits) {
		t.Fatalf("stale proposal evidence: %+v", request)
	}
	scorer := &audioTextScorer{}
	result := exportRun(t, o, tr, a, c, Dependencies{Scorer: scorer})
	if len(result.evaluation.Highlights) != 1 || len(scorer.requests) != 1 {
		t.Fatalf("expanded proposal was rescored: %+v requests=%d diagnostics=%v", result.evaluation, len(scorer.requests), result.diagnostics)
	}
}

func TestExportDurationStreamingSubmissionBoundsEvidence(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{duration: 150, starts: []float64{5, 45, 85, 125}})
	h.options.ExportDurationSec = 60
	h.options.ExportFPS = duration.FrameRate{Num: 25, Den: 1}
	// Replace the idle sequencer before execution to observe the actual producer requests.
	h.sequencer.CloseAndWait()
	var requests []ReviewRequest
	var err error
	h.sequencer, err = NewReviewSequencer(h.analysisCtx, 1, 8, func(_ context.Context, r ReviewRequest) (domain.CandidateEvaluation, []string) {
		requests = append(requests, r)
		return domain.CandidateEvaluation{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.run(); err != nil {
		t.Fatal(err)
	}
	commits := h.transcriber.commitsByEp[1]
	if len(requests) == 0 || requests[0].Audio.Coverage.EndSec != commits[0].CommittedThroughSec || requests[0].Audio.Coverage.EndSec >= 150 {
		t.Fatalf("producer exposed future evidence: requests=%+v", requests)
	}
	for _, r := range requests {
		for _, item := range r.Transcript.Items {
			if item.EndSec > r.Audio.Coverage.EndSec {
				t.Fatal("transcript outside review coverage")
			}
		}
	}
}

func TestExportDurationProposalRejectsCrossingSpeechUnit(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	units := analysis.BuildSpeechUnitsWithOptions(tr, o.Analysis)
	_, _, why, err := exportProposalInput(duration.Candidate{StartSeconds: 36, EndSeconds: 44}, units, c, tr, a, o, 0, "X000-P00")
	if !errors.Is(err, duration.ErrUnachievable) {
		t.Fatalf("crossing speech unit entered proposal evidence: %v", err)
	}
	if !strings.Contains(why, "切断语句") {
		t.Fatalf("crossing rejection lost its parameter detail: %q", why)
	}
}

// 拒绝详情必须带参数数值进 summary 文件,否则无法定位该调哪个参数;运行日志只给结论。
func TestExportRejectionDetailCarriesParameterGaps(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*Options, *audio.AudioAnalysis)
		want  []string
	}{
		{name: "fixed_span_exceeds", setup: func(o *Options, _ *audio.AudioAnalysis) { o.ExportDurationSec = 5 },
			want: []string{"事件跨度", "10.0s", "固定 5s"}},
		{name: "variable_span_exceeds", setup: func(o *Options, _ *audio.AudioAnalysis) {
			o.ExportDurationSec, o.ExportMinDurationSec, o.ExportMaxDurationSec = 0, 3, 8
		},
			want: []string{"事件跨度", "3-8s"}},
		{name: "no_legal_cuts", setup: func(_ *Options, a *audio.AudioAnalysis) { a.Silence, a.Pauses = nil, nil },
			want: []string{"无合法切点"}},
		{name: "no_interval_fits", setup: func(o *Options, a *audio.AudioAnalysis) {
			o.ExportDurationSec = 120
			a.Silence = []domain.AudioInterval{{StartSec: 1, EndSec: 35}, {StartSec: 45, EndSec: 119}}
			a.Pauses = nil
		}, want: []string{"固定 120s", "可用切点"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			tc.setup(&o, &a)
			r := exportRun(t, o, tr, a, c, Dependencies{})
			exportUnachievable(t, r)
			if len(r.evaluation.Decisions) == 0 {
				t.Fatalf("no decision recorded: %+v", r.evaluation)
			}
			detail := r.evaluation.Decisions[0].ExportDetail
			if detail == nil {
				t.Fatalf("rejection missing parameter detail: %+v diagnostics=%v", r.evaluation.Decisions[0], r.diagnostics)
			}
			for _, want := range tc.want {
				if !strings.Contains(*detail, want) {
					t.Fatalf("detail %q missing %q", *detail, want)
				}
			}
			message := candidateScoreMessage(1, 1, c.Segment, r.evaluation)
			if !strings.Contains(message, "无可行导出区间 1") {
				t.Fatalf("score log line lost the verdict count: %q", message)
			}
			if strings.Contains(message, *detail) {
				t.Fatalf("score log line must not enumerate the event detail: %q", message)
			}
		})
	}
}

func TestExportDurationStreamingReviewUsesOnlyCoveredPrefix(t *testing.T) {
	for _, through := range []float64{45, 100} {
		t.Run(fmt.Sprint(through), func(t *testing.T) {
			o, tr, a, c := exportFixture(t)
			o.AnalysisChain = domain.AnalysisChainAudioTextStreamV1
			o.ExportDurationSec = 60
			a = exportCoveredAudio(a, through)
			scorer := &audioTextScorer{}
			review := AudioTextReviewFunc(o, Dependencies{Scorer: scorer, Media: exportFrameMedia{Client: &audioTextMedia{duration: 120}, fps: o.ExportFPS}})
			evaluation, diagnostics := review(context.Background(), ReviewRequest{Episode: domain.Episode{EpisodeNumber: 1}, EpisodeDir: t.TempDir(), Transcript: tr, Candidate: c, Audio: a, DurationSec: 120})
			result := candidateResult{evaluation: evaluation, diagnostics: diagnostics}
			if through == 45 {
				exportUnachievable(t, result)
				return
			}
			if len(evaluation.Highlights) != 1 || len(scorer.requests) != 1 {
				t.Fatalf("covered stream proposal rejected: %+v diagnostics=%v", evaluation, diagnostics)
			}
			for _, r := range scorer.requests {
				if r.EndSec > through || r.AudioFeatures.Window.EndSec > through {
					t.Fatalf("review included future evidence: %+v", r)
				}
			}
		})
	}
}

func TestExportDurationPreservesFullEventMarginsAndRationalGrid(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	o.Analysis.MaxLeadSec = 2
	o.Analysis.MaxTrailSec = 3
	o.ExportDurationSec = 37
	o.ExportFPS = duration.FrameRate{Num: 30000, Den: 1001}
	scorer := &audioTextScorer{}
	result := exportRun(t, o, tr, a, c, Dependencies{Scorer: scorer})
	if len(result.evaluation.Highlights) != 1 || len(scorer.requests) != 1 {
		t.Fatalf("rational grid review failed: %+v diagnostics=%v", result.evaluation, result.diagnostics)
	}
	h := result.evaluation.Highlights[0]
	if h.StartSec > 33 || h.EndSec < 48 || math.Abs(h.EndSec-h.StartSec-37) > 1001.0/30000 {
		t.Fatalf("event margins lost: %+v", h)
	}
	for _, v := range []float64{h.StartSec, h.EndSec} {
		frame := v * 30000 / 1001
		if math.Abs(frame-math.Round(frame)) > 1e-9 {
			t.Fatalf("off output grid: %g", v)
		}
	}
	o.ExportDurationSec = 14
	exportUnachievable(t, exportRun(t, o, tr, a, c, Dependencies{}))
}

func TestExportDurationBeyondScoredWindowDoesNotRequireWholeProposalScore(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	o.Analysis.MaxContextExpansionSec = 1
	o.ExportDurationSec = 60
	scorer := &audioTextScorer{}
	result := exportRun(t, o, tr, a, c, Dependencies{Scorer: scorer})
	if len(result.evaluation.Highlights) != 1 || len(scorer.requests) != 1 {
		t.Fatalf("expanded proposal was not directly accepted: %+v diagnostics=%v", result.evaluation, result.diagnostics)
	}
	initial := scorer.requests[0]
	h := result.evaluation.Highlights[0]
	if h.StartSec >= initial.AudioFeatures.Window.StartSec && h.EndSec <= initial.AudioFeatures.Window.EndSec {
		t.Fatal("fixture did not exceed scored coverage")
	}
	if math.Abs(h.EndSec-h.StartSec-60) > 1e-9 || h.StartSec > 35 || h.EndSec < 45 {
		t.Fatalf("expanded proposal lost event coverage: %+v", h)
	}
}

func TestExportDurationDoesNotInventSourceEdgeEvidence(t *testing.T) {
	o, tr, a, c := exportFixture(t)
	o.ExportDurationSec = 120
	a.Silence = []domain.AudioInterval{{StartSec: 1, EndSec: 35}, {StartSec: 45, EndSec: 119}}
	a.Pauses = nil
	exportUnachievable(t, exportRun(t, o, tr, a, c, Dependencies{}))
}

func TestExportDurationCandidateFailureContinuesAnalysis(t *testing.T) {
	o := audioTextOptions(t, 2)
	o.ExportDurationSec = 20
	o.ExportFPS = duration.FrameRate{Num: 25, Den: 1}
	tr := audioTextTranscript(5, 65)
	scorer := exportScorerFunc(func(ctx context.Context, r scoring.CandidateInput) ([]*scoring.RawEvent, error) {
		events, err := (&audioTextScorer{}).ScoreEvents(ctx, r)
		if err == nil && r.CandidateIndex == 0 {
			events[0].EndUnitID = audioTextStringPointer("U99999")
		}
		return events, err
	})
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, o, Dependencies{
		Scorer: scorer, Media: exportFrameMedia{Client: &audioTextMedia{duration: 120}, fps: o.ExportFPS}, AudioPreparer: &fakePipelineAudioPreparer{}, AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 120, tr)}}, Transcriber: &fakePreparedTranscriber{transcript: tr},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Selected) != 1 || result.Selected[0].Highlight.StartSec > 65 || result.Selected[0].Highlight.EndSec < 75 || result.Summary.RejectedEvents["highlight_export_unachievable"] != 1 || result.Summary.Candidates != 2 {
		t.Fatalf("rejected export stopped other candidates: %+v", result)
	}
}

func TestVariableExportOptionsRejectOutsideThreeToNineHundred(t *testing.T) {
	for _, tc := range []struct {
		min, max, fixed int
		fps             duration.FrameRate
	}{
		{min: 0, max: 60, fps: duration.FrameRate{Num: 25, Den: 1}},
		{min: 2, max: 60, fps: duration.FrameRate{Num: 25, Den: 1}},
		{min: 3, max: 901, fps: duration.FrameRate{Num: 25, Den: 1}},
		{min: 4, max: 3, fps: duration.FrameRate{Num: 25, Den: 1}},
		{min: 3, max: 60, fixed: 20, fps: duration.FrameRate{Num: 25, Den: 1}},
		{min: 3, max: 60},
	} {
		o := audioTextOptions(t, 1)
		o.ExportMinDurationSec, o.ExportMaxDurationSec = tc.min, tc.max
		o.ExportDurationSec, o.ExportFPS = tc.fixed, tc.fps
		if _, err := NormalizeOptions(o); !errors.Is(err, duration.ErrInvalidInput) {
			t.Fatalf("NormalizeOptions accepted %+v: %v", tc, err)
		}
	}
}

func TestExportDurationOptionsRejectBeforeSideEffects(t *testing.T) {
	for _, v := range []struct {
		target int
		fps    duration.FrameRate
	}{{-1, duration.FrameRate{Num: 25, Den: 1}}, {601, duration.FrameRate{Num: 25, Den: 1}}, {20, duration.FrameRate{}}, {20, duration.FrameRate{Num: -1, Den: 1}}, {20, duration.FrameRate{Num: 25, Den: 0}}} {
		o := audioTextOptions(t, 1)
		o.ExportDurationSec = v.target
		o.ExportFPS = v.fps
		if _, err := NormalizeOptions(o); !errors.Is(err, duration.ErrInvalidInput) {
			t.Fatalf("NormalizeOptions accepted %+v: %v", v, err)
		}
		scanned := false
		_, err := Analyze(context.Background(), nil, o, Dependencies{AudioPreparer: &fakePipelineAudioPreparer{}, AudioAnalyzer: &audioTextAnalyzer{}, Scan: func(string) ([]domain.Episode, []string, error) { scanned = true; return nil, nil, nil }})
		if !errors.Is(err, duration.ErrInvalidInput) || scanned {
			t.Fatalf("invalid options reached scanner: %v scanned=%v", err, scanned)
		}
		o.AnalysisChain = domain.AnalysisChainAudioTextStreamV1
		if err := validateStreamingRoute(o, Dependencies{}); !errors.Is(err, duration.ErrInvalidInput) {
			t.Fatalf("stream entry accepted invalid fixed export: %v", err)
		}
	}
}
