package modelcentertest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
)

// 这些用例验证假中心与真实 runtime 传输契约同构:握手、上传、提交、SSE、查询、
// 结果、确认与取消都走真实客户端代码,任何协议偏差都会在这里先暴露。

func smokeBinding(scene, component, protocol string) highlightclient.Binding {
	return highlightclient.Binding{
		Binding:   integration.ExecutionBindingRef{Scene: scene, Revision: 1, SHA256: strings.Repeat("ab", 32)},
		Component: integration.ExecutionComponentRef{ID: component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: protocol},
	}
}

func smokeWAV(t *testing.T) (domain.Episode, audio.PreparedAudio) {
	t.Helper()
	raw := make([]byte, 44+32000)
	copy(raw, "RIFF")
	binary.LittleEndian.PutUint32(raw[4:], uint32(len(raw)-8))
	copy(raw[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(raw[16:], 16)
	binary.LittleEndian.PutUint16(raw[20:], 1)
	binary.LittleEndian.PutUint16(raw[22:], 1)
	binary.LittleEndian.PutUint32(raw[24:], 16000)
	binary.LittleEndian.PutUint32(raw[28:], 32000)
	binary.LittleEndian.PutUint16(raw[32:], 2)
	binary.LittleEndian.PutUint16(raw[34:], 16)
	copy(raw[36:], "data")
	binary.LittleEndian.PutUint32(raw[40:], 32000)
	dir := t.TempDir()
	path := filepath.Join(dir, "audio.wav")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	video := filepath.Join(dir, "source.mp4")
	return domain.Episode{EpisodeNumber: 1, VideoPath: video}, audio.PreparedAudio{
		SourceVideoPath: video, WAVPath: path, EpisodeNumber: 1, DurationSec: 1, MediaDurationSec: 1,
		SampleCount: 16000, Format: audio.AnalysisFormat(), ContentSHA256: hex.EncodeToString(sum[:]),
	}
}

func smokeClient(t *testing.T, center *Center, bindings ...highlightclient.Binding) *highlightclient.Client {
	t.Helper()
	shared, err := integration.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	refs := make([]integration.ExecutionBindingRef, 0, len(bindings))
	scenes := make([]string, 0, len(bindings))
	for _, b := range bindings {
		refs = append(refs, b.Binding)
		scenes = append(scenes, b.Binding.Scene)
	}
	session, err := shared.OpenRuntimeSession(context.Background(), "smoke-task", scenes, refs)
	if err != nil {
		t.Fatal(err)
	}
	runtime := integration.NewRuntimeClient(shared)
	t.Cleanup(runtime.CloseIdleConnections)
	client, err := highlightclient.New(runtime, session, bindings, func(integration.RuntimeSnapshot) error { return nil }, func(integration.RuntimeCompletion) error { return nil }, func(integration.RuntimeSnapshot, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func smokeItems() []integration.RuntimeTranscriptItem {
	return []integration.RuntimeTranscriptItem{{StartSec: 0, EndSec: 1, Text: "你好世界"}}
}

func smokeEvent() *integration.RuntimeRawEvent {
	return &integration.RuntimeRawEvent{
		HighlightScore: .9, ConflictScore: .8, EmotionScore: .7, ReversalScore: .6,
		VisualScore: .5, HookScore: .85, CompletenessScore: .95,
		Title: "标题", Reason: "理由", Tags: []string{"tag"}, IncludeInCompilation: true,
	}
}

func TestFakeCenterBatchTranscribeAndScore(t *testing.T) {
	center := New(Options{Handler: func(request Request) Response {
		switch request.Scene {
		case "highlight.transcribe":
			if request.Body.Transcribe == nil || request.Body.Transcribe.Stream {
				t.Errorf("batch submit carried stream input: %+v", request.Body.Transcribe)
			}
			return Response{Items: smokeItems()}
		case "highlight.score":
			if request.Body.Score == nil {
				t.Errorf("score submit missing candidate")
			}
			return Response{Events: []*integration.RuntimeRawEvent{smokeEvent()}}
		}
		t.Errorf("unexpected scene %q", request.Scene)
		return Response{Code: "center_executor_failed"}
	}})
	defer center.Close()
	client := smokeClient(t, center,
		smokeBinding("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol),
		smokeBinding("highlight.score", "llama-runtime", domain.CenterLlamaProtocol),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	episode, prepared := smokeWAV(t)

	out, err := client.Transcriber(false).TranscribeWithAudio(ctx, episode, prepared, nil)
	if err != nil {
		t.Fatalf("transcribe: %v", err)
	}
	if len(out.Items) != 1 || out.Items[0].Text != "你好世界" || out.Source == "" {
		t.Fatalf("transcript = %+v", out)
	}

	events, err := client.Scorer("highlight.score").ScoreEvents(ctx, scoring.CandidateInput{
		EpisodeNumber: 1, CandidateIndex: 0, StartSec: 0, EndSec: 1,
		AnalysisChain: domain.AnalysisChainAudioTextV1,
		AudioFeatures: &domain.CandidateAudioFeatures{
			Schema: domain.AudioFeatureSchemaV1, Window: domain.AudioInterval{StartSec: 0, EndSec: 1},
			VAD:    domain.VADStatus{Backend: "energy_v1", Reliable: true},
			Speech: []domain.AudioInterval{{StartSec: 0, EndSec: 1}}, Silence: []domain.AudioInterval{},
			Pauses: []domain.AudioInterval{}, Overlaps: []domain.OverlapInterval{},
			Loudness: domain.LoudnessMetrics{Reason: "metrics_unavailable"}, SpeechRate: domain.SpeechRateMetrics{Reason: "metrics_unavailable"},
			Pitch: domain.PitchMetrics{Reason: "metrics_unavailable"}, UnitMetrics: []domain.UnitAudioMetrics{}, SoundEvents: []domain.SoundEvent{},
		},
		MinHighlightScore: .7, MinCompletenessScore: .8,
	})
	if err != nil {
		t.Fatalf("score: %v", err)
	}
	if len(events) != 1 || events[0].Title != "标题" {
		t.Fatalf("events = %+v", events)
	}

	requests := center.Requests()
	if len(requests) != 2 || requests[0].Scene != "highlight.transcribe" || requests[1].Scene != "highlight.score" {
		t.Fatalf("requests = %+v", requests)
	}
	for _, request := range requests {
		if request.TaskID != "smoke-task" || request.SessionID == "" || request.RequestID == "" {
			t.Fatalf("request identity = %+v", request)
		}
	}
}

func TestFakeCenterBatchSubtitleCuesLifecycle(t *testing.T) {
	center := New(Options{Handler: func(request Request) Response {
		if request.Scene != "highlight.transcribe" || request.Body.Transcribe == nil || request.Body.Transcribe.Stream {
			t.Errorf("unexpected batch request: %+v", request)
		}
		return Response{Items: []integration.RuntimeTranscriptItem{{StartSec: .1, EndSec: .8, Text: "最终字幕"}}}
	}})
	defer center.Close()
	client := smokeClient(t, center, smokeBinding("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol))
	episode, prepared := smokeWAV(t)
	cues, err := client.Transcriber(false).TranscribeSubtitleCues(context.Background(), episode, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || cues[0].StartSec != .1 || cues[0].EndSec != .8 || cues[0].Text != "最终字幕" || cues[0].SourceText != "最终字幕" || cues[0].Origin != integration.SubtitleOriginCenterASR {
		t.Fatalf("final cues = %+v", cues)
	}
	requests := center.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests = %+v", requests)
	}
	snapshot, _, ok := center.Snapshot(requests[0].RequestID)
	if !ok || snapshot.State != "succeeded" || !snapshot.Acknowledged {
		t.Fatalf("batch lifecycle snapshot = %+v, ok=%v", snapshot, ok)
	}
}

func TestFakeCenterStreamReconnectsWithoutDuplicateCommits(t *testing.T) {
	commits := []integration.RuntimeStreamCommit{
		{EpisodeNumber: 1, Revision: 1, CommittedThroughSec: .5, Items: []integration.RuntimeTranscriptItem{{StartSec: 0, EndSec: .5, Text: "前半"}}},
		{EpisodeNumber: 1, Revision: 2, CommittedThroughSec: 1, Items: []integration.RuntimeTranscriptItem{{StartSec: .5, EndSec: 1, Text: "后半"}}, Final: true},
	}
	cumulative := commits[1]
	cumulative.Items = append(append([]integration.RuntimeTranscriptItem(nil), commits[0].Items...), commits[1].Items...)
	center := New(Options{DropFirstEventStream: true, Handler: func(Request) Response {
		return Response{Commits: commits, Stream: &cumulative}
	}})
	defer center.Close()
	client := smokeClient(t, center, smokeBinding("highlight.transcribe", "whisper-stream", domain.CenterWhisperStreamProtocol))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	episode, prepared := smokeWAV(t)

	var seen []transcript.StreamCommit
	err := client.StreamingTranscriber(false).TranscribeStream(ctx, episode, prepared, transcript.DefaultStreamOptions(), func(commit transcript.StreamCommit) error {
		seen = append(seen, commit)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if len(seen) != 2 || seen[0].Revision != 1 || seen[1].Revision != 2 || !seen[1].Final || len(seen[1].Items) != 1 || seen[1].Items[0].Text != "后半" {
		t.Fatalf("commits = %+v", seen)
	}
	if len(center.Requests()) != 1 || center.EventRequests() != 2 {
		t.Fatalf("stream reconnect submissions=%d event connections=%d", len(center.Requests()), center.EventRequests())
	}
}

func TestFakeCenterFailureCodeAndCancellation(t *testing.T) {
	center := New(Options{Handler: func(request Request) Response {
		if request.Body.Transcribe != nil && request.Body.Transcribe.VAD {
			return Response{Hold: true}
		}
		return Response{Code: "center_whisper_failed"}
	}})
	defer center.Close()
	client := smokeClient(t, center, smokeBinding("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol))
	episode, prepared := smokeWAV(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := client.Transcriber(false).TranscribeWithAudio(ctx, episode, prepared, nil)
	var failure interface{ FailureCode() string }
	if !errors.As(err, &failure) || failure.FailureCode() != "center_whisper_failed" {
		t.Fatalf("failure = %v", err)
	}

	held, holdCancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := client.Transcriber(true).TranscribeWithAudio(held, episode, prepared, nil)
		done <- e
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(center.Requests()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	holdCancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("held job error = %v, want context.Canceled", e)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("held job did not unwind after cancellation")
	}
	if got := center.EventRequests(); got != 2 {
		t.Fatalf("terminal/context paths blindly reconnected: event requests=%d", got)
	}
}
