package modelcentertest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
)

// TestLiveCenterBatchWhisperSubtitleCues is an explicit real-center harness.
// Skipping it because assets are absent is not a successful inference run.
func TestLiveCenterBatchWhisperSubtitleCues(t *testing.T) {
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("set MODEL_CENTER_LIVE=1, MODEL_CENTER_WAV and MODEL_CENTER_VIDEO")
	}
	wavPath, videoPath := os.Getenv("MODEL_CENTER_WAV"), os.Getenv("MODEL_CENTER_VIDEO")
	if wavPath == "" || videoPath == "" {
		t.Fatal("MODEL_CENTER_WAV and MODEL_CENTER_VIDEO are required")
	}
	base := os.Getenv("MODEL_CENTER_URL")
	if base == "" {
		base = "http://127.0.0.1:18121"
	}
	shared, err := integration.New(base)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := shared.Bindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view, ok := selection.Bindings["highlight.transcribe"]
	if !ok || view.Component.ID != "whisper-batch" {
		t.Fatal("a frozen whisper-batch binding is required")
	}
	session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-live-batch", []string{"highlight.transcribe"}, []integration.ExecutionBindingRef{view.Ref})
	if err != nil {
		t.Fatal(err)
	}
	defer shared.CloseRuntimeSession(context.Background(), session)
	runtime := integration.NewRuntimeClient(shared)
	defer runtime.CloseIdleConnections()
	client, err := highlightclient.New(runtime, session, []highlightclient.Binding{{Binding: view.Ref, Component: view.Component}}, func(integration.RuntimeSnapshot) error { return nil }, func(integration.RuntimeCompletion) error { return nil }, func(integration.RuntimeSnapshot, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	var dataBytes int64
	for offset := 12; offset+8 <= len(raw); {
		size := int64(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		if string(raw[offset:offset+4]) == "data" {
			dataBytes = size
			break
		}
		offset += 8 + int(size) + int(size&1)
	}
	if dataBytes <= 0 || dataBytes%2 != 0 {
		t.Fatal("WAV data chunk is missing or invalid")
	}
	duration := float64(dataBytes) / 32000
	prepared := audio.PreparedAudio{SourceVideoPath: videoPath, WAVPath: wavPath, EpisodeNumber: 1, DurationSec: duration, MediaDurationSec: duration, SampleCount: dataBytes / 2, Format: audio.AnalysisFormat(), ContentSHA256: hex.EncodeToString(digest[:])}
	episode := domain.Episode{EpisodeNumber: 1, VideoPath: videoPath}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cues, err := client.Transcriber(false).TranscribeSubtitleCues(ctx, episode, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) == 0 {
		t.Fatal("real batch harness requires speech cues")
	}
	lastEnd := 0.0
	for _, cue := range cues {
		if cue.Origin != integration.SubtitleOriginCenterASR || cue.SourceText == "" || cue.Text == "" || cue.StartSec < lastEnd || cue.StartSec < 0 || cue.EndSec <= cue.StartSec || cue.EndSec > duration {
			t.Fatalf("invalid final cue timing/origin: %+v", cue)
		}
		lastEnd = cue.EndSec
	}
	t.Logf("real batch Whisper produced %d timestamp-valid final cues", len(cues))
}
