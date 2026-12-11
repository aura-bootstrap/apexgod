//go:build integration

package userapp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/shared/dataroot"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

const (
	realHighlightSubtitleSourceStart = 2.0
	realHighlightSubtitleSourceEnd   = 6.0
	realHighlightSubtitleCueStart    = 0.25
	realHighlightSubtitleCueEnd      = 1.5
)

type realHighlightSubtitleSourceCase struct {
	name       string
	text       string
	origin     subtitlecue.Origin
	sidecar    string
	transcript *domain.Transcript
}

type realHighlightSubtitleCueCall struct {
	sourcePath   string
	composedPath string
	plan         subtitlecue.CompositionPlan
}

type realHighlightSubtitleCueObserver struct {
	delegate subtitleproc.CueProvider
	mu       sync.Mutex
	calls    []realHighlightSubtitleCueCall
}

func (o *realHighlightSubtitleCueObserver) Cues(ctx context.Context, sourcePath string, plan subtitlecue.CompositionPlan, composedPath string) ([]subtitlecue.Cue, error) {
	o.mu.Lock()
	o.calls = append(o.calls, realHighlightSubtitleCueCall{sourcePath: sourcePath, composedPath: composedPath, plan: plan})
	o.mu.Unlock()
	return o.delegate.Cues(ctx, sourcePath, plan, composedPath)
}

func (o *realHighlightSubtitleCueObserver) SubtitleResourceIdentity() string {
	if provider, ok := o.delegate.(interface{ SubtitleResourceIdentity() string }); ok {
		return provider.SubtitleResourceIdentity()
	}
	return ""
}

func (o *realHighlightSubtitleCueObserver) Evidence() subtitleproc.ModelEvidence {
	if provider, ok := o.delegate.(interface {
		Evidence() subtitleproc.ModelEvidence
	}); ok {
		return provider.Evidence()
	}
	return subtitleproc.ModelEvidence{}
}

func (o *realHighlightSubtitleCueObserver) snapshot() []realHighlightSubtitleCueCall {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]realHighlightSubtitleCueCall(nil), o.calls...)
}

type realHighlightSubtitleAudioRecorder struct {
	delegate audio.AudioPreparer
	mu       sync.Mutex
	requests []audio.AudioPrepareRequest
}

func (r *realHighlightSubtitleAudioRecorder) Prepare(ctx context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	prepared, err := r.delegate.Prepare(ctx, request)
	if err == nil {
		r.mu.Lock()
		r.requests = append(r.requests, request)
		r.mu.Unlock()
	}
	return prepared, err
}

func (r *realHighlightSubtitleAudioRecorder) snapshot() []audio.AudioPrepareRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audio.AudioPrepareRequest(nil), r.requests...)
}

type realHighlightSubtitleFailure struct {
	stage   engine.SourceFailureStage
	err     error
	message string
}

func TestHighlightSubtitleRealProductionQueueIntegration(t *testing.T) {
	binDir := strings.TrimSpace(os.Getenv("FENGSHEN_TEST_FFMPEG_DIR"))
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR to run real highlight subtitle production")
	}
	runner := ffmpeg.NewRunner(binDir)
	for _, path := range []string{runner.FFmpeg, runner.FFprobe} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("required real media binary %s: %v", path, err)
		}
	}
	installRealHighlightSubtitleQueueAssets(t)
	for _, stream := range []bool{false, true} {
		name := "fixed"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			runRealHighlightSubtitleProductionQueue(t, runner, stream)
		})
	}
}

