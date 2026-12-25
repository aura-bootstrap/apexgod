package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func SCCosySrcTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-sccosy-src-runner", Version: "1.0.0-cuda", ManifestSHA256: strings.Repeat("a", 64), Protocol: "dialect_sccosy_src/v1"}
}

func SCCosyVCTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-sccosy-vc-runner", Version: "1.0.0-cuda", ManifestSHA256: strings.Repeat("a", 64), Protocol: "dialect_sccosy_vc/v1"}
}

func TestDialectSCCosyBodyAndResultContracts(t *testing.T) {
	srcValid := func() Body {
		return Body{
			Component: SCCosySrcTestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals1", Dialect: "sichuan", Speaker: "vivian_tag",
				Segments: []DialectSegment{{ID: "s1", StartMS: 0, EndMS: 1500, Text: "你啷个楞个勒"}},
			},
		}
	}
	if !srcValid().validate("dialect.tts-sccosy-src") {
		t.Fatalf("valid sccosyvc source body rejected")
	}
	for _, badSpeaker := range []string{"Eric", "vivian", "Dylan"} {
		b := srcValid()
		b.Dialect.Speaker = badSpeaker
		if b.validate("dialect.tts-sccosy-src") {
			t.Fatalf("sccosyvc source accepted unlisted speaker %s", badSpeaker)
		}
	}
	b := srcValid()
	b.Dialect.ReferenceAssetID = "ref1"
	if b.validate("dialect.tts-sccosy-src") {
		t.Fatalf("sccosyvc source accepted reference asset")
	}
	b = srcValid()
	b.Dialect.Dialect = "beijing"
	if b.validate("dialect.tts-sccosy-src") {
		t.Fatalf("sccosyvc source accepted non-sichuan dialect")
	}
	b = srcValid()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-sccosy-src") {
		t.Fatalf("sccosyvc source accepted empty text")
	}

	vcValid := func() Body {
		return Body{
			Component: SCCosyVCTestComp(),
			Dialect: &DialectInput{
				AssetID: "stage1wav", ReferenceAssetID: "origvoc", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "s1", StartMS: 0, EndMS: 1500, Text: "你啷个楞个勒"}},
			},
		}
	}
	if !vcValid().validate("dialect.vc-sccosy") {
		t.Fatalf("valid sccosyvc VC body rejected")
	}
	v := vcValid()
	v.Dialect.ReferenceAssetID = ""
	if v.validate("dialect.vc-sccosy") {
		t.Fatalf("sccosyvc VC accepted missing reference")
	}
	v = vcValid()
	v.Dialect.ReferenceAssetID = v.Dialect.AssetID
	if v.validate("dialect.vc-sccosy") {
		t.Fatalf("sccosyvc VC accepted identical source and reference")
	}
	v = vcValid()
	v.Dialect.Speaker = "Vivian"
	if v.validate("dialect.vc-sccosy") {
		t.Fatalf("sccosyvc VC accepted non-empty speaker")
	}
	v = vcValid()
	v.Dialect.Dialect = "dongbei"
	if v.validate("dialect.vc-sccosy") {
		t.Fatalf("sccosyvc VC accepted non-sichuan dialect")
	}
	okRes := Result{Component: SCCosyVCTestComp(), Media: []MediaResult{{ID: "m1", Bytes: "176400", SHA256: strings.Repeat("b", 64), SampleRate: 44100, Channels: 2, DurationMS: 2000}}}
	if !okRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.vc-sccosy"}, Body: vcValid()}) {
		t.Fatalf("valid sccosyvc VC result rejected")
	}
	badRes := okRes
	badRes.Media[0].SampleRate = 16000
	if badRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.vc-sccosy"}, Body: vcValid()}) {
		t.Fatalf("sccosyvc VC accepted wrong sample rate")
	}
}
