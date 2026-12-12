package runtimejobs

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
)

func subtitleRemoveBody() Body {
	return Body{Component: integration.ExecutionComponentRef{ID: "vsr-runner", Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: integration.SubtitleRemoveProtocol}, Remove: &SubtitleRemoveInput{AssetID: "video", InpaintMode: "sttn-auto", OCRModel: "PP_OCRv5_MOBILE", BandStart: .58}}
}

func TestSubtitleRemoveBodyContract(t *testing.T) {
	base := subtitleRemoveBody()
	for _, mode := range []string{"sttn-auto", "sttn-det", "lama", "propainter", "opencv"} {
		for _, ocr := range []string{"PP_OCRv5_MOBILE", "PP_OCRv5_SERVER"} {
			b := base
			input := *base.Remove
			b.Remove = &input
			b.Remove.InpaintMode, b.Remove.OCRModel = mode, ocr
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeBody(raw)
			if err != nil || !decoded.validate("subtitle.remove") {
				t.Fatalf("valid mode rejected: %s %s %v", mode, ocr, err)
			}
		}
	}
	for _, band := range []float64{0, .58, .999999} {
		b := subtitleRemoveBody()
		b.Remove.BandStart = band
		if !b.validate("subtitle.remove") {
			t.Fatal("valid band rejected", band)
		}
	}
	for _, mutate := range []func(*Body){
		func(b *Body) { b.Remove.InpaintMode = "temporal" },
		func(b *Body) { b.Remove.InpaintMode = "STTN-AUTO" },
		func(b *Body) { b.Remove.OCRModel = "PP_OCRv4" },
		func(b *Body) { b.Remove.BandStart = -.01 },
		func(b *Body) { b.Remove.BandStart = 1 },
		func(b *Body) { b.Remove.AssetID = "../video" },
		func(b *Body) { b.Face = &FaceInput{AssetID: "video"} },
	} {
		b := subtitleRemoveBody()
		mutate(&b)
		if b.validate("subtitle.remove") {
			t.Fatalf("invalid body accepted: %+v", b.Remove)
		}
	}
	valid, _ := json.Marshal(subtitleRemoveBody())
	for name, raw := range map[string]string{
		"unknown":   strings.Replace(string(valid), `"band_start":0.58`, `"band_start":0.58,"extra":1`, 1),
		"null":      strings.Replace(string(valid), `"band_start":0.58`, `"band_start":null`, 1),
		"duplicate": strings.Replace(string(valid), `"band_start":0.58`, `"band_start":0.58,"band_start":0.5`, 1),
		"folded":    strings.Replace(string(valid), `"band_start":0.58`, `"Band_Start":0.58`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if decoded, err := DecodeBody([]byte(raw)); err == nil && decoded.validate("subtitle.remove") {
				t.Fatal("strict body accepted invalid JSON")
			}
		})
	}
}

func TestSubtitleRemoveResultContract(t *testing.T) {
	b := subtitleRemoveBody()
	req := Request{Binding: binding("subtitle.remove"), Body: b}
	result := Result{Component: b.Component, Video: &VideoResult{ID: "output", Bytes: "128", SHA256: strings.Repeat("c", 64)}}
	if !result.validate(req) {
		t.Fatal("valid video result rejected")
	}
	for _, mutate := range []func(*Result){
		func(r *Result) { r.Video = nil },
		func(r *Result) { r.Video.Bytes = "0" },
		func(r *Result) { r.Video.Bytes = "1073741825" },
		func(r *Result) { r.Video.Bytes = "01" },
		func(r *Result) { r.Video.SHA256 = strings.Repeat("C", 64) },
		func(r *Result) { r.Media = []MediaResult{} },
	} {
		bad := result
		video := *result.Video
		bad.Video = &video
		mutate(&bad)
		if bad.validate(req) {
			t.Fatal("invalid video result accepted")
		}
	}
	if got := executorFailureCode(errors.New("subtitle_remove_failed")); got != "subtitle_remove_failed" {
		t.Fatal("safe failure code rejected", got)
	}
}
