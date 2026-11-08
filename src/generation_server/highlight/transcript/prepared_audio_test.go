package transcript

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
)

func testPreparedAudio(path string, episode int) audio.PreparedAudio {
	return audio.PreparedAudio{
		WAVPath: path, EpisodeNumber: episode, DurationSec: 3, MediaDurationSec: 3,
		SampleCount: 3 * audio.AnalysisSampleRate, Format: audio.AnalysisFormat(),
		ContentSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func TestWhisperCPPReusesPreparedAnalysisWAV(t *testing.T) {
	directory := t.TempDir()
	model := filepath.Join(directory, "model.bin")
	wavPath := filepath.Join(directory, "E001", "audio.wav")
	if err := os.MkdirAll(filepath.Dir(wavPath), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{model: "model", wavPath: "bounded fake WAV"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner := &fakeRunner{json: `{"transcription":[{"offsets":{"from":1000,"to":3000},"text":"你好。","tokens":[{"offsets":{"from":1000,"to":3000},"text":"你好。","p":0.9}]}]}`}
	whisper := &WhisperCPP{CLIPath: "whisper-cli", ModelPath: model, WorkDir: directory, Runner: runner}
	prepared := testPreparedAudio(wavPath, 1)
	result, err := whisper.TranscribeWithAudio(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "video.mp4"}, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.ConfirmedNoSpeech {
		t.Fatalf("unexpected transcript: %+v", result)
	}
	if len(runner.calls) != 1 || runner.calls[0][0] != "whisper-cli" {
		t.Fatalf("Whisper repeated media extraction or was not called once: %v", runner.calls)
	}
	arguments := runner.calls[0]
	audioArgument := ""
	for index := range arguments {
		if arguments[index] == "-f" && index+1 < len(arguments) {
			audioArgument = arguments[index+1]
		}
	}
	if audioArgument != wavPath {
		t.Fatalf("whisper input = %q, want shared %q", audioArgument, wavPath)
	}
}

func TestWhisperCPPClampsWindowPaddingToPreparedTimeline(t *testing.T) {
	directory := t.TempDir()
	model := filepath.Join(directory, "model.bin")
	wavPath := filepath.Join(directory, "E001", "audio.wav")
	if err := os.MkdirAll(filepath.Dir(wavPath), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{model: "model", wavPath: "bounded fake WAV"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner := &fakeRunner{json: `{"transcription":[{"offsets":{"from":1000,"to":4000},"text":"你好。","tokens":[{"offsets":{"from":1000,"to":4000},"text":"你好。","p":0.9}]},{"offsets":{"from":4000,"to":5000},"text":"越界。","tokens":[{"offsets":{"from":4000,"to":5000},"text":"越界。","p":0.9}]}]}`}
	whisper := &WhisperCPP{CLIPath: "whisper-cli", ModelPath: model, WorkDir: directory, Runner: runner}
	prepared := testPreparedAudio(wavPath, 1)
	result, err := whisper.TranscribeWithAudio(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "video.mp4"}, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].EndSec != 3 || len(result.Items[0].Words) != 1 || result.Items[0].Words[0].EndSec != 3 {
		t.Fatalf("Whisper 窗口填充未截齐到音轨末尾: %+v", result.Items)
	}
	if err := audio.ValidateTimeline(prepared, prepared.MediaDurationSec, result); err != nil {
		t.Fatalf("截齐后的转写未通过严格时间轴校验: %v", err)
	}
}

func TestServicePreparedAudioClipsCachedTranscript(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "E01.mp4")
	wavPath := filepath.Join(directory, "audio.wav")
	for path, contents := range map[string]string{video: "video", wavPath: "fake WAV"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backend := &fakeTranscriber{err: errors.New("cache hit must not call Whisper")}
	cached := domain.Transcript{
		Source: backend.Identity(),
		Items: []domain.TranscriptItem{{
			StartSec: 1, EndSec: 4, Text: "跨越末尾。",
			Words: []domain.TranscriptWord{{StartSec: 1, EndSec: 4, Text: "跨越末尾。"}},
		}},
	}
	cache := &PersistentCache{Directory: filepath.Join(directory, "cache")}
	if err := cache.Store(video, backend.Identity(), cached); err != nil {
		t.Fatal(err)
	}
	prepared := testPreparedAudio(wavPath, 1)
	prepared.SourceVideoPath = video
	service := Service{Backend: backend, Cache: cache}
	result, err := service.TranscribeWithAudio(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 0 || len(result.Items) != 1 || result.Items[0].EndSec != 3 || len(result.Items[0].Words) != 1 || result.Items[0].Words[0].EndSec != 3 {
		t.Fatalf("cached transcript was not clipped: %+v, backend calls=%d", result, backend.calls)
	}
	if err := audio.ValidateTimeline(prepared, prepared.MediaDurationSec, result); err != nil {
		t.Fatalf("clipped cache did not pass strict timeline validation: %v", err)
	}
}

func TestServiceSidecarPriorityWithPreparedAudio(t *testing.T) {
	directory := t.TempDir()
	video := filepath.Join(directory, "E01.mp4")
	wavPath := filepath.Join(directory, "work", "E001", "audio.wav")
	if err := os.MkdirAll(filepath.Dir(wavPath), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		video: "video", wavPath: "fake WAV",
		filepath.Join(directory, "E01.srt"): "1\n00:00:01,000 --> 00:00:03,000\n字幕台词。\n",
	} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backend := &fakeTranscriber{err: errors.New("subtitle hit must not call Whisper")}
	service := Service{Backend: backend, Sidecar: LoadSidecar}
	result, err := service.TranscribeWithAudio(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: video}, testPreparedAudio(wavPath, 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || backend.calls != 0 {
		t.Fatalf("sidecar priority mismatch: %+v, backend calls=%d", result, backend.calls)
	}
}

func TestWhisperPreparedAudioValidationAndCancellation(t *testing.T) {
	directory := t.TempDir()
	model := filepath.Join(directory, "model.bin")
	wavPath := filepath.Join(directory, "audio.wav")
	for path, contents := range map[string]string{model: "model", wavPath: "fake WAV"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name     string
		prepared audio.PreparedAudio
		cancel   bool
	}{
		{name: "episode mismatch", prepared: testPreparedAudio(wavPath, 2)},
		{name: "missing content identity", prepared: func() audio.PreparedAudio {
			value := testPreparedAudio(wavPath, 1)
			value.ContentSHA256 = ""
			return value
		}()},
		{name: "missing WAV", prepared: testPreparedAudio(filepath.Join(directory, "missing.wav"), 1)},
		{name: "canceled", prepared: testPreparedAudio(wavPath, 1), cancel: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := &fakeRunner{}
			whisper := &WhisperCPP{CLIPath: "whisper-cli", ModelPath: model, WorkDir: directory, Runner: runner}
			ctx := context.Background()
			if test.cancel {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			_, err := whisper.TranscribeWithAudio(ctx, domain.Episode{EpisodeNumber: 1}, test.prepared, nil)
			if err == nil || len(runner.calls) != 0 {
				t.Fatalf("validation error/calls = %v/%d", err, len(runner.calls))
			}
			if test.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation error = %v", err)
			}
		})
	}
}

type blockingWhisperRunner struct {
	started chan struct{}
	calls   int
}

func (r *blockingWhisperRunner) Run(ctx context.Context, _ ...string) (string, string, error) {
	r.calls++
	close(r.started)
	<-ctx.Done()
	return "", "", ctx.Err()
}

func TestWhisperCPPCancelsInFlightProcess(t *testing.T) {
	directory := t.TempDir()
	model := filepath.Join(directory, "model.bin")
	wavPath := filepath.Join(directory, "audio.wav")
	for path, contents := range map[string]string{model: "model", wavPath: "fake WAV"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner := &blockingWhisperRunner{started: make(chan struct{})}
	whisper := &WhisperCPP{CLIPath: "whisper-cli", ModelPath: model, WorkDir: directory, Runner: runner}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := whisper.TranscribeWithAudio(ctx, domain.Episode{EpisodeNumber: 1}, testPreparedAudio(wavPath, 1), nil)
		result <- err
	}()
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("whisper process did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || runner.calls != 1 {
			t.Fatalf("in-flight cancellation error/calls = %v/%d", err, runner.calls)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("whisper process did not return after cancellation")
	}
}
