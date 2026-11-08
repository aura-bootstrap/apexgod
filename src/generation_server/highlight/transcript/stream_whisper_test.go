package transcript

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
)

type fakeStreamProcess struct {
	ctx           context.Context
	sent          []streamWireMessage
	responses     []streamWireMessage
	receiveCount  int
	blockAfter    int
	blocked       chan struct{}
	closeOnce     sync.Once
	blockedOnce   sync.Once
	closed        bool
}

func (p *fakeStreamProcess) Send(message streamWireMessage) error {
	p.sent = append(p.sent, message)
	return nil
}

func (p *fakeStreamProcess) Receive() (streamWireMessage, error) {
	p.receiveCount++
	if p.blockAfter > 0 && p.receiveCount > p.blockAfter {
		p.blockedOnce.Do(func() { close(p.blocked) })
		<-p.ctx.Done()
		return streamWireMessage{}, p.ctx.Err()
	}
	if len(p.responses) == 0 {
		return streamWireMessage{}, io.EOF
	}
	response := p.responses[0]
	p.responses = p.responses[1:]
	response.Protocol = StreamProtocolVersion
	response.RequestID = p.sent[0].RequestID
	return response, nil
}

func (p *fakeStreamProcess) Close() error {
	p.closeOnce.Do(func() { p.closed = true })
	return nil
}

func writeStreamTestPCM(t *testing.T, samples []int16) (audio.PreparedAudio, domain.Episode) {
	t.Helper()
	directory := t.TempDir()
	dataSize := len(samples) * 2
	data := make([]byte, 44+dataSize)
	copy(data[0:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(36+dataSize))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1)
	binary.LittleEndian.PutUint16(data[22:24], 1)
	binary.LittleEndian.PutUint32(data[24:28], audio.AnalysisSampleRate)
	binary.LittleEndian.PutUint32(data[28:32], audio.AnalysisSampleRate*2)
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], uint32(dataSize))
	for index, sample := range samples {
		binary.LittleEndian.PutUint16(data[44+index*2:46+index*2], uint16(sample))
	}
	wavPath := filepath.Join(directory, "audio.wav")
	if err := os.WriteFile(wavPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	duration := float64(len(samples)) / audio.AnalysisSampleRate
	video := filepath.Join(directory, "video.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	return audio.PreparedAudio{
		SourceVideoPath: video, WAVPath: wavPath, EpisodeNumber: 1,
		DurationSec: duration, MediaDurationSec: duration, SampleCount: int64(len(samples)),
		Format: audio.AnalysisFormat(), ContentSHA256: hex.EncodeToString(digest[:]),
	}, domain.Episode{EpisodeNumber: 1, VideoPath: video}
}

func floatPointerStream(value float64) *float64 { return &value }

