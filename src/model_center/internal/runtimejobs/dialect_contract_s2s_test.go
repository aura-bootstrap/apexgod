package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func s2sTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-s2s-runner", Version: "1.0.0-dialect-s2s-cuda", ManifestSHA256: strings.Repeat("a", 64), Protocol: "dialect_s2s/v1"}
}

func TestDialectS2SBodyAndResultContract(t *testing.T) {
	validBody := func() Body {
		return Body{
			Component: s2sTestComp(),
			Dialect: &DialectInput{
				AssetID: "src123", ReferenceAssetID: "ref123", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "seg-1", StartMS: 0, EndMS: 2000}, {ID: "seg-2", StartMS: 2100, EndMS: 4500}},
			},
		}
	}
	if !validBody().validate("dialect.s2s") {
		t.Fatal("valid s2s body rejected")
	}
	b := validBody()
	b.Dialect.ReferenceAssetID = ""
	if b.validate("dialect.s2s") {
		t.Fatal("s2s accepted missing dialect reference")
	}
	b = validBody()
	b.Dialect.Segments[1].ID = b.Dialect.Segments[0].ID
	if b.validate("dialect.s2s") {
		t.Fatal("s2s accepted duplicate segment ids")
	}
	b = validBody()
	b.Dialect.Segments[1].StartMS = 100
	if b.validate("dialect.s2s") {
		t.Fatal("s2s accepted out-of-order segments")
	}
	b = validBody()
	b.Dialect.Dialect = "unknown-dialect"
	if b.validate("dialect.s2s") {
		t.Fatal("s2s accepted unlisted dialect")
	}
	okRes := Result{Component: s2sTestComp(), Media: []MediaResult{{ID: "m1", Bytes: "176400", SHA256: strings.Repeat("b", 64), SampleRate: 44100, Channels: 2, DurationMS: 2000}}}
	if !okRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.s2s"}, Body: validBody()}) {
		t.Fatal("valid s2s media result rejected")
	}
	badRes := okRes
	badRes.Media[0].SampleRate = 22050
	if badRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.s2s"}, Body: validBody()}) {
		t.Fatal("s2s accepted wrong output sample rate")
	}
}
