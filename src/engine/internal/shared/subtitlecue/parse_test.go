package subtitlecue

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	highlightdomain "fengshen-slicer/engine/modelclient/highlightdomain"
)

func TestParseSRTStableEvidence(t *testing.T) {
	input := "\uFEFF7\r\n00:00:01,250 --> 00:00:02,500\r\n  原文第一句  \r\n第二行\r\n\r\n00:01:00.000 --> 00:01:01.000\r\n无序号也有稳定 ID\r\n"
	cues, err := ParseSRTText(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 2 || cues[0].ID != "7" || cues[1].ID != "2" {
		t.Fatalf("stable IDs = %#v", cues)
	}
	if cues[0].SourceStart != 1.25 || cues[0].SourceEnd != 2.5 || cues[0].Start != 1.25 || cues[0].End != 2.5 {
		t.Fatalf("source/final timing evidence = %#v", cues[0])
	}
	if cues[0].SourceText != "原文第一句\n第二行" || cues[0].FinalText != cues[0].SourceText || cues[0].Origin != OriginSidecar {
		t.Fatalf("text/origin evidence = %#v", cues[0])
	}
}

func TestParseWebVTTBlocksAndIdentifiers(t *testing.T) {
	input := `WEBVTT - sidecar
Kind: captions
Language: zh

NOTE generated comment
00:59.000 --> 01:00.000
not a cue

STYLE
::cue { color: red }

REGION
id:bottom

opening-voice
00:01.000 --> 00:03.500 align:start position:0%
<v Narrator>Hello</v>
World

00:04.000 --> 00:05.000
下一句
`
	cues, err := ParseVTTText(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 2 {
		t.Fatalf("len = %d, want 2: %#v", len(cues), cues)
	}
	if cues[0].ID != "opening-voice" || cues[1].ID != "2" {
		t.Errorf("IDs = %q, %q", cues[0].ID, cues[1].ID)
	}
	// Inline markup remains in SourceText for audit and is removed only by the
	// explicit text-cleaning stage; NOTE/STYLE/REGION never become cues.
	if cues[0].SourceText != "<v Narrator>Hello</v>\nWorld" || cues[0].Start != 1 || cues[0].End != 3.5 {
		t.Errorf("first cue = %#v", cues[0])
	}
}

func TestParseRejectsMalformedInputWithoutPartialCues(t *testing.T) {
	tests := []struct {
		name string
		text string
		vtt  bool
	}{
		{name: "bad SRT time", text: "1\n00:00:01,000 --> 00:00:60,000\nbad\n"},
		{name: "zero length", text: "1\n00:00:01,000 --> 00:00:01,000\nbad\n"},
		{name: "bad index", text: "zero\n00:00:01,000 --> 00:00:02,000\nbad\n"},
		{name: "missing text", text: "1\n00:00:01,000 --> 00:00:02,000\n\n"},
		{name: "second cue invalid", text: "1\n00:00:01,000 --> 00:00:02,000\ngood\n\n2\nbad --> 00:00:03,000\nbad\n"},
		{name: "VTT bad time has line", text: "WEBVTT\n\n00:01.00 --> 00:02.000\nbad\n", vtt: true},
		{name: "VTT missing header", text: "00:01.000 --> 00:02.000\nbad\n", vtt: true},
		{name: "invalid UTF-8", text: string([]byte{0xff}), vtt: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var cues []Cue
			var err error
			if test.vtt {
				cues, err = ParseVTTText(test.text)
			} else {
				cues, err = ParseSRTText(test.text)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error = %v, want ErrInvalid", err)
			}
			if cues != nil {
				t.Fatalf("partial cues = %#v", cues)
			}
		})
	}

	_, err := ParseVTTText("WEBVTT\n\ncue\nBAD --> 00:02.000\ntext\n")
	if err == nil || !strings.Contains(err.Error(), "第 4 行") {
		t.Fatalf("line-localized error = %v", err)
	}
}

func TestParseEmptyAndFile(t *testing.T) {
	for _, input := range []string{"", "\ufeff", "WEBVTT\n\nNOTE only\n"} {
		if _, err := ParseText(input); !errors.Is(err, ErrEmpty) {
			t.Errorf("ParseText(%q) error = %v, want ErrEmpty", input, err)
		}
	}
	path := filepath.Join(t.TempDir(), "episode.srt")
	if err := os.WriteFile(path, []byte("1\n00:00:00,001 --> 00:00:01,002\n文件\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cues, err := Parse(path)
	if err != nil || len(cues) != 1 || cues[0].SourceText != "文件" {
		t.Fatalf("Parse = %#v, %v", cues, err)
	}
}

func TestFromTranscriptItemsLosslessCueFields(t *testing.T) {
	probability := 0.75
	items := []highlightdomain.TranscriptItem{{
		StartSec: 1.125, EndSec: 2.375, Text: "原有台词", Probability: &probability,
		Words: []highlightdomain.TranscriptWord{{StartSec: 1.125, EndSec: 1.5, Text: "原"}},
	}}
	cues, err := FromTranscriptItems(items)
	if err != nil {
		t.Fatal(err)
	}
	want := Cue{ID: "transcript-1", SourceStart: 1.125, SourceEnd: 2.375, Start: 1.125, End: 2.375, SourceText: "原有台词", FinalText: "原有台词", Origin: OriginHighlightTranscript}
	if !reflect.DeepEqual(cues[0], want) {
		t.Fatalf("cue = %#v, want %#v", cues[0], want)
	}
	asr, err := FromTranscriptItems(items, OriginCenterASR)
	if err != nil || asr[0].Origin != OriginCenterASR || asr[0].ID != cues[0].ID {
		t.Fatalf("ASR adaptation = %#v, %v", asr, err)
	}
	items[0].Text = "修改输入"
	if cues[0].SourceText != "原有台词" {
		t.Fatal("adapter retained mutable input text")
	}
	if _, err := FromTranscriptItems([]highlightdomain.TranscriptItem{{StartSec: 2, EndSec: 1, Text: "bad"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid item error = %v", err)
	}
}
