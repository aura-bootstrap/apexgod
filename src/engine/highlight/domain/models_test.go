package domain

import (
	"math"
	"testing"
)

func TestHighlightValidation(t *testing.T) {
	valid := HighlightSegment{EpisodeNumber: 1, StartSec: 1, EndSec: 2, Title: "标题", Reason: "理由", FinalScore: .7}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := []HighlightSegment{
		{EpisodeNumber: 0, StartSec: 1, EndSec: 2, Title: "标题", Reason: "理由"},
		{EpisodeNumber: 1, StartSec: 2, EndSec: 2, Title: "标题", Reason: "理由"},
		{EpisodeNumber: 1, StartSec: 1, EndSec: 2, Title: " ", Reason: "理由"},
		{EpisodeNumber: 1, StartSec: 1, EndSec: 2, Title: "标题", Reason: "理由", FinalScore: math.NaN()},
		{EpisodeNumber: 1, StartSec: 1, EndSec: 2, Title: "标题", Reason: "理由", FinalScore: 1.1},
		{EpisodeNumber: 1, StartSec: 1, EndSec: 2, Title: "标题", Reason: "理由", Tags: []string{" "}},
	}
	for i, item := range cases {
		if err := item.Validate(); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
}

func TestTranscriptValidation(t *testing.T) {
	item := TranscriptItem{StartSec: 1, EndSec: 2, Text: "台词", Words: []TranscriptWord{{StartSec: 1, EndSec: 2, Text: "台词"}}}
	if err := (Transcript{Items: []TranscriptItem{item}}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Transcript{Items: []TranscriptItem{item}, ConfirmedNoSpeech: true}).Validate(); err == nil {
		t.Fatal("speech and confirmed silence are mutually exclusive")
	}
	wordOnly := TranscriptItem{Text: "词级台词", Words: []TranscriptWord{{StartSec: 1, EndSec: 1.5, Text: "词级"}, {StartSec: 1.5, EndSec: 2, Text: "台词"}}}
	if err := (Transcript{Items: []TranscriptItem{wordOnly}}).Validate(); err != nil {
		t.Fatalf("valid word-only transcript rejected: %v", err)
	}
	wordOnly.Words = nil
	if err := (Transcript{Items: []TranscriptItem{wordOnly}}).Validate(); err != nil {
		t.Fatalf("timestamp-less transcript evidence rejected: %v", err)
	}
	invalid := []TranscriptItem{
		{StartSec: 2, EndSec: 1, Text: "非法句级时间"},
		{StartSec: 1, EndSec: 2, Text: "非法词级时间", Words: []TranscriptWord{{StartSec: 1, EndSec: 1, Text: "词"}}},
		{Text: "非法词级时间", Words: []TranscriptWord{{StartSec: 2, EndSec: 1, Text: "词"}}},
		{Text: " "},
	}
	for i, item := range invalid {
		if err := (Transcript{Items: []TranscriptItem{item}}).Validate(); err == nil {
			t.Fatalf("invalid transcript case %d was accepted", i)
		}
	}
}
