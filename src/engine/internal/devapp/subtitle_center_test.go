package devapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	highlighttranscript "fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

func subtitleCenterTestCapability(scene, component, protocol string, revision uint64) integration.RuntimeCapability {
	return integration.RuntimeCapability{
		Scene: scene, State: integration.CapabilityAvailable,
		Binding:   &integration.ExecutionBindingRef{Scene: scene, Revision: revision, SHA256: strings.Repeat("ab", 32)},
		Component: &integration.ExecutionComponentRef{ID: component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: protocol},
	}
}

func TestSubtitleCenterPlanOffNeedsNoCapabilities(t *testing.T) {
	for _, mode := range []string{"off", ""} {
		cfg := config.DefaultLocal()
		cfg.Subtitle.Processing.Mode = mode
		cfg.Subtitle.Text.Rewrite = true
		plan, err := standardSubtitleCenterPlan(cfg, integration.RuntimeCapabilities{})
		if err != nil || plan != nil {
			t.Fatalf("mode %q unexpectedly requested center capabilities: plan=%v err=%v", mode, plan, err)
		}
	}
}

func TestStandardOffRunsWithoutCenterAndRemoveFailsClosed(t *testing.T) {
	for _, mode := range []string{"off", "remove"} {
		t.Run(mode, func(t *testing.T) {
			work := t.TempDir()
			cfg := config.DefaultLocal()
			cfg.Subtitle.Processing.Mode = mode
			cfg.SrcDir = filepath.Join(work, "missing-source")
			cfg.OutDir = filepath.Join(work, "output")
			cfg.Project = "subtitle-without-center"
			cfg.EpisodeRegex = `^(.*)$`
			s := &server{runner: &ffmpeg.Runner{}}
			if mode == "remove" {
				center := modelcentertest.New(modelcentertest.Options{})
				t.Cleanup(center.Close)
				shared, err := integration.New(center.URL)
				if err != nil {
					t.Fatal(err)
				}
				s.modelCenterClient = shared
				s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) {
					return integration.RuntimeCapabilities{Schema: 1}, nil
				}
			}
			events := make(chan engine.Event, 256)
			err := s.runCenterTimbreTask(context.Background(), &store.Task{ID: 1, WorkDir: work}, cfg, &centerTimbreVerifier{core: config.DefaultCoreProfile()}, nil, events, localhighlight.FrozenCenterTimbre{Schema: 1, Bindings: []localhighlight.CenterExecutionBinding{}})
			if mode == "remove" {
				if planErr := err; planErr == nil || !errors.Is(planErr, integration.ErrCenterBindingMissing) {
					t.Fatalf("remove without binding was not fail-closed: %v", planErr)
				}
			} else if err == nil || !strings.Contains(err.Error(), "missing-source") {
				t.Fatalf("%s did not reach the production source scan without a center: %v", mode, err)
			}
		})
	}
}

func TestSubtitleCenterPlanRewriteBindingRequired(t *testing.T) {
	cfg := config.DefaultLocal()
	cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemaster)
	cfg.Subtitle.Text.Rewrite = true
	caps := integration.RuntimeCapabilities{Schema: 1, Capabilities: []integration.RuntimeCapability{
		subtitleCenterTestCapability(integration.SceneSubtitleRemove, "vsr-runner", integration.SubtitleRemoveProtocol, 3),
		subtitleCenterTestCapability("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol, 1),
	}}
	plan, err := standardSubtitleCenterPlan(cfg, caps)
	if plan != nil || !errors.Is(err, integration.ErrCenterBindingMissing) {
		t.Fatalf("missing rewrite binding was not fail-closed: plan=%v err=%v", plan, err)
	}
	caps.Capabilities = append(caps.Capabilities, subtitleCenterTestCapability(integration.SceneSubtitleRewrite, "llama-runtime", integration.SubtitleRewriteProtocol, 2))
	plan, err = standardSubtitleCenterPlan(cfg, caps)
	if err != nil || plan == nil || plan.Rewrite == nil || plan.Rewrite.Binding.Revision != 2 {
		t.Fatalf("valid subtitle plan rejected: plan=%v err=%v", plan, err)
	}
}

