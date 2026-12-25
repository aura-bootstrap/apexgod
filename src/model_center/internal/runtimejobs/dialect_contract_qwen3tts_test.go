package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func qwenComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-qwen3-runner", Version: "1.0.0-dialect-qwen3-cuda", ManifestSHA256: strings.Repeat("d", 64), Protocol: "dialect_tts_native/v1"}
}

func TestDialectQwen3TTSAndRewriteContracts(t *testing.T) {
	b := Body{
		Component: qwenComp(),
		Dialect: &DialectInput{
			AssetID: "vocals99", Dialect: "beijing", Speaker: "Dylan",
			Segments: []DialectSegment{{ID: "b1", StartMS: 0, EndMS: 1200, Text: "您吃了吗"}},
		},
	}
	if !b.validate("dialect.tts-native") {
		t.Fatal("valid qwen3 native body rejected")
	}
	b.Dialect.Speaker = "Eric"
	if b.validate("dialect.tts-native") {
		t.Fatal("qwen3 native accepted Eric for beijing dialect")
	}
	b.Dialect.Speaker = "Dylan"
	b.Dialect.Dialect = "cantonese"
	if b.validate("dialect.tts-native") {
		t.Fatal("qwen3 native accepted cantonese native speaker mapping")
	}

	rwComp := integration.ExecutionComponentRef{ID: "llama-runtime", Version: "b12182-apexgod2-cpu-avx2", ManifestSHA256: strings.Repeat("e", 64), Protocol: "subtitle_rewrite/v1"}
	rwBody := Body{
		Component: rwComp,
		DialectRewrite: &DialectRewriteInput{
			Dialect: "cantonese",
			Cues:    []DialectRewriteCue{{ID: "r1", Text: "我不知道这件事"}},
		},
	}
	if !rwBody.validate("dialect.rewrite") {
		t.Fatal("valid dialect.rewrite body rejected")
	}
	// Dialect words like 冇/唔 change negation tokens compared to Mandarin; must be allowed.
	out := &DialectRewriteResult{Items: []DialectRewriteItem{{ID: "r1", Text: "我唔知呢件事"}}}
	if !DialectRewriteResultValid(rwBody.DialectRewrite, out) {
		t.Fatal("cantonese negation rewrite should pass dialect result check")
	}
	okRes := Result{Component: rwComp, DialectRewrite: out}
	if !okRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.rewrite"}, Body: rwBody}) {
		t.Fatal("Result.validate rejected valid dialect.rewrite result")
	}
	badOut := &DialectRewriteResult{Items: []DialectRewriteItem{{ID: "other", Text: "我唔知"}}}
	if DialectRewriteResultValid(rwBody.DialectRewrite, badOut) {
		t.Fatal("id mismatch accepted")
	}

	richBody := rwBody
	richBody.DialectRewrite = &DialectRewriteInput{
		Dialect: "sichuan", PromptVariant: "rich",
		Cues: []DialectRewriteCue{{ID: "r1", Text: "我不知道这件事"}},
	}
	if !richBody.validate("dialect.rewrite") {
		t.Fatal("sichuan rich prompt_variant rejected")
	}
	richBody.DialectRewrite.PromptVariant = "bogus"
	if richBody.validate("dialect.rewrite") {
		t.Fatal("unknown prompt_variant accepted")
	}
	richBody.DialectRewrite = &DialectRewriteInput{
		Dialect: "cantonese", PromptVariant: "rich",
		Cues: []DialectRewriteCue{{ID: "r1", Text: "我不知道这件事"}},
	}
	if richBody.validate("dialect.rewrite") {
		t.Fatal("rich prompt_variant accepted for non-sichuan dialect")
	}
}
