package transcript

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

type fakeRunner struct {
	calls [][]string
	json  string
}

func (f *fakeRunner) Run(_ context.Context, args ...string) (string, string, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	if len(args) > 0 && args[0] == "whisper-cli" {
		output := ""
		for index, arg := range args {
			if arg == "-of" {
				output = args[index+1] + ".json"
			}
		}
		if err := os.WriteFile(output, []byte(f.json), 0o600); err != nil {
			return "", "", err
		}
	}
	return "", "", nil
}

func TestWhisperCPPCommandsAndWordNormalization(t *testing.T) {
	directory := t.TempDir()
	model := filepath.Join(directory, "model.bin")
	if err := os.WriteFile(model, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{json: `{"transcription":[{"offsets":{"from":1000,"to":3000},"text":"你好。","tokens":[{"offsets":{"from":1000,"to":1500},"text":"你","p":0.9},{"offsets":{"from":1500,"to":3000},"text":"好。","p":0.8},{"offsets":{"from":0,"to":0},"text":"<|endoftext|>","p":1}]}]}`}
	whisper := &WhisperCPP{
		CLIPath: "whisper-cli", ModelPath: model, FFmpegPath: "ffmpeg", WorkDir: directory,
		Threads: 3, VAD: true, VADModelPath: "vad.bin", Runner: runner,
	}
	result, err := whisper.Transcribe(context.Background(), domain.Episode{EpisodeNumber: 1, VideoPath: "视频.mp4"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ConfirmedNoSpeech || len(result.Items) != 1 || len(result.Items[0].Words) != 1 {
		t.Fatalf("whisper 结果错误: %+v", result)
	}
	word := result.Items[0].Words[0]
	if word.StartSec != 1 || word.EndSec != 3 || word.Probability == nil || *word.Probability != 0.8 {
		t.Fatalf("词级规范化错误: %+v", word)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("命令数错误: %v", runner.calls)
	}
	wantAudio := []string{"ffmpeg", "-hide_banner", "-loglevel", "error", "-i", "视频.mp4", "-vn", "-ac", "1", "-ar", "16000", "-y", filepath.Join(directory, "E001", "audio.wav")}
	if !reflect.DeepEqual(runner.calls[0], wantAudio) {
		t.Fatalf("音频命令错误:\n got %v\nwant %v", runner.calls[0], wantAudio)
	}
	whisperArgs := runner.calls[1]
	for _, required := range []string{"-ml", "-sow", "-ojf", "--vad", "--vad-model"} {
		if !contains(whisperArgs, required) {
			t.Fatalf("whisper 参数缺少 %s: %v", required, whisperArgs)
		}
	}
}

func TestWhisperJSONRetainsInvalidAlignmentEvidence(t *testing.T) {
	tests := []string{
		`{"transcription":[{"offsets":{"from":1000,"to":3000},"text":"你好。","tokens":[{"text":"你好。","p":0.9}]}]}`,
		`{"transcription":[{"offsets":{"from":1000,"to":3000},"text":"你好。","tokens":[{"offsets":{"from":900,"to":3000},"text":"你好。","p":0.9}]}]}`,
		`{"transcription":[{"offsets":{"from":1000,"to":3000},"text":"你好。","tokens":[{"offsets":{"from":1000,"to":3000},"text":"不同","p":0.9}]}]}`,
	}
	for _, input := range tests {
		items, err := ParseWhisperJSON([]byte(input))
		if err != nil || len(items) != 1 || len(items[0].Words) == 0 {
			t.Fatalf("异常对齐证据丢失: items=%+v err=%v", items, err)
		}
		units := domain.Transcript{Source: "whisper-cli:test", Items: items}
		if items[0].Words[0].StartSec == items[0].StartSec && items[0].Words[0].EndSec == items[0].EndSec && items[0].Words[0].Text == items[0].Text {
			t.Fatalf("测试未构造出无效词对齐: %+v", units)
		}
	}
}

func TestParseWhisperJSONEmptyDoesNotProveSilence(t *testing.T) {
	items, err := ParseWhisperJSON([]byte(`{"transcription":[]}`))
	if err != nil || len(items) != 0 {
		t.Fatalf("空 JSON 解析错误: %v %v", items, err)
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
