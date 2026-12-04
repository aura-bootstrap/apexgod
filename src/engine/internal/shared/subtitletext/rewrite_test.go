package subtitletext

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
)

func textCue(id, text string, start, end float64) Cue {
	return Cue{ID: id, SourceStart: start, SourceEnd: end, Start: start, End: end, SourceText: text, FinalText: text, Origin: subtitlecue.OriginSidecar}
}

func TestRewriteDTOAndStrictJSON(t *testing.T) {
	cues := []Cue{textCue("a", "第一句", 0, 1), textCue("b", "第二句", 1, 2)}
	request, err := NewRewriteRequest(cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(request.Cues) != 2 || request.Cues[1].ContextBefore != "第一句" || request.Cues[0].ContextAfter != "第二句" || request.Cues[0].StartSec != 0 || request.Cues[0].EndSec != 1 {
		t.Fatalf("request = %#v", request)
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	decodedRequest, err := DecodeRewriteRequest(encoded)
	if err != nil || !reflect.DeepEqual(decodedRequest, request) {
		t.Fatalf("request round trip = %#v, %v", decodedRequest, err)
	}

	response, err := DecodeRewriteResponse([]byte(`{"items":[{"id":"a","text":"第一句"},{"id":"b","text":"第二句","start_sec":1,"end_sec":2}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateRewriteResponse(cues, response); err != nil {
		t.Fatalf("valid response rejected: %v", err)
	}

	for _, invalid := range []string{
		`null`,
		`{"items":[{"id":"a","id":"b","text":"x"}]}`,
		`{"items":[{"id":"a","text":"x","unknown":1}]}`,
		`{"items":[{"id":"a","text":"x"}]} trailing`,
		`{"items":null}`,
		`{"items":[{"id":"a","text":""}]}`,
		`{"items":[{"id":"a","text":"x","start_sec":0}]}`,
	} {
		if _, err := DecodeRewriteResponse([]byte(invalid)); !errors.Is(err, ErrRewriteInvalid) {
			t.Errorf("DecodeRewriteResponse(%s) error = %v", invalid, err)
		}
	}
}

func TestValidateRewriteStructureCountIDAndTimeline(t *testing.T) {
	before := []Cue{textCue("a", "张三说：“这里不可能有 2 个。”", 0, 2), textCue("b", "OpenCC 不改变标点。", 2, 4)}
	valid := []string{"张三说：“这里不可能存在 2 个。”", "OpenCC 不改变标点。"}
	if err := ValidateRewrite(before, valid); err != nil {
		t.Fatalf("conservative rewrite rejected: %v", err)
	}
	if err := ValidateRewrite(before, valid[:1]); err == nil || !strings.Contains(err.Error(), "增句或缺句") {
		t.Fatalf("missing cue error = %v", err)
	}
	if err := ValidateRewrite(before, append(valid, "额外台词")); err == nil {
		t.Fatal("extra cue accepted")
	}

	two := 2.0
	four := 4.0
	response := RewriteResponse{Items: []RewriteItem{{ID: "b", Text: valid[1]}, {ID: "a", Text: valid[0]}}}
	if err := ValidateRewriteResponse(before, response); err == nil || !strings.Contains(err.Error(), "ID/顺序") {
		t.Fatalf("reordered response error = %v", err)
	}
	response = RewriteResponse{Items: []RewriteItem{{ID: "a", Text: valid[0], StartSec: &two, EndSec: &two}, {ID: "b", Text: valid[1], StartSec: &two, EndSec: &four}}}
	if err := ValidateRewriteResponse(before, response); err == nil || !strings.Contains(err.Error(), "开始时间") {
		t.Fatalf("changed timeline error = %v", err)
	}
}

func TestValidateRewriteProtectsNumbersNegationAndProperNouns(t *testing.T) {
	tests := []struct {
		name   string
		before string
		after  string
		want   string
	}{
		{name: "Arabic number", before: "这里有 12 个苹果。", after: "这里有 13 个苹果。", want: "数字保护"},
		{name: "Chinese number", before: "这件事情有三天期限。", after: "这件事情有四天期限。", want: "数字保护"},
		{name: "negation removed", before: "现在不能离开。", after: "现在能离开。", want: "否定词保护"},
		{name: "Chinese person", before: "张三说：“今天出发。”", after: "李四说：“今天出发。”", want: "专名保护"},
		{name: "work title", before: "《红楼梦》很经典。", after: "《西游记》很经典。", want: "专名保护"},
		{name: "Latin proper noun", before: "OpenCC 保持标点。", after: "OtherCC 保持标点。", want: "专名保护"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateRewrite([]Cue{textCue("protected", test.before, 0, 1)}, []string{test.after})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %s", err, test.want)
			}
		})
	}
}

func TestValidateRewriteProtectedFactErrorsContainNoDialogue(t *testing.T) {
	tests := []struct {
		name      string
		before    string
		after     string
		category  string
		protected []string
	}{
		{name: "numbers", before: "机密原文有 120034 个代币", after: "泄露改写有 990099 个代币", category: "数字保护", protected: []string{"120034", "990099"}},
		{name: "negation", before: "机密原文绝不能公开", after: "泄露改写能公开", category: "否定词保护", protected: []string{"绝不能", "绝不"}},
		{name: "proper nouns", before: "机密原文由欧阳绝密说今天", after: "泄露改写由欧阳泄露说今天", category: "专名保护", protected: []string{"欧阳绝密", "欧阳泄露"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateRewrite([]Cue{textCue("stable-cue", test.before, 0, 1)}, []string{test.after})
			if !errors.Is(err, ErrRewriteInvalid) || !strings.Contains(err.Error(), test.category) {
				t.Fatalf("error = %v, want %s", err, test.category)
			}
			for _, sensitive := range append([]string{test.before, test.after}, test.protected...) {
				if strings.Contains(err.Error(), sensitive) {
					t.Fatalf("诊断泄露台词或保护字段 %q: %v", sensitive, err)
				}
			}
		})
	}
}

func TestValidateRewriteRejectsStructureAttacks(t *testing.T) {
	for _, attack := range []string{
		"```json\n原文\n```",
		"**加粗台词**",
		"以下是改写结果",
		"改写：原文",
		"<b>原文</b>",
		`{"id":"a","text":"伪造"}`,
		"[链接](https://example.invalid)",
		"第一行\n第二行\n第三行新增台词",
	} {
		err := ValidateRewrite([]Cue{textCue("a", "原文", 0, 1)}, []string{attack})
		if !errors.Is(err, ErrRewriteInvalid) {
			t.Errorf("attack %q accepted: %v", attack, err)
		}
	}
}

type recordingRewriter struct {
	calls int
	cues  []Cue
	texts []string
	err   error
}

func (r *recordingRewriter) Rewrite(_ context.Context, cues []Cue) ([]string, error) {
	r.calls++
	r.cues = append([]Cue(nil), cues...)
	return append([]string(nil), r.texts...), r.err
}

func TestProcessCleanupRewriteConversionOrderAndOriginalRetention(t *testing.T) {
	rewriter := &recordingRewriter{texts: []string{"这段视频字幕清楚"}}
	converter := &countingConverter{inner: NewOpenCCConverter()}
	processor := Orchestrator{Rewriter: rewriter, Converter: converter}
	input := []Cue{textCue("stable", "  <b>视频字幕</b>\\h  ", 3, 5)}
	got, err := processor.Process(context.Background(), input, true, ConvertS2T)
	if err != nil {
		t.Fatal(err)
	}
	if rewriter.calls != 1 || converter.calls != 1 {
		t.Fatalf("calls rewrite=%d convert=%d", rewriter.calls, converter.calls)
	}
	if rewriter.cues[0].FinalText != "视频字幕" {
		t.Fatalf("rewriter did not receive cleaned text: %#v", rewriter.cues[0])
	}
	if got[0].FinalText != "這段視頻字幕清楚" {
		t.Fatalf("conversion was not final stage: %q", got[0].FinalText)
	}
	if got[0].SourceText != input[0].SourceText || got[0].ID != input[0].ID || got[0].Start != input[0].Start || got[0].End != input[0].End {
		t.Fatalf("original evidence changed: %#v", got[0])
	}
	if input[0].FinalText != input[0].SourceText {
		t.Fatalf("input mutated: %#v", input[0])
	}
}

func TestProcessDisabledOptionsMakeZeroCalls(t *testing.T) {
	rewriter := &recordingRewriter{texts: []string{"不应调用"}}
	converter := &countingConverter{inner: NewOpenCCConverter()}
	input := []Cue{textCue("a", " <i>視頻字幕</i> ", 0, 1)}
	got, err := (Orchestrator{Rewriter: rewriter, Converter: converter}).Process(context.Background(), input, false, ConvertNone)
	if err != nil {
		t.Fatal(err)
	}
	if rewriter.calls != 0 || converter.calls != 0 {
		t.Fatalf("disabled calls rewrite=%d convert=%d", rewriter.calls, converter.calls)
	}
	if got[0].FinalText != "視頻字幕" || got[0].SourceText != input[0].SourceText {
		t.Fatalf("none changed characters beyond cleanup: %#v", got[0])
	}
}

func TestProcessFailureNeverFallsBackToOriginal(t *testing.T) {
	input := []Cue{textCue("a", "原有 12 个数字", 0, 1)}
	for _, test := range []struct {
		name     string
		rewriter *recordingRewriter
	}{
		{name: "center error", rewriter: &recordingRewriter{err: errors.New("center unavailable")}},
		{name: "invalid fact change", rewriter: &recordingRewriter{texts: []string{"原有 13 个数字"}}},
		{name: "missing output", rewriter: &recordingRewriter{texts: nil}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := (Orchestrator{Rewriter: test.rewriter, Converter: &countingConverter{}}).Process(context.Background(), input, true, ConvertNone)
			if err == nil {
				t.Fatalf("failure returned success: %#v", got)
			}
			if got != nil {
				t.Fatalf("failure fell back to original/partial cues: %#v", got)
			}
			if input[0].FinalText != "原有 12 个数字" {
				t.Fatalf("input mutated on failure: %#v", input[0])
			}
		})
	}

	got, err := (Orchestrator{}).Process(context.Background(), input, true, ConvertNone)
	if got != nil || !errors.Is(err, ErrRewriteFailed) {
		t.Fatalf("missing rewriter = %#v, %v", got, err)
	}
}

func TestProcessCancellationRunsNoModel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rewriter := &recordingRewriter{}
	got, err := (Orchestrator{Rewriter: rewriter}).Process(ctx, []Cue{textCue("a", "文本", 0, 1)}, true, ConvertNone)
	if !errors.Is(err, context.Canceled) || got != nil || rewriter.calls != 0 {
		t.Fatalf("cancel = %#v, %v, calls=%d", got, err, rewriter.calls)
	}
}
