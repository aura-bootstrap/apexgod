package runtimeadapter

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimejobs"
)

func TestDialectRewritePromptVariants(t *testing.T) {
	in := &runtimejobs.DialectRewriteInput{
		Dialect: "sichuan",
		Cues:    []runtimejobs.DialectRewriteCue{{ID: "s1", Text: "我不知道这件事，你什么时候回来？"}},
	}
	defReq, err := dialectRewritePrompt(in)
	if err != nil {
		t.Fatalf("default prompt failed: %v", err)
	}
	if len(defReq.Messages) != 2 || defReq.Temperature != 0 || defReq.Grammar == "" {
		t.Fatal("default prompt must keep 2 messages, Temperature=0 and grammar")
	}
	if strings.Contains(defReq.Messages[0].Content, "还在生娃儿嘞时候") || strings.Contains(defReq.Messages[0].Content, "勒个情绪分寸") {
		t.Fatal("hallucinating or homophone example still present in default prompt")
	}
	if strings.Contains(defReq.Grammar, `\"plan\"`) {
		t.Fatal("default grammar must not contain plan field")
	}

	inRich := &runtimejobs.DialectRewriteInput{
		Dialect:       "sichuan",
		PromptVariant: "rich",
		Cues:          in.Cues,
	}
	richReq, err := dialectRewritePrompt(inRich)
	if err != nil {
		t.Fatalf("rich prompt failed: %v", err)
	}
	if richReq.Temperature != 0 {
		t.Fatal("rich prompt must keep Temperature=0")
	}
	if richReq.Messages[0].Content == defReq.Messages[0].Content {
		t.Fatal("rich prompt system content must differ from default")
	}
	for _, want := range []string{"剧情零篡改", "严禁生造谐音字", "好久没", "心头", "用逗号把各分句隔开", "理所当然", "不足 10 字", "他下班过后忘了买米", "自己想出来的噻", "把日子过红火了真好看"} {
		if !strings.Contains(richReq.Messages[0].Content, want) {
			t.Fatalf("rich prompt missing rule keyword %q", want)
		}
	}
	for _, forbid := range []string{"自己想出来的噻", "不足 10 字", "用逗号把各分句隔开"} {
		if strings.Contains(defReq.Messages[0].Content, forbid) {
			t.Fatalf("default prompt must not gain rich-only rule %q", forbid)
		}
	}
	wantRichGrammar := "root ::= \"{\" sp \"\\\"items\\\"\" sp \":\" sp \"[\" sp item0 \"]\" sp \"}\" sp\n" +
		"item0 ::= \"{\" sp \"\\\"id\\\"\" sp \":\" sp \"\\\"s1\\\"\" sp \",\" sp \"\\\"text\\\"\" sp \":\" sp text \"}\" sp\n" +
		"sp ::= [ ]?\n" +
		"text ::= \"\\\"\" char{1,2048} \"\\\"\" sp\n" +
		"char ::= [^\"\\\\\\x7F\\x00-\\x1F] | [\\\\] ([\"\\\\bfnrt] | \"u\" [0-9a-fA-F]{4})\n"
	if richReq.Grammar != wantRichGrammar {
		t.Fatalf("rich grammar mismatch:\ngot:  %q\nwant: %q", richReq.Grammar, wantRichGrammar)
	}
	if strings.Contains(richReq.Messages[1].Content, `"plan"`) || !strings.Contains(richReq.Messages[1].Content, "协议：dialect_rewrite/v1") {
		t.Fatal("rich user payload must be plan-free and keep dialect_rewrite/v1 marker")
	}
	if richReq.MaxTokens != defReq.MaxTokens {
		t.Fatalf("rich and default must share compact maxTokens budget, rich=%d default=%d", richReq.MaxTokens, defReq.MaxTokens)
	}

	goodJSON := `{"items":[{"id":"s1","text":"我不晓得这个事，你啥子时候回来？"}]}`
	got, err := decodeDialectRewriteContent(inRich, goodJSON)
	if err != nil || len(got.Items) != 1 || got.Items[0].Text != "我不晓得这个事，你啥子时候回来？" {
		t.Fatalf("rich decode without plan failed: %+v %v", got, err)
	}
	withPlan := `{"items":[{"id":"s1","plan":"不知道>不晓得、什么时候>啥子时候","text":"我不晓得这个事，你啥子时候回来？"}]}`
	got, err = decodeDialectRewriteContent(inRich, withPlan)
	if err != nil || len(got.Items) != 1 || got.Items[0].Text != "我不晓得这个事，你啥子时候回来？" {
		t.Fatalf("rich decode with legacy plan failed: %+v %v", got, err)
	}
	if _, err := decodeDialectRewriteContent(inRich, `{"items":[{"id":"wrong-id","text":"我不晓得这个事，你啥子时候回来？"}]}`); err == nil {
		t.Fatal("rich decode must reject mismatched id")
	}
	if _, err := decodeDialectRewriteContent(inRich, goodJSON+" {}"); err == nil {
		t.Fatal("rich decode must reject trailing json")
	}
	if _, err := decodeDialectRewriteContent(in, `{"items":[{"id":"s1","text":"我不晓得这个事，你啥子时候回来？"}]}`); err != nil {
		t.Fatalf("default decode regression: %v", err)
	}
	if _, err := decodeDialectRewriteContent(in, withPlan); err == nil {
		t.Fatal("default strict decode must reject plan field")
	}

	bad := &runtimejobs.DialectRewriteInput{
		Dialect:       "cantonese",
		PromptVariant: "rich",
		Cues:          in.Cues,
	}
	if _, err := dialectRewritePrompt(bad); err == nil {
		t.Fatal("rich variant on cantonese must fail")
	}
}

func TestDialectRewriteRichPerCueGuard(t *testing.T) {
	in := &runtimejobs.DialectRewriteInput{
		Dialect:       "sichuan",
		PromptVariant: "rich",
		Cues: []runtimejobs.DialectRewriteCue{
			{ID: "s1", Text: "丈夫更在她生产期间背叛婚姻她带着两个孩子离婚"},
			{ID: "s2", Text: "宝姐好久没跟你好好聊聊天了最近怎么样"},
		},
	}
	content := `{"items":[{"id":"s1","plan":"背叛>背叛","text":"丈夫更在她生产期间背叛婚姻"},{"id":"s2","plan":"什么>啥子","text":"宝姐啥子时候没跟你摆龙门阵了最近啷个样"}]}`
	got, err := decodeDialectRewriteContent(in, content)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got.Items[0].Text != in.Cues[0].Text {
		t.Fatalf("truncated cue must fall back to source, got %q", got.Items[0].Text)
	}
	if strings.Contains(got.Items[1].Text, "啥子时候没") || !strings.Contains(got.Items[1].Text, "好久没") {
		t.Fatalf("hao jiu mei guard failed, got %q", got.Items[1].Text)
	}
}
