package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func ming3TestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-ming3-runner", Version: "1.0.0-dialect-ming3-cuda", ManifestSHA256: strings.Repeat("d", 64), Protocol: "dialect_tts_ming3/v1"}
}

func TestDialectMing3BodyContract(t *testing.T) {
	mk := func() Body {
		return Body{
			Component: ming3TestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals01", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "c1", StartMS: 0, EndMS: 1500, Text: "你啷个还不走嘛"}},
			},
		}
	}
	if !mk().validate("dialect.tts-ming3") {
		t.Fatal("valid ming3 body rejected")
	}
	b := mk()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 accepted empty text")
	}
	b = mk()
	b.Dialect.Segments[0].Text = "换行\n注入"
	if b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 accepted newline in text")
	}
	b = mk()
	b.Dialect.ReferenceAssetID = "unexpectedRef"
	if b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 accepted unexpected reference field")
	}
	b = mk()
	b.Dialect.Speaker = "Eric"
	if b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 accepted built-in speaker override")
	}
	b = mk()
	b.Component.Protocol = "dialect_s2s/v1"
	if b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 accepted cross-scene protocol")
	}
	for _, badDialect := range []string{"cantonese", "dongbei", "tianjin", "shanghai", "beijing"} {
		b = mk()
		b.Dialect.Dialect = badDialect
		if b.validate("dialect.tts-ming3") {
			t.Fatalf("ming3 accepted non-sichuan dialect %s", badDialect)
		}
	}
	b = mk()
	b.Dialect.Style = "sichuan_natural"
	if !b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 rejected sichuan_natural style")
	}
	b = mk()
	b.Dialect.Style = "sichuan_unknown"
	if b.validate("dialect.tts-ming3") {
		t.Fatal("ming3 accepted unknown style")
	}
	if b.validate("dialect.tts-clone") {
		t.Fatal("ming3 body accepted by cosy3 scene")
	}
}
