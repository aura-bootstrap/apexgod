package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

type fakeScorer struct {
	events  []*scoring.RawEvent
	err     error
	request scoring.ScoringRequest
}

func (f *fakeScorer) ScoreEvents(_ context.Context, request scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	f.request = request
	return f.events, f.err
}

func rawEvent() *scoring.RawEvent {
	start, end := "U00001", "U00001"
	return &scoring.RawEvent{
		HighlightScore: 0.95, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		VisualScore: 0.9, HookScore: 0.9, CompletenessScore: 0.9,
		StartUnitID: &start, EndUnitID: &end, Title: "完整冲突", Reason: "完整对白",
		Tags: []string{"冲突"}, IncludeInCompilation: true,
	}
}

func dialogueCandidate() domain.CandidateSegment {
	return domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 30}
}

func dialogueTranscript() domain.Transcript {
	return transcriptRows([3]interface{}{10.0, 20.0, "这句话必须说完。"})
}

func TestEvaluateCandidateQualityAndBoundary(t *testing.T) {
	scorer := &fakeScorer{events: []*scoring.RawEvent{rawEvent()}}
	evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), dialogueTranscript(), scorer, EvaluationOptions{VideoDurationSec: 30})
	if evaluation.Failure != "" || len(evaluation.Highlights) != 1 {
		t.Fatalf("有效事件未通过: %+v", evaluation)
	}
	highlight := evaluation.Highlights[0]
	if highlight.StartSec > 10 || highlight.EndSec < 20 {
		t.Fatalf("语句被截断: %+v", highlight)
	}

	tests := []struct {
		name    string
		mutate  func(*scoring.RawEvent)
		outcome string
	}{
		{name: "AI排除", mutate: func(event *scoring.RawEvent) { event.IncludeInCompilation = false }, outcome: "ai_excluded"},
		{name: "低分", mutate: func(event *scoring.RawEvent) { event.HighlightScore = 0.69 }, outcome: "low_score"},
		{name: "不完整", mutate: func(event *scoring.RawEvent) { event.CompletenessScore = 0.79 }, outcome: "incomplete"},
		{name: "缺ID", mutate: func(event *scoring.RawEvent) { event.StartUnitID = nil }, outcome: "boundary_error"},
		{name: "未知ID", mutate: func(event *scoring.RawEvent) { id := "U99999"; event.StartUnitID = &id }, outcome: "boundary_error"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event := rawEvent()
			test.mutate(event)
			scorer := &fakeScorer{events: []*scoring.RawEvent{event}}
			evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), dialogueTranscript(), scorer, EvaluationOptions{VideoDurationSec: 30})
			if len(evaluation.Highlights) != 0 || len(evaluation.Decisions) != 1 || evaluation.Decisions[0].Outcome != test.outcome {
				t.Fatalf("审核分类错误: %+v", evaluation)
			}
		})
	}
}

func TestEvaluateCandidateFailuresAndInvalidEventIsolation(t *testing.T) {
	for _, scorer := range []scoring.Scorer{nil, &fakeScorer{err: errors.New("secret_test_token")}} {
		diagnostics := []string{}
		evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), dialogueTranscript(), scorer, EvaluationOptions{VideoDurationSec: 30, Diagnostics: &diagnostics})
		if len(evaluation.Highlights) != 0 || evaluation.Failure == "" {
			t.Fatalf("AI 失败仍导出: %+v", evaluation)
		}
		for _, diagnostic := range diagnostics {
			if containsText(diagnostic, "secret_test_token") {
				t.Fatal("AI 错误泄漏敏感文本")
			}
		}
	}
	valid := rawEvent()
	scorer := &fakeScorer{events: []*scoring.RawEvent{nil, valid}}
	evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), dialogueTranscript(), scorer, EvaluationOptions{VideoDurationSec: 30})
	if len(evaluation.Highlights) != 1 || len(evaluation.Decisions) != 2 || evaluation.Decisions[0].Outcome != "invalid_event" {
		t.Fatalf("单事件无效影响其他事件: %+v", evaluation)
	}
}

