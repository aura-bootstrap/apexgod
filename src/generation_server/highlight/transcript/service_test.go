package transcript

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

type fakeTranscriber struct {
	result domain.Transcript
	err    error
	calls  int
}

func (f *fakeTranscriber) Transcribe(context.Context, domain.Episode, ProgressFunc) (domain.Transcript, error) {
	f.calls++
	return f.result, f.err
}

func (f *fakeTranscriber) Identity() string { return "whisper-cli:fake;model=fake" }

func validTranscript() domain.Transcript {
	return domain.Transcript{
		Source: "whisper-cli:fake;model=fake",
		Items:  []domain.TranscriptItem{{StartSec: 1, EndSec: 3, Text: "完整台词。"}},
	}
}

func TestServicePrioritizesSidecar(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "E01.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "E01.srt"), []byte("1\n00:00:01,000 --> 00:00:03,000\n字幕台词。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &fakeTranscriber{err: errors.New("不应调用")}
	service := Service{Backend: backend, Sidecar: LoadSidecar}
	result, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil)
	if err != nil || len(result.Items) != 1 || backend.calls != 0 {
		t.Fatalf("字幕优先失败: %+v calls=%d err=%v", result, backend.calls, err)
	}
}

func TestServiceInvalidSidecarFallsBackAndFailureIsNotCached(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "E01.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "E01.vtt"), []byte("WEBVTT\n\ninvalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &fakeTranscriber{err: errors.New("failed")}
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	service := Service{Backend: backend, Cache: cache, Sidecar: LoadSidecar}
	if _, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil); err == nil {
		t.Fatal("转写失败未返回")
	}
	entries, err := os.ReadDir(cache.Directory)
	if err == nil && len(entries) != 0 {
		t.Fatalf("失败结果被缓存: %v", entries)
	}
}

func TestPersistentCacheHitCorruptionAndIdentityChange(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "video.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	result := validTranscript()
	if err := cache.Store(video, result.Source, result); err != nil {
		t.Fatal(err)
	}
	backend := &fakeTranscriber{err: errors.New("缓存命中不应调用")}
	service := Service{Backend: backend, Cache: cache}
	cached, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil)
	if err != nil || len(cached.Items) != 1 || backend.calls != 0 {
		t.Fatalf("缓存命中失败: %+v calls=%d err=%v", cached, backend.calls, err)
	}
	other := &fakeTranscriber{result: validTranscript()}
	otherService := Service{Backend: other, Cache: cache, Identity: func() string { return "whisper-cli:other" }}
	if _, err := otherService.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, nil); err == nil {
		t.Fatal("模型身份变化不应命中旧缓存")
	}
	entries, _ := filepath.Glob(filepath.Join(cache.Directory, "*.json"))
	for _, path := range entries {
		if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := cache.Load(video, result.Source); ok {
		t.Fatal("损坏缓存被接受")
	}
}

func TestPersistentCacheRejectsTrailingJSON(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "video.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	result := validTranscript()
	if err := cache.Store(video, result.Source, result); err != nil {
		t.Fatal(err)
	}
	entries, _ := filepath.Glob(filepath.Join(cache.Directory, "*.json"))
	data, err := os.ReadFile(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entries[0], append(data, []byte(`{"extra":true}`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Load(video, result.Source); ok {
		t.Fatal("带尾随 JSON 的缓存被接受")
	}
}

func TestEmptyWhisperResultIsNotConfirmedSilence(t *testing.T) {
	backend := &fakeTranscriber{result: domain.Transcript{Source: "whisper-cli:fake;model=fake"}}
	service := Service{Backend: backend}
	if _, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "unused"}, nil); err == nil {
		t.Fatal("空转写被当作成功结果")
	}
}

func TestConfirmNoSpeechRequiresKnownSourceAndReliableVAD(t *testing.T) {
	reliable := &domain.NoSpeechEvidence{Backend: "vad", Reliable: true}
	result, ok := ConfirmNoSpeech("whisper-cli:fake;model=fake", reliable)
	if !ok || !result.ConfirmedNoSpeech || result.NoSpeechEvidence != reliable || result.Validate() != nil {
		t.Fatalf("reliable VAD evidence rejected: %+v, ok=%v", result, ok)
	}
	for _, tt := range []struct {
		name     string
		source   string
		evidence *domain.NoSpeechEvidence
	}{
		{name: "empty ASR without evidence", source: "whisper-cli:fake;model=fake"},
		{name: "unreliable VAD", source: "whisper-cli:fake;model=fake", evidence: &domain.NoSpeechEvidence{Backend: "vad", Reliable: false}},
		{name: "unknown VAD backend", source: "whisper-cli:fake;model=fake", evidence: &domain.NoSpeechEvidence{Backend: " ", Reliable: true}},
		{name: "unknown source", source: "", evidence: reliable},
		{name: "blank source", source: " \t", evidence: reliable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if result, ok := ConfirmNoSpeech(tt.source, tt.evidence); ok || result.ConfirmedNoSpeech {
				t.Fatalf("ConfirmNoSpeech() = %+v, %v", result, ok)
			}
		})
	}
}

func TestServiceAcceptsOnlyEvidenceBackedNoSpeechResults(t *testing.T) {
	for _, tt := range []struct {
		name     string
		evidence *domain.NoSpeechEvidence
		valid    bool
	}{
		{name: "reliable evidence", evidence: &domain.NoSpeechEvidence{Backend: "vad", Reliable: true}, valid: true},
		{name: "missing evidence", valid: false},
		{name: "unreliable evidence", evidence: &domain.NoSpeechEvidence{Backend: "vad"}, valid: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := &fakeTranscriber{result: domain.Transcript{
				Source: "whisper-cli:fake;model=fake", ConfirmedNoSpeech: true, NoSpeechEvidence: tt.evidence,
			}}
			service := Service{Backend: backend}
			result, err := service.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "unused"}, nil)
			if tt.valid && (err != nil || !result.ConfirmedNoSpeech) {
				t.Fatalf("valid no-speech result rejected: %+v, %v", result, err)
			}
			if !tt.valid {
				var invalid *InvalidResultError
				if !errors.As(err, &invalid) {
					t.Fatalf("invalid no-speech result error = %v", err)
				}
			}
		})
	}
}
