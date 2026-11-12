package media

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

const validProbeJSON = `{
  "format": {"duration": "30.000", "start_time": "0.000"},
  "streams": [
    {"codec_type": "video", "duration": "30.000", "start_time": "0.000"},
    {"codec_type": "audio", "duration": "29.900", "start_time": "0.000"}
  ]
}`

func TestProbeReadsStrictMetadataAndCommand(t *testing.T) {
	runner := &fakeRunner{stdout: validProbeJSON}
	client := NewClient("ffmpeg", "ffprobe custom", runner)
	info, err := client.Probe(context.Background(), "source clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	want := Info{DurationSec: 30, VideoDurationSec: 30, AudioDurationSec: 29.9, HasVideo: true, HasAudio: true}
	if !reflect.DeepEqual(info, want) {
		t.Fatalf("Probe() = %+v, want %+v", info, want)
	}
	assertSingleCall(t, runner, []string{
		"ffprobe custom", "-v", "error", "-show_entries",
		"format=duration,start_time:stream=codec_type,duration,start_time",
		"-of", "json", "source clip.mp4",
	})
}

func TestProbeRejectsInvalidJSONDurationAndMissingVideo(t *testing.T) {
	tests := []struct {
		name   string
		stdout string
		target error
	}{
		{name: "malformed", stdout: `{`, target: ErrInvalidDuration},
		{name: "trailing JSON", stdout: validProbeJSON + `{}`, target: ErrInvalidDuration},
		{name: "missing duration", stdout: `{"streams":[{"codec_type":"video"}]}`, target: ErrInvalidDuration},
		{name: "zero duration", stdout: `{"format":{"duration":"0"},"streams":[{"codec_type":"video"}]}`, target: ErrInvalidDuration},
		{name: "infinite duration", stdout: `{"format":{"duration":"+Inf"},"streams":[{"codec_type":"video"}]}`, target: ErrInvalidDuration},
		{name: "infinite stream duration", stdout: `{"format":{"duration":"30"},"streams":[{"codec_type":"video","duration":"NaN"}]}`, target: ErrInvalidDuration},
		{name: "negative stream duration", stdout: `{"format":{"duration":"30"},"streams":[{"codec_type":"video","duration":"-1"}]}`, target: ErrInvalidDuration},
		{name: "invalid start", stdout: `{"format":{"duration":"30","start_time":"NaN"},"streams":[{"codec_type":"video","duration":"30"}]}`, target: ErrInvalidRequest},
		{name: "audio only", stdout: `{"format":{"duration":"30"},"streams":[{"codec_type":"audio","duration":"30"}]}`, target: ErrInvalidRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient("ffmpeg", "ffprobe", &fakeRunner{stdout: tt.stdout})
			if _, err := client.Probe(context.Background(), "source.mp4"); !errors.Is(err, tt.target) {
				t.Fatalf("Probe() error = %v, want %v", err, tt.target)
			}
		})
	}
}

func TestProbePropagatesCancellationAndRunnerErrors(t *testing.T) {
	client := NewClient("ffmpeg", "ffprobe", &fakeRunner{err: errRunner})
	if _, err := client.Probe(context.Background(), "source.mp4"); !errors.Is(err, errRunner) {
		t.Fatalf("runner error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client = NewClient("ffmpeg", "ffprobe", &fakeRunner{runHook: func(ctx context.Context, _ ...string) (string, string, error) {
		return "", "", ctx.Err()
	}})
	if _, err := client.Probe(ctx, "source.mp4"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
}

func TestVerifySourceDurationStartAndDrift(t *testing.T) {
	tests := []struct {
		name     string
		stdout   string
		expected float64
		target   error
	}{
		{name: "valid", stdout: validProbeJSON, expected: 30},
		{name: "exact drift boundary", stdout: strings.Replace(validProbeJSON, `"29.900"`, `"29.750"`, 1), expected: 30},
		{name: "duration mismatch", stdout: validProbeJSON, expected: 31, target: ErrInvalidDuration},
		{name: "invalid expected duration", stdout: validProbeJSON, expected: math.NaN(), target: ErrInvalidDuration},
		{name: "nonzero start", stdout: strings.Replace(validProbeJSON, `"start_time": "0.000"`, `"start_time": "0.300"`, 1), expected: 30, target: ErrInvalidRequest},
		{name: "audio video drift", stdout: strings.Replace(validProbeJSON, `"29.900"`, `"29.700"`, 1), expected: 30, target: ErrInvalidDuration},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient("ffmpeg", "ffprobe", &fakeRunner{stdout: tt.stdout})
			_, err := client.VerifySource(context.Background(), "source.mp4", tt.expected)
			if tt.target == nil && err != nil {
				t.Fatalf("VerifySource() error = %v", err)
			}
			if tt.target != nil && !errors.Is(err, tt.target) {
				t.Fatalf("VerifySource() error = %v, want %v", err, tt.target)
			}
		})
	}
}
