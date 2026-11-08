package transcript

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
)

type fakeStreamingBackend struct {
	identity string
	commits  []StreamCommit
	err      error
	calls    int
}

func (b *fakeStreamingBackend) Identity() string { return b.identity }

func (b *fakeStreamingBackend) TranscribeStream(_ context.Context, episode domain.Episode, _ audio.PreparedAudio, _ StreamOptions, emit func(StreamCommit) error) error {
	b.calls++
	for _, commit := range b.commits {
		commit.EpisodeNumber = episode.EpisodeNumber
		if err := emit(cloneStreamCommit(commit)); err != nil {
			return err
		}
	}
	return b.err
}

func streamReplayFixture(t *testing.T, duration float64) (domain.Episode, audio.PreparedAudio) {
	t.Helper()
	video := filepath.Join(t.TempDir(), "episode.mp4")
	if err := os.WriteFile(video, []byte("video fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepared := streamTestPrepared(duration)
	prepared.SourceVideoPath = video
	return domain.Episode{EpisodeNumber: 1, VideoPath: video}, prepared
}

func TestStreamingServiceReplaysSidecarWithoutBackendAndFlushesTail(t *testing.T) {
	episode, prepared := streamReplayFixture(t, 8)
	result := domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
		streamTestItem(0, 2, "已就绪语句"),
		streamTestItem(7, 8, "延迟尾部语句"),
	}}
	options := DefaultStreamOptions()
	options.FinalizeDelaySec = 1
	service := StreamingService{Sidecar: func(domain.Episode) (domain.Transcript, bool) { return result, true }}
	commits := make([]StreamCommit, 0)
	if err := service.TranscribeStream(context.Background(), episode, prepared, options, func(commit StreamCommit) error {
		commits = append(commits, commit)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || len(commits[0].Items) != 1 || commits[0].CommittedThroughSec != 3 || commits[0].Final {
		t.Fatalf("incremental sidecar replay = %+v", commits)
	}
	if !commits[1].Final || commits[1].CommittedThroughSec != 8 || len(commits[1].Items) != 1 || commits[1].Items[0].Text != "延迟尾部语句" {
		t.Fatalf("sidecar delayed tail was not flushed at EOF: %+v", commits)
	}
}

func TestStreamingServiceReplaysCompleteCacheWithoutBackend(t *testing.T) {
	episode, prepared := streamReplayFixture(t, 8)
	identity := "whisper-cli:stream-v1:test-model"
	cache := &PersistentCache{Directory: t.TempDir()}
	result := domain.Transcript{Source: identity, Items: []domain.TranscriptItem{streamTestItem(0, 2, "完整缓存语句")}}
	if err := cache.Store(episode.VideoPath, identity, result); err != nil {
		t.Fatal(err)
	}
	service := StreamingService{Cache: cache, Identity: func() string { return identity }}
	var commits []StreamCommit
	if err := service.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(commit StreamCommit) error {
		commits = append(commits, commit)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || !commits[len(commits)-1].Final {
		t.Fatalf("complete cache replay did not finish naturally: %+v", commits)
	}
}

func TestStreamingServiceFailsClosedWhenRealBackendIsMissing(t *testing.T) {
	episode, prepared := streamReplayFixture(t, 8)
	service := StreamingService{}
	err := service.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(StreamCommit) error { return nil })
	if !errors.Is(err, ErrStreamingBackendUnavailable) {
		t.Fatalf("missing native backend error = %v", err)
	}
}

func TestStreamingServiceCachesOnlySuccessfulNativeFinal(t *testing.T) {
	identity := "whisper-cli:stream-v1:cache-test"
	item := streamTestItem(0, 2, "原生流式结果")
	tests := []struct {
		name        string
		commits     []StreamCommit
		backendErr  error
		callbackErr error
		wantCached  bool
	}{
		{
			name: "complete natural EOF",
			commits: []StreamCommit{
				{Revision: 1, CommittedThroughSec: 2, Items: []domain.TranscriptItem{item}},
				{Revision: 2, CommittedThroughSec: 8, Final: true},
			},
			wantCached: true,
		},
		{
			name:       "missing final",
			commits:    []StreamCommit{{Revision: 1, CommittedThroughSec: 2, Items: []domain.TranscriptItem{item}}},
			wantCached: false,
		},
		{
			name: "consumer rejects final",
			commits: []StreamCommit{
				{Revision: 1, CommittedThroughSec: 2, Items: []domain.TranscriptItem{item}},
				{Revision: 2, CommittedThroughSec: 8, Final: true},
			},
			callbackErr: errors.New("consumer stopped"),
			wantCached:  false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			episode, prepared := streamReplayFixture(t, 8)
			cache := &PersistentCache{Directory: t.TempDir()}
			backend := &fakeStreamingBackend{identity: identity, commits: test.commits, err: test.backendErr}
			service := StreamingService{Backend: backend, Cache: cache}
			calls := 0
			err := service.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(commit StreamCommit) error {
				calls++
				if test.callbackErr != nil && commit.Final {
					return test.callbackErr
				}
				return nil
			})
			if test.wantCached && err != nil {
				t.Fatal(err)
			}
			if !test.wantCached && err == nil {
				t.Fatal("incomplete or rejected native stream succeeded")
			}
			cached, ok := cache.Load(episode.VideoPath, identity)
			if ok != test.wantCached {
				t.Fatalf("complete cache presence = %v, want %v", ok, test.wantCached)
			}
			if test.wantCached && (len(cached.Items) != 1 || cached.Source != identity) {
				t.Fatalf("cached native transcript = %+v", cached)
			}
			if test.callbackErr != nil && !errors.Is(err, test.callbackErr) {
				t.Fatalf("consumer callback error = %v", err)
			}
			if calls == 0 || backend.calls != 1 {
				t.Fatalf("native stream/callback calls = %d/%d", backend.calls, calls)
			}
		})
	}
}

func TestStreamingServiceDoesNotFallbackAfterReplayCallbackError(t *testing.T) {
	episode, prepared := streamReplayFixture(t, 8)
	backend := &fakeStreamingBackend{identity: "whisper-cli:stream-v1:unused"}
	callbackErr := errors.New("downstream backpressure failure")
	service := StreamingService{
		Backend: backend,
		Sidecar: func(domain.Episode) (domain.Transcript, bool) {
			return domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{streamTestItem(0, 2, "字幕")}}, true
		},
	}
	err := service.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(StreamCommit) error { return callbackErr })
	if !errors.Is(err, callbackErr) || backend.calls != 0 {
		t.Fatalf("replay callback caused native fallback: err=%v calls=%d", err, backend.calls)
	}
}

func TestReplayStreamingTranscriberClipsPreparedAudioAndValidatesTimeline(t *testing.T) {
	episode, prepared := streamReplayFixture(t, 10)
	replay := ReplayStreamingTranscriber{Transcript: domain.Transcript{
		Source: "sidecar:test", Items: []domain.TranscriptItem{streamTestItem(0, 12, "越界尾部")},
	}}
	var final StreamCommit
	if err := replay.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(commit StreamCommit) error {
		if commit.Final {
			final = commit
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(final.Items) != 1 || final.Items[0].EndSec != 10 || final.Items[0].Words[0].EndSec != 10 {
		t.Fatalf("prepared-audio replay clipping = %+v", final)
	}

	prepared.MediaDurationSec = 10.3
	err := replay.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(StreamCommit) error { return nil })
	if !errors.Is(err, audio.ErrTimeline) {
		t.Fatalf("replay complete timeline validation error = %v", err)
	}
}
