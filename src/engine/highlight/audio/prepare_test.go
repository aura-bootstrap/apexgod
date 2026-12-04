package audio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/internal/shared/cpucount"
)

type fakePreparer struct {
	requests []AudioPrepareRequest
	result   PreparedAudio
	err      error
}

func (f *fakePreparer) Prepare(_ context.Context, request AudioPrepareRequest) (PreparedAudio, error) {
	f.requests = append(f.requests, request)
	return f.result, f.err
}

func TestAudioPreparerContract(t *testing.T) {
	root := t.TempDir()
	prepared := validPrepared(AnalysisWAVPath(root, 7), 2)
	prepared.EpisodeNumber = 7
	fake := &fakePreparer{result: prepared}
	var preparer AudioPreparer = fake
	request := AudioPrepareRequest{
		SourceVideoPath: "E07.mp4", EpisodeNumber: 7, TaskTempDir: root,
		MediaDurationSec: 2, Format: AnalysisFormat(),
	}
	result, err := preparer.Prepare(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("prepared identity is invalid: %v", err)
	}
	if len(fake.requests) != 1 || !reflect.DeepEqual(fake.requests[0], request) {
		t.Fatalf("request mismatch: %+v", fake.requests)
	}
	if result.EpisodeNumber != 7 || result.WAVPath != AnalysisWAVPath(root, 7) || result.DurationSec != 2 || result.Format != AnalysisFormat() {
		t.Fatalf("prepared contract mismatch: %+v", result)
	}
}

type runnerCall struct {
	args []string
}

type fakeAudioRunner struct {
	mu          sync.Mutex
	calls       []runnerCall
	probeStdout string
	probeErr    error
	ffmpegErr   error
	onFFmpeg    func(context.Context, []string) error
}

func (f *fakeAudioRunner) Run(ctx context.Context, args ...string) (string, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, runnerCall{args: append([]string(nil), args...)})
	f.mu.Unlock()
	if len(args) == 0 {
		return "", "", errors.New("missing executable")
	}
	switch args[0] {
	case "ffprobe-test":
		return f.probeStdout, "", f.probeErr
	case "ffmpeg-test":
		if f.onFFmpeg != nil {
			if err := f.onFFmpeg(ctx, args); err != nil {
				return "", "", err
			}
		}
		return "", "", f.ffmpegErr
	default:
		return "", "", fmt.Errorf("unexpected executable %q", args[0])
	}
}

func (f *fakeAudioRunner) snapshotCalls() []runnerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runnerCall(nil), f.calls...)
}

func probeJSON(duration float64, hasAudio bool) string {
	audioStream := ""
	if hasAudio {
		audioStream = fmt.Sprintf(`,{"codec_type":"audio","duration":"%.3f"}`, duration)
	}
	return fmt.Sprintf(`{"format":{"duration":"%.3f","start_time":"0"},"streams":[{"codec_type":"video","duration":"%.3f"}%s]}`, duration, duration, audioStream)
}

