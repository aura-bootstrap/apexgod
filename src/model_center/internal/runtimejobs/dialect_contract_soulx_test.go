package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func soulxTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-soulx-runner", Version: "1.0.0-dialect-soulx-cuda", ManifestSHA256: strings.Repeat("e", 64), Protocol: "dialect_tts_soulx/v1"}
}

func TestDialectSoulxBodyContract(t *testing.T) {
	mk := func() Body {
		return Body{
			Component: soulxTestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals01", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "c1", StartMS: 0, EndMS: 1500, Text: "你啷个还不走嘛", OrigText: "你怎么还不走啊"}},
			},
		}
	}
	if !mk().validate("dialect.tts-soulx") {
		t.Fatal("valid soulx body rejected")
	}
	b := mk()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-soulx") {
		t.Fatal("soulx accepted empty text")
	}
	b = mk()
	b.Dialect.Segments[0].OrigText = "换行\n注入"
	if b.validate("dialect.tts-soulx") {
		t.Fatal("soulx accepted newline in orig_text")
	}
	b = mk()
	b.Dialect.Segments[0].OrigText = strings.Repeat("长", 5000)
	if b.validate("dialect.tts-soulx") {
		t.Fatal("soulx accepted oversized orig_text")
	}
	b = mk()
	b.Dialect.ReferenceAssetID = "unexpectedRef"
	if b.validate("dialect.tts-soulx") {
		t.Fatal("soulx accepted unexpected reference field")
	}
	b = mk()
	b.Dialect.Speaker = "Eric"
	if b.validate("dialect.tts-soulx") {
		t.Fatal("soulx accepted built-in speaker override")
	}
	b = mk()
	b.Component.Protocol = "dialect_tts_ming3/v1"
	if b.validate("dialect.tts-soulx") {
		t.Fatal("soulx accepted cross-scene protocol")
	}
	for _, badDialect := range []string{"mandarin", "cantonese", "dongbei"} {
		b = mk()
		b.Dialect.Dialect = badDialect
		if b.validate("dialect.tts-soulx") {
			t.Fatalf("soulx accepted non-sichuan dialect %s", badDialect)
		}
	}
	b = mk()
	b.Dialect.Style = "sichuan_natural"
	if !b.validate("dialect.tts-soulx") {
		t.Fatal("soulx rejected sichuan_natural style")
	}
	if b.validate("dialect.tts-ming3") {
		t.Fatal("soulx body accepted by ming3 scene")
	}
}