func TestStandardRemasterWithoutTimbreBindingsOpensSubtitleSession(t *testing.T) {
	center := modelcentertest.New(modelcentertest.Options{})
	t.Cleanup(center.Close)
	shared, err := integration.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	caps := integration.RuntimeCapabilities{Schema: 1, Capabilities: []integration.RuntimeCapability{
		subtitleCenterTestCapability(integration.SceneSubtitleRemove, "vsr-runner", integration.SubtitleRemoveProtocol, 3),
		subtitleCenterTestCapability("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol, 1),
	}}
	s := &server{runner: &ffmpeg.Runner{}, modelCenterClient: shared}
	s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
	work := t.TempDir()
	cfg := config.DefaultLocal()
	cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemaster)
	cfg.SrcDir = filepath.Join(work, "missing-source")
	cfg.OutDir = filepath.Join(work, "output")
	cfg.Project = "subtitle-center-session"
	cfg.EpisodeRegex = `^(.*)$`
	core := config.DefaultCoreProfile()
	events := make(chan engine.Event, 256)
	err = s.runCenterTimbreTask(context.Background(), &store.Task{ID: 1, WorkDir: work}, cfg, &centerTimbreVerifier{core: core}, nil, events, localhighlight.FrozenCenterTimbre{Schema: 1, Bindings: []localhighlight.CenterExecutionBinding{}})
	if err == nil || !strings.Contains(err.Error(), "missing-source") {
		t.Fatalf("remaster without timbre bindings did not open a subtitle session and reach source scan: %v", err)
	}
	if len(center.Requests()) != 0 {
		t.Fatal("source scan failure unexpectedly submitted inference")
	}
}

type subtitleCenterTestPreparer struct {
	mu       sync.Mutex
	requests []audio.AudioPrepareRequest
}

func (p *subtitleCenterTestPreparer) Prepare(_ context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	duration := request.SourceEnd - request.SourceStart
	return audio.PreparedAudio{
		SourceVideoPath: request.SourceVideoPath, WAVPath: audio.AnalysisWAVPath(request.TaskTempDir, request.EpisodeNumber),
		EpisodeNumber: request.EpisodeNumber, DurationSec: duration, MediaDurationSec: duration,
		SampleCount: int64(duration * audio.AnalysisSampleRate), Format: audio.AnalysisFormat(), ContentSHA256: strings.Repeat("a", 64),
	}, nil
}

type subtitleCenterTestBackend struct {
	mu    sync.Mutex
	calls []audio.PreparedAudio
}

func (b *subtitleCenterTestBackend) Transcribe(_ context.Context, _ domain.Episode, prepared audio.PreparedAudio) ([]integration.RuntimeTranscriptItem, error) {
	b.mu.Lock()
	b.calls = append(b.calls, prepared)
	b.mu.Unlock()
	return []integration.RuntimeTranscriptItem{{StartSec: 0, EndSec: prepared.DurationSec, Text: "字幕"}}, nil
}

func (b *subtitleCenterTestBackend) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

type subtitleCenterTestRewriter struct {
	mu    sync.Mutex
	calls int
}

func (r *subtitleCenterTestRewriter) Rewrite(_ context.Context, cues []subtitlecue.Cue) ([]string, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	result := make([]string, len(cues))
	for i := range cues {
		result[i] = cues[i].SourceText
	}
	return result, nil
}

