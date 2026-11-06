package subtitle

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestParseTextValid(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []domain.TranscriptItem
	}{
		{
			name: "SRT with BOM and two cues",
			text: "\uFEFF1\n00:00:01,000 --> 00:00:02,500\n你好\n\n2\n00:01:00.000 --> 00:01:01,250\n第二句\n",
			want: []domain.TranscriptItem{
				{StartSec: 1, EndSec: 2.5, Text: "你好"},
				{StartSec: 60, EndSec: 61.25, Text: "第二句"},
			},
		},
		{
			name: "multi-line text",
			text: "1\n00:00:00,000 --> 00:00:01,001\n第一行\n第二行\n第三行\n",
			want: []domain.TranscriptItem{{StartSec: 0, EndSec: 1.001, Text: "第一行\n第二行\n第三行"}},
		},
		{
			name: "short timestamps with either millisecond separator",
			text: "1\n02:03.004 --> 02:04,005\n短格式\n",
			want: []domain.TranscriptItem{{StartSec: 123.004, EndSec: 124.005, Text: "短格式"}},
		},
		{
			name: "VTT identifier and cue settings",
			text: "WEBVTT\n\ncue-1\n00:01.000 --> 00:03.500 align:start position:0%\nHello\nWorld\n",
			want: []domain.TranscriptItem{{StartSec: 1, EndSec: 3.5, Text: "Hello\nWorld"}},
		},
		{
			name: "VTT metadata comments and style blocks",
			text: "WEBVTT - test\nKind: captions\nLanguage: zh\n\nNOTE comment\n00:59.000 --> 01:00.000\nnot a cue\n\nSTYLE\n::cue { color: red }\n\n00:02.000 --> 00:04.000 line:90%\n有效字幕\n",
			want: []domain.TranscriptItem{{StartSec: 2, EndSec: 4, Text: "有效字幕"}},
		},
		{
			name: "SRT without optional index",
			text: "00:00:10,020 --> 00:00:11,030\n无序号\n",
			want: []domain.TranscriptItem{{StartSec: 10.02, EndSec: 11.03, Text: "无序号"}},
		},
		{
			name: "CRLF and surrounding blank lines",
			text: "\r\n1\r\n00:00:01,000 --> 00:00:02,000\r\n  保留文本  \r\n\r\n",
			want: []domain.TranscriptItem{{StartSec: 1, EndSec: 2, Text: "保留文本"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseText(tt.text, "test-sidecar")
			if err != nil {
				t.Fatalf("ParseText() error = %v", err)
			}
			if got.Source != "test-sidecar" {
				t.Errorf("Source = %q, want test-sidecar", got.Source)
			}
			if got.ConfirmedNoSpeech {
				t.Error("subtitle cues must not set ConfirmedNoSpeech")
			}
			if !reflect.DeepEqual(got.Items, tt.want) {
				t.Errorf("Items = %#v, want %#v", got.Items, tt.want)
			}
			for i, item := range got.Items {
				if item.Words != nil {
					t.Errorf("item %d Words = %#v, want nil without word timestamps", i, item.Words)
				}
			}
			if err := got.Validate(); err != nil {
				t.Errorf("returned transcript is invalid: %v", err)
			}
		})
	}
}

func TestParseTextInvalid(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		wantError error
	}{
		{name: "empty", text: "", wantError: ErrEmpty},
		{name: "whitespace only", text: " \r\n\t", wantError: ErrEmpty},
		{name: "BOM only", text: "\uFEFF", wantError: ErrEmpty},
		{name: "VTT header only", text: "WEBVTT\n", wantError: ErrEmpty},
		{name: "VTT comments only", text: "WEBVTT\n\nNOTE no cues\n", wantError: ErrEmpty},
		{name: "not a subtitle", text: "plain text", wantError: ErrInvalid},
		{name: "invalid SRT index", text: "zero\n00:00:01,000 --> 00:00:02,000\ntext", wantError: ErrInvalid},
		{name: "zero SRT index", text: "0\n00:00:01,000 --> 00:00:02,000\ntext", wantError: ErrInvalid},
		{name: "missing timing", text: "1\ntext only", wantError: ErrInvalid},
		{name: "missing arrow", text: "1\n00:00:01,000 00:00:02,000\ntext", wantError: ErrInvalid},
		{name: "bad start timestamp", text: "1\nbad --> 00:00:02,000\ntext", wantError: ErrInvalid},
		{name: "bad end timestamp", text: "1\n00:00:01,000 --> bad align:start\ntext", wantError: ErrInvalid},
		{name: "zero duration", text: "1\n00:00:01,000 --> 00:00:01,000\ntext", wantError: ErrInvalid},
		{name: "negative duration", text: "1\n00:00:02,000 --> 00:00:01,999\ntext", wantError: ErrInvalid},
		{name: "negative timestamp", text: "1\n-00:00:01,000 --> 00:00:02,000\ntext", wantError: ErrInvalid},
		{name: "minutes out of range", text: "1\n00:60:00,000 --> 00:61:00,000\ntext", wantError: ErrInvalid},
		{name: "short minutes out of range", text: "1\n60:00.000 --> 61:00.000\ntext", wantError: ErrInvalid},
		{name: "seconds out of range", text: "1\n00:00:60,000 --> 00:01:00,000\ntext", wantError: ErrInvalid},
		{name: "milliseconds too short", text: "1\n00:00:01,00 --> 00:00:02,000\ntext", wantError: ErrInvalid},
		{name: "hour too long", text: "1\n000:00:01,000 --> 000:00:02,000\ntext", wantError: ErrInvalid},
		{name: "missing cue text", text: "1\n00:00:01,000 --> 00:00:02,000\n\n", wantError: ErrInvalid},
		{name: "blank cue text", text: "1\n00:00:01,000 --> 00:00:02,000\n   \n", wantError: ErrInvalid},
		{name: "no partial result", text: "1\n00:00:01,000 --> 00:00:02,000\nvalid\n\n2\n00:00:03,000 --> 00:00:03,000\ninvalid\n", wantError: ErrInvalid},
		{name: "invalid UTF-8", text: string([]byte{0xff, 0xfe}), wantError: ErrInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseText(tt.text, "test-sidecar")
			if !errors.Is(err, tt.wantError) {
				t.Fatalf("ParseText() error = %v, want errors.Is(_, %v)", err, tt.wantError)
			}
			if got.Items != nil || got.Source != "" || got.ConfirmedNoSpeech {
				t.Errorf("error returned a partial transcript: %#v", got)
			}
		})
	}
}

func TestParseFile(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "episode.vtt")
	content := "\uFEFFWEBVTT\n\n00:00.001 --> 00:01.002\n文件字幕\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Parse(path, "vtt")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	want := []domain.TranscriptItem{{StartSec: 0.001, EndSec: 1.002, Text: "文件字幕"}}
	if got.Source != "vtt" || !reflect.DeepEqual(got.Items, want) {
		t.Errorf("Parse() = %#v, want source vtt and items %#v", got, want)
	}
}

func TestParseFileErrors(t *testing.T) {
	t.Run("read failure", func(t *testing.T) {
		_, err := Parse(filepath.Join(t.TempDir(), "missing.srt"), "srt")
		if err == nil {
			t.Fatal("Parse() should return a read error")
		}
	})

	t.Run("wrapped parse error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty.srt")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Parse(path, "srt")
		if !errors.Is(err, ErrEmpty) {
			t.Fatalf("Parse() error = %v, want ErrEmpty", err)
		}
		if got.Items != nil {
			t.Fatalf("Parse() returned partial items: %#v", got.Items)
		}
	})
}