func runRealHighlightSubtitleProductionQueue(t *testing.T, runner *ffmpeg.Runner, stream bool) {
	t.Helper()
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(filepath.Join(workDir, "highlight_sources"), 0o700); err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(root, "master.mp4")
	generateRealHighlightSubtitleMaster(t, runner, master)

	cases := []realHighlightSubtitleSourceCase{
		{
			name: "sidecar", text: "sidecar 原文", origin: subtitlecue.OriginSidecar,
			sidecar: "1\n00:00:02,250 --> 00:00:03,500\nsidecar 原文\n",
		},
		{
			name: "sentence_transcript", text: "sentence 原文", origin: subtitlecue.OriginHighlightTranscript,
			transcript: &domain.Transcript{Source: "integration-sentence", Items: []domain.TranscriptItem{{StartSec: 2.25, EndSec: 3.5, Text: "sentence 原文"}}},
		},
		{
			name: "word_transcript", text: "word 原文", origin: subtitlecue.OriginHighlightTranscript,
			transcript: &domain.Transcript{Source: "integration-word", Items: []domain.TranscriptItem{{
				Text: "word 原文", Words: []domain.TranscriptWord{{StartSec: 2.25, EndSec: 3.5, Text: "word 原文"}},
			}}},
		},
		{
			name: "missing_timing_composed_asr", text: "composed 原文", origin: subtitlecue.OriginCenterASR,
			transcript: &domain.Transcript{Source: "integration-missing-timing", Items: []domain.TranscriptItem{{Text: "无时间原文"}}},
		},
		{name: "invalid_sidecar", sidecar: "not a subtitle sidecar\n"},
	}

	sources := make([]engine.SourceVersion, 0, len(cases))
	selected := make([]catalog.Selected, 0, len(cases))
	caseBySeq := make(map[int]realHighlightSubtitleSourceCase, len(cases))
	store, err := openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatal(err)
	}
	for index, tc := range cases {
		seq := index + 1
		sourcePath := filepath.Join(root, fmt.Sprintf("source-%02d.mp4", seq))
		copyRealHighlightSubtitleFile(t, master, sourcePath)
		if tc.sidecar != "" {
			if err := os.WriteFile(strings.TrimSuffix(sourcePath, ".mp4")+".srt", []byte(tc.sidecar), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if tc.transcript != nil {
			if err := store.record(domain.Episode{EpisodeNumber: 1, VideoPath: sourcePath}, *tc.transcript); err != nil {
				t.Fatalf("persist %s transcript: %v", tc.name, err)
			}
		}
		info, err := os.Stat(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		relative := fmt.Sprintf("highlight_sources/E001_%04d.mp4", seq)
		source := engine.SourceVersion{
			Seq: seq, HighlightID: tc.name, Path: filepath.Join(workDir, filepath.FromSlash(relative)),
			Duration:   realHighlightSubtitleSourceEnd - realHighlightSubtitleSourceStart,
			SourcePath: sourcePath, SourceStart: realHighlightSubtitleSourceStart, SourceEnd: realHighlightSubtitleSourceEnd,
			SourceIdentity: fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano()), CandidateFallback: true,
		}
		sources = append(sources, source)
		selected = append(selected, catalog.Selected{
			Seq: seq, HighlightID: tc.name, EpisodeNumber: 1, SourcePath: sourcePath,
			SourceSize: info.Size(), SourceMTimeNS: info.ModTime().UnixNano(),
			StartSec: realHighlightSubtitleSourceStart, EndSec: realHighlightSubtitleSourceEnd,
			RawRelativePath: relative, CandidateFallback: true,
		})
		caseBySeq[seq] = tc
	}

	// Reopen the production store before constructing the output queue. This is
	// the resume boundary used by both fixed and stream SourceVersion attachment.
	store, err = openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if tc := caseBySeq[source.Seq]; tc.transcript != nil {
			persisted, found := store.SubtitleTranscript(source.SourcePath)
			if !found || len(persisted.Items) != 1 || persisted.Items[0].Text != tc.transcript.Items[0].Text {
				t.Fatalf("%s transcript did not survive reopen: %+v, found=%v", tc.name, persisted, found)
			}
		}
	}

	center := modelcentertest.New(modelcentertest.Options{Handler: func(request modelcentertest.Request) modelcentertest.Response {
		switch request.Scene {
		case integration.SceneSubtitleRewrite:
			if request.Body.Rewrite == nil || len(request.Body.Rewrite.Cues) != 1 {
				return modelcentertest.Response{Code: "center_request_invalid"}
			}
			cue := request.Body.Rewrite.Cues[0]
			return modelcentertest.Response{Rewrite: &integration.RuntimeRewriteResult{Items: []integration.RuntimeRewriteItem{{ID: cue.ID, Text: cue.Text + "（已微改）"}}}}
		case "highlight.transcribe":
			if request.Body.Transcribe == nil {
				return modelcentertest.Response{Code: "center_request_invalid"}
			}
			items := []integration.RuntimeTranscriptItem{{StartSec: realHighlightSubtitleCueStart, EndSec: realHighlightSubtitleCueEnd, Text: "composed 原文"}}
			if request.Body.Transcribe.Stream {
				commit := integration.RuntimeStreamCommit{
					EpisodeNumber: request.Body.Transcribe.EpisodeNumber, Revision: 1,
					CommittedThroughSec: realHighlightSubtitleSourceEnd - realHighlightSubtitleSourceStart,
					Items:               items, Final: true,
				}
				return modelcentertest.Response{Commits: []integration.RuntimeStreamCommit{commit}, Stream: &commit}
			}
			return modelcentertest.Response{Items: items}
		default:
			return modelcentertest.Response{Code: "center_request_invalid"}
		}
	}})
	defer center.Close()

	taskID := "real-subtitle-fixed"
	if stream {
		taskID = "real-subtitle-stream"
	}
	shared, err := integration.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	transcribe := realHighlightSubtitleBinding("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol)
	if stream {
		transcribe = realHighlightSubtitleBinding("highlight.transcribe", "whisper-stream", domain.CenterWhisperStreamProtocol)
	}
	rewrite := realHighlightSubtitleBinding(integration.SceneSubtitleRewrite, "llama-runtime", integration.SubtitleRewriteProtocol)
	session, err := shared.OpenRuntimeSession(context.Background(), taskID,
		[]string{"highlight.transcribe", integration.SceneSubtitleRewrite},
		[]integration.ExecutionBindingRef{transcribe.Binding, rewrite.Binding})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shared.CloseRuntimeSession(context.Background(), session) }()
	runtimeClient := integration.NewRuntimeClient(shared)
	defer runtimeClient.CloseIdleConnections()
	journal, err := openCenterJobJournal(workDir, taskID, strings.Repeat("e", 64))
	if err != nil {
		t.Fatal(err)
	}
	highlightClient, err := highlightclient.New(runtimeClient, session, []highlightclient.Binding{transcribe, rewrite}, journal.record, journal.recordCompletion, journal.recordRejection)
	if err != nil {
		t.Fatal(err)
	}
	state, err := newSubtitleCenterState(runtimeClient, session, highlightClient, &subtitleCenterPlan{Transcribe: transcribe, Rewrite: &rewrite}, false, journal)
	if err != nil {
		t.Fatal(err)
	}
	preparer := &realHighlightSubtitleAudioRecorder{delegate: audio.NewFFmpegPreparer(runner.FFmpeg, runner.FFprobe, highlightmedia.ExecRunner{})}
	adapter, err := newReplaceableSubtitleCenter(state, preparer, workDir)
	if err != nil {
		t.Fatal(err)
	}
	adapter.transcripts = store
	subtitles := adapter.options()
	cueObserver := &realHighlightSubtitleCueObserver{delegate: subtitles.Cues}
	subtitles.Cues = cueObserver

	cfg := realHighlightSubtitleQueueConfig(root, outDir)
	mediaClient := highlightmedia.NewClient(runner.FFmpeg, runner.FFprobe, highlightmedia.ExecRunner{})
	var outputMu sync.Mutex
	outputs := make(map[int]string)
	failures := make(map[int]realHighlightSubtitleFailure)
	options := engine.SourceOptions{
		RequireCenterModels: true,
		Subtitles:           subtitles,
		BeforeSourceCleanup: journal.beforeSourceCleanup,
		PrepareSource: func(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
			return prepareHighlightSource(ctx, mediaClient, source)
		},
		ValidateSource: func(ctx context.Context, source engine.SourceVersion) error {
			_, err := mediaClient.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart)
			return err
		},
		ValidateOutput: func(ctx context.Context, _ engine.SourceVersion, output string) error {
			_, err := mediaClient.Probe(ctx, output)
			return err
		},
		OnOutput: func(_ context.Context, source engine.SourceVersion, output string) error {
			outputMu.Lock()
			defer outputMu.Unlock()
			outputs[source.Seq] = output
			return nil
		},
		OnFailure: func(_ context.Context, source engine.SourceVersion, stage engine.SourceFailureStage, failure error) {
			outputMu.Lock()
			defer outputMu.Unlock()
			message := ""
			if failure != nil {
				message = failure.Error()
			}
			failures[source.Seq] = realHighlightSubtitleFailure{stage: stage, err: failure, message: message}
		},
	}
	events := make(chan engine.Event, 1024)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if stream {
		queue, err := engine.NewDynamicSourceQueue(ctx, cfg, runner, workDir, taskID, nil, nil, events, options, len(selected))
		if err != nil {
			t.Fatal(err)
		}
		outputQueue := engine.NewStreamOutputAdapterWithSubtitles(queue, workDir, subtitles)
		for _, item := range selected {
			if err := outputQueue.Submit(ctx, item); err != nil {
				_ = outputQueue.CloseAndWait(context.Background())
				t.Fatal(err)
			}
		}
		if err := outputQueue.CloseAndWait(ctx); err != nil {
			t.Fatal(err)
		}
	} else {
		attached := make([]engine.SourceVersion, len(sources))
		for i, source := range sources {
			attached[i] = subtitles.AttachSource(source)
		}
		if err := engine.RunSources(ctx, cfg, runner, workDir, taskID, nil, nil, events, attached, options); err != nil {
			t.Fatal(err)
		}
	}

	outputMu.Lock()
	if len(outputs) != 4 || len(failures) != 1 {
		outputMu.Unlock()
		t.Fatalf("real queue outputs/failures = %d/%d, want 4/1; outputs=%v failures=%+v", len(outputs), len(failures), outputs, failures)
	}
	invalid, found := failures[5]
	if !found || invalid.stage != engine.SourceStagePrepare || invalid.err == nil {
		outputMu.Unlock()
		t.Fatalf("invalid sidecar was not rejected in prepare: %+v", failures)
	}
	if _, exists := outputs[5]; exists {
		outputMu.Unlock()
		t.Fatal("invalid sidecar published an output")
	}
	for seq := 1; seq <= 4; seq++ {
		if _, exists := failures[seq]; exists {
			outputMu.Unlock()
			t.Fatalf("successful source %d failed: %+v", seq, failures[seq])
		}
	}
	outputPaths := make(map[int]string, len(outputs))
	for seq, path := range outputs {
		outputPaths[seq] = path
	}
	outputMu.Unlock()
	if _, err := os.Stat(filepath.Join(outDir, "highlight-05.mp4")); !os.IsNotExist(err) {
		t.Fatalf("invalid sidecar final output exists or stat failed unexpectedly: %v", err)
	}

	for seq := 1; seq <= 4; seq++ {
		assertRealHighlightSubtitleOutput(t, runner, outputPaths[seq], caseBySeq[seq])
	}
	assertRealHighlightSubtitleCenterLifecycle(t, center, stream)

	cueCalls := cueObserver.snapshot()
	if len(cueCalls) != 1 {
		t.Fatalf("CenterCues composed-path calls = %d, want exactly one missing-timing fallback", len(cueCalls))
	}
	call := cueCalls[0]
	if call.composedPath == "" || call.composedPath == outputPaths[4] || call.sourcePath == call.composedPath || len(call.plan.Segments) != 1 {
		t.Fatalf("missing-timing fallback did not use final composition input: %+v", call)
	}
	if math.Abs(call.plan.Duration-4) > 1e-6 || call.plan.Segments[0].SourcePath != call.sourcePath {
		t.Fatalf("unexpected final composition plan: %+v", call.plan)
	}
	audioRequests := preparer.snapshot()
	if len(audioRequests) != 1 {
		t.Fatalf("real audio preparations = %d, want one final-composition ASR", len(audioRequests))
	}
	request := audioRequests[0]
	if request.SourceVideoPath != call.composedPath || request.SourceStart != 0 || math.Abs(request.SourceEnd-call.plan.Duration) > 1e-6 {
		t.Fatalf("ASR did not prepare the final composed path and full local timeline: request=%+v call=%+v", request, call)
	}
}

