package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func voxcpmTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-voxcpm-runner", Version: "1.0.0-dialect-voxcpm-cuda", ManifestSHA256: strings.Repeat("f", 64), Protocol: "dialect_tts_voxcpm/v1"}
}

func TestDialectVoxcpmBodyContract(t *testing.T) {
	mk := func() Body {
		return Body{
			Component: voxcpmTestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals01", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "c1", StartMS: 0, EndMS: 1500, Text: "你啷个还不走嘛", OrigText: "你怎么还不走啊"}},
			},
		}
	}
	if !mk().validate("dialect.tts-voxcpm") {
		t.Fatal("valid voxcpm body rejected")
	}
	b := mk()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm accepted empty text")
	}
	b = mk()
	b.Dialect.Segments[0].OrigText = "换行\n注入"
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm accepted newline in orig_text")
	}
	b = mk()
	b.Dialect.Segments[0].OrigText = strings.Repeat("长", 5000)
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm accepted oversized orig_text")
	}
	b = mk()
	b.Dialect.ReferenceAssetID = "unexpectedRef"
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm accepted unexpected reference field")
	}
	b = mk()
	b.Dialect.Speaker = "Eric"
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm accepted built-in speaker override")
	}
	b = mk()
	b.Component.Protocol = "dialect_tts_soulx/v1"
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm accepted cross-scene protocol")
	}
	for _, badDialect := range []string{"mandarin", "cantonese", "dongbei"} {
		b = mk()
		b.Dialect.Dialect = badDialect
		if b.validate("dialect.tts-voxcpm") {
			t.Fatalf("voxcpm accepted non-sichuan dialect %s", badDialect)
		}
	}
	b = mk()
	b.Dialect.Style = "sichuan_natural"
	if !b.validate("dialect.tts-voxcpm") {
		t.Fatal("voxcpm rejected sichuan_natural style")
	}
	if b.validate("dialect.tts-soulx") {
		t.Fatal("voxcpm body accepted by soulx scene")
	}
}
