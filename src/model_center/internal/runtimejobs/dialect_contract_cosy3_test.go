package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func cosy3TestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-cosy3-runner", Version: "1.0.0-dialect-cosy3-cuda", ManifestSHA256: strings.Repeat("c", 64), Protocol: "dialect_tts_clone/v1"}
}

func TestDialectCosy3BodyContract(t *testing.T) {
	mk := func() Body {
		return Body{
			Component: cosy3TestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals01", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "c1", StartMS: 0, EndMS: 1500, Text: "你在干什么"}},
			},
		}
	}
	if !mk().validate("dialect.tts-clone") {
		t.Fatal("valid cosy3 body rejected")
	}
	b := mk()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-clone") {
		t.Fatal("cosy3 accepted empty text")
	}
	b = mk()
	b.Dialect.Segments[0].Text = "换行\n注入"
	if b.validate("dialect.tts-clone") {
		t.Fatal("cosy3 accepted newline in text")
	}
	b = mk()
	b.Dialect.ReferenceAssetID = "unexpectedRef"
	if b.validate("dialect.tts-clone") {
		t.Fatal("cosy3 accepted unexpected reference field")
	}
	b = mk()
	b.Component.Protocol = "dialect_s2s/v1"
	if b.validate("dialect.tts-clone") {
		t.Fatal("cosy3 accepted cross-scene protocol")
	}
	b = mk()
	b.Dialect.Style = "sichuan_natural"
	if !b.validate("dialect.tts-clone") {
		t.Fatal("cosy3 rejected sichuan_natural style")
	}
	b = mk()
	b.Dialect.Style = "sichuan_unknown"
	if b.validate("dialect.tts-clone") {
		t.Fatal("cosy3 accepted unknown style")
	}
}