func TestVisualOnlyRequiresVerifiedSilenceVisionAndImage(t *testing.T) {
	directory := t.TempDir()
	sheet := filepath.Join(directory, "sheet.jpg")
	if err := os.WriteFile(sheet, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	start, end := 13.0, 17.0
	newVisualScorer := func() *fakeScorer {
		event := rawEvent()
		event.StartUnitID, event.EndUnitID = nil, nil
		event.RecommendedStartSec, event.RecommendedEndSec = &start, &end
		return &fakeScorer{events: []*scoring.RawEvent{event}}
	}
	tests := []struct {
		confirmed, vision, sheet, expected bool
	}{
		{true, true, true, true}, {false, true, true, false},
		{true, false, true, false}, {true, true, false, false},
	}
	for _, test := range tests {
		transcript := domain.Transcript{Source: "whisper-cli:test", ConfirmedNoSpeech: test.confirmed, NoSpeechEvidence: &domain.NoSpeechEvidence{Backend: "vad", Reliable: true}}
		path := sheet
		if !test.sheet {
			path = ""
		}
		evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), transcript, newVisualScorer(), EvaluationOptions{
			VideoDurationSec: 30, VisionEnabled: test.vision, ContactSheetPath: path,
		})
		if (len(evaluation.Highlights) == 1) != test.expected {
			t.Fatalf("纯视觉门禁错误: %+v evaluation=%+v", test, evaluation)
		}
	}
}

func TestContextOnlyIDCannotBeSelected(t *testing.T) {
	transcript := transcriptRows(
		[3]interface{}{10.0, 20.0, "可选。"},
		[3]interface{}{31.0, 34.0, "只提供前后文。"},
	)
	event := rawEvent()
	id := "U00002"
	event.StartUnitID, event.EndUnitID = &id, &id
	scorer := &fakeScorer{events: []*scoring.RawEvent{event}}
	evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), transcript, scorer, EvaluationOptions{VideoDurationSec: 60})
	if len(evaluation.Highlights) != 0 || evaluation.Decisions[0].Outcome != "boundary_error" {
		t.Fatalf("上下文 ID 被接受: %+v", evaluation)
	}
	if !containsText(scorer.request.Context, "U00002") || containsText(scorer.request.Transcript, "U00002") {
		t.Fatalf("可选清单与上下文混用: %+v", scorer.request)
	}
}

func TestRealSavedBoundarySamplesCompleteLines(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "highlight_boundary_samples.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Samples []struct {
			Episode        int      `json:"episode"`
			OldCut         float64  `json:"old_cut"`
			ExpectedMinEnd float64  `json:"expected_min_end"`
			EndUnitID      string   `json:"end_unit_id"`
			Segments       [][3]any `json:"segments"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, sample := range fixture.Samples {
		transcript := transcriptRows(sample.Segments...)
		event := rawEvent()
		event.StartUnitID, event.EndUnitID = stringPointer("U00001"), &sample.EndUnitID
		scorer := &fakeScorer{events: []*scoring.RawEvent{event}}
		candidate := domain.CandidateSegment{EpisodeNumber: sample.Episode, StartSec: 50, EndSec: 58}
		evaluation := EvaluateCandidate(context.Background(), candidate, transcript, scorer, EvaluationOptions{VideoDurationSec: 70})
		if len(evaluation.Highlights) != 1 {
			t.Fatalf("真实样本被拒绝: episode=%d evaluation=%+v", sample.Episode, evaluation)
		}
		end := evaluation.Highlights[0].EndSec
		if end < sample.ExpectedMinEnd || end <= sample.OldCut {
			t.Fatalf("真实样本尾句不完整: episode=%d end=%f", sample.Episode, end)
		}
	}
}

func TestVisualOnlyFailureDoesNotRejectLaterValidEvent(t *testing.T) {
	sheet := filepath.Join(t.TempDir(), "sheet.jpg")
	if err := os.WriteFile(sheet, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalid := rawEvent()
	invalid.StartUnitID, invalid.EndUnitID = nil, nil
	valid := rawEvent()
	valid.StartUnitID, valid.EndUnitID = nil, nil
	start, end := 13.0, 17.0
	valid.RecommendedStartSec, valid.RecommendedEndSec = &start, &end
	scorer := &fakeScorer{events: []*scoring.RawEvent{invalid, valid}}
	transcript := domain.Transcript{Source: "whisper-cli:test", ConfirmedNoSpeech: true, NoSpeechEvidence: &domain.NoSpeechEvidence{Backend: "vad", Reliable: true}}
	evaluation := EvaluateCandidate(context.Background(), dialogueCandidate(), transcript, scorer, EvaluationOptions{
		VideoDurationSec: 30, VisionEnabled: true, ContactSheetPath: sheet,
	})
	if len(evaluation.Highlights) != 1 || evaluation.Decisions[0].Outcome != "boundary_error" || evaluation.Decisions[1].Outcome != "accepted" {
		t.Fatalf("纯视觉事件间错误状态串扰: %+v", evaluation)
	}
}

func containsText(text, part string) bool {
	return len(part) > 0 && len(text) >= len(part) && jsonContains(text, part)
}

func jsonContains(text, part string) bool {
	for index := 0; index+len(part) <= len(text); index++ {
		if text[index:index+len(part)] == part {
			return true
		}
	}
	return false
}