func realHighlightSubtitleBinding(scene, component, protocol string) highlightclient.Binding {
	revision := uint64(1)
	if scene == integration.SceneSubtitleRewrite {
		revision = 2
	}
	return highlightclient.Binding{
		Binding:   integration.ExecutionBindingRef{Scene: scene, Revision: revision, SHA256: strings.Repeat("a", 64)},
		Component: integration.ExecutionComponentRef{ID: component, Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: protocol},
	}
}

func assertRealHighlightSubtitleOutput(t *testing.T, runner *ffmpeg.Runner, output string, tc realHighlightSubtitleSourceCase) {
	t.Helper()
	if output == "" {
		t.Fatalf("%s returned an empty output", tc.name)
	}
	base := strings.TrimSuffix(output, filepath.Ext(output))
	data, err := os.ReadFile(base + ".subtitle-report.json")
	if err != nil {
		t.Fatal(err)
	}
	var report subtitleproc.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Mode != subtitleproc.ModeRemaster || !report.Rewrite || report.CueCount != 1 || len(report.Cues) != 1 {
		t.Fatalf("%s report shape: %+v", tc.name, report)
	}
	cue := report.Cues[0]
	wantText := tc.text + "（已微改）"
	if cue.Origin != tc.origin || cue.SourceText != tc.text || cue.FinalText != wantText {
		t.Fatalf("%s cue provenance/rewrite mismatch: %+v", tc.name, cue)
	}
	if math.Abs(cue.Start-realHighlightSubtitleCueStart) > 0.002 || math.Abs(cue.End-realHighlightSubtitleCueEnd) > 0.002 {
		t.Fatalf("%s final cue timeline = %.6f..%.6f, want %.6f..%.6f", tc.name, cue.Start, cue.End, realHighlightSubtitleCueStart, realHighlightSubtitleCueEnd)
	}
	if !report.Output.BurnIn || !report.Output.VerifyRequested || !report.Output.DurationVerified || math.Abs(report.Output.Duration-report.Output.ExpectedDuration) > 0.12 || math.Abs(report.Output.ExpectedDuration-4) > 0.12 {
		t.Fatalf("%s output timeline was not verified: %+v", tc.name, report.Output)
	}
	parsed, err := subtitlecue.ParseSRT(base + ".srt")
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].FinalText != wantText || math.Abs(parsed[0].Start-cue.Start) > 0.002 || math.Abs(parsed[0].End-cue.End) > 0.002 {
		t.Fatalf("%s SRT differs from final report: parsed=%+v report=%+v", tc.name, parsed, cue)
	}
	if err := subtitlecue.Validate(parsed, report.Output.Duration); err != nil {
		t.Fatalf("%s SRT exceeds the published video timeline: %v", tc.name, err)
	}
	ass, err := os.ReadFile(base + ".ass")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ass), "Dialogue: 0,0:00:00.25,0:00:01.50,") || !strings.Contains(string(ass), wantText) {
		t.Fatalf("%s ASS does not share final cue text/timeline:\n%s", tc.name, ass)
	}
	operations := make(map[string]subtitleproc.ModelEvidence)
	for _, evidence := range report.Models {
		operations[evidence.Operation] = evidence
	}
	rewrite, found := operations["rewrite"]
	if !found || rewrite.JobID == "" || rewrite.Receipt == "" {
		t.Fatalf("%s rewrite model evidence missing: %+v", tc.name, report.Models)
	}
	if tc.origin == subtitlecue.OriginCenterASR {
		asr, found := operations["center_asr"]
		if !found || asr.ComponentID == "" || asr.ComponentProtocol == "" {
			t.Fatalf("%s center ASR evidence missing: %+v", tc.name, report.Models)
		}
	} else if _, found := operations["center_asr"]; found {
		t.Fatalf("%s unexpectedly reported center ASR: %+v", tc.name, report.Models)
	}

	// The source is black and every non-subtitle overlay is disabled. Comparing
	// only the lower third inside and outside the cue proves libass burn-in rather
	// than accepting arbitrary bright pixels from a generated test pattern.
	active := realHighlightSubtitleBottomBrightPixels(t, runner, output, 0.75)
	inactive := realHighlightSubtitleBottomBrightPixels(t, runner, output, 2.0)
	if active < 64 || active <= inactive+64 {
		t.Fatalf("%s subtitle burn-in not visible in bottom band: active=%d inactive=%d", tc.name, active, inactive)
	}
}

