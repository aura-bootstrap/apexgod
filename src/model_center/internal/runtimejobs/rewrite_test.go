package runtimejobs

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
)

func validRewriteBody() Body {
	return Body{
		Component: integration.ExecutionComponentRef{ID: "llama-runtime", Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: "subtitle_rewrite/v1"},
		Rewrite: &RewriteInput{Cues: []RewriteCue{
			{ID: "cue-1", Text: "第一句", ContextAfter: "第二句"},
			{ID: "cue-2", Text: "第二句", ContextBefore: "第一句"},
		}},
	}
}

func TestRewriteContractStrictAndMapped(t *testing.T) {
	body := validRewriteBody()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeBody(raw)
	if err != nil || !decoded.validate("subtitle.rewrite") || decoded.validate("highlight.score") {
		t.Fatalf("rewrite body admission failed: %+v %v", decoded, err)
	}
	result := &RewriteResult{Items: []RewriteItem{{ID: "cue-1", Text: "第一句。"}, {ID: "cue-2", Text: "第二句。"}}}
	if !RewriteResultValid(decoded.Rewrite, result) {
		t.Fatal("valid rewrite result rejected")
	}
	request := Request{Binding: binding("subtitle.rewrite"), Body: decoded}
	wireResult := Result{Component: decoded.Component, Rewrite: result}
	if !wireResult.validate(request) {
		t.Fatal("valid result union rejected")
	}
	for _, mutate := range []func(*RewriteResult){
		func(r *RewriteResult) { r.Items[0].ID = "other" },
		func(r *RewriteResult) { r.Items = r.Items[:1] },
		func(r *RewriteResult) { r.Items[1].Text = "" },
		func(r *RewriteResult) { r.Items[0].Text = "第一\n句" },
	} {
		bad := &RewriteResult{Items: append([]RewriteItem(nil), result.Items...)}
		mutate(bad)
		if RewriteResultValid(decoded.Rewrite, bad) || (Result{Component: decoded.Component, Rewrite: bad}).validate(request) {
			t.Fatal("invalid per-cue mapping accepted")
		}
	}
	for _, content := range []string{
		`{"items":[{"id":"cue-1","text":"x","extra":true}]}`,
		`{"items":[{"id":"cue-1","id":"cue-1","text":"x"}]}`,
		`{"items":null}`, `{"items":[]} trailing`,
	} {
		if _, err := DecodeRewriteResult([]byte(content)); err == nil {
			t.Fatalf("strict rewrite decoder accepted %s", content)
		}
	}
}

func TestRewriteResultProtectsConservativeFacts(t *testing.T) {
	for _, test := range []struct {
		name   string
		before string
		after  string
		valid  bool
	}{
		{name: "conservative", before: "张三说：“《红楼梦》在 2026 年 12 月 4 日不能由 OpenCC 改成三天。”", after: "张三说：“《红楼梦》在 2026 年 12 月 4 日不能由 OpenCC 改为三天。”", valid: true},
		{name: "arabic_number", before: "这里有 12 个苹果。", after: "这里有 13 个苹果。"},
		{name: "chinese_number", before: "期限是三天。", after: "期限是四天。"},
		{name: "added_number_fact", before: "今天交付。", after: "今天交付，新增 2 个条件。"},
		{name: "negation_removed", before: "现在不能离开。", after: "现在能离开。"},
		{name: "negation_added", before: "现在能离开。", after: "现在不能离开。"},
		{name: "chinese_name", before: "张三说：“今天出发。”", after: "李四说：“今天出发。”"},
		{name: "work_title", before: "《红楼梦》很经典。", after: "《西游记》很经典。"},
		{name: "latin_name", before: "OpenCC 保持标点。", after: "OtherCC 保持标点。"},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := &RewriteInput{Cues: []RewriteCue{{ID: "cue-1", Text: test.before}}}
			result := &RewriteResult{Items: []RewriteItem{{ID: "cue-1", Text: test.after}}}
			if got := RewriteResultValid(input, result); got != test.valid {
				t.Fatalf("RewriteResultValid=%v want %v", got, test.valid)
			}
		})
	}
}

func TestRewriteExecutorFailureCodes(t *testing.T) {
	for _, code := range []string{"subtitle_rewrite_invalid", "subtitle_rewrite_failed"} {
		if got := executorFailureCode(errors.New(code)); got != code {
			t.Fatalf("failure code=%q want %q", got, code)
		}
	}
}
