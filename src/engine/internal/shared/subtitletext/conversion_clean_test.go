package subtitletext

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
)

type countingConverter struct {
	calls int
	inner Converter
}

func (c *countingConverter) Convert(text string, direction Conversion) (string, error) {
	c.calls++
	if c.inner != nil {
		return c.inner.Convert(text, direction)
	}
	return text, nil
}

func TestConversionStrictJSON(t *testing.T) {
	for _, valid := range []Conversion{ConvertNone, ConvertS2T, ConvertT2S} {
		data, err := json.Marshal(valid)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Conversion
		if err := json.Unmarshal(data, &decoded); err != nil || decoded != valid {
			t.Errorf("round trip %q = %q, %v", valid, decoded, err)
		}
	}
	for _, invalid := range []string{`""`, `"S2T"`, `"auto"`, `null`, `false`, `0`, `{}`} {
		var decoded Conversion
		if err := json.Unmarshal([]byte(invalid), &decoded); !errors.Is(err, ErrInvalidConversion) {
			t.Errorf("UnmarshalJSON(%s) error = %v", invalid, err)
		}
	}
	if _, err := ParseConversion(""); !errors.Is(err, ErrInvalidConversion) {
		t.Fatalf("empty conversion accepted: %v", err)
	}
}

func TestOpenCCDeterministicWordsContextAndPunctuation(t *testing.T) {
	converter := NewOpenCCConverter()
	tests := []struct {
		direction Conversion
		input     string
		want      string
	}{
		{ConvertS2T, "视频字幕，后面有软件。", "視頻字幕，後面有軟件。"},
		{ConvertS2T, "头发和皇后", "頭髮和皇后"},
		{ConvertT2S, "視頻字幕，後面有軟件。", "视频字幕，后面有软件。"},
		{ConvertT2S, "頭髮和皇后", "头发和皇后"},
		{ConvertS2T, "00:00:01,000 --> 00:00:02,000", "00:00:01,000 --> 00:00:02,000"},
	}
	for _, test := range tests {
		first, err := converter.Convert(test.input, test.direction)
		if err != nil {
			t.Fatal(err)
		}
		second, err := converter.Convert(test.input, test.direction)
		if err != nil {
			t.Fatal(err)
		}
		if first != test.want || second != first {
			t.Errorf("%s %q = %q / %q, want %q", test.direction, test.input, first, second, test.want)
		}
	}
}

func TestConvertNoneZeroCallsAndEvidencePreserved(t *testing.T) {
	converter := &countingConverter{}
	cues := []Cue{{
		ID: "cue-a", SourceStart: 2, SourceEnd: 3, Start: 1, End: 2,
		SourceText: "视频字幕", FinalText: "视频字幕", Origin: subtitlecue.OriginSidecar,
	}}
	if err := ConvertWith(cues, ConvertNone, converter); err != nil {
		t.Fatal(err)
	}
	if converter.calls != 0 {
		t.Fatalf("none called converter %d times", converter.calls)
	}
	before := cues[0]
	converter.inner = NewOpenCCConverter()
	if err := ConvertWith(cues, ConvertS2T, converter); err != nil {
		t.Fatal(err)
	}
	if converter.calls != 1 || cues[0].FinalText != "視頻字幕" {
		t.Fatalf("conversion = %#v, calls = %d", cues, converter.calls)
	}
	if cues[0].ID != before.ID || cues[0].Start != before.Start || cues[0].End != before.End ||
		cues[0].SourceStart != before.SourceStart || cues[0].SourceEnd != before.SourceEnd ||
		cues[0].SourceText != before.SourceText || cues[0].Origin != before.Origin {
		t.Fatalf("cue evidence changed: before %#v after %#v", before, cues[0])
	}
}

func TestCleanTranscriptTextAndIdempotence(t *testing.T) {
	input := "\uFEFF{\\b1}<v 张三>  视频&nbsp;字幕 </v>{\\b0}\\N  第二行\u200b\x00\n\n\n第三行\t  内容"
	want := "视频 字幕\n第二行\n第三行 内容"
	cleaned := CleanTranscriptText(input)
	if cleaned != want {
		t.Fatalf("CleanTranscriptText = %q, want %q", cleaned, want)
	}
	if again := CleanTranscriptText(cleaned); again != cleaned {
		t.Fatalf("not idempotent: %q -> %q", cleaned, again)
	}
	nested := CleanTranscriptText("&amp;lt;b&amp;gt;文本&amp;lt;/b&amp;gt;")
	if nested != "文本" || CleanTranscriptText(nested) != nested {
		t.Fatalf("nested markup cleanup = %q", nested)
	}
	if got := CleanTranscriptText("{\\p1}m 0 0 l 100 100{\\p0}可见"); got != "可见" {
		t.Fatalf("ASS drawing residue = %q", got)
	}
	if got := CleanTranscriptText("2 < 3 且 5 > 4"); got != "2 < 3 且 5 > 4" {
		t.Fatalf("comparison operators damaged: %q", got)
	}
}

func TestConvertIsAllOrNothing(t *testing.T) {
	converter := converterFunc(func(text string, direction Conversion) (string, error) {
		if strings.Contains(text, "bad") {
			return "", errors.New("injected")
		}
		return text + "x", nil
	})
	cues := []Cue{{ID: "a", FinalText: "good"}, {ID: "b", FinalText: "bad"}}
	if err := ConvertWith(cues, ConvertS2T, converter); err == nil {
		t.Fatal("expected conversion failure")
	}
	if cues[0].FinalText != "good" || cues[1].FinalText != "bad" {
		t.Fatalf("partial conversion leaked: %#v", cues)
	}
}

type converterFunc func(string, Conversion) (string, error)

func (f converterFunc) Convert(text string, direction Conversion) (string, error) {
	return f(text, direction)
}
