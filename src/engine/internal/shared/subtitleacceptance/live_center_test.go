package subtitleacceptance

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
)

type liveSegmentTranscriber struct {
	client   *highlightclient.Client
	wav      string
	video    string
	duration float64
	calls    atomic.Int32
}

func (t *liveSegmentTranscriber) TranscribeSegment(ctx context.Context, segment subtitlecue.SourceSegment) ([]modelclient.RuntimeTranscriptItem, error) {
	t.calls.Add(1)
	if segment.SourcePath == "" || segment.SourcePath == t.video || segment.SourceStart != 0 || segment.SourceEnd-t.duration > .001 || t.duration-segment.SourceEnd > .001 {
		return nil, fmt.Errorf("ASR must use the complete composed video: %+v", segment)
	}
	if _, err := os.Stat(segment.SourcePath); err != nil {
		return nil, fmt.Errorf("composed ASR source: %w", err)
	}
	cues, err := t.client.Transcriber(false).TranscribeSubtitleCues(ctx, domain.Episode{EpisodeNumber: 1, VideoPath: segment.SourcePath}, t.prepared(segment.SourcePath), nil)
	if err != nil {
		return nil, err
	}
	items := make([]modelclient.RuntimeTranscriptItem, len(cues))
	for i, cue := range cues {
		items[i] = modelclient.RuntimeTranscriptItem{StartSec: cue.StartSec, EndSec: cue.EndSec, Text: cue.Text}
	}
	return items, nil
}

func (t *liveSegmentTranscriber) prepared(sourcePath string) audio.PreparedAudio {
	raw, err := os.ReadFile(t.wav)
	if err != nil {
		return audio.PreparedAudio{}
	}
	digest := sha256.Sum256(raw)
	dataBytes := wavDataBytes(raw)
	return audio.PreparedAudio{
		SourceVideoPath: sourcePath, WAVPath: t.wav, EpisodeNumber: 1,
		DurationSec: t.duration, MediaDurationSec: t.duration, SampleCount: dataBytes / 2,
		Format: audio.AnalysisFormat(), ContentSHA256: hex.EncodeToString(digest[:]),
	}
}

