package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func vevo2TestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-vevo2-runner", Version: "1.0.0-dialect-vevo2-cuda", ManifestSHA256: strings.Repeat("f", 64), Protocol: "dialect_tts_vevo2/v1"}
}

func TestDialectVevo2BodyContract(t *testing.T) {
	mk := func() Body {
		return Body{
			Component: vevo2TestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals01", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "c1", StartMS: 0, EndMS: 1500, Text: "你啷个还不走嘛", OrigText: "你怎么还不走啊"}},
			},
		}
	}
	if !mk().validate("dialect.tts-vevo2") {
		t.Fatal("valid vevo2 body rejected")
	}
	b := mk()
	b.Dialect.ReferenceAssetID = "refVocals01"
	if !b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 rejected valid opaque ReferenceAssetID")
	}
	b.Dialect.ReferenceAssetID = "bad ref id!"
	if b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 accepted invalid ReferenceAssetID")
	}
	b = mk()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 accepted empty text")
	}
	b = mk()
	b.Dialect.Segments[0].OrigText = "换行\n注入"
	if b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 accepted newline in orig_text")
	}
	b = mk()
	b.Dialect.Segments[0].OrigText = strings.Repeat("长", 5000)
	if b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 accepted oversized orig_text")
	}
	b = mk()
	b.Dialect.Speaker = "Eric"
	if b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 accepted built-in speaker override")
	}
	b = mk()
	b.Component.Protocol = "dialect_tts_voxcpm/v1"
	if b.validate("dialect.tts-vevo2") {
		t.Fatal("vevo2 accepted cross-scene protocol")
	}
	for _, badDialect := range []string{"mandarin", "cantonese", "dongbei"} {
		b = mk()
		b.Dialect.Dialect = badDialect
		if b.validate("dialect.tts-vevo2") {
			t.Fatalf("vevo2 accepted non-sichuan dialect %s", badDialect)
		}
	}
	for _, okStyle := range []string{"", "sichuan_natural", "serious", "happy"} {
		b = mk()
		b.Dialect.Style = okStyle
		if !b.validate("dialect.tts-vevo2") {
			t.Fatalf("vevo2 rejected valid style %q", okStyle)
		}
	}
	b = mk()
	if b.validate("dialect.tts-voxcpm") {
		t.Fatal("vevo2 body accepted by voxcpm scene")
	}
}
