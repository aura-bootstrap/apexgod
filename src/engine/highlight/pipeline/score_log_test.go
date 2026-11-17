package pipeline

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
)

type scoreLogRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *scoreLogRecorder) record(message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, message)
}

func (r *scoreLogRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.lines...)
}

func TestCandidateScoreMessageSummarizesOutcomes(t *testing.T) {
	candidate := domain.CandidateSegment{EpisodeNumber: 1, StartSec: 12.44, EndSec: 18.96}
	tests := []struct {
		name       string
		evaluation domain.CandidateEvaluation
		want       []string
		notWant    []string
	}{
		{
			name: "accepted candidate counts the verdict without scores",
			evaluation: domain.CandidateEvaluation{
				Highlights: []domain.HighlightSegment{{EpisodeNumber: 1, StartSec: 12.4, EndSec: 18.9, FinalScore: 0.95}},
				Decisions: []domain.EventDecision{{
					EventIndex: 1, Outcome: "accepted",
					HighlightScore: audioTextFloatPointer(0.95), CompletenessScore: audioTextFloatPointer(0.9),
				}},
			},
			want:    []string{"第 1 集候选 3 评分 [12.4-19.0s]", "1 事件（达标 1）", "入选 1 条"},
			notWant: []string{"事件1", "0.95", "0.9"},
		},
		{
			name: "threshold rejection keeps the fallback pool but drops the numbers",
			evaluation: domain.CandidateEvaluation{
				FallbackHighlights: []domain.HighlightSegment{{EpisodeNumber: 1, StartSec: 12.4, EndSec: 18.9, FinalScore: 0.42}},
				Decisions: []domain.EventDecision{{
					EventIndex: 1, Outcome: "low_score",
					HighlightScore: audioTextFloatPointer(0.42), CompletenessScore: audioTextFloatPointer(0.8),
					ScoreGap: audioTextFloatPointer(0.28),
				}},
			},
			want:    []string{"1 事件（高光分不足 1）", "入选 0 条", "保底备选 1 条"},
			notWant: []string{"事件1", "0.42", "0.28", "0.8"},
		},
		{
			name: "completeness shortfall names completeness without the score",
			evaluation: domain.CandidateEvaluation{
				Decisions: []domain.EventDecision{{
					EventIndex: 1, Outcome: "incomplete",
					HighlightScore: audioTextFloatPointer(0.9), CompletenessScore: audioTextFloatPointer(0.75),
					ScoreGap: audioTextFloatPointer(0.05),
				}},
			},
			want:    []string{"1 事件（完整度不足 1）", "入选 0 条"},
			notWant: []string{"事件1", "0.75", "0.05"},
		},
		{
			name: "threshold rejection without score value still counts the outcome",
			evaluation: domain.CandidateEvaluation{
				Decisions: []domain.EventDecision{{
					EventIndex: 1, Outcome: "low_score",
					ScoreGap: audioTextFloatPointer(0.28),
				}},
			},
			want:    []string{"1 事件（高光分不足 1）", "入选 0 条"},
			notWant: []string{"0.28"},
		},
		{
			name: "threshold rejection without gap keeps the plain verdict",
			evaluation: domain.CandidateEvaluation{
				Decisions: []domain.EventDecision{{EventIndex: 1, Outcome: "low_score"}},
			},
			want: []string{"1 事件（高光分不足 1）", "入选 0 条"},
		},
		{
			name: "invalid event is counted without its index",
			evaluation: domain.CandidateEvaluation{
				Decisions: []domain.EventDecision{{EventIndex: 2, Outcome: "invalid_event"}},
			},
			want:    []string{"1 事件（事件无效 1）", "入选 0 条"},
			notWant: []string{"事件2"},
		},
		{
			name: "mixed outcomes aggregate by verdict in first-appearance order",
			evaluation: domain.CandidateEvaluation{
				Highlights: []domain.HighlightSegment{
					{EpisodeNumber: 1, StartSec: 12.4, EndSec: 18.9, FinalScore: 0.95},
					{EpisodeNumber: 1, StartSec: 20.0, EndSec: 26.0, FinalScore: 0.91},
				},
				Decisions: []domain.EventDecision{
					{EventIndex: 1, Outcome: "accepted"},
					{EventIndex: 2, Outcome: "low_score", ScoreGap: audioTextFloatPointer(0.28)},
					{EventIndex: 3, Outcome: "highlight_export_unachievable", ExportDetail: audioTextStringPointer("提案1 [0.0-4.0s] 源帧上找不到合法切点对")},
					{EventIndex: 4, Outcome: "low_score"},
					{EventIndex: 5, Outcome: "accepted"},
				},
			},
			want:    []string{"5 事件（达标 2，高光分不足 2，无可行导出区间 1）", "入选 2 条"},
			notWant: []string{"事件1", "事件3", "提案1", "0.28"},
		},
		{
			name:       "scoring failure reports the stable label only",
			evaluation: domain.CandidateEvaluation{Failure: "ai_error"},
			want:       []string{"第 1 集候选 3 评分 [12.4-19.0s]：失败（AI 精评失败）"},
			notWant:    []string{"事件", "入选"},
		},
		{
			name: "scoring failure surfaces the diagnostic sub-code",
			evaluation: domain.CandidateEvaluation{
				Failure:           "ai_error",
				FailureDiagnostic: &domain.CandidateFailureDiagnostic{Stage: "scoring", Code: "center_llama_inference_failed"},
			},
			want:    []string{"失败（AI 精评失败：center_llama_inference_failed）"},
			notWant: []string{"事件", "入选"},
		},
		{
			name: "export rejection reads as a reason, not an error code",
			evaluation: domain.CandidateEvaluation{
				Decisions: []domain.EventDecision{{
					EventIndex: 1, Outcome: "highlight_export_unachievable",
					HighlightScore: audioTextFloatPointer(0.75), CompletenessScore: audioTextFloatPointer(0.85),
				}},
			},
			want:    []string{"1 事件（无可行导出区间 1）", "入选 0 条"},
			notWant: []string{"highlight_export_unachievable", "0.75", "0.85", "事件1"},
		},
		{
			name: "export detail stays out of the run log",
			evaluation: domain.CandidateEvaluation{
				Decisions: []domain.EventDecision{{
					EventIndex: 1, Outcome: "highlight_export_unachievable",
					ExportDetail: audioTextStringPointer("事件跨度 25.0s 超过成片时长上限（3-20s）"),
				}},
			},
			want:    []string{"1 事件（无可行导出区间 1）", "入选 0 条"},
			notWant: []string{"事件跨度", "25.0s", "highlight_export_unachievable"},
		},
		{
			name:       "empty model answer is stated explicitly",
			evaluation: domain.CandidateEvaluation{},
			want:       []string{"AI 未返回事件", "入选 0 条"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message := candidateScoreMessage(1, 3, candidate, tt.evaluation)
			for _, want := range tt.want {
				if !strings.Contains(message, want) {
					t.Fatalf("missing %q in %q", want, message)
				}
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(message, notWant) {
					t.Fatalf("unexpected %q in %q", notWant, message)
				}
			}
		})
	}
}