func wavDataBytes(raw []byte) int64 {
	for offset := 12; offset+8 <= len(raw); {
		size := int64(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		if string(raw[offset:offset+4]) == "data" {
			return size
		}
		offset += 8 + int(size) + int(size&1)
	}
	return 0
}

func TestLiveCenterRewriteToRealRemaster(t *testing.T) {
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("explicit real-center harness")
	}
	base := os.Getenv("MODEL_CENTER_URL")
	if base == "" {
		base = "http://127.0.0.1:18121"
	}
	shared, err := modelclient.New(base)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := shared.Bindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := selection.Bindings[modelclient.SceneSubtitleRewrite]
	if !ok {
		t.Fatal("a frozen subtitle.rewrite binding is required")
	}
	t.Logf("rewrite binding=%+v component=%+v", binding.Ref, binding.Component)
	session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-real-rewrite-remaster", []string{modelclient.SceneSubtitleRewrite}, []modelclient.ExecutionBindingRef{binding.Ref})
	if err != nil {
		t.Fatal(err)
	}
	defer shared.CloseRuntimeSession(context.Background(), session)
	t.Logf("rewrite scope=%+v allows=%v", session.Scope(), session.Scope().Allows(session.Scope().TaskID, binding.Ref))
	runtime := modelclient.NewRuntimeClient(shared)
	defer runtime.CloseIdleConnections()
	var completions atomic.Int32
	var rejections atomic.Int32
	centerRewriter := &subtitleproc.CenterRewriter{Rewriter: &modelclient.Rewriter{
		Runtime: runtime, Session: session, Binding: binding.Ref, Component: binding.Component, BatchSize: 2,
		Record:   func(modelclient.RuntimeSnapshot) error { return nil },
		Complete: func(modelclient.RuntimeCompletion) error { completions.Add(1); return nil },
		Reject:   func(modelclient.RuntimeSnapshot, string) error { rejections.Add(1); return nil },
	}}
	fixture := newRealRemasterFixture(t)
	dir := t.TempDir()
	sidecarPath := filepath.Join(dir, "facts.srt")
	sidecarText := "1\n00:00:00,200 --> 00:00:00,900\n张三说，他今天没有迟到，2026年会议十点开始。\n\n2\n00:00:01,000 --> 00:00:01,800\n《封神》和 OpenAI 都没有改名。\n"
	if err := os.WriteFile(sidecarPath, []byte(sidecarText), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecar := &realSidecar{path: sidecarPath}
	cache, err := subtitleproc.NewCache(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	processor := &subtitleproc.Processor{
		Cache: cache, Cleaner: subtitleproc.CoreCleaner{FFmpeg: fixture.ffmpeg, FFprobe: fixture.ffprobe},
		Cues: &subtitleproc.CenterCues{Sidecar: sidecar}, Rewriter: centerRewriter,
		FontSourceManifest: fixture.manifest, FontsDir: fixture.fonts, ResourceRevision: "real-live-rewrite", BurnRunner: fixture.runner,
	}
	req := fixture.request(dir, "live-rewrite", sidecar, "s2t", "SourceHanSansCN-Bold.otf")
	req.Config.Text.Rewrite = true
	req.Config.Style.FontSize = 16
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	prepared, err := processor.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	result, err := processor.Finish(ctx, prepared, prepared.Sources[0].Path, filepath.Join(dir, "rewrite-final.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if completions.Load() == 0 || rejections.Load() != 0 {
		t.Fatalf("rewrite lifecycle complete=%d reject=%d", completions.Load(), rejections.Load())
	}
	if !result.Report.Rewrite || result.Report.Conversion != "s2t" || result.Report.CueCount != 2 {
		t.Fatalf("rewrite report incomplete: %+v", result.Report)
	}
	required := [][]string{{"張三", "沒有", "2026", "十點"}, {"《封神》", "OpenAI", "沒有"}}
	for i, cue := range result.Report.Cues {
		if cue.Origin != subtitlecue.OriginSidecar || cue.SourceText == "" || cue.FinalText == cue.SourceText {
			t.Fatalf("rewrite did not preserve evidence or produce final text: %+v", cue)
		}
		for _, fact := range required[i] {
			if !strings.Contains(cue.FinalText, fact) {
				t.Fatalf("rewrite lost fact %q in %q", fact, cue.FinalText)
			}
		}
	}
	foundEvidence := false
	for _, evidence := range result.Report.Models {
		if evidence.Operation == "rewrite" && evidence.SessionID != "" && evidence.JobID != "" && evidence.Receipt != "" {
			foundEvidence = true
		}
	}
	if !foundEvidence {
		t.Fatalf("rewrite report lacks durable model evidence: %+v", result.Report.Models)
	}
	parsed, err := subtitlecue.ParseSRT(result.SRTPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 2 {
		t.Fatalf("rewrite SRT cue count=%d", len(parsed))
	}
	for i := range parsed {
		if parsed[i].FinalText != result.Report.Cues[i].FinalText {
			t.Fatalf("rewrite SRT/report mismatch at %d", i)
		}
	}
	if !result.Report.Output.DurationVerified {
		t.Fatal("rewrite output duration was not verified")
	}
	t.Logf("real center rewrite burned %d fact-preserving cues with %d receipts", result.Report.CueCount, completions.Load())
}

func TestLiveCenterWhisperToRealRemaster(t *testing.T) {
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("explicit real-center harness")
	}
	wavPath, videoPath := os.Getenv("MODEL_CENTER_WAV"), os.Getenv("MODEL_CENTER_VIDEO")
	if wavPath == "" || videoPath == "" {
		t.Fatal("MODEL_CENTER_WAV and MODEL_CENTER_VIDEO are required")
	}
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	dataBytes := wavDataBytes(raw)
	if dataBytes <= 0 || dataBytes%2 != 0 {
		t.Fatal("invalid WAV data")
	}
	duration := float64(dataBytes) / 32000
	base := os.Getenv("MODEL_CENTER_URL")
	if base == "" {
		base = "http://127.0.0.1:18121"
	}
	shared, err := modelclient.New(base)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := shared.Bindings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := selection.Bindings["highlight.transcribe"]
	if !ok || binding.Component.ID != "whisper-batch" {
		t.Fatal("a frozen whisper-batch binding is required")
	}
	session, err := shared.OpenRuntimeSession(context.Background(), "subtitle-real-remaster", []string{"highlight.transcribe"}, []modelclient.ExecutionBindingRef{binding.Ref})
	if err != nil {
		t.Fatal(err)
	}
	defer shared.CloseRuntimeSession(context.Background(), session)
	runtime := modelclient.NewRuntimeClient(shared)
	defer runtime.CloseIdleConnections()
	var completions atomic.Int32
	var rejections atomic.Int32
	client, err := highlightclient.New(runtime, session, []highlightclient.Binding{{Binding: binding.Ref, Component: binding.Component}},
		func(modelclient.RuntimeSnapshot) error { return nil },
		func(modelclient.RuntimeCompletion) error { completions.Add(1); return nil },
		func(modelclient.RuntimeSnapshot, string) error { rejections.Add(1); return nil })
	if err != nil {
		t.Fatal(err)
	}
	transcriber := &liveSegmentTranscriber{client: client, wav: wavPath, video: videoPath, duration: duration}
	fixture := newRealRemasterFixture(t)
	cache, err := subtitleproc.NewCache(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	processor := &subtitleproc.Processor{
		Cache: cache, Cleaner: subtitleproc.CoreCleaner{FFmpeg: fixture.ffmpeg, FFprobe: fixture.ffprobe},
		Cues:               &subtitleproc.CenterCues{Transcriber: transcriber},
		FontSourceManifest: fixture.manifest, FontsDir: fixture.fonts, ResourceRevision: "real-live-whisper", BurnRunner: fixture.runner,
	}
	workDir := t.TempDir()
	req := subtitleproc.Request{
		VersionID: "live-whisper", Width: 640, Height: 360, WorkDir: workDir,
		Plan: subtitlecue.CompositionPlan{VersionID: "live-whisper", Duration: duration, Segments: []subtitlecue.SourceSegment{{
			SourcePath: videoPath, SourceStart: 0, SourceEnd: duration, OutputStart: 0, OutputEnd: duration, Speed: 1, FPS: 25,
		}}},
		Config: subtitleproc.Config{
			Mode:      subtitleproc.ModeRemaster,
			Detection: subtitleproc.DetectionConfig{BandStart: .58, SceneThreshold: .35, CloseGap: 24, EdgePad: 2, Motion: true, Alpha: true, Grain: true},
			Text:      subtitleproc.TextConfig{Conversion: "s2t"},
			Style:     subtitleproc.StyleConfig{OverrideFont: true, FontFile: "SourceHanSansCN-Regular.otf", FontSize: 32, MaxLines: 2, BottomMargin: 24, Outline: 2, Shadow: 1},
			Output:    subtitleproc.OutputConfig{WriteSRT: true, WriteASS: true, BurnIn: true, Verify: true, CRF: 23},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	prepared, err := processor.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	result, err := processor.Finish(ctx, prepared, prepared.Sources[0].Path, filepath.Join(workDir, "whisper-final.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if transcriber.calls.Load() != 1 || completions.Load() == 0 || rejections.Load() != 0 {
		t.Fatalf("unexpected center lifecycle: ASR=%d complete=%d reject=%d", transcriber.calls.Load(), completions.Load(), rejections.Load())
	}
	if result.Report.CueCount == 0 || len(result.Report.Cues) != result.Report.CueCount {
		t.Fatalf("empty real Whisper result: %+v", result.Report)
	}
	for _, cue := range result.Report.Cues {
		if cue.Origin != subtitlecue.OriginCenterASR || strings.TrimSpace(cue.FinalText) == "" || cue.Start < 0 || cue.End <= cue.Start || cue.End > duration {
			t.Fatalf("invalid final Whisper cue: %+v", cue)
		}
	}
	parsed, err := subtitlecue.ParseSRT(result.SRTPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != result.Report.CueCount {
		t.Fatalf("SRT cues=%d report=%d", len(parsed), result.Report.CueCount)
	}
	assData, err := os.ReadFile(result.ASSPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(assData), "Dialogue:") != result.Report.CueCount {
		t.Fatal("ASS cue count differs from report")
	}
	if !result.Report.Output.DurationVerified {
		t.Fatal("real Whisper output duration was not verified")
	}
	t.Logf("real Whisper remaster burned %d cues with %d completion receipts", result.Report.CueCount, completions.Load())
}
