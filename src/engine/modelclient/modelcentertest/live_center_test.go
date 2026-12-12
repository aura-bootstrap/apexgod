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
	"fengshen-slicer/engine/highlight/transcript"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
)

// TestLiveCenterWhisperInference exercises the actual loopback center and its
// current frozen whisper-stream binding. It is skipped unless both the live
// center and a prepared 16 kHz mono PCM WAV are explicitly supplied.
func TestLiveCenterWhisperInference(t *testing.T) {
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("set MODEL_CENTER_LIVE=1, MODEL_CENTER_URL and MODEL_CENTER_WAV")
	}
	base := os.Getenv("MODEL_CENTER_URL")
	if base == "" {
		base = "http://127.0.0.1:18121"
	}
	wavPath := os.Getenv("MODEL_CENTER_WAV")
	videoPath := os.Getenv("MODEL_CENTER_VIDEO")
	if wavPath == "" || videoPath == "" {
		t.Fatal("MODEL_CENTER_WAV and MODEL_CENTER_VIDEO are required")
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
	if !ok {
		t.Fatal("highlight.transcribe binding is missing")
	}
	session, err := shared.OpenRuntimeSession(context.Background(), "migration-live", []string{"highlight.transcribe"}, []integration.ExecutionBindingRef{view.Ref})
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
	if _, err = os.Stat(wavPath); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	dataBytes := int64(0)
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
	prepared := audio.PreparedAudio{
		SourceVideoPath: videoPath, WAVPath: wavPath, EpisodeNumber: 1,
		DurationSec: duration, MediaDurationSec: duration, SampleCount: dataBytes / 2,
		Format: audio.AnalysisFormat(), ContentSHA256: hex.EncodeToString(digest[:]),
	}
	episode := domain.Episode{EpisodeNumber: 1, VideoPath: videoPath}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	commits := 0
	words := 0
	err = client.StreamingTranscriber(false).TranscribeStream(ctx, episode, prepared, transcript.DefaultStreamOptions(), func(commit transcript.StreamCommit) error {
		commits++
		for _, item := range commit.Items {
			words += len(item.Words)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if commits == 0 || words == 0 {
		t.Fatalf("no speech commits: commits=%d words=%d", commits, words)
	}
	t.Logf("live whisper inference passed: commits=%d words=%d", commits, words)
}

func TestLiveCenterSubtitleRemove(t *testing.T) {
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("set MODEL_CENTER_LIVE=1, MODEL_CENTER_URL and MODEL_CENTER_VIDEO")
	}
	base := os.Getenv("MODEL_CENTER_URL")
	if base == "" {
		base = "http://127.0.0.1:18121"
	}
	videoPath := os.Getenv("MODEL_CENTER_VIDEO")
	if videoPath == "" {
		t.Fatal("MODEL_CENTER_VIDEO is required")
	}
	mode := os.Getenv("MODEL_CENTER_INPAINT_MODE")
	if mode == "" {
		mode = "opencv"
	}
	ocrModel := os.Getenv("MODEL_CENTER_OCR_MODEL")
	if ocrModel == "" {
		ocrModel = "PP_OCRv5_SERVER"
	}
	output := os.Getenv("MODEL_CENTER_REMOVE_OUTPUT")
	if output == "" {
		output = t.TempDir() + string(os.PathSeparator) + "removed.mp4"
	}
	shared, err := integration.New(base)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := shared.Bindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view, ok := selection.Bindings[integration.SceneSubtitleRemove]
	if !ok {
		t.Fatal("subtitle.remove binding is missing")
	}
	session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-remove-live", []string{integration.SceneSubtitleRemove}, []integration.ExecutionBindingRef{view.Ref})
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	progressCalls := 0
	if err = client.RemoveVideo(ctx, videoPath, output, mode, ocrModel, .58, func(float64) error {
		progressCalls++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(output)
	if err != nil || len(raw) == 0 || progressCalls == 0 {
		t.Fatalf("invalid remove result: bytes=%d progress=%d err=%v", len(raw), progressCalls, err)
	}
	digest := sha256.Sum256(raw)
	t.Logf("live subtitle remove passed: mode=%s ocr=%s bytes=%d sha256=%s progress=%d", mode, ocrModel, len(raw), hex.EncodeToString(digest[:]), progressCalls)
}
