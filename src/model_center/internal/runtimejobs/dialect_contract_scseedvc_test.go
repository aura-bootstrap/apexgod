package runtimejobs

import (
	"strings"
	"testing"

	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

func SCSeedSrcTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-scseed-src-runner", Version: "1.0.0-cuda", ManifestSHA256: strings.Repeat("a", 64), Protocol: "dialect_scseed_src/v1"}
}

func SCSeedVCTestComp() integration.ExecutionComponentRef {
	return integration.ExecutionComponentRef{ID: "dialect-scseed-vc-runner", Version: "1.0.0-cuda", ManifestSHA256: strings.Repeat("a", 64), Protocol: "dialect_scseed_vc/v1"}
}

func TestDialectSCSeedBodyAndResultContracts(t *testing.T) {
	srcValid := func() Body {
		return Body{
			Component: SCSeedSrcTestComp(),
			Dialect: &DialectInput{
				AssetID: "vocals1", Dialect: "sichuan", Speaker: "vivian_tag",
				Segments: []DialectSegment{{ID: "s1", StartMS: 0, EndMS: 1500, Text: "你啷个楞个勒"}},
			},
		}
	}
	if !srcValid().validate("dialect.tts-scseed-src") {
		t.Fatalf("valid scseedvc source body rejected")
	}
	for _, badSpeaker := range []string{"Eric", "vivian", "Dylan"} {
		b := srcValid()
		b.Dialect.Speaker = badSpeaker
		if b.validate("dialect.tts-scseed-src") {
			t.Fatalf("scseedvc source accepted unlisted speaker %s", badSpeaker)
		}
	}
	b := srcValid()
	b.Dialect.ReferenceAssetID = "ref1"
	if b.validate("dialect.tts-scseed-src") {
		t.Fatalf("scseedvc source accepted reference asset")
	}
	b = srcValid()
	b.Dialect.Dialect = "beijing"
	if b.validate("dialect.tts-scseed-src") {
		t.Fatalf("scseedvc source accepted non-sichuan dialect")
	}
	b = srcValid()
	b.Dialect.Segments[0].Text = ""
	if b.validate("dialect.tts-scseed-src") {
		t.Fatalf("scseedvc source accepted empty text")
	}

	vcValid := func() Body {
		return Body{
			Component: SCSeedVCTestComp(),
			Dialect: &DialectInput{
				AssetID: "stage1wav", ReferenceAssetID: "origvoc", Dialect: "sichuan",
				Segments: []DialectSegment{{ID: "s1", StartMS: 0, EndMS: 1500, Text: "你啷个楞个勒"}},
			},
		}
	}
	if !vcValid().validate("dialect.vc-scseed") {
		t.Fatalf("valid scseedvc VC body rejected")
	}
	v := vcValid()
	v.Dialect.ReferenceAssetID = ""
	if v.validate("dialect.vc-scseed") {
		t.Fatalf("scseedvc VC accepted missing reference")
	}
	v = vcValid()
	v.Dialect.ReferenceAssetID = v.Dialect.AssetID
	if v.validate("dialect.vc-scseed") {
		t.Fatalf("scseedvc VC accepted identical source and reference")
	}
	v = vcValid()
	v.Dialect.Speaker = "Vivian"
	if v.validate("dialect.vc-scseed") {
		t.Fatalf("scseedvc VC accepted non-empty speaker")
	}
	v = vcValid()
	v.Dialect.Dialect = "dongbei"
	if v.validate("dialect.vc-scseed") {
		t.Fatalf("scseedvc VC accepted non-sichuan dialect")
	}
	okRes := Result{Component: SCSeedVCTestComp(), Media: []MediaResult{{ID: "m1", Bytes: "176400", SHA256: strings.Repeat("b", 64), SampleRate: 44100, Channels: 2, DurationMS: 2000}}}
	if !okRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.vc-scseed"}, Body: vcValid()}) {
		t.Fatalf("valid scseedvc VC result rejected")
	}
	badRes := okRes
	badRes.Media[0].SampleRate = 16000
	if badRes.validate(Request{Binding: integration.ExecutionBindingRef{Scene: "dialect.vc-scseed"}, Body: vcValid()}) {
		t.Fatalf("scseedvc VC accepted wrong sample rate")
	}
}