func assertRealHighlightSubtitleCenterLifecycle(t *testing.T, center *modelcentertest.Center, stream bool) {
	t.Helper()
	var rewrites, transcriptions []modelcentertest.Request
	for _, request := range center.Requests() {
		switch request.Scene {
		case integration.SceneSubtitleRewrite:
			rewrites = append(rewrites, request)
		case "highlight.transcribe":
			transcriptions = append(transcriptions, request)
		}
	}
	if len(rewrites) != 4 || len(transcriptions) != 1 {
		t.Fatalf("center requests rewrite/transcribe = %d/%d, want 4/1", len(rewrites), len(transcriptions))
	}
	if transcriptions[0].Body.Transcribe == nil || transcriptions[0].Body.Transcribe.Stream != stream {
		t.Fatalf("wrong ASR backend route for stream=%v: %+v", stream, transcriptions[0])
	}
	for _, request := range append(rewrites, transcriptions...) {
		snapshot, _, found := center.Snapshot(request.RequestID)
		if !found || snapshot.State != "succeeded" || !snapshot.Acknowledged {
			t.Fatalf("center receipt/ack incomplete for %s: %+v, found=%v", request.Scene, snapshot, found)
		}
	}
}

func realHighlightSubtitleBottomBrightPixels(t *testing.T, runner *ffmpeg.Runner, video string, at float64) int {
	t.Helper()
	command := ffmpeg.HiddenCommand(context.Background(), runner.FFmpeg,
		"-v", "error", "-ss", fmt.Sprintf("%.3f", at), "-i", video,
		"-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "gray", "pipe:1")
	output, err := command.Output()
	if err != nil {
		t.Fatalf("decode real subtitle frame at %.3f: %v", at, err)
	}
	const width, height = 320, 240
	if len(output) != width*height {
		t.Fatalf("decoded real subtitle frame has %d bytes, want %d", len(output), width*height)
	}
	count := 0
	for _, value := range output[width*(height*2/3):] {
		if value > 100 {
			count++
		}
	}
	return count
}

func generateRealHighlightSubtitleMaster(t *testing.T, runner *ffmpeg.Runner, output string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := ffmpeg.HiddenCommand(ctx, runner.FFmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:size=320x240:rate=24:duration=12",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=12",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-y", output)
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate real black highlight media: %v: %s", err, data)
	}
}

func copyRealHighlightSubtitleFile(t *testing.T, source, target string) {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func installRealHighlightSubtitleQueueAssets(t *testing.T) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate real subtitle assets")
	}
	fontName := "SourceHanSansCN-Regular.otf"
	fontData, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "assets", "fonts", fontName))
	if err != nil {
		t.Fatalf("read repository subtitle font: %v", err)
	}
	dataRoot := t.TempDir()
	t.Setenv(dataroot.DataDirEnv, dataRoot)
	root := filepath.Join(dataRoot, "assets")
	paths := map[string]string{
		"voices": filepath.Join(root, "voices"), "fonts": filepath.Join(root, "fonts"),
		"template_fusion_metadata": filepath.Join(root, "templates", "template_fusion_metadata"),
		"template_fusion_assets":   filepath.Join(root, "templates", "template_fusion_assets"),
		"runtime_bins":             filepath.Join(root, "runtime_bins"),
	}
	manifest := assetclient.Manifest{Schema: 1, Root: root}
	for _, id := range []string{"voices", "fonts", "template_fusion_metadata", "template_fusion_assets", "runtime_bins"} {
		if err := os.MkdirAll(paths[id], 0o700); err != nil {
			t.Fatal(err)
		}
		manifest.Entries = append(manifest.Entries, assetclient.Entry{AssetID: id, Role: "asset", Path: paths[id]})
	}
	if err := os.WriteFile(filepath.Join(paths["fonts"], fontName), fontData, 0o600); err != nil {
		t.Fatal(err)
	}
	fontManifest := []byte(`{"fonts":[{"id":"SourceHanSansCN-Regular.otf","file":"SourceHanSansCN-Regular.otf","family":"Source Han Sans CN"}]}`)
	if err := os.WriteFile(filepath.Join(paths["fonts"], "manifest.json"), fontManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dataRoot, "assets_manifest.json")
	if err := os.WriteFile(manifestPath, manifestData, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(assetclient.ManifestEnv, manifestPath)
}

