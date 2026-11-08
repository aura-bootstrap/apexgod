package transcript

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestAudioTextSourceOrderSubtitleCacheThenWhisper(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "E01.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	identity := "whisper-cli:fake;model=cache"
	cached := domain.Transcript{Source: identity, Items: []domain.TranscriptItem{{StartSec: 4, EndSec: 6, Text: "缓存台词。"}}}
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	if err := cache.Store(video, identity, cached); err != nil {
		t.Fatal(err)
	}

	t.Run("valid subtitle wins over cache and whisper", func(t *testing.T) {
		sidecar := filepath.Join(directory, "E01.srt")
		if err := os.WriteFile(sidecar, []byte("1\n00:00:01,000 --> 00:00:03,000\n字幕台词。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(sidecar)
		backend := &fakeTranscriber{err: errors.New("whisper must not run")}
		service := Service{Backend: backend, Cache: cache, Sidecar: LoadSidecar, Identity: func() string { return identity }}
		result, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil)
		if err != nil || len(result.Items) != 1 || result.Items[0].Text != "字幕台词。" || backend.calls != 0 {
			t.Fatalf("subtitle priority = %+v calls=%d err=%v", result, backend.calls, err)
		}
	})

	t.Run("invalid subtitle uses matching successful cache", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(directory, "E01.vtt"), []byte("WEBVTT\n\ninvalid"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(filepath.Join(directory, "E01.vtt"))
		backend := &fakeTranscriber{err: errors.New("whisper must not run")}
		service := Service{Backend: backend, Cache: cache, Sidecar: LoadSidecar, Identity: func() string { return identity }}
		result, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil)
		if err != nil || result.Source != identity || result.Items[0].Text != "缓存台词。" || backend.calls != 0 {
			t.Fatalf("cache priority = %+v calls=%d err=%v", result, backend.calls, err)
		}
	})

	t.Run("cache miss invokes whisper and preserves identity", func(t *testing.T) {
		missCache := &PersistentCache{Directory: filepath.Join(directory, "miss-cache")}
		backend := &fakeTranscriber{result: domain.Transcript{Source: identity, Items: []domain.TranscriptItem{{StartSec: 7, EndSec: 9, Text: "Whisper 台词。"}}}}
		service := Service{Backend: backend, Cache: missCache, Identity: func() string { return identity }}
		result, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil)
		if err != nil || result.Source != identity || backend.calls != 1 {
			t.Fatalf("whisper fallback = %+v calls=%d err=%v", result, backend.calls, err)
		}
		if _, ok := missCache.Load(video, identity); !ok {
			t.Fatal("successful whisper result was not cached with its source identity")
		}
	})
}

func TestAudioTextCacheIdentityTracksSourceAndModelWithoutBackendOnHit(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "video.mp4")
	if err := os.WriteFile(video, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	identity := "whisper-cli:fake;model=one"
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	stored := domain.Transcript{Source: identity, Items: []domain.TranscriptItem{{StartSec: 1, EndSec: 2, Text: "缓存。"}}}
	if err := cache.Store(video, identity, stored); err != nil {
		t.Fatal(err)
	}

	// A successful cache does not require a Whisper binary or model at read time.
	service := Service{Cache: cache, Identity: func() string { return identity }}
	result, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil)
	if err != nil || result.Source != identity {
		t.Fatalf("backend-free cache hit = %+v, %v", result, err)
	}

	oldKey, err := CacheKey(video, identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(video, []byte("second-version"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedTime := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(video, changedTime, changedTime); err != nil {
		t.Fatal(err)
	}
	newKey, err := CacheKey(video, identity)
	if err != nil {
		t.Fatal(err)
	}
	if oldKey == newKey {
		t.Fatal("source file change did not change cache identity")
	}
	modelKey, err := CacheKey(video, "whisper-cli:fake;model=two")
	if err != nil {
		t.Fatal(err)
	}
	if modelKey == newKey {
		t.Fatal("model identity change did not change cache identity")
	}
	backend := &fakeTranscriber{result: stored}
	service = Service{Backend: backend, Cache: cache, Identity: func() string { return identity }}
	if _, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil); err != nil || backend.calls != 1 {
		t.Fatalf("changed source incorrectly hit old cache: calls=%d err=%v", backend.calls, err)
	}
}

func TestWhisperIdentityTracksModelRevision(t *testing.T) {
	directory := t.TempDir()
	model := filepath.Join(directory, "model.bin")
	if err := os.WriteFile(model, []byte("model-one"), 0o600); err != nil {
		t.Fatal(err)
	}
	whisper := &WhisperCPP{CLIPath: "whisper-cli", ModelPath: model}
	original := whisper.Identity()
	changedTime := time.Now().Add(3 * time.Second)
	if err := os.WriteFile(model, []byte("model-two-longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(model, changedTime, changedTime); err != nil {
		t.Fatal(err)
	}
	if changed := whisper.Identity(); changed == original {
		t.Fatal("model revision was omitted from transcriber identity")
	}
}

func TestPreparedAudioSourceMismatchOrOmissionCannotPoisonTranscriptCache(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "video.mp4")
	wav := filepath.Join(directory, "audio.wav")
	for path, contents := range map[string]string{video: "video", wav: "wav"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	identity := "whisper-cli:fake;model=cache"
	backend := &fakeTranscriber{result: domain.Transcript{Source: identity, Items: []domain.TranscriptItem{{StartSec: 1, EndSec: 2, Text: "错误来源。"}}}}
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	service := Service{Backend: backend, Cache: cache, Identity: func() string { return identity }}
	prepared := testPreparedAudio(wav, 1)
	prepared.SourceVideoPath = filepath.Join(directory, "other.mp4")
	_, err := service.TranscribeWithAudio(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, prepared, nil)
	if err == nil || backend.calls != 0 {
		t.Fatalf("mismatched prepared source reached backend: calls=%d err=%v", backend.calls, err)
	}
	if _, ok := cache.Load(video, identity); ok {
		t.Fatal("mismatched prepared source populated the video cache")
	}

	prepared.SourceVideoPath = ""
	_, err = service.TranscribeWithAudio(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, prepared, nil)
	if err == nil || backend.calls != 0 {
		t.Fatalf("prepared audio without a source reached backend: calls=%d err=%v", backend.calls, err)
	}
	if _, ok := cache.Load(video, identity); ok {
		t.Fatal("prepared audio without a source populated the video cache")
	}
}