func TestFFmpegPreparerExtractsFixedAnalysisWAV(t *testing.T) {
	root := t.TempDir()
	runner := &fakeAudioRunner{probeStdout: probeJSON(1, true)}
	runner.onFFmpeg = func(_ context.Context, args []string) error {
		return writeTestWAV(args[len(args)-1], make([]int16, AnalysisSampleRate))
	}
	preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
	result, err := preparer.Prepare(context.Background(), AudioPrepareRequest{
		SourceVideoPath: "video file.mp4", EpisodeNumber: 3, TaskTempDir: root, MediaDurationSec: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if result.EpisodeNumber != 3 || result.DurationSec != 1 || result.SampleCount != AnalysisSampleRate || result.Format != AnalysisFormat() {
		t.Fatalf("unexpected prepared audio: %+v", result)
	}
	calls := runner.snapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("runner calls = %d, want probe and extraction", len(calls))
	}
	threads := strconv.Itoa(cpucount.Physical())
	want := []string{
		"ffmpeg-test", "-hide_banner", "-loglevel", "error", "-threads", threads, "-i", "video file.mp4",
		"-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le",
		"-filter_threads", threads, "-f", "wav", "-y", AnalysisWAVPath(root, 3),
	}
	if !reflect.DeepEqual(calls[1].args, want) {
		t.Fatalf("ffmpeg arguments:\n got %#v\nwant %#v", calls[1].args, want)
	}
}

func TestFFmpegPreparerClipsExactSourceInterval(t *testing.T) {
	root := t.TempDir()
	runner := &fakeAudioRunner{probeStdout: probeJSON(10, true)}
	runner.onFFmpeg = func(_ context.Context, args []string) error {
		return writeTestWAV(args[len(args)-1], make([]int16, 2*AnalysisSampleRate))
	}
	preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
	result, err := preparer.Prepare(context.Background(), AudioPrepareRequest{
		SourceVideoPath: "video.mp4", EpisodeNumber: 4, TaskTempDir: root,
		SourceStart: 1.25, SourceEnd: 3.25, CPUThreads: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaDurationSec != 2 || result.DurationSec != 2 {
		t.Fatalf("clip timeline was not projected to the source interval: %+v", result)
	}
	calls := runner.snapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("runner calls = %d, want probe and extraction", len(calls))
	}
	want := []string{
		"ffmpeg-test", "-hide_banner", "-loglevel", "error", "-threads", "2",
		"-ss", "1.250000", "-i", "video.mp4", "-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le",
		"-filter_threads", "2", "-t", "2.000000", "-f", "wav", "-y", AnalysisWAVPath(root, 4),
	}
	if !reflect.DeepEqual(calls[1].args, want) {
		t.Fatalf("ffmpeg arguments:\n got %#v\nwant %#v", calls[1].args, want)
	}
}

func TestFFmpegPreparerUsesExplicitCPUThreads(t *testing.T) {
	root := t.TempDir()
	runner := &fakeAudioRunner{probeStdout: probeJSON(1, true)}
	runner.onFFmpeg = func(_ context.Context, args []string) error {
		return writeTestWAV(args[len(args)-1], make([]int16, AnalysisSampleRate))
	}
	preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
	_, err := preparer.Prepare(context.Background(), AudioPrepareRequest{
		SourceVideoPath: "video.mp4", EpisodeNumber: 1, TaskTempDir: root, MediaDurationSec: 1, CPUThreads: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := runner.snapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("runner calls = %d, want probe and extraction", len(calls))
	}
	want := []string{
		"ffmpeg-test", "-hide_banner", "-loglevel", "error", "-threads", "3", "-i", "video.mp4",
		"-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le",
		"-filter_threads", "3", "-f", "wav", "-y", AnalysisWAVPath(root, 1),
	}
	if !reflect.DeepEqual(calls[1].args, want) {
		t.Fatalf("ffmpeg arguments:\n got %#v\nwant %#v", calls[1].args, want)
	}
}

func TestFFmpegPreparerFailuresAreClassifiedAndCleaned(t *testing.T) {
	commandFailure := errors.New("ffmpeg failed with sensitive stderr")
	tests := []struct {
		name       string
		probe      string
		ffmpegErr  error
		write      func(string) error
		want       error
		wantKind   FailureKind
		wantFFmpeg bool
	}{
		{name: "no audio stream", probe: probeJSON(1, false), want: ErrNoAudioStream, wantKind: FailureExtraction},
		{name: "ffmpeg failure", probe: probeJSON(1, true), ffmpegErr: commandFailure, write: func(path string) error { return os.WriteFile(path, []byte("partial"), 0o600) }, want: ErrExtraction, wantKind: FailureExtraction, wantFFmpeg: true},
		{name: "malformed WAV", probe: probeJSON(1, true), write: func(path string) error { return os.WriteFile(path, []byte("bad"), 0o600) }, want: ErrWAVFormat, wantKind: FailureFormat, wantFFmpeg: true},
		{name: "empty WAV", probe: probeJSON(1, true), write: func(path string) error { return writeTestWAV(path, nil) }, want: ErrEmptyAudio, wantKind: FailureTimeline, wantFFmpeg: true},
		{name: "timeline drift", probe: probeJSON(2, true), write: func(path string) error { return writeTestWAV(path, make([]int16, AnalysisSampleRate)) }, want: ErrTimeline, wantKind: FailureTimeline, wantFFmpeg: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if !test.wantFFmpeg {
				if err := os.Mkdir(filepath.Join(root, "E001"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(AnalysisWAVPath(root, 1), []byte("stale partial"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			runner := &fakeAudioRunner{probeStdout: test.probe, ffmpegErr: test.ffmpegErr}
			runner.onFFmpeg = func(_ context.Context, args []string) error {
				if test.write != nil {
					return test.write(args[len(args)-1])
				}
				return nil
			}
			preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
			_, err := preparer.Prepare(context.Background(), AudioPrepareRequest{SourceVideoPath: "secret-source.mp4", EpisodeNumber: 1, TaskTempDir: root})
			if !errors.Is(err, test.want) {
				t.Fatalf("Prepare error = %v, want %v", err, test.want)
			}
			var preparationError *PreparationError
			if !errors.As(err, &preparationError) || preparationError.Kind != test.wantKind || preparationError.Code() != DiagnosticCode {
				t.Fatalf("failure classification = %+v (%v)", preparationError, err)
			}
			if strings.Contains(err.Error(), "secret-source") || strings.Contains(err.Error(), "sensitive stderr") {
				t.Fatalf("diagnostic leaked sensitive detail: %v", err)
			}
			calls := runner.snapshotCalls()
			if test.wantFFmpeg && len(calls) != 2 || !test.wantFFmpeg && len(calls) != 1 {
				t.Fatalf("unexpected runner calls: %+v", calls)
			}
			if _, statErr := os.Lstat(AnalysisWAVPath(root, 1)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("partial output remains: %v", statErr)
			}
		})
	}
}

func TestFFmpegPreparerRejectsInvalidFormatBeforeCommands(t *testing.T) {
	runner := &fakeAudioRunner{}
	preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
	_, err := preparer.Prepare(context.Background(), AudioPrepareRequest{
		SourceVideoPath: "video.mp4", EpisodeNumber: 1, TaskTempDir: t.TempDir(),
		Format: PCMFormat{SampleRate: 8000, Channels: 1, BitsPerSample: 16},
	})
	if !errors.Is(err, ErrInvalidRequest) || len(runner.snapshotCalls()) != 0 {
		t.Fatalf("invalid format error/calls = %v/%d", err, len(runner.snapshotCalls()))
	}
	var preparationError *PreparationError
	if !errors.As(err, &preparationError) || preparationError.EpisodeNumber != 1 {
		t.Fatalf("invalid request lost episode identity: %+v", preparationError)
	}
}

func TestFFmpegPreparerCancellationKillsCommandAndRemovesPartial(t *testing.T) {
	root := t.TempDir()
	started := make(chan struct{})
	exited := make(chan struct{})
	runner := &fakeAudioRunner{probeStdout: probeJSON(10, true)}
	runner.onFFmpeg = func(ctx context.Context, args []string) error {
		if err := os.WriteFile(args[len(args)-1], []byte("partial"), 0o600); err != nil {
			return err
		}
		close(started)
		<-ctx.Done()
		close(exited)
		return ctx.Err()
	}
	preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := preparer.Prepare(ctx, AudioPrepareRequest{SourceVideoPath: "video.mp4", EpisodeNumber: 1, TaskTempDir: root})
		done <- err
	}()
	<-started
	cancel()
	err := <-done
	<-exited
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
	if _, statErr := os.Lstat(AnalysisWAVPath(root, 1)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("canceled output remains: %v", statErr)
	}
}

func TestFFmpegPreparerRejectsLinkedEpisodeDirectory(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "E001")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runner := &fakeAudioRunner{probeStdout: probeJSON(1, true)}
	preparer := NewFFmpegPreparer("ffmpeg-test", "ffprobe-test", runner)
	_, err := preparer.Prepare(context.Background(), AudioPrepareRequest{SourceVideoPath: "video.mp4", EpisodeNumber: 1, TaskTempDir: root})
	if !errors.Is(err, ErrUnsafeOutput) || len(runner.snapshotCalls()) != 0 {
		t.Fatalf("linked directory error/calls = %v/%d", err, len(runner.snapshotCalls()))
	}
	if contents, readErr := os.ReadFile(keep); readErr != nil || string(contents) != "keep" {
		t.Fatalf("linked target was modified: %q, %v", contents, readErr)
	}
}
