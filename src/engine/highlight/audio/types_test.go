package audio

import (
	"errors"
	"math"
	"testing"

	"fengshen-slicer/engine/internal/shared/cpucount"
)

func TestAudioPrepareRequestNormalizesCPUThreads(t *testing.T) {
	valid := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir(), MediaDurationSec: 1}
	normalized, err := valid.normalized()
	if err != nil {
		t.Fatal(err)
	}
	if normalized.CPUThreads != cpucount.Physical() {
		t.Fatalf("default CPU threads = %d, want %d", normalized.CPUThreads, cpucount.Physical())
	}
	valid.CPUThreads = 3
	normalized, err = valid.normalized()
	if err != nil {
		t.Fatal(err)
	}
	if normalized.CPUThreads != 3 {
		t.Fatalf("explicit CPU threads = %d, want 3", normalized.CPUThreads)
	}
}

func TestAudioPrepareRequestValidation(t *testing.T) {
	valid := AudioPrepareRequest{SourceVideoPath: "E01.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir(), MediaDurationSec: 1}
	tests := []struct {
		name    string
		mutate  func(*AudioPrepareRequest)
		wantErr bool
	}{
		{name: "default fixed format"},
		{name: "empty source", mutate: func(r *AudioPrepareRequest) { r.SourceVideoPath = " " }, wantErr: true},
		{name: "invalid episode", mutate: func(r *AudioPrepareRequest) { r.EpisodeNumber = 0 }, wantErr: true},
		{name: "empty temp dir", mutate: func(r *AudioPrepareRequest) { r.TaskTempDir = "" }, wantErr: true},
		{name: "negative duration", mutate: func(r *AudioPrepareRequest) { r.MediaDurationSec = -1 }, wantErr: true},
		{name: "NaN duration", mutate: func(r *AudioPrepareRequest) { r.MediaDurationSec = math.NaN() }, wantErr: true},
		{name: "infinite duration", mutate: func(r *AudioPrepareRequest) { r.MediaDurationSec = math.Inf(1) }, wantErr: true},
		{name: "negative CPU threads", mutate: func(r *AudioPrepareRequest) { r.CPUThreads = -1 }, wantErr: true},
		{name: "unexpected format", mutate: func(r *AudioPrepareRequest) { r.Format = PCMFormat{SampleRate: 48000, Channels: 2, BitsPerSample: 16} }, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := valid
			if test.mutate != nil {
				test.mutate(&request)
			}
			err := request.Validate()
			if test.wantErr && !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("Validate error = %v", err)
			}
			if !test.wantErr && err != nil {
				t.Fatalf("Validate error = %v", err)
			}
		})
	}
}