func (r *subtitleCenterTestRewriter) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func TestReplaceableSubtitleCenterUsesSourceIntervalsAndFreshSession(t *testing.T) {
	preparer := &subtitleCenterTestPreparer{}
	oldBackend := &subtitleCenterTestBackend{}
	oldRewriter := &subtitleCenterTestRewriter{}
	plan := subtitleCenterPlan{Transcribe: highlightclient.Binding{Binding: integration.ExecutionBindingRef{Scene: "highlight.transcribe", Revision: 1, SHA256: strings.Repeat("ab", 32)}}}
	adapter, err := newReplaceableSubtitleCenter(&subtitleCenterState{sessionID: "old", plan: plan, backend: oldBackend, rewriter: oldRewriter}, preparer, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	segments := []subtitlecue.SourceSegment{
		{SourcePath: "E01.mp4", SourceStart: 1.25, SourceEnd: 4.5},
		{SourcePath: "E02.mp4", SourceStart: 10, SourceEnd: 12.75},
	}
	for _, segment := range segments {
		if _, err := adapter.TranscribeSegment(context.Background(), segment); err != nil {
			t.Fatal(err)
		}
	}
	preparer.mu.Lock()
	requests := append([]audio.AudioPrepareRequest(nil), preparer.requests...)
	preparer.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("prepare calls=%d", len(requests))
	}
	for i, request := range requests {
		if request.SourceVideoPath != segments[i].SourcePath || request.SourceStart != segments[i].SourceStart || request.SourceEnd != segments[i].SourceEnd {
			t.Fatalf("request %d used wrong source interval: %+v", i, request)
		}
		if request.EpisodeNumber < 1 || i > 0 && request.EpisodeNumber == requests[i-1].EpisodeNumber {
			t.Fatalf("episode identity reused: %+v", requests)
		}
	}

	newBackend := &subtitleCenterTestBackend{}
	newRewriter := &subtitleCenterTestRewriter{}
	if err := adapter.Replace(&subtitleCenterState{sessionID: "new", plan: plan, backend: newBackend, rewriter: newRewriter}); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Rewrite(context.Background(), []subtitlecue.Cue{{SourceText: "原文"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.TranscribeSegment(context.Background(), subtitlecue.SourceSegment{SourcePath: "E03.mp4", SourceStart: 20, SourceEnd: 22}); err != nil {
		t.Fatal(err)
	}
	if oldBackend.count() != 2 || oldRewriter.count() != 0 || newBackend.count() != 1 || newRewriter.count() != 1 {
		t.Fatalf("recovery mixed sessions: oldASR=%d oldRewrite=%d newASR=%d newRewrite=%d", oldBackend.count(), oldRewriter.count(), newBackend.count(), newRewriter.count())
	}
	changed := plan
	changed.Transcribe.Binding.Revision++
	if err := adapter.Replace(&subtitleCenterState{sessionID: "stale", plan: changed, backend: oldBackend, rewriter: oldRewriter}); err == nil {
		t.Fatal("binding change accepted during recovery")
	}
	options := adapter.options()
	cues, ok := options.Cues.(*subtitleproc.CenterCues)
	if !ok || options.Rewriter == nil || cues.Sidecar == nil || cues.Highlight == nil || cues.Transcriber == nil || options.PrepareSubtitleSource == nil {
		t.Fatalf("unsafe subtitle fallback configured: %+v", options)
	}
}

func newSubtitleRoutingTestCenter(t *testing.T) (*replaceableSubtitleCenter, *subtitleCenterTestBackend) {
	t.Helper()
	backend := &subtitleCenterTestBackend{}
	plan := subtitleCenterPlan{Transcribe: highlightclient.Binding{Binding: integration.ExecutionBindingRef{Scene: "highlight.transcribe", Revision: 1, SHA256: strings.Repeat("ab", 32)}}}
	adapter, err := newReplaceableSubtitleCenter(&subtitleCenterState{sessionID: "source-test", plan: plan, backend: backend, rewriter: &subtitleCenterTestRewriter{}}, &subtitleCenterTestPreparer{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return adapter, backend
}

func TestSubtitleCenterSidecarPriorityAndFailClosed(t *testing.T) {
	adapter, backend := newSubtitleRoutingTestCenter(t)
	sourcePath := filepath.Join(t.TempDir(), "E01.mp4")
	if err := os.WriteFile(sourcePath, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecarPath := strings.TrimSuffix(sourcePath, filepath.Ext(sourcePath)) + ".srt"
	if err := os.WriteFile(sidecarPath, []byte("1\n00:00:00,500 --> 00:00:01,500\n已有字幕\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := subtitlecue.CompositionPlan{Duration: 2, Segments: []subtitlecue.SourceSegment{{SourcePath: sourcePath, SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1}}}
	cues, err := adapter.options().Cues.Cues(context.Background(), sourcePath, plan, "composed.mp4")
	if err != nil || len(cues) != 1 || cues[0].Origin != subtitlecue.Origin(integration.SubtitleOriginSidecar) || backend.count() != 0 {
		t.Fatalf("sidecar did not bypass ASR: %+v %v calls=%d", cues, err, backend.count())
	}
	if err := os.WriteFile(sidecarPath, []byte("not a subtitle"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.options().Cues.Cues(context.Background(), sourcePath, plan, "composed.mp4"); !errors.Is(err, integration.ErrSubtitleSourceInvalid) || backend.count() != 0 {
		t.Fatalf("bad sidecar was hidden by ASR: %v calls=%d", err, backend.count())
	}
	if err := os.Remove(sidecarPath); err != nil {
		t.Fatal(err)
	}
	cues, err = adapter.options().Cues.Cues(context.Background(), sourcePath, plan, "composed.mp4")
	if err != nil || len(cues) != 1 || cues[0].Origin != subtitlecue.Origin(integration.SubtitleOriginCenterASR) || backend.count() != 1 {
		t.Fatalf("absent sources did not reach one ASR call: %+v %v calls=%d", cues, err, backend.count())
	}
}

func TestSubtitleCenterReusesHighlightSentenceAndWordTiming(t *testing.T) {
	for _, wordOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("word_only=%t", wordOnly), func(t *testing.T) {
			adapter, backend := newSubtitleRoutingTestCenter(t)
			item := domain.TranscriptItem{StartSec: 10.5, EndSec: 11.5, Text: "高光原文"}
			if wordOnly {
				item.StartSec, item.EndSec = 0, 0
				item.Words = []domain.TranscriptWord{{StartSec: 10.5, EndSec: 11, Text: "高光"}, {StartSec: 11, EndSec: 11.5, Text: "原文"}}
			}
			source := engine.SourceVersion{Seq: 1, Path: "raw.mp4", SourcePath: "episode.mp4", SourceStart: 10, SourceEnd: 12, SubtitleTranscript: &domain.Transcript{Source: "analysis", Items: []domain.TranscriptItem{item}}}
			prepared, err := adapter.PrepareSubtitleSource(context.Background(), source)
			if err != nil || len(prepared.SourceCues) != 1 || backend.count() != 0 {
				t.Fatalf("highlight evidence was not reused: %+v %v calls=%d", prepared.SourceCues, err, backend.count())
			}
			cue := prepared.SourceCues[0]
			if cue.Start != .5 || cue.End != 1.5 || cue.SourceStart != .5 || cue.SourceEnd != 1.5 || cue.SourcePath != "raw.mp4" ||
				cue.Origin != subtitlecue.Origin(integration.SubtitleOriginHighlightTranscript) || cue.SourceText != "高光原文" || cue.FinalText != "高光原文" || cue.ID == "" {
				t.Fatalf("highlight cue lost timing or evidence: %+v", cue)
			}
		})
	}
}

func TestSubtitleCenterHighlightSidecarAndInvalidTranscriptStayFailClosed(t *testing.T) {
	adapter, backend := newSubtitleRoutingTestCenter(t)
	original := filepath.Join(t.TempDir(), "episode.mp4")
	sidecar := strings.TrimSuffix(original, filepath.Ext(original)) + ".srt"
	if err := os.WriteFile(sidecar, []byte("1\n00:00:10,000 --> 00:00:11,000\nSidecar 优先\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := engine.SourceVersion{Seq: 1, Path: "raw.mp4", SourcePath: original, SourceStart: 10, SourceEnd: 12, SubtitleTranscript: &domain.Transcript{Source: "analysis", Items: []domain.TranscriptItem{{StartSec: 10, EndSec: 11, Text: "转写"}}}}
	prepared, err := adapter.PrepareSubtitleSource(context.Background(), source)
	if err != nil || len(prepared.SourceCues) != 1 || prepared.SourceCues[0].Origin != subtitlecue.Origin(integration.SubtitleOriginSidecar) || backend.count() != 0 {
		t.Fatalf("highlight sidecar priority failed: %+v %v ASR=%d", prepared.SourceCues, err, backend.count())
	}
	if err := os.WriteFile(sidecar, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.PrepareSubtitleSource(context.Background(), source); !errors.Is(err, integration.ErrSubtitleSourceInvalid) || backend.count() != 0 {
		t.Fatalf("highlight bad sidecar fell back: %v ASR=%d", err, backend.count())
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	source.SubtitleTranscript = &domain.Transcript{Source: "analysis", Items: []domain.TranscriptItem{{StartSec: 11, EndSec: 10, Text: "非法时间"}}}
	if _, err := adapter.PrepareSubtitleSource(context.Background(), source); !errors.Is(err, integration.ErrSubtitleSourceInvalid) || backend.count() != 0 {
		t.Fatalf("invalid highlight timeline fell back: %v ASR=%d", err, backend.count())
	}
	source.SubtitleTranscript = &domain.Transcript{Source: "analysis", ConfirmedNoSpeech: true, NoSpeechEvidence: &domain.NoSpeechEvidence{Backend: "vad", Reliable: true}}
	if _, err := adapter.PrepareSubtitleSource(context.Background(), source); !errors.Is(err, integration.ErrSubtitleNoSpeech) || backend.count() != 0 {
		t.Fatalf("confirmed no speech fell back: %v ASR=%d", err, backend.count())
	}
}

func TestSubtitleCenterMissingTimingUsesASRAfterRecovery(t *testing.T) {
	adapter, oldBackend := newSubtitleRoutingTestCenter(t)
	diagnostics := 0
	adapter.diagnostic = func(message string) {
		if strings.Contains(message, "缺少可用句级/词级时间戳") {
			diagnostics++
		}
	}
	source := engine.SourceVersion{Seq: 1, Path: "raw.mp4", SourcePath: "episode.mp4", SourceStart: 10, SourceEnd: 12, SubtitleTranscript: &domain.Transcript{Source: "analysis", Items: []domain.TranscriptItem{{Text: "缺少时间"}}}}
	prepared, err := adapter.PrepareSubtitleSource(context.Background(), source)
	if err != nil || len(prepared.SourceCues) != 0 || diagnostics != 1 || oldBackend.count() != 0 {
		t.Fatalf("missing timing did not select explicit fallback: %+v %v diagnostics=%d", prepared.SourceCues, err, diagnostics)
	}
	newBackend := &subtitleCenterTestBackend{}
	state := adapter.current.Load()
	if err := adapter.Replace(&subtitleCenterState{sessionID: "recovered", plan: state.plan, backend: newBackend, rewriter: &subtitleCenterTestRewriter{}}); err != nil {
		t.Fatal(err)
	}
	plan := subtitlecue.CompositionPlan{Duration: 2, Segments: []subtitlecue.SourceSegment{{SourcePath: "raw.mp4", SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1}}}
	cues, err := adapter.options().Cues.Cues(context.Background(), "raw.mp4", plan, "composed.mp4")
	if err != nil || len(cues) != 1 || oldBackend.count() != 0 || newBackend.count() != 1 {
		t.Fatalf("recovery destroyed source reference or ASR count: %+v %v old=%d new=%d", cues, err, oldBackend.count(), newBackend.count())
	}
}

type subtitleCaptureBatchBackend struct {
	calls  int
	result domain.Transcript
}

func (b *subtitleCaptureBatchBackend) Transcribe(context.Context, domain.Episode, highlighttranscript.ProgressFunc) (domain.Transcript, error) {
	b.calls++
	return b.result, nil
}

func (b *subtitleCaptureBatchBackend) TranscribeWithAudio(context.Context, domain.Episode, audio.PreparedAudio, highlighttranscript.ProgressFunc) (domain.Transcript, error) {
	b.calls++
	return b.result, nil
}

type subtitleCaptureStreamBackend struct {
	calls int
}

func (b *subtitleCaptureStreamBackend) Identity() string { return "stream-analysis" }

func (b *subtitleCaptureStreamBackend) TranscribeStream(_ context.Context, _ domain.Episode, _ audio.PreparedAudio, _ highlighttranscript.StreamOptions, emit func(highlighttranscript.StreamCommit) error) error {
	b.calls++
	for _, commit := range []highlighttranscript.StreamCommit{
		{EpisodeNumber: 2, Revision: 1, Items: []domain.TranscriptItem{{StartSec: 0, EndSec: 1, Text: "第一句"}}},
		{EpisodeNumber: 2, Revision: 2, Items: []domain.TranscriptItem{{StartSec: 1, EndSec: 2, Text: "第二句"}}, Final: true},
	} {
		if err := emit(commit); err != nil {
			return err
		}
	}
	return nil
}

func TestSubtitleTranscriptCapturePersistsBatchAndOrderedStream(t *testing.T) {
	workDir := t.TempDir()
	store, err := openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatal(err)
	}
	episode := domain.Episode{EpisodeNumber: 1, VideoPath: "batch.mp4"}
	backend := &subtitleCaptureBatchBackend{result: domain.Transcript{Source: "batch-analysis", Items: []domain.TranscriptItem{{
		StartSec: 0, EndSec: 1, Text: "句", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 1, Text: "词"}},
	}}}}
	capture := subtitleTranscriptCapture{backend: backend, store: store}
	if _, err := capture.TranscribeWithAudio(context.Background(), episode, audio.PreparedAudio{}, nil); err != nil {
		t.Fatal(err)
	}
	backend.result.Items[0].Words[0].Text = "外部修改"
	cached, found := store.SubtitleTranscript(episode.VideoPath)
	if !found || backend.calls != 1 || cached.Items[0].Words[0].Text != "词" {
		t.Fatalf("batch capture is not an immutable real product: %+v calls=%d", cached, backend.calls)
	}
	store.stage(domain.Episode{VideoPath: "partial.mp4"}, domain.Transcript{Source: "stream-analysis", Items: []domain.TranscriptItem{{StartSec: 0, EndSec: 1, Text: "未完成"}}})
	partialCheck, err := openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := partialCheck.SubtitleTranscript("partial.mp4"); found {
		t.Fatal("an incomplete stream episode was persisted as resume evidence")
	}

	streamEpisode := domain.Episode{EpisodeNumber: 2, VideoPath: "stream.mp4"}
	streamBackend := &subtitleCaptureStreamBackend{}
	streamCapture := subtitleStreamTranscriptCapture{backend: streamBackend, store: store}
	commits := 0
	if err := streamCapture.TranscribeStream(context.Background(), streamEpisode, audio.PreparedAudio{}, highlighttranscript.DefaultStreamOptions(), func(highlighttranscript.StreamCommit) error {
		commits++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if streamCapture.Identity() != "stream-analysis" || streamBackend.calls != 1 || commits != 2 {
		t.Fatalf("stream identity or commits changed: %q calls=%d commits=%d", streamCapture.Identity(), streamBackend.calls, commits)
	}
	resumed, err := openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatal(err)
	}
	streamed, found := resumed.SubtitleTranscript(streamEpisode.VideoPath)
	if !found || len(streamed.Items) != 2 || streamed.Items[0].Text != "第一句" || streamed.Items[1].Text != "第二句" {
		t.Fatalf("resume lost ordered stream deltas: %+v", streamed)
	}
	if _, found := resumed.SubtitleTranscript("partial.mp4"); found {
		t.Fatal("another completed stream persisted an unrelated partial episode")
	}
}

func TestSubtitleMissingTimingSurvivesCaptureResumeAndUsesComposedASR(t *testing.T) {
	workDir := t.TempDir()
	store, err := openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatal(err)
	}
	mediaDir := t.TempDir()
	episode := domain.Episode{EpisodeNumber: 1, VideoPath: filepath.Join(mediaDir, "episode.mp4")}
	backend := &subtitleCaptureBatchBackend{result: domain.Transcript{Source: "batch-analysis", Items: []domain.TranscriptItem{{Text: "缺少时间"}}}}
	capture := subtitleTranscriptCapture{backend: backend, store: store}
	if _, err := capture.Transcribe(context.Background(), episode, nil); err != nil {
		t.Fatalf("timestamp-less production capture rejected: %v", err)
	}
	resumed, err := openSubtitleTranscriptStore(workDir)
	if err != nil {
		t.Fatalf("timestamp-less production resume rejected: %v", err)
	}

	adapter, segmentBackend := newSubtitleRoutingTestCenter(t)
	adapter.transcripts = resumed
	diagnostics := 0
	adapter.diagnostic = func(message string) {
		if strings.Contains(message, "缺少可用句级/词级时间戳") {
			diagnostics++
		}
	}
	options := adapter.options()
	rawPath := filepath.Join(mediaDir, "raw.mp4")
	composedPath := filepath.Join(mediaDir, "composed.mp4")
	source := options.AttachSource(engine.SourceVersion{
		Seq: 1, Path: rawPath, SourcePath: episode.VideoPath, SourceStart: 10, SourceEnd: 12,
	})
	if source.SubtitleTranscript == nil {
		t.Fatal("production attach did not restore transcript evidence")
	}
	prepared, err := options.PrepareSubtitleSource(context.Background(), source)
	if err != nil || len(prepared.SourceCues) != 0 || diagnostics != 1 || segmentBackend.count() != 0 {
		t.Fatalf("missing timing became a cue or triggered early ASR: %+v err=%v diagnostics=%d ASR=%d", prepared.SourceCues, err, diagnostics, segmentBackend.count())
	}
	plan := subtitlecue.CompositionPlan{Duration: 2, Segments: []subtitlecue.SourceSegment{{
		SourcePath: rawPath, SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1,
	}}}
	cues, err := options.Cues.Cues(context.Background(), rawPath, plan, composedPath)
	if err != nil || len(cues) != 1 || segmentBackend.count() != 1 || diagnostics != 1 {
		t.Fatalf("composed path did not supplement exactly one ASR result: %+v err=%v diagnostics=%d ASR=%d", cues, err, diagnostics, segmentBackend.count())
	}
	cue := cues[0]
	if cue.Start != 0 || cue.End != 2 || cue.SourceText != "字幕" || cue.Origin != subtitlecue.Origin(integration.SubtitleOriginCenterASR) {
		t.Fatalf("timestamp-less evidence produced an invalid or non-ASR cue: %+v", cue)
	}
	segmentBackend.mu.Lock()
	calls := append([]audio.PreparedAudio(nil), segmentBackend.calls...)
	segmentBackend.mu.Unlock()
	if len(calls) != 1 || calls[0].SourceVideoPath != composedPath {
		t.Fatalf("supplementary ASR did not use the final composed media: %+v", calls)
	}
}

func TestSubtitleWordOnlyTranscriptSurvivesCaptureAndResume(t *testing.T) {
	store, err := openSubtitleTranscriptStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	episode := domain.Episode{EpisodeNumber: 1, VideoPath: "word-only.mp4"}
	backend := &subtitleCaptureBatchBackend{result: domain.Transcript{Source: "batch-analysis", Items: []domain.TranscriptItem{{
		Text: "词级原文", Words: []domain.TranscriptWord{{StartSec: 10.5, EndSec: 11, Text: "词级"}, {StartSec: 11, EndSec: 11.5, Text: "原文"}},
	}}}}
	capture := subtitleTranscriptCapture{backend: backend, store: store}
	if _, err := capture.Transcribe(context.Background(), episode, nil); err != nil {
		t.Fatalf("word-only capture rejected: %v", err)
	}
	resumed, err := openSubtitleTranscriptStore(filepath.Dir(store.path))
	if err != nil {
		t.Fatalf("word-only resume rejected: %v", err)
	}
	_, found := resumed.SubtitleTranscript(episode.VideoPath)
	if !found {
		t.Fatal("word-only transcript was not persisted")
	}
	adapter, segmentBackend := newSubtitleRoutingTestCenter(t)
	adapter.transcripts = resumed
	options := adapter.options()
	source := options.AttachSource(engine.SourceVersion{
		Seq: 1, Path: "raw.mp4", SourcePath: episode.VideoPath, SourceStart: 10, SourceEnd: 12,
	})
	if source.SubtitleTranscript == nil {
		t.Fatal("production attach did not restore word-only transcript evidence")
	}
	prepared, err := options.PrepareSubtitleSource(context.Background(), source)
	if err != nil || len(prepared.SourceCues) != 1 || prepared.SourceCues[0].Start != .5 || prepared.SourceCues[0].End != 1.5 || segmentBackend.count() != 0 {
		t.Fatalf("word-only resume did not reuse timing: %+v err=%v ASR=%d", prepared.SourceCues, err, segmentBackend.count())
	}
}