func TestStreamingWhisperCPPUsesOneContinuousNativeProcess(t *testing.T) {
	samples := make([]int16, audio.AnalysisSampleRate)
	for index := range samples {
		samples[index] = int16(index % 100)
	}
	prepared, episode := writeStreamTestPCM(t, samples)
	first := streamTestItem(0, 0.5, "前半句")
	second := streamTestItem(0.5, 1, "后半句")
	process := &fakeStreamProcess{responses: []streamWireMessage{
		{Type: "ready"},
		{Type: "hypothesis", Revision: 1, CommittedThroughSec: floatPointerStream(0.5), Items: []domain.TranscriptItem{first}},
		{Type: "hypothesis", Revision: 2, CommittedThroughSec: floatPointerStream(1), Items: []domain.TranscriptItem{first, second}},
		{Type: "final", Revision: 3, CommittedThroughSec: floatPointerStream(1), Items: []domain.TranscriptItem{first, second}, Final: true},
	}}
	var arguments []string
	calls := 0
	backend := &StreamingWhisperCPP{
		CLIPath: "whisper-stream", ModelPath: "model.bin", Threads: 3, PCMChunkSamples: 8000,
		processFactory: func(_ context.Context, args ...string) (streamProcess, error) {
			calls++
			arguments = append([]string(nil), args...)
			return process, nil
		},
	}
	options := DefaultStreamOptions()
	options.StableRounds = 1
	options.FinalizeDelaySec = 0
	commits := []StreamCommit{}
	if err := backend.TranscribeStream(context.Background(), episode, prepared, options, func(commit StreamCommit) error {
		commits = append(commits, commit)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(arguments) == 0 || arguments[0] != "whisper-stream" || arguments[1] != StreamProtocolArgument {
		t.Fatalf("native process argv/calls = %v/%d", arguments, calls)
	}
	for _, argument := range arguments {
		if argument == "-f" {
			t.Fatalf("batch whisper-cli file mode was used: %v", arguments)
		}
	}
	if len(process.sent) != 4 || process.sent[0].Type != "start" || process.sent[1].Type != "audio" ||
		process.sent[2].Type != "audio" || process.sent[3].Type != "finalize" {
		t.Fatalf("long-lived protocol messages = %+v", process.sent)
	}
	if *process.sent[1].StartSec != 0 || *process.sent[1].EndSec != 0.5 ||
		*process.sent[2].StartSec != 0.5 || *process.sent[2].EndSec != 1 {
		t.Fatalf("PCM absolute source boundaries are wrong: %+v", process.sent[1:3])
	}
	decoded, err := base64.StdEncoding.DecodeString(process.sent[1].PCM)
	if err != nil || len(decoded) != 16000 {
		t.Fatalf("bounded PCM payload length/error = %d/%v", len(decoded), err)
	}
	if len(commits) != 3 || len(commits[0].Items) != 1 || len(commits[1].Items) != 1 ||
		!commits[2].Final || commits[2].Revision != 3 {
		t.Fatalf("stable commits = %+v", commits)
	}
	if commits[0].Items[0].Text != first.Text || commits[1].Items[0].Text != second.Text {
		t.Fatalf("continuous hypothesis prefix mapping = %+v", commits)
	}
	if !process.closed {
		t.Fatal("native process was not reaped")
	}
}

func TestStreamingWhisperCPPCancelInFlight(t *testing.T) {
	prepared, episode := writeStreamTestPCM(t, []int16{1, 2, 3, 4})
	ctx, cancel := context.WithCancel(context.Background())
	process := &fakeStreamProcess{ctx: ctx, blockAfter: 1, blocked: make(chan struct{}), responses: []streamWireMessage{{Type: "ready"}}}
	backend := &StreamingWhisperCPP{
		CLIPath: "whisper-stream", ModelPath: "model.bin", PCMChunkSamples: 2,
		processFactory: func(_ context.Context, _ ...string) (streamProcess, error) { return process, nil },
	}
	result := make(chan error, 1)
	go func() {
		result <- backend.TranscribeStream(ctx, episode, prepared, DefaultStreamOptions(), func(StreamCommit) error { return nil })
	}()
	select {
	case <-process.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not reach in-flight process receive")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || !process.closed {
			t.Fatalf("stream cancellation error/closed = %v/%v", err, process.closed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream transcription did not return after cancellation")
	}
}

func TestStreamingWhisperCPPRejectsBackendProtocolErrorWithoutRawOutput(t *testing.T) {
	prepared, episode := writeStreamTestPCM(t, []int16{1, 2})
	process := &fakeStreamProcess{responses: []streamWireMessage{{Type: "error", ErrorCode: "invalid_state"}}}
	backend := &StreamingWhisperCPP{
		CLIPath: "whisper-stream", ModelPath: "model.bin",
		processFactory: func(_ context.Context, _ ...string) (streamProcess, error) { return process, nil },
	}
	err := backend.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(StreamCommit) error { return nil })
	if !errors.Is(err, ErrStreamProtocol) || err.Error() != ErrStreamProtocol.Error()+": backend_invalid_state" {
		t.Fatalf("sanitized backend error = %v", err)
	}
}

func TestStreamingWhisperCPPArgumentOrderIsDeterministic(t *testing.T) {
	backend := &StreamingWhisperCPP{CLIPath: "stream", ModelPath: "model", Threads: 2, VAD: true, VADModelPath: "vad"}
	want := []string{"stream", StreamProtocolArgument, "--model", "model", "--threads", "2", "--vad", "--vad-model", "vad"}
	if got := backend.streamArguments(); !reflect.DeepEqual(got, want) {
		t.Fatalf("stream arguments = %v, want %v", got, want)
	}
}