func realHighlightSubtitleQueueConfig(root, outDir string) *config.Config {
	cfg := config.Default()
	configureRealHighlightSubtitleQueueConfig(cfg)
	cfg.SrcDir = root
	cfg.OutDir = outDir
	cfg.OutName = "highlight-{seq:02d}.mp4"
	cfg.VersionsPerProcess = 5
	cfg.Master.Cropping.Mode = "full"
	cfg.Encoding.AutomaticEncoding.Enabled = false
	cfg.Encoding.Encoder.Codec = "libx264"
	cfg.Encoding.Encoder.Preset = "ultrafast"
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Concurrency.AutomaticConcurrency.Enabled = false
	cfg.Concurrency.TaskScheduling.WorkerCount = 1
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
	cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"24"}
	cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemaster)
	cfg.Subtitle.Text.Conversion = "none"
	cfg.Subtitle.Text.Rewrite = true
	cfg.Subtitle.Detection.Motion = false
	cfg.Subtitle.Detection.Alpha = false
	cfg.Subtitle.Detection.Grain = false
	cfg.Subtitle.Style.OverrideFont = true
	cfg.Subtitle.Style.FontFile = "SourceHanSansCN-Regular.otf"
	cfg.Subtitle.Style.FontSize = 16
	cfg.Subtitle.Style.MaxLines = 2
	cfg.Subtitle.Style.BottomMargin = 20
	cfg.Subtitle.Output.WriteSRT = true
	cfg.Subtitle.Output.WriteASS = true
	cfg.Subtitle.Output.BurnIn = true
	cfg.Subtitle.Output.Verify = true
	cfg.Subtitle.Output.CRF = 28
	return cfg
}