func TestAnalyzeStreamingLogsCandidateScores(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1})
	recorder := &scoreLogRecorder{}
	h.deps.Log = recorder.record
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	lines := recorder.snapshot()
	if len(lines) != 4 {
		t.Fatalf("scored candidates logged = %d, want 4: %v", len(lines), lines)
	}
	t.Logf("stream score log:\n%s", strings.Join(lines, "\n"))
	for index, line := range lines {
		want := fmt.Sprintf("第 1 集候选 %d 评分", index+1)
		if !strings.Contains(line, want) || !strings.Contains(line, "1 事件（达标 1）") ||
			!strings.Contains(line, "入选 1 条") {
			t.Fatalf("candidate %d score line missing verdict: %q", index+1, line)
		}
	}
}

func TestAnalyzeStreamingScoringSelectionDisabledLogsNoScores(t *testing.T) {
	h := newStreamHarness(t, streamHarnessConfig{episodes: 1, workers: 1, target: 2})
	h.options.ScoringSelectionDisabled = true
	recorder := &scoreLogRecorder{}
	h.deps.Log = recorder.record
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if lines := recorder.snapshot(); len(lines) != 0 {
		t.Fatalf("直裁候选没有分数，不应产生评分日志: %v", lines)
	}
}

func audioTextScoreLogDependencies(fixture domain.Transcript, scorer scoring.Scorer, log LogFunc) Dependencies {
	return Dependencies{
		Scorer: scorer, Media: &audioTextMedia{duration: 150}, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 150, fixture)}},
		Transcriber:   &fakePreparedTranscriber{transcript: fixture},
		Log:           log,
	}
}

func TestAnalyzeLogsCandidateScores(t *testing.T) {
	fixture := audioTextTranscript(5, 35, 65, 95)
	recorder := &scoreLogRecorder{}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}},
		audioTextOptions(t, 1), audioTextScoreLogDependencies(fixture, &audioTextScorer{}, recorder.record))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Selected) != 4 {
		t.Fatalf("selection changed: %+v", result.Selected)
	}
	lines := recorder.snapshot()
	if len(lines) != 4 {
		t.Fatalf("scored candidates logged = %d, want 4: %v", len(lines), lines)
	}
	for index, line := range lines {
		if !strings.Contains(line, fmt.Sprintf("第 1 集候选 %d 评分", index+1)) ||
			!strings.Contains(line, "1 事件（达标 1）") {
			t.Fatalf("candidate %d score line missing verdict: %q", index+1, line)
		}
	}
}

func TestAnalyzeLogsScoringFailureCode(t *testing.T) {
	fixture := audioTextTranscript(5, 35, 65, 95)
	recorder := &scoreLogRecorder{}
	scorer := &audioTextScorer{failByID: map[int]error{
		1: scoring.NewStableError(scoring.ErrorKindUnauthorized, "sensitive provider detail"),
	}}
	if _, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}},
		audioTextOptions(t, 1), audioTextScoreLogDependencies(fixture, scorer, recorder.record)); err != nil {
		t.Fatal(err)
	}
	lines := recorder.snapshot()
	if len(lines) != 4 {
		t.Fatalf("scored candidates logged = %d, want 4: %v", len(lines), lines)
	}
	if !strings.Contains(lines[1], "第 1 集候选 2 评分") || !strings.Contains(lines[1], "失败（AI 精评失败：HIGHLIGHT_UNAUTHORIZED）") {
		t.Fatalf("failed candidate did not log its failure code: %q", lines[1])
	}
	for _, line := range lines {
		if strings.Contains(line, "sensitive provider detail") {
			t.Fatalf("provider detail leaked into score log: %q", line)
		}
	}
}

func TestAnalyzeScoringSelectionDisabledLogsNoScores(t *testing.T) {
	fixture := audioTextTranscript(5, 35, 65, 95)
	options := audioTextOptions(t, 1)
	options.ScoringSelectionDisabled = true
	recorder := &scoreLogRecorder{}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}},
		options, audioTextScoreLogDependencies(fixture, &audioTextScorer{}, recorder.record))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Selected) == 0 {
		t.Fatal("直裁未产出候选，用例失去判别力")
	}
	if lines := recorder.snapshot(); len(lines) != 0 {
		t.Fatalf("直裁候选没有分数，不应产生评分日志: %v", lines)
	}
}