func configureRealHighlightSubtitleQueueConfig(cfg *config.Config) {
	cfg.Master.Assembly.TargetDurationSec = 0
	cfg.Master.Cropping.WindowDurationSec = config.RangeF{Min: 2, Max: 3}
	cfg.Master.Cropping.MaxHeadTrimSec = 0
	cfg.Master.Cropping.ShuffleSegmentCount = config.RangeF{Min: 1, Max: 1}
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
	cfg.Master.Transition.Probability = 0
	cfg.Encoding.Encoder.Preset = "ultrafast"
	cfg.Encoding.Encoder.TimeoutSec = 120
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	cfg.Dedup.GeometryTransform.PixelShiftPX = config.RangeF{}
	cfg.Dedup.GeometryTransform.ScaleJitterRatio = 0
	cfg.Dedup.GeometryTransform.RotationProbability = 0
	cfg.Dedup.GeometryTransform.DriftAmplitudePX = config.RangeF{}
	cfg.Dedup.GeometryTransform.DriftSpeedPXPerSec = config.RangeF{}
	cfg.Dedup.GeometryTransform.ZoomKeyframeRatio = config.RangeF{}
	cfg.Dedup.GeometryTransform.MirrorProbability = 0
	cfg.Dedup.GeometryTransform.CropOffsetJitterPX = config.RangeF{}
	cfg.Dedup.GeometryTransform.RotationOverscanRatio = 1
	cfg.Dedup.TemporalProcessing.InterpolationProbability = 0
	cfg.Dedup.TemporalProcessing.BlackFrameRatio = config.RangeF{}
	cfg.Dedup.TemporalProcessing.DropProbability = 0
	cfg.Dedup.ColorAdjustment.EQJitterRatio = 0
	cfg.Dedup.ColorAdjustment.HueProbability = 0
	cfg.Dedup.ColorAdjustment.TemperatureProbability = 0
	cfg.Dedup.ColorAdjustment.ExposureDrift = config.RangeF{}
	cfg.Dedup.ColorAdjustment.HueDriftDegrees = config.RangeF{}
	cfg.Dedup.NoiseDisturbance.Probability = 0
	cfg.Dedup.SoftGlow.Probability = 0
	cfg.Dedup.AudioAdjustment.TempoJitterRatio = 0
	cfg.Dedup.AudioAdjustment.GainDB = config.RangeF{}
	cfg.Dedup.AudioAdjustment.PitchSemitone = config.RangeF{}
	cfg.Dedup.AudioAdjustment.StereoWidth = config.RangeF{Min: 1, Max: 1}
	cfg.Dedup.AudioAdjustment.EqGain = config.RangeF{}
	cfg.Dedup.AudioTimbre.Enabled = false
	cfg.Dedup.StemSeparation.Enabled = false
	cfg.Dedup.VoiceConversion.Enabled = false
	cfg.Dedup.EncodingVariation.GopJitter = config.RangeF{}
	cfg.Dedup.CurvesAndVibrance = config.CurvesAndVibranceCfg{}
	cfg.Dedup.ColorBalance.Strength = config.RangeF{}
	cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
	cfg.Dedup.ContainerMetadata.MetadataJitter = false
	cfg.Dedup.DisplayMatrix.ZeroKeyValues = false
	cfg.Dedup.BlockGlitch.Probability = 0
	cfg.Dedup.Vignette.Probability = 0
	cfg.Overlay.TemplateFusion.Enabled = false
	cfg.Overlay.TopBand.Enabled = false
	cfg.Overlay.BottomBand.Enabled = false
	cfg.Overlay.Title.TopEnabled = false
	cfg.Overlay.Title.BottomEnabled = false
	cfg.Overlay.ScrollingText.TopEnabled = false
	cfg.Overlay.ScrollingText.BottomEnabled = false
}
